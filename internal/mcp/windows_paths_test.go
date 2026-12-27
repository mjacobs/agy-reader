package mcp

import "testing"

func TestWindowsSensitivePaths(t *testing.T) {
	for _, name := range []string{`C:\src\.env`, `C:\src\.docker\config.json`, `D:\src\.kube\config`, `type C:\user\.aws\config`, `\\server\share\private.key`} {
		if !isSecretPath(name) {
			t.Errorf("missed %q", name)
		}
	}
	if isSecretPath(`C:\repo\readme.md`) {
		t.Fatal("ordinary file marked sensitive")
	}
}
