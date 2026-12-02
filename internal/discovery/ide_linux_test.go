package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestIDEProcessCredentialFollowsLoggedHTTPListener(t *testing.T) {
	const pid = 100
	const port = 45993
	for _, tc := range []struct {
		name, base, executable, namespace, command, inode, extraEnv string
		wantToken                                                   bool
		store                                                       string
	}{
		{name: "active HTTP listener with inline store flag", wantToken: true},
		{name: "active HTTP listener with separate store flag", command: "--app_data_dir\x00antigravity\x00", wantToken: true},
		{name: "default store moved through a symlink", store: "moved", wantToken: true},
		{name: "alias for physical default store", store: "alias", wantToken: true},
		{name: "unrelated store", store: "unrelated"},
		{name: "unrelated endpoint", base: "http://example.test:45993"},
		{name: "unrelated port", base: "http://127.0.0.1:45994"},
		{name: "unrelated program", executable: "/opt/other"},
		{name: "other namespace", namespace: "net:[99]"},
		{name: "other store", command: "--app_data_dir=antigravity-cli\x00"},
		{name: "nondefault store", command: "--app_data_dir=antigravity\x00--gemini_dir=/tmp/demo\x00"},
		{name: "conflicting stores", command: "--app_data_dir=antigravity\x00--app_data_dir=another\x00"},
		{name: "process did not own socket", inode: "345"},
		{name: "ambiguous credential", extraEnv: "ANTIGRAVITY_SERVER_CSRF_TOKEN=other\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userDir := t.TempDir()
			t.Setenv("HOME", userDir)
			root := filepath.Join(userDir, DefaultIDERootSubpath)
			if err := os.MkdirAll(filepath.Dir(root), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.store == "moved" {
				procLink(t, root, t.TempDir())
			} else if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			switch tc.store {
			case "alias":
				alias := filepath.Join(userDir, "store-alias")
				procLink(t, alias, root)
				root = alias
			case "unrelated":
				root = t.TempDir()
			}
			proc := t.TempDir()
			dir := filepath.Join(proc, "100")
			defaults := map[*string]string{
				&tc.base: "http://127.0.0.1:45993", &tc.executable: "/opt/Antigravity/resources/bin/language_server",
				&tc.namespace: "net:[42]", &tc.command: "--app_data_dir=antigravity\x00", &tc.inode: "123",
			}
			for field, value := range defaults {
				if *field == "" {
					*field = value
				}
			}
			procLink(t, filepath.Join(proc, "self/ns/net"), "net:[42]")
			procLink(t, filepath.Join(dir, "ns/net"), tc.namespace)
			procLink(t, filepath.Join(dir, "exe"), tc.executable)
			procLink(t, filepath.Join(dir, "fd/9"), "socket:["+tc.inode+"]")
			procFile(t, filepath.Join(dir, "net/tcp"), fmt.Sprintf("0: 0100007F:%04X 00000000:0000 0A 0 0 0 1000 0 123\n", port))
			procFile(t, filepath.Join(dir, "cmdline"), "language_server\x00--standalone\x00"+tc.command)
			procFile(t, filepath.Join(dir, "environ"), "ANTIGRAVITY_SERVER_CSRF_TOKEN=fixture\x00"+tc.extraEnv)
			got := ideCSRFTokenFromProc(proc, root, tc.base, pid)
			if (got == "fixture") != tc.wantToken || got != "" && !tc.wantToken {
				t.Fatal("unexpected credential selection")
			}
		})
	}
}

func TestIDELogBindsPortToLatestStartedProcess(t *testing.T) {
	const start = "ERROR: logging before google.Init: I1202 01:45:38       1 server.go:2796] Starting language server process with pid "
	const http = "ERROR: logging before google.Init: I1202 01:45:38       1 server.go:1354] Language server listening on random port at 45993 for HTTP\n"
	const grpc = "ERROR: logging before google.Init: I1202 01:45:38       1 server.go:1346] Language server listening on random port at 45994 for HTTPS (gRPC)\n"
	if port, pid := parseIDEEndpoint(start + "185\n" + http + grpc); port != "45993" || pid != 185 {
		t.Fatalf("got %q and PID %d", port, pid)
	}
	if port, pid := parseIDEEndpoint(start + "185\n" + http + start + "286\n" + grpc); port != "" || pid != 0 {
		t.Fatalf("used the previous listener %q and PID %d", port, pid)
	}
}
