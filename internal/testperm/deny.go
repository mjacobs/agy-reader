package testperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// DenyRead makes a temporary fixture unreadable until cleanup. For a
// directory this denies listing. Verify the denial before exercising the
// reader so an unexpectedly readable fixture cannot count as coverage.
func DenyRead(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		t.Fatalf("expected an ordinary fixture file or directory: %s", path)
	}
	// Go puts all TempDir allocations for this test under one private
	// parent. Check the resolved path too, in case an ancestor is a link.
	base, err := filepath.EvalSymlinks(filepath.Dir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(base, resolved)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		t.Fatalf("fixture outside this test's temporary directory: %s", path)
	}

	denyRead(t, resolved, info)
	if info.IsDir() {
		_, err = os.ReadDir(path)
	} else {
		_, err = os.ReadFile(path)
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("read %s: expected permission denied, got %v", path, err)
	}
}
