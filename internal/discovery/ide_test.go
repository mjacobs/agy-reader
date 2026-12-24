package discovery_test

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

func TestDetectSurface(t *testing.T) {
	cases := []struct {
		name  string
		files []string // files created inside the root
		want  discovery.Surface
	}{
		{"cli root with cli.log", []string{"cli.log"}, discovery.SurfaceCLI},
		{"ide root with state file", []string{"antigravity_state.pbtxt"}, discovery.SurfaceIDE},
		{"cli.log wins over ide marker", []string{"cli.log", "antigravity_state.pbtxt"}, discovery.SurfaceCLI},
		{"bare root defaults to cli", nil, discovery.SurfaceCLI},
		{"cli root markers", []string{"jetski_state.pbtxt", "history.jsonl"}, discovery.SurfaceCLI},
		// The shared CLI server writes the IDE's state file into the CLI store.
		{"shared server only", []string{"daemon/cli-server.json", "daemon/cli-server.log", "antigravity_state.pbtxt"}, discovery.SurfaceCLI},
		{"stopped shared server", []string{"daemon/cli-server.log", "antigravity_state.pbtxt"}, discovery.SurfaceCLI},
		{"remote-control daemon dir alone", []string{"daemon/other", "antigravity_state.pbtxt"}, discovery.SurfaceIDE},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, f := range tc.files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
					t.Fatalf("write %s: %v", f, err)
				}
			}
			if got := discovery.DetectSurface(root); got != tc.want {
				t.Errorf("DetectSurface = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectSurfaceDefaultIDERoot(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("UserHomeDir not available:", err)
	}
	root := filepath.Join(home, discovery.DefaultIDERootSubpath)
	if _, err := os.Stat(filepath.Join(root, "cli.log")); err == nil {
		t.Skipf("unexpected cli.log in %s; default IDE root not usable for this test", root)
	}
	if got := discovery.DetectSurface(root); got != discovery.SurfaceIDE {
		t.Errorf("DetectSurface(%s) = %q, want ide", root, got)
	}
}

// A store is classified by the directory it resolves to. The default CLI path
// linked to a markerless default IDE store is the IDE store (agy-reader#v4rw);
// a default IDE path linked to the CLI store does not make the CLI store the
// IDE's.
func TestDetectSurfaceResolvesLinkedDefaultRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gemini := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(filepath.Join(gemini, "antigravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(home, discovery.DefaultRootSubpath)
	if err := os.Symlink("antigravity", cli); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if got := discovery.DetectSurface(cli); got != discovery.SurfaceIDE {
		t.Errorf("CLI path linked to the IDE store: DetectSurface = %q, want ide", got)
	}

	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cli = filepath.Join(home, discovery.DefaultRootSubpath)
	if err := os.MkdirAll(cli, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("antigravity-cli", filepath.Join(home, discovery.DefaultIDERootSubpath)); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if got := discovery.DetectSurface(cli); got != discovery.SurfaceCLI {
		t.Errorf("CLI store behind a linked IDE path: DetectSurface = %q, want cli", got)
	}
}

// ideLogsDirUnder points IDELogsDir at a temp config tree via
// XDG_CONFIG_HOME and returns the Antigravity logs dir inside it, skipping
// the test on platforms where os.UserConfigDir does not honor XDG.
func ideLogsDirUnder(t *testing.T) string {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	logsDir, err := discovery.IDELogsDir()
	if err != nil {
		t.Fatalf("IDELogsDir: %v", err)
	}
	if !strings.HasPrefix(logsDir, cfg) {
		t.Skipf("os.UserConfigDir ignores XDG_CONFIG_HOME on this platform (got %s)", logsDir)
	}
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatalf("mkdir logs dir: %v", err)
	}
	return logsDir
}

// ideRoot returns a temp root carrying the IDE marker file.
func ideRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "antigravity_state.pbtxt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write ide marker: %v", err)
	}
	return root
}

func TestDiscoverDaemonURLIDERoot(t *testing.T) {
	logsDir := ideLogsDirUnder(t)
	root := ideRoot(t)

	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	_, port, err := net.SplitHostPort(live.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}

	// Real IDE language_server.log shape: gRPC line first, HTTP line second.
	logContent := "I0702 22:12:11.358699 32171 server.go:514] Language server listening on random port at 40953 for HTTPS (gRPC)\n" +
		"I0702 22:12:11.358803 32171 server.go:522] Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(logsDir, "language_server.log"), []byte(logContent), 0o644); err != nil {
		t.Fatalf("write language_server.log: %v", err)
	}

	got, err := discovery.DiscoverDaemonURL(root)
	if err != nil {
		t.Fatalf("DiscoverDaemonURL: %v", err)
	}
	want := "http://127.0.0.1:" + port
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDiscoverDaemonURLIDERootMissingLog(t *testing.T) {
	ideLogsDirUnder(t) // exists but holds no language_server.log
	root := ideRoot(t)

	_, err := discovery.DiscoverDaemonURL(root)
	if err == nil {
		t.Fatal("expected error for missing language_server.log")
	}
	if !strings.Contains(err.Error(), "language_server.log") {
		t.Errorf("error should name language_server.log, got %v", err)
	}
}

// spawnLine builds a main.log daemon spawn line in the shape the IDE writes.
func spawnLine(token string) string {
	return "[2000-01-01 00:00:00.123] [info]  Spawning: /opt/Antigravity-x64/resources/bin/language_server " +
		"--standalone --override_ide_name antigravity --https_server_port 0 " +
		"--csrf_token " + token + " --app_data_dir antigravity --enable_sidecars"
}

func TestCSRFTokenFromLog(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			"single spawn line",
			spawnLine("22222222-2222-4222-8222-222222222222") + "\n",
			"22222222-2222-4222-8222-222222222222",
		},
		{
			"latest spawn wins after IDE restart",
			spawnLine("old-token") + "\nsome other line\n" + spawnLine("new-token") + "\n",
			"new-token",
		},
		{
			"equals form",
			"Spawning: language_server --csrf_token=abc123 --app_data_dir antigravity\n",
			"abc123",
		},
		{
			"token at end of line",
			"Spawning: language_server --csrf_token abc123\n",
			"abc123",
		},
		{
			"no token recorded",
			"[info] window loaded\n[warn] APPIMAGE env is not defined\n",
			"",
		},
		{
			"longer flag sharing the prefix is not the token",
			"Spawning: language_server --csrf_token_file /tmp/tok\n",
			"",
		},
		{
			"flag with missing value yields nothing",
			"Spawning: language_server --csrf_token --app_data_dir antigravity\n",
			"",
		},
		{
			"missing value never reuses an earlier spawn",
			spawnLine("earlier-token") + "\nSpawning: language_server --csrf_token --app_data_dir x\n",
			"",
		},
		{"empty log", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "main.log")
			if err := os.WriteFile(logPath, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write main.log: %v", err)
			}
			got, err := discovery.CSRFTokenFromLog(logPath)
			if err != nil {
				t.Fatalf("CSRFTokenFromLog: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestCSRFTokenFromLogMissingFile(t *testing.T) {
	_, err := discovery.CSRFTokenFromLog(filepath.Join(t.TempDir(), "main.log"))
	if err == nil {
		t.Fatal("expected error for missing main.log")
	}
	if !strings.Contains(err.Error(), "main.log") {
		t.Errorf("error should name main.log, got %v", err)
	}
}

func TestDiscoverCSRFTokenIDERoot(t *testing.T) {
	logsDir := ideLogsDirUnder(t)
	root := ideRoot(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	if err := os.WriteFile(filepath.Join(logsDir, "main.log"),
		[]byte(spawnLine("11111111-1111-4111-8111-111111111111")+"\n"), 0o644); err != nil {
		t.Fatalf("write main.log: %v", err)
	}
	if got := discovery.DiscoverCSRFToken(root); got != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("got %q, want the token from main.log", got)
	}
}

func TestDiscoverCSRFTokenCLIRootHasNone(t *testing.T) {
	logsDir := ideLogsDirUnder(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	// Even with an IDE token available on the machine, a CLI root's daemon
	// was launched without one and must not have a token attached.
	if err := os.WriteFile(filepath.Join(logsDir, "main.log"),
		[]byte(spawnLine("ide-only-token")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cli.log"), []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := discovery.DiscoverCSRFToken(root); got != "" {
		t.Errorf("CLI root should have no CSRF token, got %q", got)
	}
}

func TestDiscoverCSRFTokenEnvOverrideWins(t *testing.T) {
	logsDir := ideLogsDirUnder(t)
	root := ideRoot(t)

	if err := os.WriteFile(filepath.Join(logsDir, "main.log"),
		[]byte(spawnLine("log-token")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "pinned-token")
	if got := discovery.DiscoverCSRFToken(root); got != "pinned-token" {
		t.Errorf("env override should win, got %q", got)
	}

	// The override also applies to CLI roots as a manual escape hatch.
	cliRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(cliRoot, "cli.log"), []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := discovery.DiscoverCSRFToken(cliRoot); got != "pinned-token" {
		t.Errorf("env override should apply to any root, got %q", got)
	}
}

func TestDiscoverCSRFTokenIDERootNoLog(t *testing.T) {
	ideLogsDirUnder(t) // logs dir exists but has no main.log
	root := ideRoot(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	if got := discovery.DiscoverCSRFToken(root); got != "" {
		t.Errorf("missing main.log should yield no token, got %q", got)
	}
}

// A CLI root must keep using cli.log even when IDE logs exist on the machine.
func TestDiscoverDaemonURLCLIRootIgnoresIDELogs(t *testing.T) {
	logsDir := ideLogsDirUnder(t)

	// IDE log advertises a dead port; if the CLI path consulted it, discovery
	// would fail with "unreachable" rather than the CLI's own port.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, deadPort, _ := net.SplitHostPort(dead.Addr().String())
	dead.Close()
	ideLog := "Language server listening on random port at " + deadPort + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(logsDir, "language_server.log"), []byte(ideLog), 0o644); err != nil {
		t.Fatal(err)
	}

	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	_, livePort, _ := net.SplitHostPort(live.Addr().String())

	root := t.TempDir()
	cliLog := "Language server listening on random port at " + livePort + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(root, "cli.log"), []byte(cliLog), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := discovery.DiscoverDaemonURL(root)
	if err != nil {
		t.Fatalf("DiscoverDaemonURL: %v", err)
	}
	want := "http://127.0.0.1:" + livePort
	if got != want {
		t.Errorf("got %q want %q (CLI root must read its own cli.log)", got, want)
	}
}
