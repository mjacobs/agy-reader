package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// lookupFixture is a T3 Code store whose log names a service that runs handle for
// request number n, counted from 1.
func lookupFixture(t *testing.T, handle func(n int32, w http.ResponseWriter, r *http.Request)) (root, base string, asked *atomic.Int32) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	asked = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		handle(asked.Add(1), w, r)
	}))
	t.Cleanup(srv.Close)
	root = t.TempDir()
	writeACPLog(t, root, "acp-server-1.log", srv.URL)
	return root, srv.URL, asked
}

func writeACPLog(t *testing.T, root, name, base string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	port := base[strings.LastIndex(base, ":")+1:]
	if err := os.WriteFile(filepath.Join(root, "log", name), []byte("Language server listening on random port at "+port+" for HTTP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func list(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"trajectorySummaries":{}}`) }

func silent(_ int32, _ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func TestACPLookupTakesALateAnswer(t *testing.T) {
	answer := make(chan struct{})
	root, base, asked := lookupFixture(t, func(_ int32, w http.ResponseWriter, r *http.Request) {
		select {
		case <-answer:
			list(w)
		case <-r.Context().Done():
		}
	})
	l := &ACPLookup{firstWait: 50 * time.Millisecond}
	for range 3 {
		if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrACPUndecided) || errors.Is(err, ErrUnverifiedACPDaemon) {
			t.Fatalf("got %v, want ErrACPUndecided", err)
		}
	}
	close(answer)
	deadline := time.Now().Add(5 * time.Second)
	for len(l.open) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	conn, err := l.Discover(t.Context(), root)
	if err != nil || conn.BaseURL != base {
		t.Fatalf("got %+v, %v, want the late answer to count", conn, err)
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("asked %d times, want once", n)
	}
	// The next lookup does not live on the old answer.
	if conn, err = l.Discover(t.Context(), root); err != nil || conn.BaseURL != base || asked.Load() != 2 {
		t.Fatalf("got %+v, %v after %d questions, want a second question", conn, err, asked.Load())
	}
}

// A port that never answers is undecided only for its first question. Afterwards it
// is unverified, as before, so a watch can still end as idle.
func TestACPLookupSilentPortIsUnverifiedAfterTheLimit(t *testing.T) {
	root, _, _ := lookupFixture(t, silent)
	l := &ACPLookup{firstWait: 20 * time.Millisecond, limit: 200 * time.Millisecond}
	if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrACPUndecided) {
		t.Fatalf("got %v, want ErrACPUndecided", err)
	}
	for range 5 {
		time.Sleep(150 * time.Millisecond)
	}
	for range 3 {
		if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrUnverifiedACPDaemon) {
			t.Fatalf("got %v, want ErrUnverifiedACPDaemon", err)
		}
	}
}

func TestACPLookupFindsDaemonThatLeftOneRequestHanging(t *testing.T) {
	root, base, _ := lookupFixture(t, func(n int32, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			silent(n, w, r)
			return
		}
		list(w)
	})
	l := &ACPLookup{firstWait: 50 * time.Millisecond, limit: 100 * time.Millisecond}
	if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrACPUndecided) {
		t.Fatalf("got %v, want ErrACPUndecided", err)
	}
	time.Sleep(200 * time.Millisecond)
	l.firstWait = 5 * time.Second
	if conn, err := l.Discover(t.Context(), root); err != nil || conn.BaseURL != base {
		t.Fatalf("got %+v, %v, want the daemon", conn, err)
	}
}

// A newer log names another port, about which the open question says nothing.
func TestACPLookupAsksANewPortAtOnce(t *testing.T) {
	root, _, _ := lookupFixture(t, silent)
	l := &ACPLookup{firstWait: 50 * time.Millisecond}
	if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrACPUndecided) {
		t.Fatalf("got %v, want ErrACPUndecided", err)
	}
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { list(w) }))
	defer second.Close()
	writeACPLog(t, root, "acp-server-2.log", second.URL)
	l.firstWait = 5 * time.Second
	if conn, err := l.Discover(t.Context(), root); err != nil || conn.BaseURL != second.URL {
		t.Fatalf("got %+v, %v, want %s", conn, err, second.URL)
	}
}

func TestACPLookupRefusalAndCancel(t *testing.T) {
	root, _, _ := lookupFixture(t, func(_ int32, w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	if _, err := new(ACPLookup).Discover(t.Context(), root); !errors.Is(err, ErrUnverifiedACPDaemon) {
		t.Fatalf("got %v, want a refusal at once", err)
	}
	root, _, _ = lookupFixture(t, silent)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := new(ACPLookup).Discover(ctx, root); err == nil || time.Since(start) > time.Second {
		t.Fatalf("got %v after %s, want an error once ctx ends", err, time.Since(start))
	}
}

// Once a port was silent, each later question may hold up its caller only briefly.
func TestACPLookupWaitsBrieflyForAPortThatWasSilent(t *testing.T) {
	root, _, asked := lookupFixture(t, silent)
	l := &ACPLookup{firstWait: time.Second, limit: 1200 * time.Millisecond}
	if _, err := l.Discover(t.Context(), root); !errors.Is(err, ErrACPUndecided) {
		t.Fatalf("got %v, want ErrACPUndecided", err)
	}
	time.Sleep(400 * time.Millisecond)
	start := time.Now()
	_, err := l.Discover(t.Context(), root)
	if took := time.Since(start); err == nil || asked.Load() != 2 || took > 700*time.Millisecond {
		t.Fatalf("got %v after %s and %d questions, want a second question that waits about %s", err, took, asked.Load(), acpRetryWait)
	}
}
