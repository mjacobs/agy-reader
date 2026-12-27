package discovery_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
)

func listenLocal(t *testing.T) (port string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port, func() { ln.Close() }
}

func deadPort(t *testing.T) string {
	t.Helper()
	port, stop := listenLocal(t)
	stop()
	return port
}

func acpLog(port string) string {
	return "Language server listening on random port at 1 for HTTPS (gRPC)\nLanguage server listening on random port at " + port + " for HTTP\n"
}

// Only a recognizable reply from the most recent ACP log authorizes use of
// that endpoint. The RPC fixtures never receive session requests.
func TestDiscoverDaemonURLFromACPServerLogs(t *testing.T) {
	now := time.Now()
	var olderProbes atomic.Int32
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		olderProbes.Add(1)
		io.WriteString(w, `{"trajectorySummaries":{}}`)
	}))
	defer older.Close()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		wantOK bool
	}{
		{"listing", 200, `{"trajectorySummaries":{}}`, true},
		{"unknown method", 404, "", false},
		{"unrecognized JSON", 200, `{"status":"ok"}`, false},
		{"empty object", 200, `{}`, false},
		{"omitted summaries", 200, `{"trajectorySummaries":null}`, false},
		{"unauthorized", 401, "", false},
		{"forbidden", 403, "", false},
		{"temporarily unavailable", 503, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const token = "fixture-token"
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", token)
			var probes atomic.Int32
			newest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				probes.Add(1)
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
					t.Error("expected the read-only listing RPC")
				}
				if r.Header.Get(daemon.CSRFHeader) != "" {
					t.Error("identity check included a credential")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer newest.Close()
			root := t.TempDir()
			newLog := filepath.Join(root, "log", "acp-server-20260102_000000-222.log")
			port := newest.Listener.Addr().(*net.TCPAddr).Port
			writeFile(t, filepath.Join(root, "log", "acp-server-20260101_000000-111.log"), acpLog(strconv.Itoa(older.Listener.Addr().(*net.TCPAddr).Port)), now.Add(-time.Hour))
			writeFile(t, newLog, acpLog(strconv.Itoa(port)), now)
			writeFile(t, filepath.Join(root, "log", "other-20260103.log"), acpLog(deadPort(t)), now.Add(time.Hour))
			conn, err := discovery.DiscoverConnection(root)
			if tc.wantOK {
				if err != nil || conn.BaseURL != newest.URL || conn.Token != token {
					t.Fatalf("did not select the verified daemon and its configured token: %v", err)
				}
			} else if err == nil || conn != (discovery.Connection{}) || !strings.Contains(err.Error(), newLog) || !strings.Contains(err.Error(), strconv.Itoa(port)) {
				t.Fatalf("want refusal naming newest port and log, got URL %q, err %v", conn.BaseURL, err)
			}
			if probes.Load() != 1 || olderProbes.Load() != 0 {
				t.Fatalf("got %d newest probes, %d older probes", probes.Load(), olderProbes.Load())
			}
		})
	}
}

func TestDiscoverDaemonURLNewestACPServerExited(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	older, stop := listenLocal(t)
	defer stop()
	writeFile(t, filepath.Join(root, "log", "acp-server-older.log"), acpLog(older), now.Add(-time.Hour))
	log := filepath.Join(root, "log", "acp-server-newest.log")
	port := deadPort(t)
	writeFile(t, log, acpLog(port), now)
	got, err := discovery.DiscoverDaemonURL(root)
	if err == nil || got != "" || !strings.Contains(err.Error(), log) || !strings.Contains(err.Error(), port) {
		t.Fatalf("got %q, %v, want refusal naming the newest log and unreachable port", got, err)
	}
}

// A root with a cli.log keeps its CLI behavior even when ACP logs exist.
func TestDiscoverDaemonURLPrefersCLILog(t *testing.T) {
	root := t.TempDir()
	live, stop := listenLocal(t)
	defer stop()
	writeFile(t, filepath.Join(root, "cli.log"), "Language server listening on random port at "+deadPort(t)+" for HTTP\n", time.Time{})
	writeFile(t, filepath.Join(root, "log", "acp-server-20260101_000000-111.log"), acpLog(live), time.Time{})
	if got, err := discovery.DiscoverDaemonURL(root); err == nil {
		t.Fatalf("got %q from an ACP log although cli.log is present", got)
	}
}

func TestACPRootIsCLISurface(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "jetski_state.pbtxt"), "", time.Time{})
	writeFile(t, filepath.Join(root, "log", "acp-server-20260101_000000-111.log"), "", time.Time{})
	if got := discovery.DetectSurface(root); got != discovery.SurfaceCLI {
		t.Fatalf("surface %q, want cli: ACP roots never read the IDE's main.log", got)
	}
}

// Bare invocations include each T3 Code ACP root after the CLI and IDE
// stores, in path order. Other provider directories are ignored.
func TestDefaultRootsIncludesT3ACPRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	cli := filepath.Join(home, ".gemini", "antigravity-cli")
	mkdirAll(t, cli)
	providers := filepath.Join(home, ".t3", "userdata", "providers")
	b := filepath.Join(providers, "antigravity", "bbbb", "antigravity-acp")
	a := filepath.Join(providers, "antigravity", "aaaa", "antigravity-acp")
	mkdirAll(t, b)
	mkdirAll(t, a)
	mkdirAll(t, filepath.Join(providers, "antigravity", "cccc", "other"))
	mkdirAll(t, filepath.Join(providers, "codex", "dddd", "antigravity-acp"))
	writeFile(t, filepath.Join(providers, "antigravity", "eeee", "antigravity-acp"), "not a directory", time.Time{})

	roots, err := discovery.DefaultRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 3 || roots[0] != cli || roots[1] != a || roots[2] != b {
		t.Fatalf("want [%s %s %s], got %v", cli, a, b, roots)
	}

	t.Setenv("ANTIGRAVITY_CLI_ROOT", "/custom/root")
	if roots, _ := discovery.DefaultRoots(); len(roots) != 1 || roots[0] != "/custom/root" {
		t.Fatalf("env pin must stay a single root, got %v", roots)
	}
}

// With only a T3 Code ACP root on disk, it is the only default root.
func TestDefaultRootsOnlyT3ACPRoot(t *testing.T) {
	home := t.TempDir()
	acp := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "ffff", "antigravity-acp")
	mkdirAll(t, acp)
	if roots := discovery.DefaultStoreRootsUnder(home); len(roots) != 1 || roots[0] != acp {
		t.Fatalf("want [%s], got %v", acp, roots)
	}
}

// Glob metacharacters in the home directory name must be treated literally.
func TestDefaultRootsLiteralHomeBrackets(t *testing.T) {
	parent := t.TempDir()
	sibling := filepath.Join(parent, "user1")
	home := filepath.Join(parent, "user[1]")
	mkdirAll(t, filepath.Join(sibling, ".t3", "userdata", "providers", "antigravity", "sib", "antigravity-acp"))
	expected := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "own", "antigravity-acp")
	mkdirAll(t, expected)

	roots := discovery.DefaultStoreRootsUnder(home)
	if len(roots) != 1 || roots[0] != expected {
		t.Fatalf("want [%s], got %v", expected, roots)
	}
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// agy-reader#1vnn: a live ACP daemon whose full trajectory listing exceeds 2s
// must still be verified and selected without probing older logs or sending
// credentials during identification.
func TestDiscoverConnectionAllowsSlowACPListingAndPreservesMYWR(t *testing.T) {
	now := time.Now()
	var olderProbes atomic.Int32
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		olderProbes.Add(1)
		_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
	}))
	defer older.Close()

	const token = "fixture-token"
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", token)

	var newestProbes atomic.Int32
	done := make(chan struct{})
	newest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newestProbes.Add(1)
		if r.Header.Get(daemon.CSRFHeader) != "" {
			t.Error("identity check included a credential")
		}
		select {
		case <-time.After(2200 * time.Millisecond):
		case <-done:
			return
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
	}))
	defer newest.Close()
	defer close(done)

	root := t.TempDir()
	newLog := filepath.Join(root, "log", "acp-server-20260102_000000-222.log")
	newPort := newest.Listener.Addr().(*net.TCPAddr).Port
	oldPort := older.Listener.Addr().(*net.TCPAddr).Port
	writeFile(t, filepath.Join(root, "log", "acp-server-20260101_000000-111.log"), acpLog(strconv.Itoa(oldPort)), now.Add(-time.Hour))
	writeFile(t, newLog, acpLog(strconv.Itoa(newPort)), now)

	conn, err := discovery.DiscoverConnection(root)
	if err != nil {
		t.Fatalf("DiscoverConnection rejected slow ACP listing: %v", err)
	}
	if conn.BaseURL != newest.URL || conn.Token != token {
		t.Fatalf("got %+v, want BaseURL=%q Token=%q", conn, newest.URL, token)
	}
	if newestProbes.Load() != 1 || olderProbes.Load() != 0 {
		t.Fatalf("got %d newest probes, %d older probes", newestProbes.Load(), olderProbes.Load())
	}

	// A cancelled/expired context must refuse the newest log (naming port and
	// log) and never fall back to the older log.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	conn, err = discovery.DiscoverConnectionContext(ctx, root)
	if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) || conn != (discovery.Connection{}) {
		t.Fatalf("got conn=%+v err=%v, want ErrUnverifiedACPDaemon", conn, err)
	}
	if !strings.Contains(err.Error(), newLog) || !strings.Contains(err.Error(), strconv.Itoa(newPort)) {
		t.Fatalf("refusal %q must name newest log %q and port %d", err, newLog, newPort)
	}
	if olderProbes.Load() != 0 {
		t.Fatalf("fell back to older log (%d probes)", olderProbes.Load())
	}
}
