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

// A drive path can also be written with percent escapes, its separators too.
func TestWindowsSensitivePathsWithEscapes(t *testing.T) {
	for _, name := range []string{`C:\src\%2Eenv`, `C%3A%5Csrc%5C.env`, `D:\src\%2Ekube%5Cconfig`, `C%253A%255Csrc%255C%252Eenv`} {
		if isSecretPath(name) {
			t.Errorf("%q needs no decoding", name)
		}
		if !inAnyForm(name, isSecretPath) || !inAnyForm("type "+name, namesSecretFile) {
			t.Errorf("missed %q", name)
		}
	}
	if inAnyForm(`C%3A%5Crepo%5Cread%20me.md`, isSecretPath) {
		t.Error("ordinary file marked sensitive")
	}
}
