package watchlock

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The record names the folder the watcher polls, not the one that $PWD would
// make of a relative root (agy-reader#7pjq).
func TestRecordRootFromLinkedWorkingDirectory(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(base, "store")
	for _, dir := range []string{filepath.Join(store, "work"), filepath.Join(base, "launch")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(store, "work"), filepath.Join(base, "launch", "work")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(base, "launch", "work"))
	lock, err := os.Create(filepath.Join(base, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	record, err := RecordRoot(lock, "..")
	if err != nil {
		t.Fatal(err)
	}
	defer record.Close()
	if got := ReadRoot(fmt.Sprintf("/proc/self/fd/%d", record.Fd())); got != store {
		t.Errorf("recorded root %q, want %q", got, store)
	}
}
