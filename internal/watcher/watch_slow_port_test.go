package watcher

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// slowACPDaemon is acpDaemon with a listing that takes delay.
func slowACPDaemon(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	srv := acpDaemon(t)
	next := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
	return srv
}

func slowPortEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
}

func waitSaved(t *testing.T, root, id string, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	path := filepath.Join(root, "conversations", id+".trajectory.json")
	for {
		if _, err := os.Stat(path); err == nil {
			return time.Since(start)
		}
		if time.Since(start) > limit {
			t.Fatalf("%s not saved within %s", id, limit)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// startLoop runs RunLoop and returns its result channel. The loop ends with the test.
func startLoop(t *testing.T, roots []string, interval, idle time.Duration) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done, ended := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(ended)
		done <- RunLoop(ctx, roots, interval, idle)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the watch did not stop")
		}
	})
	return done
}

// agy-reader#zf3b: every poll of every store used to wait two seconds for one T3 Code
// port that accepted connections and did not answer.
func TestSilentT3PortDoesNotDelayOtherStores(t *testing.T) {
	slowPortEnv(t)
	silent := slowACPDaemon(t, time.Hour)
	t3 := t.TempDir()
	for i := range 3 {
		advertiseACPLog(t, t3, silent.URL)
		dir := filepath.Join(t3, "log")
		if err := os.Rename(filepath.Join(dir, "acp-server-20260101_000000-111.log"), filepath.Join(dir, fmt.Sprintf("acp-server-%d.log", i))); err != nil {
			t.Fatal(err)
		}
	}
	cli := t.TempDir()
	seedPB(t, cli, "conversations", "first", time.Now().Add(-time.Hour))
	srv := fakeDaemon(t, nil)
	t.Cleanup(srv.Close)
	advertiseCLIDaemon(t, cli, srv.URL)

	startLoop(t, []string{cli, t3}, 100*time.Millisecond, 0)
	waitSaved(t, cli, "first", 5*time.Second)
	for i := range 4 {
		id := fmt.Sprintf("later-%d", i)
		seedPB(t, cli, "conversations", id, time.Now().Add(-time.Hour))
		if took := waitSaved(t, cli, id, 10*time.Second); took > 1500*time.Millisecond {
			t.Errorf("%s saved after %s behind the silent port", id, took)
		}
	}
}

// agy-reader#3ede: a listing slower than two seconds made rediscovery drop the daemon
// and count the poll as idle.
func TestSlowT3ListingKeepsTheDaemon(t *testing.T) {
	slowPortEnv(t)
	srv := slowACPDaemon(t, 2500*time.Millisecond)
	root := t.TempDir()
	advertiseACPLog(t, root, srv.URL)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{BaseURL: srv.URL}, false, log.New(&logs, "", 0), time.Second, time.Second, nil)
	w.ConsecutiveFailures, w.IdleTicks = 1, 1
	if w.Tick() || w.IdleTicks != 1 || w.BaseURL != srv.URL {
		t.Fatalf("a poll without an answer yet: idle polls %d, address %q, want 1 and %s: %s", w.IdleTicks, w.BaseURL, srv.URL, logs.String())
	}
	time.Sleep(time.Second)
	w.Tick()
	waitSaved(t, root, "aaa", 0)
	if w.IdleTicks != 0 || w.ConsecutiveFailures != 0 {
		t.Fatalf("idle polls %d and failures %d after a sync", w.IdleTicks, w.ConsecutiveFailures)
	}
}

func TestWatchWithSlowT3ListingDoesNotEndAsIdle(t *testing.T) {
	slowPortEnv(t)
	// With a token, the connection that carries it waits for a listing of its own.
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "made-up-token")
	srv := slowACPDaemon(t, 3*time.Second)
	root := t.TempDir()
	advertiseACPLog(t, root, srv.URL)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	startLoop(t, []string{root}, 200*time.Millisecond, 400*time.Millisecond)
	waitSaved(t, root, "aaa", 15*time.Second)
}

func TestWatchWithSilentT3PortStillEndsAsIdle(t *testing.T) {
	slowPortEnv(t)
	srv := slowACPDaemon(t, time.Hour)
	root := t.TempDir()
	advertiseACPLog(t, root, srv.URL)
	select {
	case err := <-startLoop(t, []string{root}, 200*time.Millisecond, 400*time.Millisecond):
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(discovery.ACPAnswerLimit + 10*time.Second):
		t.Fatal("a port that never answers kept the watch from ending")
	}
}

// The answer of a slow T3 Code can be used after it has quit. By then another service
// can have the port, and it must not get the token (agy-reader#f30g).
func TestLateT3AnswerSendsNoTokenToNextService(t *testing.T) {
	const token = "made-up-token"
	slowPortEnv(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", token)
	srv := slowACPDaemon(t, 2500*time.Millisecond)
	root := t.TempDir()
	advertiseACPLog(t, root, srv.URL)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{}, false, log.New(&logs, "", 0), time.Second, 0, nil)
	w.Tick()
	time.Sleep(time.Second)
	requests, tokens := takePort(t, srv, token)
	w.Tick()
	if !strings.Contains(logs.String(), "discovered at "+srv.URL) || requests.Load() == 0 {
		t.Fatalf("the late answer was not used: %s", logs.String())
	}
	w.Tick()
	if tokens.Load() != 0 || w.BaseURL != "" {
		t.Fatalf("the next service got the token %d time(s), address %q: %s", tokens.Load(), w.BaseURL, logs.String())
	}
}

func TestQuietWatchAfterLateT3Listing(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprintf("replaced=%v", replaced), func(t *testing.T) {
			slowPortEnv(t)
			srv := slowACPDaemon(t, 2500*time.Millisecond)
			var listings atomic.Int32
			next := srv.Config.Handler
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
					listings.Add(1)
				}
				next.ServeHTTP(w, r)
			})
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "conversations"), 0700); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			w := NewWatcher(t.Context(), root, discovery.Connection{}, false, log.New(&logs, "", 0), time.Second, 2*time.Second, nil)
			if w.Tick() || w.IdleTicks != 1 {
				t.Fatal("first missing poll should count toward idle")
			}
			advertiseACPLog(t, root, srv.URL)
			if w.Tick() || !w.undecided || w.IdleTicks != 1 {
				t.Fatal("an outstanding listing should preserve the idle count")
			}
			time.Sleep(time.Second)
			if replaced {
				takePort(t, srv, "unused")
				for range 6 {
					if w.Tick() && w.BaseURL == "" {
						return
					}
				}
				t.Fatalf("the replacement kept watch awake: %s", logs.String())
			}
			w.Tick()
			if w.BaseURL != srv.URL {
				t.Fatalf("lost the discovered address: %s", logs.String())
			}
			if err := os.Truncate(filepath.Join(root, "log", "acp-server-20260101_000000-111.log"), 0); err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Second)
			for range 3 {
				if w.Tick() || w.IdleTicks != 0 || w.BaseURL != srv.URL {
					t.Fatalf("quiet daemon did not settle: %s", logs.String())
				}
			}
			if n := listings.Load(); n != 2 {
				t.Fatalf("got %d listings, want discovery and one confirmation", n)
			}
			srv.Close()
			if w.Tick() || !w.Tick() {
				t.Fatalf("expected two missing polls after recovery: %s", logs.String())
			}
		})
	}
}

// A server that lists slowly and always refuses one conversation is looked up again
// after each poll. Its refusal shows that it is up, so an earlier outage is forgotten.
func TestQuietWatchForgetsOutageWhenSlowT3DaemonRefuses(t *testing.T) {
	slowPortEnv(t)
	srv := slowACPDaemon(t, 2500*time.Millisecond)
	next := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("denied")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
	root := t.TempDir()
	seedPB(t, root, "conversations", "denied", time.Now())
	seedPB(t, root, "conversations", "allowed", time.Now().Add(-time.Hour))
	advertiseACPLog(t, root, srv.URL)
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{}, false, log.New(&logs, "", 0), time.Second, 2*time.Second, nil)
	poll := func() {
		t.Helper()
		if w.Tick() {
			t.Fatalf("watch expired with a server that answers:\n%s", logs.String())
		}
		time.Sleep(time.Second)
	}
	for len(w.forbiddenOnly) == 0 {
		if poll(); strings.Count(logs.String(), "tick:") > 10 {
			t.Fatalf("the refused conversation was not set aside:\n%s", logs.String())
		}
	}
	w.IdleTicks = 1 // one short outage
	for range 8 {
		if poll(); w.IdleTicks == 0 {
			return
		}
	}
	t.Fatalf("healthy polls kept the count of the earlier outage:\n%s", logs.String())
}
