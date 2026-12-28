package watcher

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// runAgyProcess runs the test binary as args, holding root/logName open, and returns the
// connection that discovery finds. stop ends the process.
func runAgyProcess(t *testing.T, root, logName string, args ...string) (conn discovery.Connection, stop func()) {
	t.Helper()
	slowPortEnv(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", agyProcessToken)
	if err := os.MkdirAll(filepath.Join(root, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, logName)
	cmd := exec.Command(os.Args[0])
	cmd.Args = args
	cmd.Env = append(os.Environ(), agyProcessLog+"="+path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stop)
	for start := time.Now(); conn.BaseURL == ""; time.Sleep(10 * time.Millisecond) {
		// The process can write its log while it is looked for. Its address then comes
		// from the log alone, which is not the case under test.
		if found, _ := discovery.DiscoverConnection(root); found.Process && discovery.OwnsEndpoint(root, found.BaseURL) {
			conn = found
		} else if time.Since(start) > 10*time.Second {
			t.Fatal("the process was not discovered")
		}
	}
	return conn, stop
}

// startAgyProcess is runAgyProcess with a watcher that synced one conversation.
func startAgyProcess(t *testing.T, root, logName string, args ...string) (w *Watcher, logs *bytes.Buffer, stop func()) {
	t.Helper()
	conn, stop := runAgyProcess(t, root, logName, args...)
	logs = &bytes.Buffer{}
	w = NewWatcher(t.Context(), root, conn, false, log.New(logs, "", 0), time.Second, 0, nil)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	w.Tick()
	waitSaved(t, root, "aaa", 0)
	return w, logs, stop
}

// visibleStores are stores whose daemon is found by its process, not in an ACP log.
var visibleStores = []struct {
	name, log, oldLog string
	args              []string
}{
	{"T3 Code with a custom log name", "log/cli-acp.log", "", []string{"agy", "acp"}},
	{"T3 Code beside an old cli.log", "log/acp-server-1.log", "cli.log", []string{"antigravity", "acp"}},
	{"ordinary CLI", "cli.log", "", []string{"agy"}},
}

func visibleStoreRoot(t *testing.T, oldLog string) string {
	t.Helper()
	root := t.TempDir()
	if oldLog != "" {
		if err := os.WriteFile(filepath.Join(root, oldLog), []byte("ended\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// agy-reader#dvxm: the daemon ends after discovery and before the client is made.
func TestWatchSendsNoTokenWhenDaemonEndsBeforeFirstPoll(t *testing.T) {
	for _, tc := range visibleStores {
		t.Run(tc.name, func(t *testing.T) {
			root := visibleStoreRoot(t, tc.oldLog)
			conn, stop := runAgyProcess(t, root, tc.log, tc.args...)
			candidates := discovery.Connections(root)
			stop()
			requests, tokens := serveOther(t, strings.TrimPrefix(conn.BaseURL, "http://"), agyProcessToken)
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			if len(candidates) != 1 {
				t.Fatalf("got %d recovery candidates, want 1", len(candidates))
			}
			for _, found := range []discovery.Connection{conn, candidates[0]} {
				var logs bytes.Buffer
				before := requests.Load()
				NewWatcher(t.Context(), root, found, false, log.New(&logs, "", 0), time.Second, 0, nil).Tick()
				if tokens.Load() != 0 || requests.Load() == before {
					t.Fatalf("the next service got %d requests, %d with the token: %s", requests.Load()-before, tokens.Load(), logs.String())
				}
			}
		})
	}
}

// agy-reader#v0r0: the daemon ends between two polls.
func TestWatchSendsNoTokenAfterVisibleDaemonEnds(t *testing.T) {
	for _, tc := range visibleStores {
		t.Run(tc.name, func(t *testing.T) {
			root := visibleStoreRoot(t, tc.oldLog)
			w, logs, stop := startAgyProcess(t, root, tc.log, tc.args...)
			addr := strings.TrimPrefix(w.BaseURL, "http://")
			stop()
			requests, tokens := serveOther(t, addr, agyProcessToken)
			seedPB(t, root, "conversations", "bbb", time.Now().Add(-time.Hour))
			for range 3 {
				w.Tick()
			}
			if tokens.Load() != 0 || requests.Load() == 0 {
				t.Fatalf("the next service got %d requests, %d with the token: %s", requests.Load(), tokens.Load(), logs.String())
			}
		})
	}
}

// agy-reader#a6h2: a log truncated in place hides which listener is the daemon's.
func TestWatchReconnectsToDaemonWithTruncatedLog(t *testing.T) {
	root := t.TempDir()
	w, logs, _ := startAgyProcess(t, root, "log/acp-server-1.log", "antigravity", "acp")
	if err := os.Truncate(filepath.Join(root, "log/acp-server-1.log"), 0); err != nil {
		t.Fatal(err)
	}
	w.Client.HTTP.CloseIdleConnections()
	seedPB(t, root, "conversations", "bbb", time.Now().Add(-time.Hour))
	w.Tick()
	if _, err := os.Stat(filepath.Join(root, "conversations", "bbb.trajectory.json")); err != nil {
		t.Fatalf("a running daemon was dropped: %s", logs.String())
	}
}
