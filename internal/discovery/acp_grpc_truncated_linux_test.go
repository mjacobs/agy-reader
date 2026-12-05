//go:build linux

package discovery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestACPEndpointRefusesSoleToolTokenOnTruncatedGRPCPort(t *testing.T) {
	proc, root := acpProcFixture(t)
	procLink(t, filepath.Join(proc, "301/ns/net"), "net:[42]")
	environ := filepath.Join(proc, "301/environ")
	procFile(t, environ, "ANTIGRAVITY_LS_ADDRESS=localhost:41110\x00ANTIGRAVITY_CSRF_TOKEN=grpc-token\x00ANTIGRAVITY_LS_VERSION=cli-1.5.16\x00")

	logPath := filepath.Join(root, "log/acp-server-20260102_000000-300.log")
	const truncatedLog = "Language server listening on random port at 41110 for HTTPS"
	if err := os.WriteFile(logPath, []byte(truncatedLog), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cliEndpointsFromProc(proc, root, ""); len(got) != 0 {
		t.Fatalf("got %+v, want no candidate on the gRPC port named in the truncated log", got)
	}

	procFile(t, environ, "ANTIGRAVITY_LS_ADDRESS=localhost:41111\x00ANTIGRAVITY_CSRF_TOKEN=fixture-token\x00ANTIGRAVITY_LS_VERSION=cli-1.5.16\x00")
	got := cliEndpointsFromProc(proc, root, "")
	if len(got) != 1 || got[0].BaseURL != "http://127.0.0.1:41111" || got[0].Token != "fixture-token" {
		t.Fatalf("got %+v, want the listener absent from the truncated log with its tool token", got)
	}
}

func TestParseGRPCPortsFinalLineCutInsideGRPCSuffix(t *testing.T) {
	for _, tail := range []string{"", " ", " (", " (gR", " (gRPC"} {
		log := "Language server listening on random port at 41111 for HTTP\nLanguage server listening on random port at 41110 for HTTPS" + tail
		if got := parseGRPCPorts(log); !got["41110"] || got["41111"] {
			t.Errorf("tail %q: parseGRPCPorts = %v, want only 41110", tail, got)
		}
	}
	// Only the final line may be cut; an earlier line must carry the full suffix.
	if got := parseGRPCPorts("listening on random port at 41110 for HTTPS (gR\nnext\n"); got["41110"] {
		t.Errorf("non-final cut line counted as gRPC: %v", got)
	}
	// Text that is not a prefix of " (gRPC)" is not the gRPC listener.
	if got := parseGRPCPorts("listening on random port at 41110 for HTTPS (x"); got["41110"] {
		t.Errorf("unrelated suffix counted as gRPC: %v", got)
	}
}
