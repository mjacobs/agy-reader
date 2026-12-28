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

// startAgyProcess runs the test binary as args, holding root/logName open, and returns
// a watcher that found it and synced one conversation. stop ends the process.
func startAgyProcess(t *testing.T, root, logName string, args ...string) (w *Watcher, logs *bytes.Buffer, stop func()) {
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
	var conn discovery.Connection
	for start := time.Now(); conn.BaseURL == ""; time.Sleep(10 * time.Millisecond) {
		if found, _ := discovery.DiscoverConnection(root); discovery.OwnsEndpoint(root, found.BaseURL) {
			conn = found
		} else if time.Since(start) > 10*time.Second {
			t.Fatal("the process was not discovered")
		}
	}
	logs = &bytes.Buffer{}
	w = NewWatcher(t.Context(), root, conn, false, log.New(logs, "", 0), time.Second, 0, nil)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	w.Tick()
	waitSaved(t, root, "aaa", 0)
	return w, logs, stop
}

// agy-reader#v0r0: stores whose daemon was found by its process, not in an ACP log.
func TestWatchSendsNoTokenAfterVisibleDaemonEnds(t *testing.T) {
	for _, tc := range []struct {
		name, log, oldLog string
		args              []string
	}{
		{"T3 Code with a custom log name", "log/cli-acp.log", "", []string{"agy", "acp"}},
		{"T3 Code beside an old cli.log", "log/acp-server-1.log", "cli.log", []string{"antigravity", "acp"}},
		{"ordinary CLI", "cli.log", "", []string{"agy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.oldLog != "" {
				if err := os.WriteFile(filepath.Join(root, tc.oldLog), []byte("ended\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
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
