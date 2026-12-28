package watcher

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// agyProcessLog makes the test binary stand in for a running agy that holds this log
// open, wants agyProcessToken for every request and serves any conversation.
const (
	agyProcessLog   = "AGY_READER_TEST_AGY_LOG"
	agyProcessToken = "made-up-token"
)

func serveAsAgy(path string) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintf(file, "Language server listening on random port at %d for HTTP\n", ln.Addr().(*net.TCPAddr).Port)
	panic(http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != agyProcessToken {
			http.Error(w, "missing token", http.StatusForbidden)
			return
		}
		var req daemon.GetCascadeTrajectoryRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || !strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_ = json.NewEncoder(w).Encode(daemon.GetCascadeTrajectoryResponse{Trajectory: daemon.Trajectory{
			CascadeID: req.CascadeID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}},
		}})
	})))
}

// TestMain clears ambient Antigravity overrides and redirects XDG_CACHE_HOME to
// a disposable directory so tests behave the same regardless of developer host
// configuration. HOME is left intact for tests that inspect os.UserHomeDir().
func TestMain(m *testing.M) {
	if path := os.Getenv(agyProcessLog); path != "" {
		serveAsAgy(path)
	}
	for _, k := range []string{"ANTIGRAVITY_DAEMON_URL", "ANTIGRAVITY_CSRF_TOKEN", "ANTIGRAVITY_CLI_ROOT"} {
		os.Unsetenv(k)
	}
	dir, err := os.MkdirTemp("", "agy-reader-test-cache-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CACHE_HOME", dir); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
