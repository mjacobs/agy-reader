package watcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const secondID = "22222222-2222-4222-8222-222222222222"

func payloadFor(id, text string) []byte {
	return []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":%q}}]}`, id, text))
}

// requestID returns the conversation a JSON daemon request names.
func requestID(r *http.Request) string {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		CascadeID string `json:"cascadeId"`
	}
	_ = json.Unmarshal(body, &req)
	return req.CascadeID
}

// shellVerifier runs script as the agy-pair helper. The script receives the
// private run directory as $1 and must print the isolated daemon's ready line.
func shellVerifier(t *testing.T, script string) *copyVerifier {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the isolated verifier helper is a POSIX shell script")
	}
	return &copyVerifier{
		config:      verifierConfig{Command: []string{"/bin/sh", "-c", script, "sh"}, Directory: t.TempDir()},
		lastAttempt: map[string]time.Time{},
	}
}

// readyVerifier is an isolated verifier whose agy daemon is at url.
func readyVerifier(t *testing.T, url string) *copyVerifier {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return shellVerifier(t, `printf '{"Port":`+port+`,"Token":"isolated"}\n'; cat >/dev/null`)
}

func oneTick(t *testing.T, w *Watcher, logs *bytes.Buffer) (expired bool, synced int) {
	t.Helper()
	count := func() int { return strings.Count("\n"+logs.String(), "\nsynced ") }
	before := count()
	expired = w.Tick()
	return expired, count() - before
}

// TestPollThatSyncsKeepsWatchRunning is Matt's rule on agy-reader#8d4y
// (2026-12-07): a poll in which any conversation syncs, through any daemon,
// a standalone session or the isolated verifier, does not count toward the
// idle timeout, also when the same poll was refused or then found its daemon
// unreachable. A poll that syncs nothing still counts. The idle timeout is one
// poll and an earlier poll already counted (agy-reader#kgvv: no root expires on
// its first counted poll), so a poll that counts expires the root.
func TestPollThatSyncsKeepsWatchRunning(t *testing.T) {
	type row struct {
		name       string
		setup      func(t *testing.T, logs *bytes.Buffer) *Watcher
		wantSynced int
		wantIdle   bool
	}
	pinnedWatcher := func(t *testing.T, root string, client *daemon.Client, logs *bytes.Buffer) *Watcher {
		w := authWatcher(t, root, client, logs)
		w.IdleTimeout = w.Interval
		return w
	}
	rows := []row{
		{
			name: "sync and refusal through one daemon",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				root := t.TempDir()
				seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
				seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
				served := fakeDaemon(t, nil)
				t.Cleanup(served.Close)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					if bytes.Contains(body, []byte("denied")) {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					served.Config.Handler.ServeHTTP(w, r)
				}))
				t.Cleanup(srv.Close)
				return pinnedWatcher(t, root, daemon.NewClient(srv.URL), logs)
			},
			wantSynced: 1,
		},
		{
			name: "sync and then the daemon unreachable",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				root := t.TempDir()
				seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
				seedPB(t, root, "conversations", "bbb", time.Now().Add(-2*time.Hour))
				var aaaRequests atomic.Int32
				srv := fakeDaemon(t, nil)
				inner := srv.Config.Handler
				srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					if bytes.Contains(body, []byte("aaa")) {
						aaaRequests.Add(1)
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					inner.ServeHTTP(w, r)
				})
				t.Cleanup(srv.Close)
				client := daemon.NewClient(srv.URL)
				// One connection per request; once aaa's three requests are
				// answered, every new connection is refused.
				var dialer net.Dialer
				client.HTTP.Transport = &http.Transport{
					DisableKeepAlives: true,
					DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
						if aaaRequests.Load() >= 3 {
							return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
						}
						return dialer.DialContext(ctx, network, addr)
					},
				}
				return pinnedWatcher(t, root, client, logs)
			},
			wantSynced: 1,
		},
		{
			name: "sync through a standalone session, shared server refuses another",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
				root, s, _ := completeFixture(t)
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(s.PBPath, old, old); err != nil {
					t.Fatal(err)
				}
				seedPB(t, root, "conversations", "denied", time.Now())
				shared := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if requestID(r) == "denied" {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					http.Error(w, "internal error", http.StatusInternalServerError)
				}))
				t.Cleanup(shared.Close)
				standalone := newPayloadDaemon(t, completePayload("current"))
				advertiseCLIDaemon(t, root, standalone.URL)
				withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: "shared-secret", Shared: true})
				return &Watcher{
					Ctx: t.Context(), Root: root, BaseURL: shared.URL,
					Client:   &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true},
					Logger:   log.New(logs, "", 0),
					Interval: 10 * time.Millisecond, IdleTimeout: 10 * time.Millisecond,
				}
			},
			wantSynced: 1,
		},
		{
			name: "sync through the isolated verifier, live daemon refuses another",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
				root, s, _ := completeFixture(t)
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(s.PBPath, old, old); err != nil {
					t.Fatal(err)
				}
				seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
				live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if requestID(r) == "denied" {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					_, _ = io.WriteString(w, `{}`)
				}))
				t.Cleanup(live.Close)
				isolated := newPayloadDaemon(t, completePayload("current"))
				w := pinnedWatcher(t, root, daemon.NewClient(live.URL), logs)
				w.verifier = readyVerifier(t, isolated.URL)
				return w
			},
			wantSynced: 1,
		},
		{
			name: "no sync, refusal",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
				root := t.TempDir()
				seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				}))
				t.Cleanup(srv.Close)
				return pinnedWatcher(t, root, daemon.NewClient(srv.URL), logs)
			},
			wantIdle: true,
		},
		{
			name: "no contact",
			setup: func(t *testing.T, logs *bytes.Buffer) *Watcher {
				root := t.TempDir()
				seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
				srv := httptest.NewServer(http.NotFoundHandler())
				url := srv.URL
				srv.Close()
				return pinnedWatcher(t, root, daemon.NewClient(url), logs)
			},
			wantIdle: true,
		},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			var logs bytes.Buffer
			w := tc.setup(t, &logs)
			// An earlier poll counted, so this one is the second the idle rule
			// needs. A poll that does not count resets the streak to zero.
			w.IdleTicks = 1
			expired, synced := oneTick(t, w, &logs)
			if synced != tc.wantSynced {
				t.Fatalf("synced %d conversation(s), want %d\n%s", synced, tc.wantSynced, logs.String())
			}
			if idle := w.IdleTicks > 0; idle != tc.wantIdle || expired != tc.wantIdle {
				t.Fatalf("poll counted toward idle=%v (idle ticks %d, expired %v), want %v\n%s", idle, w.IdleTicks, expired, tc.wantIdle, logs.String())
			}
			if tc.wantSynced > 0 && strings.Contains(logs.String(), "sync blocked") {
				t.Fatalf("a poll that synced logged that sync was blocked\n%s", logs.String())
			}
		})
	}
}

// agy-reader#18d3: one isolated verification per poll postpones a second
// eligible conversation, but the live daemon's reply for it carried the
// conversation, so the daemon accepted the credential. That evidence counts
// before the postponement: a third conversation's HTTP 401 is specific to it,
// and the poll, which synced nothing, does not count toward the idle timeout.
func TestPostponedConversationKeepsItsServedEvidence(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	now := time.Now()
	first := filepath.Join(dir, completeID+".db")
	testfixture.Source(t, first, completePayload("current"))
	second := filepath.Join(dir, secondID+".db")
	testfixture.Source(t, second, payloadFor(secondID, "current"))
	for path, mtime := range map[string]time.Time{first: now.Add(-time.Hour), second: now.Add(-2 * time.Hour)} {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	seedPB(t, root, "conversations", "denied", now.Add(-3*time.Hour))
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := requestID(r)
		switch {
		case id == "denied":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case id == secondID && strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(secondID, "stale"))
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(live.Close)
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
	w.IdleTimeout = w.Interval
	// The first conversation spends the poll's one isolated verification,
	// which fails.
	w.verifier = shellVerifier(t, "exit 1")

	expired := w.Tick()
	if !strings.Contains(logs.String(), "isolated verification for "+completeID+" failed") {
		t.Fatalf("the first conversation did not spend the poll's isolated verification\n%s", logs.String())
	}
	if _, tried := w.verifier.lastAttempt[second]; tried {
		t.Fatalf("the second conversation was not postponed\n%s", logs.String())
	}
	if expired || w.ConsecutiveFailures != 0 || w.AuthBlocked {
		t.Fatalf("the postponed conversation's served reply was not counted: expired=%v failures=%d blocked=%v\n%s", expired, w.ConsecutiveFailures, w.AuthBlocked, logs.String())
	}
	if !w.forbiddenOnly.has(filepath.Join(dir, "denied.pb"), refusalKey(w.Client)) {
		t.Fatalf("the refusal was not remembered as specific to its conversation\n%s", logs.String())
	}
}

// sharedAndStandalone builds an unpinned poll against a shared CLI server and
// a standalone session advertised in the store. shared answers the shared
// server's requests; the standalone session serves every seeded legacy
// conversation.
func sharedAndStandalone(t *testing.T, root string, shared http.HandlerFunc) (poll func() (synced int), client *daemon.Client, failures *int, blocked *bool, forbidden forbiddenOnly, logs *bytes.Buffer, standalone *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(shared)
	t.Cleanup(srv.Close)
	standalone = fakeDaemon(t, nil)
	t.Cleanup(standalone.Close)
	advertiseCLIDaemon(t, root, standalone.URL)
	client = &daemon.Client{BaseURL: srv.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true}
	logs = new(bytes.Buffer)
	logger := log.New(logs, "", 0)
	failures = new(int)
	blocked = new(bool)
	forbidden = forbiddenOnly{}
	held := RefusalMemo{}
	poll = func() int {
		synced, _, _, _, authBlocked := watchTickCachedPolicy(t.Context(), client, root, logger, failures, false, held, nil, nil, *blocked, nil, forbidden, nil, nil, nil, nil)
		*blocked = authBlocked
		return synced
	}
	return poll, client, failures, blocked, forbidden, logs, standalone
}

// agy-reader#2wzn: the shared server returns the older conversation's
// trajectory and then fails only its full-detail request, which a standalone
// session serves. The shared server's own reply carried the conversation with
// its endpoint and token, so its HTTP 401 for `denied` is specific to that
// conversation, also on later polls after the older conversation is current.
func TestSharedServerOwnReplyCountsWhenStandaloneServes(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	seedPB(t, root, "conversations", "older", time.Now().Add(-time.Hour))
	seedPB(t, root, "conversations", "denied", time.Now())
	poll, _, failures, blocked, forbidden, logs, _ := sharedAndStandalone(t, root, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			CascadeID          string `json:"cascadeId"`
			DisableRehydration bool   `json:"disableRehydration"`
		}
		_ = json.Unmarshal(body, &req)
		switch {
		case req.CascadeID == "denied":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case req.DisableRehydration:
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			fmt.Fprintf(w, `{"trajectory":{"cascadeId":%q,"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hi"}}]}}`, req.CascadeID)
		}
	})
	if synced := poll(); synced != 1 {
		t.Fatalf("the standalone session did not serve the older conversation: synced=%d\n%s", synced, logs.String())
	}
	for i := 1; i <= 3; i++ {
		if *failures != 0 || *blocked {
			t.Fatalf("poll %d: the shared server's own reply was lost: failures=%d blocked=%v\n%s", i, *failures, *blocked, logs.String())
		}
		if len(forbidden) != 1 {
			t.Fatalf("poll %d: `denied` not remembered as refused only for itself: %v\n%s", i, forbidden, logs.String())
		}
		poll()
	}
}

// agy-reader#x9w6r: the shared server refuses `denied` while serving
// `allowed`, so `denied` is forbidden-only. A later poll in which the shared
// server fails `denied` with HTTP 500 and a standalone session serves it does
// not show the shared server served it: the remembered refusal stays, and a
// renewed HTTP 403 for `denied` does not count toward the idle timeout.
func TestStandaloneSyncKeepsSharedServerForbiddenOnly(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	seedPB(t, root, "conversations", "allowed", time.Now().Add(-time.Hour))
	denied := seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
	var phase atomic.Int32
	inner := fakeDaemon(t, nil)
	t.Cleanup(inner.Close)
	poll, _, failures, blocked, forbidden, logs, standalone := sharedAndStandalone(t, root, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("denied")) {
			if phase.Load() == 2 {
				http.Error(w, "internal error", http.StatusInternalServerError)
			} else {
				http.Error(w, "forbidden", http.StatusForbidden)
			}
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		inner.Config.Handler.ServeHTTP(w, r)
	})
	phase.Store(1)
	if synced := poll(); synced != 1 || len(forbidden) != 1 {
		t.Fatalf("poll 1: synced=%d forbidden=%v, want `allowed` synced and `denied` forbidden-only\n%s", synced, forbidden, logs.String())
	}
	phase.Store(2)
	if synced := poll(); synced != 1 {
		t.Fatalf("poll 2: the standalone session at %s did not serve `denied`: synced=%d\n%s", standalone.URL, synced, logs.String())
	}
	if len(forbidden) != 1 {
		t.Fatalf("poll 2: a standalone sync erased the shared server's remembered refusal\n%s", logs.String())
	}
	phase.Store(3)
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(denied, future, future); err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= 5; i++ {
		if synced := poll(); synced != 0 || *failures != 0 || *blocked {
			t.Fatalf("poll %d: synced=%d failures=%d blocked=%v, want the remembered refusal to keep counting as contact\n%s", i, synced, *failures, *blocked, logs.String())
		}
	}
}
