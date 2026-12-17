//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package watcher

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// watchRun is a watch loop under test, with what it logged.
type watchRun struct {
	t      *testing.T
	logs   string
	cancel context.CancelFunc
	done   chan error
}

// startWatch runs the loop of "agy-reader --watch" on roots, polling every 10ms.
// defaults says that the roots were found, not given by the user.
func startWatch(t *testing.T, idleTimeout time.Duration, defaults bool, roots ...string) *watchRun {
	t.Helper()
	logs, err := os.Create(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	w := &watchRun{t: t, logs: logs.Name(), cancel: cancel, done: make(chan error, 1)}
	stderr := os.Stderr
	os.Stderr = logs
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		err := runLoop(ctx, roots, 10*time.Millisecond, idleTimeout, defaults)
		if ctx.Err() == context.DeadlineExceeded {
			err = ctx.Err()
		}
		w.done <- err
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
		os.Stderr = stderr
		_ = logs.Close()
		if t.Failed() {
			t.Logf("the watch logged:\n%s", w.log())
		}
	})
	return w
}

func (w *watchRun) log() string {
	w.t.Helper()
	data, err := os.ReadFile(w.logs)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

// runsOn fails if the watch ends within many times the idle timeouts used here.
func (w *watchRun) runsOn(when string) {
	w.t.Helper()
	select {
	case err := <-w.done:
		w.t.Fatalf("the watch ended %s: %v", when, err)
	case <-time.After(400 * time.Millisecond):
	}
}

// ends fails unless the watch ends by itself.
func (w *watchRun) ends(when string) {
	w.t.Helper()
	select {
	case err := <-w.done:
		if err != nil {
			w.t.Fatalf("the watch did not end as idle %s: %v", when, err)
		}
	case <-time.After(10 * time.Second):
		w.t.Fatalf("the watch did not end as idle %s", when)
	}
}

func symlinkT(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// waitForSync waits until the watch has synced conversation id of store.
func waitForSync(t *testing.T, store, id string) {
	t.Helper()
	waitForWatchFile(t, filepath.Join(store, "conversations", id+".trajectory.json"), "\"sourceDigest\"")
}

// agy-reader#2es1: the operating system cannot open missing/../store until the
// missing folder appears. Watch says so, outlasts its idle timeout, syncs the
// store once the path opens, and from then on can end as idle.
func TestRunLoopSyncsOnceRootOpens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := t.TempDir()
	store := filepath.Join(base, "store")
	seedPB(t, store, "conversations", "aaa", time.Now())
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, store, srv.URL)

	root := base + "/missing/../store"
	w := startWatch(t, 50*time.Millisecond, false, root)
	line := "watch: cannot open " + root + ": no such file or directory"
	waitForWatchFile(t, w.logs, line)
	w.runsOn("while its root could not be opened")
	if _, err := os.Stat(filepath.Join(store, watchLockName)); err == nil {
		t.Fatal("the watch locked a store its path does not open")
	}
	if err := os.Mkdir(filepath.Join(base, "missing"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitForSync(t, store, "aaa")
	// As for a root that opens at the start, the folder is no longer needed.
	if err := os.Remove(filepath.Join(base, "missing")); err != nil {
		t.Fatal(err)
	}
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	srv.Close()
	w.ends("after its root opened and the daemon stopped")
	if n := strings.Count(w.log(), line); n != 1 {
		t.Errorf("the watch said %d times that it cannot open the path, want once", n)
	}
}

// agy-reader#8s1e: the missing folder can appear long before the store does. The path
// still does not open then, so the idle timeout must not count yet.
func TestRunLoopWaitsUntilWholeRootOpens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := t.TempDir()
	store := filepath.Join(base, "store")
	root := base + "/missing/../store"
	w := startWatch(t, 50*time.Millisecond, false, root)
	line := "watch: cannot open " + root + ": no such file or directory"
	waitForWatchFile(t, w.logs, line)
	if err := os.Mkdir(filepath.Join(base, "missing"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.runsOn("before the store was there")
	seedPB(t, store, "conversations", "aaa", time.Now())
	waitForSync(t, store, "aaa")
	srv.Close()
	w.ends("after the store opened and the daemon stopped")
	if n := strings.Count(w.log(), line); n != 1 {
		t.Errorf("the watch said %d times that it cannot open the path, want once", n)
	}
}

// A root that opens later can be a store this process already syncs. It must not
// wait for that store's lock as if another process held it, which would keep the
// watch from ever ending as idle, and the store must be synced once, not twice.
func TestRunLoopLateRootIsAWatchedStore(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		open func(base string) error
	}{
		{"parent of a missing folder", "missing/../store", func(base string) error {
			return os.Mkdir(filepath.Join(base, "missing"), 0o755)
		}},
		{"missing link", "alias", func(base string) error {
			return os.Symlink("store", filepath.Join(base, "alias"))
		}},
	} {
		for _, first := range []bool{true, false} {
			name := tc.name + " after the store"
			if first {
				name = tc.name + " before the store"
			}
			t.Run(name, func(t *testing.T) {
				if runtime.GOOS == "windows" {
					t.Skip("Windows applies .. to the spelling of a path")
				}
				t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
				t.Setenv("XDG_CACHE_HOME", t.TempDir())
				base := t.TempDir()
				store := filepath.Join(base, "store")
				seedPB(t, store, "conversations", "aaa", time.Now())
				srv := fakeDaemon(t, nil)
				defer srv.Close()
				advertiseCLIDaemon(t, store, srv.URL)
				roots := []string{store, base + "/" + tc.path}
				if first {
					roots[0], roots[1] = roots[1], roots[0]
				}
				w := startWatch(t, 50*time.Millisecond, false, roots...)
				waitForSync(t, store, "aaa")
				if err := tc.open(base); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
				waitForWatchFile(t, w.logs, "already synced")
				seedPB(t, store, "conversations", "bbb", time.Now())
				waitForSync(t, store, "bbb")
				w.runsOn("while the daemon was up")
				srv.Close()
				w.ends("after the daemon stopped")
				if log := w.log(); strings.Contains(log, "another watcher") || strings.Count(log, "syncing enabled") != 1 {
					t.Error("two roots of one store did not share it")
				}
			})
		}
	}
}

// A store that cannot be locked ends a watch that was started on it. One whose
// path opens only later must not end the watch of the other stores.
func TestRunLoopLateRootCannotBeLocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := t.TempDir()
	store := filepath.Join(base, "store")
	seedPB(t, store, "conversations", "aaa", time.Now())
	if err := os.MkdirAll(filepath.Join(base, "bad", watchLockName), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, store, srv.URL)
	w := startWatch(t, 50*time.Millisecond, false, base+"/missing/../bad", store)
	waitForSync(t, store, "aaa")
	if err := os.Mkdir(filepath.Join(base, "missing"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitForWatchFile(t, w.logs, "cannot write store lock for "+filepath.Join(base, "bad"))
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	w.runsOn("while one daemon was up")
	srv.Close()
	w.ends("after the daemon stopped")
}
