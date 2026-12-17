package cli

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/watcher"
)

// agy-reader#k8vq: Linux can refuse a path for a moment. The command then hands the
// path to watch as it was given, and by the time watch resolves it, it opens. Watch
// must sync the folder that the path opens, not the one its text spells.
func TestWatchRootRefusedOnce(t *testing.T) {
	p := newStorePaths(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p.store("far", otherStoreID)
	p.link("far/live", "hop01")
	p.mkdir("far/live")
	p.link("hop01", "hop02")
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)

	refused := 0
	lookup := storepath.StatParent
	defer func() { storepath.StatParent = lookup }()
	storepath.StatParent = func(path string) (os.FileInfo, error) {
		if refused++; refused == 1 {
			return nil, &os.PathError{Op: "stat", Path: path, Err: syscall.ELOOP}
		}
		return lookup(path)
	}
	root := p.at("hop02/..")
	roots := watchRoots([]string{root}, nil)
	if refused != 1 || len(roots) != 1 || roots[0] != root {
		t.Fatalf("after %d lookups the roots are %q, want the path as given after one", refused, roots)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- watcher.RunLoop(ctx, roots, 10*time.Millisecond, 0) }()
	sidecar := p.at("far/conversations/" + otherStoreID + ".trajectory.json")
	for ctx.Err() == nil {
		if _, err := os.Stat(sidecar); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Error("the store that the path opens was never synced")
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if locks, _ := filepath.Glob(p.at(".agy-reader-*")); len(locks) > 0 {
		t.Errorf("watch locked another folder: %q", locks)
	}
}
