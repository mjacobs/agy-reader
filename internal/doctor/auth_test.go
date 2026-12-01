package doctor

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHealthyIDECannotHideRejectedCLIAuthentication(t *testing.T) {
	var out bytes.Buffer
	reports := []Report{
		{Surface: "cli", DaemonURL: "http://localhost:1234", AuthRejected: true},
		{Surface: "ide", CSRFFound: true},
	}
	if code := WriteMultiReport(&out, reports, false); code == 0 {
		t.Fatalf("authentication failure was hidden by a healthy root: %s", out.String())
	}
}

func TestDoctorReportsCLIAuthenticationFailure(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
			t.Errorf("doctor should use read-only authentication check, got %s", r.URL.Path)
		}
		http.Error(w, "missing CSRF token", http.StatusUnauthorized)
	}))
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	var out bytes.Buffer
	if code := RunTo(&out, []string{t.TempDir()}, true); code == 0 {
		t.Fatal("authentication failure must fail doctor even with no pending sessions")
	}
	if !strings.Contains(out.String(), "daemon:      reachable") || !strings.Contains(out.String(), "auth:        rejected") {
		t.Fatalf("doctor must distinguish auth failure from absent daemon: %s", out.String())
	}
}

func TestDoctorReportsUnverifiedACPLog(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-token")
	root := t.TempDir()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	dir := filepath.Join(root, "log")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "acp-server-test.log")
	if err := os.WriteFile(log, []byte("listening on random port at "+port+" for HTTP"), 0600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code := RunTo(&out, []string{root}, true); code != 1 || !strings.Contains(out.String(), log) || !strings.Contains(out.String(), port) {
		t.Fatalf("want doctor to report unverified port and log, got exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "configured token withheld") {
		t.Fatalf("want doctor to report that it withheld the configured token: %s", out.String())
	}
	// An explicitly pinned endpoint keeps its own reachability policy.
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	conn, err := ReachableDaemonConnection(root)
	if err != nil || conn.BaseURL != srv.URL {
		t.Fatalf("explicit address not preserved: %v", err)
	}
}
