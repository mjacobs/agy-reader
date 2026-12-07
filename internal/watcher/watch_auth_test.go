package watcher

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
)

// A rejected credential is reported once per poll, though every pending
// conversation is tried (agy-reader#jqbm: one refused conversation must not
// hide another the daemon serves), and a fresh token recovers on the same port.
func TestWatchAuthenticationFailureLogsOncePerPollAndRecoversOnSamePort(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	for _, id := range []string{"aaa", "bbb", "ccc"} {
		seedPB(t, root, "conversations", id, time.Now().Add(-time.Hour))
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get(daemon.CSRFHeader) != "fresh-token" {
			http.Error(w, "expired-token", http.StatusUnauthorized)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
		} else {
			var req daemon.GetCascadeTrajectoryRequest
			json.NewDecoder(r.Body).Decode(&req)
			json.NewEncoder(w).Encode(daemon.GetCascadeTrajectoryResponse{Trajectory: daemon.Trajectory{CascadeID: req.CascadeID, Steps: []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}}}})
		}
	}))
	defer srv.Close()
	advertiseCLIDaemon(t, root, srv.URL)
	var logs bytes.Buffer
	w := Watcher{
		Ctx: context.Background(), Root: root, BaseURL: srv.URL,
		Client: session.NewDaemonClient(root, discovery.Connection{BaseURL: srv.URL}),
		Logger: log.New(&logs, "", 0), Interval: time.Second, IdleTimeout: 3 * time.Second,
	}
	if w.Tick() {
		t.Fatal("one authentication failure must not expire the watch before its idle timeout")
	}
	if requests.Load() != 3 {
		t.Fatalf("a rejected poll should try each of the 3 conversations once, got %d RPCs", requests.Load())
	}
	if strings.Count(logs.String(), "authentication failed; sync blocked") != 1 || strings.Contains(logs.String(), "expired-token") {
		t.Fatalf("missing safe authentication diagnostic: %s", logs.String())
	}
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fresh-token")
	w.Tick()
	for _, id := range []string{"aaa", "bbb", "ccc"} {
		if _, err := os.Stat(filepath.Join(root, "conversations", id+".trajectory.json")); err != nil {
			t.Fatalf("did not recover on unchanged URL: %v", err)
		}
	}
	if !strings.Contains(logs.String(), "3 synced") {
		t.Fatalf("expected successful batch: %s", logs.String())
	}
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	other := fakeDaemon(t, nil)
	defer other.Close()
	advertiseCLIDaemon(t, root, other.URL)
	seedPB(t, root, "conversations", "ddd", time.Now().Add(-time.Hour))
	w.Tick()
	if w.BaseURL != srv.URL {
		t.Fatal("healthy watcher switched away from its authenticated daemon")
	}
	if _, err := os.Stat(filepath.Join(root, "conversations", "ddd.trajectory.json")); err != nil {
		t.Fatalf("lost working token when discovery became unavailable: %v", err)
	}
}

func TestWatchDiscardsAddressAfterFailedACPRediscovery(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "log")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "acp-server-test.log")
	if err := os.WriteFile(logPath, []byte("starting up"), 0600); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(t.Context(), root, discovery.Connection{BaseURL: "http://127.0.0.1:1"}, false, log.New(io.Discard, "", 0), time.Second, 0, nil)
	w.ConsecutiveFailures = 1
	w.Tick()
	if w.BaseURL != "" || w.Client.BaseURL != "" {
		t.Fatal("watch retained its previous address after the newest log could not identify a daemon")
	}
}
