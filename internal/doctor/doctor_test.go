package doctor

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func writeFileT(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func mustChtimes(t *testing.T, p string, ts time.Time) {
	t.Helper()
	if err := os.Chtimes(p, ts, ts); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
}

func TestSidecarCoverage(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")

	// A newer mtime cannot certify an unsupported SQLite source.
	writeFileT(t, filepath.Join(conv, "a.db"), []byte("x"))
	writeFileT(t, filepath.Join(conv, "a.trajectory.json"), []byte("{}"))
	old := time.Unix(1779000000, 0)
	newer := time.Unix(1779000300, 0)
	mustChtimes(t, filepath.Join(conv, "a.db"), old)
	mustChtimes(t, filepath.Join(conv, "a.trajectory.json"), newer)

	// stale: .db newer than sidecar
	writeFileT(t, filepath.Join(conv, "b.db"), []byte("x"))
	writeFileT(t, filepath.Join(conv, "b.trajectory.json"), []byte("{}"))
	mustChtimes(t, filepath.Join(conv, "b.trajectory.json"), old)
	mustChtimes(t, filepath.Join(conv, "b.db"), newer)

	// missing: no sidecar
	writeFileT(t, filepath.Join(conv, "c.db"), []byte("x"))

	total, fresh, stale, err := SidecarCoverage(root)
	if err != nil {
		t.Fatalf("SidecarCoverage: %v", err)
	}
	// None of the three is a readable SQLite source, so none is stale:
	// watch would refuse each one, and doctor reports them as unsupported.
	if total != 3 || fresh != 0 || stale != 0 {
		t.Fatalf("got total=%d fresh=%d stale=%d, want 3/0/0", total, fresh, stale)
	}
	r := Report{}
	PopulateSidecarCoverage(&r, root)
	if r.Unsupported != 3 || r.Unknown != 3 {
		t.Fatalf("got unsupported=%d unknown=%d, want 3/3: %+v", r.Unsupported, r.Unknown, r)
	}
}

func TestCompatibilityMDSyncWithRoot(t *testing.T) {
	rootCompat, err := os.ReadFile("../../COMPATIBILITY.md")
	if os.IsNotExist(err) {
		t.Skip("not running in repo checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	if string(rootCompat) != compatibilityMD {
		t.Fatal("internal/doctor/COMPATIBILITY.md is out of sync with root COMPATIBILITY.md")
	}
}

func TestRecordedAgyVersionParsesEmbed(t *testing.T) {
	v := RecordedAgyVersion()
	if v == "" {
		t.Fatal("expected a recorded agy version from embedded COMPATIBILITY.md")
	}
	// COMPATIBILITY.md is machine-generated as "1.0.13"-style; assert shape.
	if !regexp.MustCompile(`^\d+\.\d+\.\d+`).MatchString(v) {
		t.Fatalf("recorded version %q is not semver-shaped", v)
	}
}

func TestParseRecordedVersionLine(t *testing.T) {
	got := ParseRecordedAgyVersion(
		"- **agy version:** 1.0.13\n- **Verified on:** 2026-06-27\n")
	if got != "1.0.13" {
		t.Fatalf("got %q want 1.0.13", got)
	}
}

func TestWriteDoctorReportHealthy(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:    "http://127.0.0.1:51847",
		AgyVer:       "1.0.13",
		RecordedVer:  "1.0.13",
		Total:        23,
		Fresh:        23,
		Verified:     23,
		Stale:        0,
		WatchKnown:   true,
		WatchRunning: true,
	})
	if code != 0 {
		t.Fatalf("healthy report should exit 0, got %d", code)
	}
	out := buf.String()
	if !strings.Contains(out, "reachable") || !strings.Contains(out, "23 verified") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestWriteDoctorReportStaleNeedsAction(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:   "http://127.0.0.1:51847",
		AgyVer:      "1.0.13",
		RecordedVer: "1.0.13",
		Total:       23,
		Fresh:       18,
		Stale:       5,
	})
	if code == 0 {
		t.Fatal("stale sidecars should be actionable (non-zero exit)")
	}
	if !strings.Contains(buf.String(), "agy-reader --watch") {
		t.Fatalf("should suggest --watch:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "agy-reader --sync\n") {
		t.Fatalf("should not recommend bare --sync:\n%s", buf.String())
	}
}

func TestWriteDoctorReportCoverageError(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:   "http://127.0.0.1:51847",
		AgyVer:      "1.0.14",
		RecordedVer: "1.0.14",
		CoverageErr: errStubCoverage,
	})
	if code == 0 {
		t.Fatal("an unreadable sidecar root should be actionable, not healthy")
	}
	out := buf.String()
	if !strings.Contains(out, "unknown") {
		t.Fatalf("should report sidecar coverage as unknown:\n%s", out)
	}
	if strings.Contains(out, "0/0 fresh") {
		t.Fatalf("must not imply a healthy 0/0 when coverage failed:\n%s", out)
	}
}

func TestWriteDoctorReportPinnedDaemonUnreachable(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		PinnedURL:   "http://127.0.0.1:51847",
		AgyVer:      "1.0.14",
		RecordedVer: "1.0.14",
		Total:       5,
		Fresh:       2,
		Stale:       3,
	})
	out := buf.String()
	if !strings.Contains(out, "ANTIGRAVITY_DAEMON_URL (http://127.0.0.1:51847) unreachable") {
		t.Fatalf("daemon line should name the unreachable pinned override:\n%s", out)
	}
	if strings.Contains(out, "not running") {
		t.Fatalf("should not report generic 'not running' for a pinned override:\n%s", out)
	}
	if !strings.Contains(out, "fix or unset ANTIGRAVITY_DAEMON_URL") {
		t.Fatalf("stale remediation should advise fixing the env var:\n%s", out)
	}
	if code == 0 {
		t.Fatal("stale sidecars should be actionable")
	}
}

func TestWriteDoctorReportPinnedUnreachableActionableWhenFresh(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		PinnedURL:    "http://127.0.0.1:51847",
		AgyVer:       "1.0.14",
		RecordedVer:  "1.0.14",
		Total:        9,
		Fresh:        9,
		Stale:        0,
		WatchKnown:   true,
		WatchRunning: true,
	})
	if code == 0 {
		t.Fatalf("unreachable pinned daemon URL must be actionable even with fresh sidecars:\n%s", buf.String())
	}
}

func TestWriteDoctorReportVersionSkew(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:   "http://127.0.0.1:51847",
		AgyVer:      "1.0.20",
		RecordedVer: "1.0.13",
		Total:       1,
		Fresh:       1,
		Stale:       0,
	})
	if code == 0 {
		t.Fatal("version skew should be actionable")
	}
	if !strings.Contains(buf.String(), "1.0.20") {
		t.Fatalf("should show running version:\n%s", buf.String())
	}
}

func TestWriteDoctorReportCLIHasNoCSRFLine(t *testing.T) {
	var buf bytes.Buffer
	WriteReport(&buf, Report{
		DaemonURL:    "http://127.0.0.1:51847",
		AgyVer:       "1.0.16",
		RecordedVer:  "1.0.16",
		Total:        1,
		Fresh:        1,
		WatchKnown:   true,
		WatchRunning: true,
	})
	out := buf.String()
	if !strings.Contains(out, "surface:     cli") {
		t.Fatalf("zero-value surface should render as cli:\n%s", out)
	}
	if strings.Contains(out, "csrf:") {
		t.Fatalf("CLI reports must not carry a csrf line:\n%s", out)
	}
}

func TestWriteDoctorReportIDEHealthy(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		Surface:      "ide",
		DaemonURL:    "http://127.0.0.1:38775",
		CSRFFound:    true,
		AgyVer:       "1.0.16",
		RecordedVer:  "1.0.16",
		Total:        4,
		Fresh:        4,
		WatchKnown:   true,
		WatchRunning: true,
	})
	if code != 0 {
		t.Fatalf("healthy IDE report should exit 0, got %d:\n%s", code, buf.String())
	}
	out := buf.String()
	if !strings.Contains(out, "surface:     ide") {
		t.Fatalf("should report the ide surface:\n%s", out)
	}
	if !strings.Contains(out, "csrf:        token found") {
		t.Fatalf("should report the discovered token:\n%s", out)
	}
}

func TestWriteDoctorReportIDEMissingTokenActionable(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		Surface:     "ide",
		DaemonURL:   "http://127.0.0.1:38775",
		CSRFFound:   false,
		AgyVer:      "1.0.16",
		RecordedVer: "1.0.16",
		Total:       4,
		Fresh:       4,
	})
	if code == 0 {
		t.Fatal("a reachable IDE daemon with no CSRF token must be actionable")
	}
	if !strings.Contains(buf.String(), "ANTIGRAVITY_CSRF_TOKEN") {
		t.Fatalf("remediation should name the override env var:\n%s", buf.String())
	}
}

func TestWriteDoctorReportIDEMissingTokenInformationalWhenClosed(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		Surface:      "ide",
		CSRFFound:    false,
		AgyVer:       "1.0.16",
		RecordedVer:  "1.0.16",
		Total:        4,
		Fresh:        4,
		WatchKnown:   true,
		WatchRunning: true,
	})
	if code != 0 {
		t.Fatalf("a closed IDE with no token must stay informational:\n%s", buf.String())
	}
}

func TestWriteDoctorReportIDEStaleSuggestsRootedWatch(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		Surface:     "ide",
		Root:        "/home/x/.gemini/antigravity",
		DaemonURL:   "http://127.0.0.1:38775",
		CSRFFound:   true,
		AgyVer:      "1.0.16",
		RecordedVer: "1.0.16",
		Total:       4,
		Fresh:       1,
		Stale:       3,
	})
	if code == 0 {
		t.Fatal("stale sidecars should be actionable")
	}
	if !strings.Contains(buf.String(), "agy-reader --root /home/x/.gemini/antigravity --watch") {
		t.Fatalf("IDE stale remediation must carry --root:\n%s", buf.String())
	}
}

func TestCmdlineIsWatch(t *testing.T) {
	nul := func(args ...string) []byte {
		return []byte(strings.Join(args, "\x00") + "\x00")
	}
	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{"installed watcher", nul("/home/user-a/.local/bin/agy-reader", "--watch", "--watch-idle-timeout=5m"), true},
		{"bare name", nul("agy-reader", "--watch"), true},
		{"go run temp binary", nul("/tmp/go-build123/b001/exe/agy-reader", "--watch"), true},
		{"single dash", nul("agy-reader", "-watch"), true},
		{"explicit true", nul("agy-reader", "--watch=true"), true},
		{"value flag then watch still parses", nul("agy-reader", "--root", "/foo", "--watch"), true},
		{"explicit false is not running", nul("agy-reader", "--watch=false"), false},
		{"explicit zero is not running", nul("agy-reader", "-watch=0"), false},
		{"watch after a positional does not parse as a flag", nul("agy-reader", "some-cascade-id", "--watch"), false},
		{"watch after -- terminator does not parse", nul("agy-reader", "--", "--watch"), false},
		{"interval flag only is not the watch bool", nul("agy-reader", "--watch-interval=30s"), false},
		{"idle-timeout flag only is not the watch bool", nul("agy-reader", "--watch-idle-timeout=5m"), false},
		{"doctor invocation", nul("agy-reader", "doctor"), false},
		{"shell echoing the strings", nul("/usr/bin/zsh", "-c", "echo agy-reader --watch"), false},
		{"unrelated proc with agy-reader in a path", nul("node", "serve", "--path", "/home/user-a/dev/projects/agy-reader"), false},
		{"empty", []byte(""), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, isWatch := CmdlineWatchRoots(tc.data)
			if isWatch != tc.want {
				t.Fatalf("CmdlineWatchRoots(%q) = %v, want %v", tc.data, isWatch, tc.want)
			}
		})
	}
}

func TestDaemonReachableDirect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	if err := daemon.DaemonReachable("http://" + ln.Addr().String()); err != nil {
		t.Fatalf("live listener should be reachable: %v", err)
	}
	if err := daemon.DaemonReachable("http://"); err == nil {
		t.Fatal("url with no host should error")
	}
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dead := "http://" + ln2.Addr().String()
	ln2.Close()
	if err := daemon.DaemonReachable(dead); err == nil {
		t.Fatal("closed listener should be unreachable")
	}
}

func TestReachableDaemonConnectionHonorsEnvOverride(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	want := "http://" + ln.Addr().String()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", want)

	got, err := ReachableDaemonConnection(t.TempDir())
	if err != nil {
		t.Fatalf("ReachableDaemonConnection: %v", err)
	}
	if got.BaseURL != want {
		t.Fatalf("got %q, want the env override %q", got.BaseURL, want)
	}
}

func TestReachableDaemonConnectionPinnedUnreachableDoesNotFallBack(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	_, port, err := net.SplitHostPort(live.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "cli.log"),
		[]byte("listening on random port at "+port+" for HTTP\n"))

	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadURL := "http://" + dead.Addr().String()
	dead.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", deadURL)

	got, err := ReachableDaemonConnection(root)
	if err == nil {
		t.Fatalf("pinned-unreachable override must error, not fall back to %q", got.BaseURL)
	}
}

func TestRunDoctorEndToEnd(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")
	writeFileT(t, filepath.Join(conv, "c.db"), []byte("x"))

	var buf bytes.Buffer
	code := RunTo(&buf, []string{root}, true)
	if code == 0 {
		t.Fatal("a missing sidecar should make doctor non-zero")
	}
	if !strings.Contains(buf.String(), "sidecars:") {
		t.Fatalf("expected a sidecars line:\n%s", buf.String())
	}
}

func TestRunDoctorACPDaemonDiscovery(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	_, livePort, err := net.SplitHostPort(other.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, deadPort, err := net.SplitHostPort(listener.Addr().String())
	listener.Close()
	if err != nil {
		t.Fatal(err)
	}

	const portLine = "listening on random port at %s for HTTP\n"
	for _, tc := range []struct {
		name       string
		log        string
		wantDaemon string
		wantExit   int
	}{
		{"unreachable port", fmt.Sprintf(portLine, deadPort), "not running (", 0},
		{"no HTTP port", "starting up\n", "not running (", 0},
		{"unrelated HTTP service", fmt.Sprintf(portLine, livePort), "cannot verify T3 Code daemon", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFileT(t, filepath.Join(root, "log", "acp-server-test.log"), []byte(tc.log))
			var buf bytes.Buffer
			code := RunTo(&buf, []string{root}, true)
			if code != tc.wantExit || !strings.Contains(buf.String(), "daemon:      "+tc.wantDaemon) {
				t.Fatalf("want exit %d and daemon report %q, got exit %d:\n%s", tc.wantExit, tc.wantDaemon, code, buf.String())
			}
		})
	}
}

func TestReachableDaemonConnectionCarriesTheScannedToken(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "cli.log"),
		[]byte("listening on random port at "+port+" for HTTP\n"))
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "scanned-token")

	got, err := ReachableDaemonConnection(root)
	if err != nil {
		t.Fatalf("ReachableDaemonConnection: %v", err)
	}
	if got.BaseURL != "http://127.0.0.1:"+port {
		t.Errorf("BaseURL = %q, want the discovered endpoint", got.BaseURL)
	}
	if got.Token != "scanned-token" {
		t.Errorf("Token = %q, want the token from the same scan", got.Token)
	}
}

func TestWriteDoctorReportUnsupportedNeedsCompatibilityUpdate(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:    "http://127.0.0.1:51847",
		AgyVer:       "1.0.16",
		RecordedVer:  "1.0.16",
		SQLite:       1,
		Unknown:      1,
		Unsupported:  1,
		Total:        1,
		WatchKnown:   true,
		WatchRunning: true,
	})
	if code == 0 {
		t.Fatal("unsupported SQLite session should fail doctor (non-zero exit)")
	}
	out := buf.String()
	want := "1 unsupported -> needs an agy-reader compatibility update (see README)"
	if !strings.Contains(out, want) {
		t.Fatalf("expected unsupported remediation line %q in:\n%s", want, out)
	}
	if strings.Contains(out, "agy-reader --watch") {
		t.Fatalf("unsupported session must not suggest watch hint:\n%s", out)
	}
	if strings.Contains(out, "missing/stale") {
		t.Fatalf("unsupported session must not be labeled missing/stale:\n%s", out)
	}
}

func TestWriteDoctorReportMissingSidecarSuggestsWatch(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:   "http://127.0.0.1:51847",
		AgyVer:      "1.0.16",
		RecordedVer: "1.0.16",
		Total:       1,
		Stale:       1,
	})
	if code == 0 {
		t.Fatal("missing sidecar should fail doctor (non-zero exit)")
	}
	out := buf.String()
	if !strings.Contains(out, "1 missing/stale -> run: agy-reader --watch") {
		t.Fatalf("expected missing/stale watch hint in:\n%s", out)
	}
	if strings.Contains(out, "unsupported") {
		t.Fatalf("ordinary missing sidecar must not report unsupported:\n%s", out)
	}
}

func TestPopulateSidecarCoverageUnsupportedSourceIsNotStale(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")
	writeFileT(t, filepath.Join(conv, "sess.db"), []byte("not-a-db"))

	r := Report{}
	PopulateSidecarCoverage(&r, root)
	if r.Total != 1 || r.SQLite != 1 || r.Stale != 0 || r.Unsupported != 1 || r.Unknown != 1 || r.Fresh != 0 {
		t.Fatalf("expected 1 total, 1 sqlite, 0 stale, 1 unsupported, 1 unknown, 0 fresh; got %+v", r)
	}
	var out bytes.Buffer
	WriteReport(&out, r)
	if !strings.Contains(out.String(), "1 unsupported -> needs an agy-reader compatibility update (see README)") || strings.Contains(out.String(), "missing/stale") {
		t.Fatalf("unsupported source must get the compatibility hint, not the watch hint:\n%s", out.String())
	}
}

func TestPopulateSidecarCoverageParallelDeterministicAndTruncated(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")
	base := time.Unix(1779000000, 0)

	// Create 14 sessions (> max 8 workers): 7 unsupported and 7 missing/stale,
	// with increasing mtimes so ListConversationSessions returns newest-first.
	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("stale-%02d", i)
		p := filepath.Join(conv, id+".db")
		payload := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hi"}}]}`, id))
		testfixture.Source(t, p, payload)
		mustChtimes(t, p, base.Add(time.Duration(i)*time.Minute))
	}
	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("unsup-%02d", i)
		p := filepath.Join(conv, id+".db")
		writeFileT(t, p, []byte("not-a-db"))
		mustChtimes(t, p, base.Add(time.Duration(10+i)*time.Minute))
	}

	var first Report
	PopulateSidecarCoverage(&first, root)
	if first.Total != 14 || first.SQLite != 14 || first.Unsupported != 7 || first.Stale != 7 || first.Unknown != 14 || first.Fresh != 0 {
		t.Fatalf("unexpected counts: %+v", first)
	}
	if len(first.UnsupportedSessions) != 5 {
		t.Fatalf("UnsupportedSessions len = %d, want 5: %v", len(first.UnsupportedSessions), first.UnsupportedSessions)
	}
	if len(first.StaleIDs) != 5 {
		t.Fatalf("StaleIDs len = %d, want 5: %v", len(first.StaleIDs), first.StaleIDs)
	}
	for idx, wantPrefix := range []string{"unsup-07 (", "unsup-06 (", "unsup-05 (", "unsup-04 (", "unsup-03 ("} {
		if !strings.HasPrefix(first.UnsupportedSessions[idx], wantPrefix) {
			t.Fatalf("UnsupportedSessions[%d] = %q, want prefix %q", idx, first.UnsupportedSessions[idx], wantPrefix)
		}
	}
	wantStale := []string{"stale-07", "stale-06", "stale-05", "stale-04", "stale-03"}
	if !reflect.DeepEqual(first.StaleIDs, wantStale) {
		t.Fatalf("StaleIDs = %v, want %v", first.StaleIDs, wantStale)
	}

	// Repeat several times to verify deterministic ordering under concurrency.
	for run := range 5 {
		var r Report
		PopulateSidecarCoverage(&r, root)
		if !reflect.DeepEqual(r, first) {
			t.Fatalf("run %d differed from first:\ngot:  %+v\nwant: %+v", run, r, first)
		}
	}

	var buf bytes.Buffer
	code := WriteReport(&buf, first)
	if code == 0 {
		t.Fatal("report with unsupported and stale sessions must exit non-zero")
	}
	out := buf.String()
	for _, want := range append(append([]string{}, first.UnsupportedSessions...), wantStale...) {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in report:\n%s", want, out)
		}
	}
	if strings.Count(out, "(+2 more)") != 2 {
		t.Fatalf("expected (+2 more) under both unsupported and missing/stale:\n%s", out)
	}
}

func TestWriteReportBodyListsExactSessionsWithoutTruncation(t *testing.T) {
	var buf bytes.Buffer
	code := WriteReport(&buf, Report{
		DaemonURL:           "http://127.0.0.1:51847",
		AgyVer:              "1.0.16",
		RecordedVer:         "1.0.16",
		Total:               4,
		SQLite:              4,
		Unknown:             4,
		Unsupported:         2,
		UnsupportedSessions: []string{"u-1 (bad schema)", "u-2 (empty cascade_id)"},
		Stale:               2,
		StaleIDs:            []string{"s-1", "s-2"},
	})
	if code == 0 {
		t.Fatal("expected non-zero exit code")
	}
	out := buf.String()
	for _, want := range []string{"u-1 (bad schema)", "u-2 (empty cascade_id)", "s-1", "s-2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "more)") {
		t.Fatalf("must not print (+N more) when not truncated:\n%s", out)
	}
}

func isolateIDELogsDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("AppData", cfg)
	logsDir, err := discovery.IDELogsDir()
	if err != nil {
		t.Fatalf("IDELogsDir: %v", err)
	}
	if !strings.HasPrefix(logsDir, home) {
		t.Skipf("os.UserConfigDir ignores HOME/XDG_CONFIG_HOME on this platform (got %s)", logsDir)
	}
	return logsDir
}

func TestBuildReportUnreachableIDEDoesNotProbeStaleMainLogCSRF(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	logsDir := isolateIDELogsDir(t)
	writeFileT(t, filepath.Join(logsDir, "main.log"),
		[]byte("--csrf_token=stale-token-from-closed-ide\n"))

	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "antigravity_state.pbtxt"), []byte(""))

	r := BuildReport(root)
	if r.DaemonURL != "" {
		t.Fatalf("expected unreachable daemon, got %q", r.DaemonURL)
	}
	if r.CSRFFound {
		t.Fatal("unreachable IDE daemon without pinned token must not set CSRFFound")
	}

	var buf bytes.Buffer
	WriteReportBody(&buf, r)
	out := buf.String()
	if strings.Contains(out, "csrf:        token found") {
		t.Fatalf("unreachable IDE must not report token found:\n%s", out)
	}
	if !strings.Contains(out, "no token found (discovered from the IDE's main.log when it runs)") {
		t.Fatalf("expected closed-IDE message:\n%s", out)
	}
}

func TestBuildReportUnreachableDaemonHonorsPinnedCSRF(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "pinned-csrf-token")
	isolateIDELogsDir(t)

	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "antigravity_state.pbtxt"), []byte(""))

	r := BuildReport(root)
	if r.DaemonURL != "" {
		t.Fatalf("expected unreachable daemon, got %q", r.DaemonURL)
	}
	if !r.CSRFFound || !r.PinnedCSRF {
		t.Fatalf("expected CSRFFound=true and PinnedCSRF=true, got %+v", r)
	}

	var buf bytes.Buffer
	WriteReportBody(&buf, r)
	if !strings.Contains(buf.String(), "csrf:        token found (sent as x-codeium-csrf-token)") {
		t.Fatalf("pinned CSRF token should be reported:\n%s", buf.String())
	}
}

func TestWriteReportBodySuppressesUnpinnedCSRFWhenDaemonUnreachable(t *testing.T) {
	var ideBuf bytes.Buffer
	WriteReportBody(&ideBuf, Report{
		Surface:   "ide",
		CSRFFound: true, // unreachable DaemonURL and PinnedCSRF=false
	})
	ideOut := ideBuf.String()
	if strings.Contains(ideOut, "csrf:        token found") {
		t.Fatalf("unreachable IDE without PinnedCSRF must not report token found:\n%s", ideOut)
	}
	if !strings.Contains(ideOut, "no token found (discovered from the IDE's main.log when it runs)") {
		t.Fatalf("expected closed-IDE fallback message:\n%s", ideOut)
	}

	var cliBuf bytes.Buffer
	WriteReportBody(&cliBuf, Report{
		Surface:   "cli",
		CSRFFound: true, // unreachable DaemonURL and PinnedCSRF=false
	})
	if strings.Contains(cliBuf.String(), "csrf:") {
		t.Fatalf("unreachable CLI without PinnedCSRF must not report csrf line:\n%s", cliBuf.String())
	}
}

func TestDoctorReportsUnverifiedAfterSourceRemoval(t *testing.T) {
	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "conversations", "archived.trajectory.json"), []byte(`{"agyReader":{"completeness":{"state":"unverified","reason":"unsupported projection"}}}`))
	var r Report
	PopulateSidecarCoverage(&r, root)
	var out bytes.Buffer
	if r.SavedUnverified != 1 || r.Fresh != 0 || WriteMultiReport(&out, []Report{r, {}}, false) != 1 || !strings.Contains(out.String(), "1 saved unverified") {
		t.Fatal(r, out.String())
	}
}

func TestDoctorReportsNewerUnverifiedTranscript(t *testing.T) {
	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "conversations", "a.trajectory.json"), []byte(`{}`))
	writeFileT(t, filepath.Join(root, "conversations", "a.trajectory.unverified.json"), []byte(`{"agyReader":{"completeness":{"state":"unverified","reason":"x"}}}`))
	var r Report
	PopulateSidecarCoverage(&r, root)
	var out bytes.Buffer
	if r.SavedNewer != 1 || r.SavedUnverified != 0 || WriteMultiReport(&out, []Report{r}, false) != 1 || !strings.Contains(out.String(), "1 newer, saved unverified") {
		t.Fatal(r, out.String())
	}
	p := filepath.Join(root, "conversations", "a.trajectory.unverified.json")
	writeFileT(t, p, []byte(`{"steps":[`))
	r = Report{}
	PopulateSidecarCoverage(&r, root)
	if r.SavedNewer != 0 || r.UnreadableSidecars != 1 {
		t.Fatal(r)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(p); err == nil {
		t.Skip("process can read mode 000")
	}
	r = Report{}
	PopulateSidecarCoverage(&r, root)
	if r.SavedNewer != 0 || r.UnreadableSidecars != 1 {
		t.Fatal(r)
	}
}

func TestUnreadableSidecarKeepsOtherCounts(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "conversations", "hidden.trajectory.json")
	writeFileT(t, p, []byte("{}"))
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(p); err == nil {
		t.Skip("process can read mode 000")
	}
	writeFileT(t, filepath.Join(root, "conversations", "saved.trajectory.json"), []byte(`{"agyReader":{"completeness":{"state":"unverified","reason":"unsupported projection"}}}`))
	var r Report
	PopulateSidecarCoverage(&r, root)
	if r.CoverageErr != nil || r.UnreadableSidecars != 1 || r.SavedUnverified != 1 {
		t.Fatal(r)
	}
}

// A listener that accepts and never answers must not hold doctor for the
// regular RPC timeout.
func TestRunDoctorBoundsStalledACPDaemonIdentification(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	release := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer stalled.Close()
	defer close(release)
	_, port, err := net.SplitHostPort(stalled.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFileT(t, filepath.Join(root, "log", "acp-server-test.log"),
		[]byte(fmt.Sprintf("listening on random port at %s for HTTP\n", port)))

	start := time.Now()
	var buf bytes.Buffer
	RunTo(&buf, []string{root}, true)
	if elapsed := time.Since(start); elapsed > doctorDiscoveryTimeout+3*time.Second {
		t.Fatalf("doctor took %v with a stalled listener, want about %v", elapsed, doctorDiscoveryTimeout)
	}
}

// The absent CLI root kept for watch mode must not make doctor healthy when
// the only installed store cannot be read.
func TestRunDoctorFailsWhenOnlyExistingStoreUnreadable(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	home := t.TempDir()
	conv := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp", "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conv, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.ReadDir(conv); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}
	roots := discovery.DefaultStoreRootsUnder(home)
	if len(roots) != 2 {
		t.Fatalf("DefaultStoreRootsUnder = %v, want the absent CLI root and the T3 Code store", roots)
	}

	var buf bytes.Buffer
	if code := RunTo(&buf, roots, false); code != 1 {
		t.Fatalf("doctor exit = %d, want 1:\n%s", code, buf.String())
	}
}

// agy-reader#wbhp: conversation entries that cannot be statted must not look
// like a healthy empty store.
func TestRunDoctorFailsWhenT3ConversationEntriesUnstatable(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	home := t.TempDir()
	store := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp")
	conv := filepath.Join(store, "conversations")
	writeFileT(t, filepath.Join(conv, "example.pb"), []byte("x"))
	if err := os.Chmod(conv, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.Stat(filepath.Join(conv, "example.pb")); err == nil {
		t.Skip("the current account can search a mode-0400 directory")
	}
	roots := discovery.DefaultStoreRootsUnder(home)

	var buf bytes.Buffer
	if code := RunTo(&buf, roots, false); code != 1 {
		t.Fatalf("doctor exit = %d, want 1:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), store) {
		t.Fatalf("doctor output does not name the store %s:\n%s", store, buf.String())
	}
}

// seedMixedConversations writes good.pb plus one unreadable entry of the given
// kind: "loop" is a symlink to itself (ELOOP), "denied" a symlink into a
// mode-000 folder (EACCES). It skips when the account ignores permissions.
func seedMixedConversations(t *testing.T, root, kind string) {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "good.pb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	switch kind {
	case "loop":
		if err := os.Symlink(filepath.Join(conv, "loop.pb"), filepath.Join(conv, "loop.pb")); err != nil {
			t.Fatal(err)
		}
	case "denied":
		locked := filepath.Join(root, "locked")
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(locked, "t.pb"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := os.Stat(filepath.Join(locked, "t.pb")); err == nil {
			t.Skip("the current account can search a mode-000 directory")
		}
		if err := os.Symlink(filepath.Join(locked, "t.pb"), filepath.Join(conv, "link.pb")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunDoctorFailsWhenOneConversationEntryUnreadable(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	for _, kind := range []string{"loop", "denied"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			seedMixedConversations(t, root, kind)
			var buf bytes.Buffer
			if code := RunTo(&buf, []string{root}, false); code != 1 {
				t.Fatalf("doctor exit = %d, want 1:\n%s", code, buf.String())
			}
			if !strings.Contains(buf.String(), root) {
				t.Fatalf("doctor output does not name the store:\n%s", buf.String())
			}
		})
	}
}

// agy-reader#7r2b: a healthy CLI store beside a T3 Code store whose
// conversations cannot be enumerated does not make doctor healthy. The failure
// names the T3 Code store.
func TestRunDoctorFailsWhenT3ConversationsUnreadableBesideHealthyCLIStore(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp")
	conv := filepath.Join(store, "conversations")
	writeFileT(t, filepath.Join(conv, "example.pb"), []byte("x"))
	if err := os.Chmod(conv, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.Stat(filepath.Join(conv, "example.pb")); err == nil {
		t.Skip("the current account can search a mode-0400 directory")
	}
	roots := discovery.DefaultStoreRootsUnder(home)
	if len(roots) != 2 {
		t.Fatalf("DefaultStoreRootsUnder = %v, want the CLI store and the T3 Code store", roots)
	}

	var buf bytes.Buffer
	if code := RunTo(&buf, roots, false); code != 1 {
		t.Fatalf("doctor exit = %d, want 1:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), store+":") || !strings.Contains(buf.String(), "could not read sessions") {
		t.Fatalf("doctor output does not name the unreadable store %s:\n%s", store, buf.String())
	}
}

// The same holds when one entry of a store cannot be read beside a healthy
// store, and the other way round: the order of the roots does not matter.
func TestRunDoctorFailsWhenOneEntryUnreadableBesideHealthyStore(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	healthy := t.TempDir()
	bad := t.TempDir()
	loop := filepath.Join(bad, "conversations", "loop.pb")
	if err := os.MkdirAll(filepath.Dir(loop), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	for name, roots := range map[string][]string{"healthy first": {healthy, bad}, "bad first": {bad, healthy}} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if code := RunTo(&buf, roots, false); code != 1 {
				t.Fatalf("doctor exit = %d, want 1:\n%s", code, buf.String())
			}
			if !strings.Contains(buf.String(), bad+":") {
				t.Fatalf("doctor output does not name the store %s:\n%s", bad, buf.String())
			}
		})
	}
}

// agy-reader#nqvr: a database beside an unreadable old .pb of the same
// conversation is the source whatever the .pb is. Doctor names the entry but
// does not count it as a store it could not read.
func TestRunDoctorNamesButIgnoresUnreadableOldPBBesideDatabase(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	db := testfixture.Source(t, filepath.Join(root, "conversations", id+".db"), []byte(`{"cascadeId":"`+id+`","steps":[]}`))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "archive")
	writeFileT(t, filepath.Join(archive, id+".pb"), []byte("old"))
	if err := os.Chmod(archive, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(archive, 0o755) })
	if _, err := os.Stat(filepath.Join(archive, id+".pb")); err == nil {
		t.Skip("the current account can search a mode-000 directory")
	}
	link := filepath.Join(root, "conversations", id+".pb")
	if err := os.Symlink(filepath.Join(archive, id+".pb"), link); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	RunTo(&buf, []string{root}, false)
	out := buf.String()
	if strings.Contains(out, "could not read sessions") {
		t.Fatalf("an old .pb beside its database made doctor report an unreadable store:\n%s", out)
	}
	if !strings.Contains(out, link) {
		t.Fatalf("doctor does not name the ignored entry %s:\n%s", link, out)
	}
	if !strings.Contains(out, "SQLite 0 verified") && !strings.Contains(out, "1 incomplete") && !strings.Contains(out, "unknown") {
		t.Fatalf("the database was not counted:\n%s", out)
	}
}
