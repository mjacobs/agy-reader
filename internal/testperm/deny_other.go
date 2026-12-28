//go:build !windows

package testperm

import (
	"os"
	"testing"
)

func denyRead(t *testing.T, path string, info os.FileInfo) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 fixtures")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, info.Mode().Perm()); err != nil {
			t.Error(err)
		}
	})
}
