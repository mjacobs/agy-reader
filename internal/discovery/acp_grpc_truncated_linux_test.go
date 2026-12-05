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
