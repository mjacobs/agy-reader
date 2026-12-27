package vcache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChangeTimeUsesUnixNanoseconds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sentinel")
	before := time.Now().Add(-2 * time.Second).UnixNano()
	if err := os.WriteFile(path, []byte("probe"), 0600); err != nil {
		t.Fatal(err)
	}
	s, ok := statFile(path, true)
	if !ok || s.Ctime < before || s.Ctime > time.Now().Add(time.Second).UnixNano() {
		t.Fatalf("invalid change time: %+v", s)
	}
}
