package testfixture

import (
	"database/sql"
	"os"
	"runtime"
	"testing"
)

// FreezeForMove emulates an open Unix WAL on Windows where SQLite does not
// share DELETE. Preserve the bytes and main database timestamp before Close
// checkpoints the WAL. This tests recovery from a moved file set, not moving
// an open Windows SQLite handle.
func FreezeForMove(t *testing.T, db *sql.DB, path string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	image := map[string][]byte{}
	for _, s := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(path + s)
		if err != nil {
			t.Fatal(err)
		}
		image[s] = data
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for s, data := range image {
		if err = os.WriteFile(path+s, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}
