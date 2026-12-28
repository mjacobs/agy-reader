//go:build !windows

package testperm

import (
	"os"
	"testing"
)

func CheckTree(t *testing.T, path string, info os.FileInfo) {
	t.Helper()
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("non-private output %s", path)
	}
}
func Check(t *testing.T, _ string, info os.FileInfo, private bool) {
	t.Helper()
	want := os.FileMode(0644)
	if private {
		want = 0600
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode = %o, want %o", got, want)
	}
}
