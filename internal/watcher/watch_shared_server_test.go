package watcher

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
)

// A request the shared CLI server fails may still succeed in a standalone
// agy session holding the conversation; any other server's failure keeps
// the earlier behavior and asks no one else.
func TestFetchFallsBackFromFailedSharedServer(t *testing.T) {
	for _, shared := range []bool{true, false} {
		root, s, _ := completeFixture(t)
		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "internal error", http.StatusInternalServerError)
		}))
		defer failing.Close()
		standalone := newPayloadDaemon(t, completePayload("current"))
		client := daemon.NewClient(failing.URL)
		client.Shared = shared
		candidates := func(context.Context, string) []discovery.Connection {
			return []discovery.Connection{{BaseURL: failing.URL}, {BaseURL: standalone.URL}}
		}
		traj, err := session.FetchCandidatesContext(t.Context(), client, root, s, false, candidates)
		if shared && (err != nil || traj == nil || standalone.calls.Load() == 0) {
			t.Fatalf("shared server failure did not reach the standalone session: %v", err)
		}
		if !shared && (err == nil || standalone.calls.Load() != 0) {
			t.Fatalf("a standalone failure asked another server: %v, %d calls", err, standalone.calls.Load())
		}
		if client.BaseURL != failing.URL {
			t.Fatal("the watcher's client was moved off the shared server")
		}
	}
}

// Once the shared server cannot be confirmed, the watcher must not send its
// token to whatever now listens on the port.
func TestWatcherDropsSharedServerItCannotConfirm(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, _, _ := completeFixture(t)
	var tokenSeen atomic.Bool
	squatter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != "" {
			tokenSeen.Store(true)
		}
		http.NotFound(w, r)
	}))
	defer squatter.Close()
	var logs bytes.Buffer
	w := &Watcher{
		Ctx:      t.Context(),
		Root:     root,
		BaseURL:  squatter.URL,
		Client:   &daemon.Client{BaseURL: squatter.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true},
		Logger:   log.New(&logs, "", 0),
		Interval: time.Second,
	}
	w.Tick()
	if tokenSeen.Load() {
		t.Fatal("sent the shared server's token to the program on its port")
	}
	if w.BaseURL != "" || w.Client.CSRFToken != "" || !strings.Contains(logs.String(), "shared CLI server at "+squatter.URL+" is gone") {
		t.Fatalf("kept the unconfirmed server: %q; %s", w.BaseURL, logs.String())
	}
}

func withSharedServer(t *testing.T, conn *discovery.Connection) {
	t.Helper()
	old := sharedServerConnection
	sharedServerConnection = func(string) (discovery.Connection, bool, error) {
		if conn == nil || conn.BaseURL == "" {
			return discovery.Connection{}, false, nil
		}
		return *conn, true, nil
	}
	t.Cleanup(func() { sharedServerConnection = old })
}

// A pinned address keeps its pin, but not the token of a shared server that
// can no longer be confirmed there.
func TestPinnedWatcherDropsVanishedSharedToken(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, _, _ := completeFixture(t)
	var tokenSeen atomic.Bool
	squatter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != "" {
			tokenSeen.Store(true)
		}
		http.NotFound(w, r)
	}))
	defer squatter.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", squatter.URL)
	withSharedServer(t, nil)
	w := &Watcher{
		Ctx: t.Context(), Root: root, BaseURL: squatter.URL, UrlPinned: true,
		Client:   &daemon.Client{BaseURL: squatter.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true},
		Logger:   log.New(new(bytes.Buffer), "", 0),
		Interval: time.Second,
	}
	w.Tick()
	if tokenSeen.Load() || w.Client.CSRFToken != "" || w.BaseURL != squatter.URL {
		t.Fatalf("pinned watcher kept or sent the vanished server's token (base %q)", w.BaseURL)
	}
}

// A watcher that fell back to a standalone session returns to the shared
// server once it is confirmed again, on whatever port it restarted.
func TestWatcherReturnsToRestartedSharedServer(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, s, _ := completeFixture(t)
	standalone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	defer standalone.Close()
	restarted := newPayloadDaemon(t, completePayload("current"))
	withSharedServer(t, &discovery.Connection{BaseURL: restarted.URL, Token: "new-secret", Shared: true})
	var logs bytes.Buffer
	w := &Watcher{
		Ctx: t.Context(), Root: root, BaseURL: standalone.URL,
		Client:   daemon.NewClient(standalone.URL),
		Logger:   log.New(&logs, "", 0),
		Interval: time.Second,
	}
	w.Tick()
	if w.BaseURL != restarted.URL || !w.Client.Shared || w.Client.CSRFToken != "new-secret" || restarted.calls.Load() == 0 {
		t.Fatalf("stayed on the standalone session: %q; %s", w.BaseURL, logs.String())
	}
	if r := session.Completeness(s); r.State != "verified" {
		t.Fatalf("conversation not synced from the shared server: %+v", r)
	}
}

// When the shared server goes away, a running standalone session takes over
// in the same tick, so a short idle timeout cannot end the watch first.
func TestWatcherMovesToStandaloneInTheTickSharedServerGoes(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, s, _ := completeFixture(t)
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL
	gone.Close()
	standalone := newPayloadDaemon(t, completePayload("current"))
	advertiseCLIDaemon(t, root, standalone.URL)
	withSharedServer(t, nil)
	var logs bytes.Buffer
	w := &Watcher{
		Ctx: t.Context(), Root: root, BaseURL: goneURL,
		Client:   &daemon.Client{BaseURL: goneURL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true},
		Logger:   log.New(&logs, "", 0),
		Interval: time.Second,
	}
	w.Tick()
	if w.BaseURL != standalone.URL || standalone.calls.Load() == 0 {
		t.Fatalf("did not move to the standalone session this tick: %q; %s", w.BaseURL, logs.String())
	}
	if r := session.Completeness(s); r.State != "verified" {
		t.Fatalf("conversation not synced through the standalone session: %+v", r)
	}
}
