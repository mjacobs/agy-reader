package discovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const sharedServerTestLog = "Language server listening on random port at 33057 for HTTPS (gRPC)\n" +
	"Language server listening on random port at 46391 for HTTP\n"

// sharedServerFixture lays out a store whose shared server (pid 500) has
// published cli-server.json, and a fake /proc in which that server holds the
// store's server log open and listens on the published HTTP port and on its
// gRPC port.
func sharedServerFixture(t *testing.T) (proc, root string, info sharedServerInfo) {
	t.Helper()
	proc = t.TempDir()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(root, "daemon", "cli-server.log")
	procFile(t, logFile, sharedServerTestLog)
	info = sharedServerInfo{SchemaVersion: 1, ProtocolVersion: 1, PID: 500, Port: 46391, CSRFToken: "shared-secret", Version: "1.5.25", LogFile: logFile, Mode: "local"}
	procFile(t, filepath.Join(root, "daemon", "cli-server.json"), fmt.Sprintf(
		`{"schemaVersion":1,"protocolVersion":1,"pid":500,"port":46391,"csrfToken":"shared-secret","startedAt":1796626044,"version":"1.5.25","binaryId":"34c6d1afb0a39b2c","exePath":"/usr/bin/agy","logFile":%q,"mode":"local"}`, logFile))
	procLink(t, filepath.Join(proc, "self/ns/net"), "net:[42]")
	procLink(t, filepath.Join(proc, "500/ns/net"), "net:[42]")
	procFile(t, filepath.Join(proc, "500/cmdline"), "/usr/bin/agy\x00--log-file="+logFile+"\x00server\x00run\x00")
	procLink(t, filepath.Join(proc, "500/fd/2"), logFile)
	procLink(t, filepath.Join(proc, "500/fd/15"), "socket:[111]")
	procLink(t, filepath.Join(proc, "500/fd/17"), "socket:[222]")
	procFile(t, filepath.Join(proc, "500/net/tcp"), fmt.Sprintf(
		"0: 0100007F:%04X 00000000:0000 0A 0 0 0 1000 0 111\n1: 0100007F:%04X 00000000:0000 0A 0 0 0 1000 0 222\n", 33057, 46391))
	return proc, root, info
}

func TestSharedServerVerifiedFromProc(t *testing.T) {
	proc, root, info := sharedServerFixture(t)
	address, err := verifySharedServerProc(proc, root, info)
	if err != nil || address != "127.0.0.1:46391" {
		t.Fatalf("shared server not verified: %q, %v", address, err)
	}
	data, err := readSharedServerInfo(filepath.Join(root, "daemon", "cli-server.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseSharedServerInfo(data, root)
	if err != nil || parsed != info {
		t.Fatalf("parsed %+v, %v; want %+v", parsed, err, info)
	}
}

func TestSharedServerRefusesUnconfirmedProcess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, proc, root string, info *sharedServerInfo)
	}{
		{"server stopped", func(t *testing.T, p, r string, i *sharedServerInfo) { os.RemoveAll(filepath.Join(p, "500")) }},
		{"pid reused by another program", func(t *testing.T, p, r string, i *sharedServerInfo) {
			procFile(t, filepath.Join(p, "500/cmdline"), "/usr/bin/python3\x00")
		}},
		{"other network namespace", func(t *testing.T, p, r string, i *sharedServerInfo) {
			os.Remove(filepath.Join(p, "500/ns/net"))
			procLink(t, filepath.Join(p, "500/ns/net"), "net:[99]")
		}},
		{"serves another store", func(t *testing.T, p, r string, i *sharedServerInfo) {
			os.Remove(filepath.Join(p, "500/fd/2"))
			procLink(t, filepath.Join(p, "500/fd/2"), filepath.Join(t.TempDir(), "daemon", "cli-server.log"))
		}},
		{"not listening on the port", func(t *testing.T, p, r string, i *sharedServerInfo) { i.Port = 40000 }},
		{"published port is gRPC", func(t *testing.T, p, r string, i *sharedServerInfo) { i.Port = 33057 }},
		{"listener only established", func(t *testing.T, p, r string, i *sharedServerInfo) {
			path := filepath.Join(p, "500/net/tcp")
			data, _ := os.ReadFile(path)
			procFile(t, path, strings.ReplaceAll(string(data), " 0A ", " 01 "))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, root, info := sharedServerFixture(t)
			tc.change(t, proc, root, &info)
			if address, err := verifySharedServerProc(proc, root, info); err == nil {
				t.Fatalf("accepted %s", address)
			}
		})
	}
}

func TestSharedServerInfoRefusesUnknownOrForeignFile(t *testing.T) {
	_, root, _ := sharedServerFixture(t)
	logFile := filepath.Join(root, "daemon", "cli-server.log")
	for name, body := range map[string]string{
		"newer schema":   fmt.Sprintf(`{"schemaVersion":2,"protocolVersion":1,"pid":5,"port":1,"csrfToken":"x","logFile":%q}`, logFile),
		"newer protocol": fmt.Sprintf(`{"schemaVersion":1,"protocolVersion":2,"pid":5,"port":1,"csrfToken":"x","logFile":%q}`, logFile),
		"no token":       fmt.Sprintf(`{"schemaVersion":1,"protocolVersion":1,"pid":5,"port":1,"csrfToken":" ","logFile":%q}`, logFile),
		"bad port":       fmt.Sprintf(`{"schemaVersion":1,"protocolVersion":1,"pid":5,"port":70000,"csrfToken":"x","logFile":%q}`, logFile),
		"other store":    `{"schemaVersion":1,"protocolVersion":1,"pid":5,"port":1,"csrfToken":"x","logFile":"/elsewhere/daemon/cli-server.log"}`,
		"not json":       `{`,
	} {
		if _, err := parseSharedServerInfo([]byte(body), root); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSharedServerFileMustBeOwnerOnlyWritable(t *testing.T) {
	_, root, _ := sharedServerFixture(t)
	path := filepath.Join(root, "daemon", "cli-server.json")
	if _, err := readSharedServerInfo(filepath.Join(t.TempDir(), "daemon", "cli-server.json")); !errors.Is(err, errNoSharedServer) {
		t.Fatalf("missing file: %v", err)
	}
	// A group-writable daemon directory without the file publishes nothing.
	empty := filepath.Join(t.TempDir(), "daemon")
	if err := os.Mkdir(empty, 0o700); err != nil || os.Chmod(empty, 0o775) != nil {
		t.Fatal("make daemon dir")
	}
	if _, err := readSharedServerInfo(filepath.Join(empty, "cli-server.json")); !errors.Is(err, errNoSharedServer) {
		t.Fatalf("missing file in a group-writable directory: %v", err)
	}
	if err := os.Chmod(path, 0o620); err != nil {
		t.Fatal(err)
	}
	if _, err := readSharedServerInfo(path); err == nil {
		t.Fatal("read a group-writable file")
	}
	os.Chmod(path, 0o600)
	if err := os.Chmod(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := readSharedServerInfo(path); err == nil {
		t.Fatal("read from a world-writable directory")
	}
	os.Chmod(filepath.Dir(path), 0o700)
	link := filepath.Join(root, "daemon", "linked.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readSharedServerInfo(link); err == nil {
		t.Fatal("followed a symlinked file")
	}
}

// The test binary is not agy, so a file naming its pid must not be used.
func TestSharedServerConnectionRequiresAgyProcess(t *testing.T) {
	_, root, _ := sharedServerFixture(t)
	path := filepath.Join(root, "daemon", "cli-server.json")
	data, _ := os.ReadFile(path)
	procFile(t, path, strings.Replace(string(data), `"pid":500`, fmt.Sprintf(`"pid":%d`, os.Getpid()), 1))
	if conn, ok, err := SharedServerConnection(root); ok || err == nil || conn.Token != "" {
		t.Fatalf("used an unconfirmed server: %+v, %v, %v", conn, ok, err)
	}
	if _, ok, err := SharedServerConnection(t.TempDir()); ok || err != nil {
		t.Fatalf("store without a server: %v, %v", ok, err)
	}
}

// An attached session's own language server holds none of its conversations
// and rejects the shared server's token, so discovery must not offer it.
func TestCLIEndpointSkipsSessionAttachedToSharedServer(t *testing.T) {
	proc, root := cliProcFixture(t)
	logPath := filepath.Join(root, "log/cli-20260915_231752.log")
	procFile(t, logPath, "Language server listening on random port at 45993 for HTTP\n"+
		"I1206 22:48:12.883952 1 shared_server.go:105] Attaching CLI conversation backend to shared server at 127.0.0.1:46391 (pid=500, mode=\"local\")\n")
	if os.RemoveAll(filepath.Join(proc, "200")) != nil {
		t.Fatal("remove tool process")
	}
	if candidates := cliEndpointsFromProc(proc, root, ""); len(candidates) != 0 {
		t.Fatalf("offered the attached session's local server: %+v", candidates)
	}
	procFile(t, filepath.Join(root, "cli.log"), "Language server listening on random port at 45993 for HTTP\n"+sharedServerAttachMarker+"127.0.0.1:46391\n")
	var notRunning *DaemonNotRunningError
	if _, err := daemonURLFromLog(filepath.Join(root, "cli.log")); !errors.As(err, &notRunning) {
		t.Fatalf("cli.log fallback used an attached session: %v", err)
	}
}

// With the server confirmed, every discovery entry point uses it and its
// token, including for a store with no cli.log that holds the IDE's marker.
func TestSharedServerUsedByDiscovery(t *testing.T) {
	proc, root, _ := sharedServerFixture(t)
	procFile(t, filepath.Join(root, "antigravity_state.pbtxt"), "x")
	old := sharedServerProc
	sharedServerProc = proc
	t.Cleanup(func() { sharedServerProc = old })

	want := Connection{BaseURL: "http://127.0.0.1:46391", Token: "shared-secret", Shared: true, Process: true}
	if conn, ok, err := SharedServerConnection(root); !ok || err != nil || conn != want {
		t.Fatalf("SharedServerConnection = %+v, %v, %v", conn, ok, err)
	}
	if DetectSurface(root) != SurfaceCLI {
		t.Fatal("store used through the shared server taken for the IDE's")
	}
	if conn, err := DiscoverConnection(root); err != nil || conn != want {
		t.Fatalf("DiscoverConnection = %+v, %v", conn, err)
	}
	if candidates := Connections(root); len(candidates) == 0 || candidates[0] != want {
		t.Fatalf("Connections = %+v", candidates)
	}
	// A pinned address gets the token only when it is the server's.
	if token, shared := DiscoverCredentialForURL(root, "http://127.0.0.1:46391/"); token != want.Token || !shared {
		t.Fatal("pinned shared server address did not get its token and provenance")
	}
	if got := DiscoverCSRFTokenForURL(root, "http://127.0.0.1:046391"); got != "shared-secret" {
		t.Fatal("zero-padded port of the verified address did not get its token")
	}
	// localhost may reach another service on ::1 with the same port.
	if got := DiscoverCSRFTokenForURL(root, "http://localhost:46391"); got != "" {
		t.Fatal("token sent to localhost rather than the verified address")
	}
	if got := DiscoverCSRFTokenForURL(root, "http://127.0.0.1:33057"); got != "" {
		t.Fatal("token sent to the server's gRPC port")
	}
}

// A named pipe in place of the file must be refused, not waited on.
func TestSharedServerFileRefusesNamedPipe(t *testing.T) {
	_, root, _ := sharedServerFixture(t)
	path := filepath.Join(root, "daemon", "cli-server.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := readSharedServerInfo(path); done <- err }()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, errNoSharedServer) {
			t.Fatalf("named pipe accepted: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("discovery blocked on a named pipe")
	}
}
