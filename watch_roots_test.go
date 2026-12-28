package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// watchStores prepares the stores store-a and store-b in one folder, with a daemon
// for both, and the environment for running the real command as a child process.
func watchStores(t *testing.T) (base string, env []string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := fakeDaemon(t, nil)
	t.Cleanup(srv.Close)
	for _, store := range []string{"store-a", "store-b"} {
		seedPB(t, filepath.Join(base, store), "conversations", "first", time.Now())
	}
	return base, daemonWatchEnv(t, srv.URL)
}

// daemonWatchEnv is the environment of a watch process with a scratch home, the daemon
// at url and no other setting of the user.
func daemonWatchEnv(t *testing.T, url string) []string {
	t.Helper()
	home := t.TempDir()
	return append(os.Environ(), "AGY_READER_TEST_AS_CLI=1", "GOMAXPROCS=2", "HOME="+home, "USERPROFILE="+home,
		"XDG_CACHE_HOME="+filepath.Join(home, "cache"), "XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"ANTIGRAVITY_CLI_ROOT=", "ANTIGRAVITY_CSRF_TOKEN=", "AGY_READER_PAIR_VERIFIER=", "ANTIGRAVITY_DAEMON_URL="+url)
}

// pointLink replaces an existing link in one step on Unix. Windows cannot
// rename a directory symlink over another one.
func pointLink(t *testing.T, target, path string) {
	t.Helper()
	next := path + ".next"
	if err := os.Symlink(target, next); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if runtime.GOOS == "windows" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
}

// syncs waits until a conversation added to store now is synced.
func syncs(t *testing.T, store, id string, logs *lockedBuffer, exited <-chan struct{}) {
	t.Helper()
	seedPB(t, store, "conversations", id, time.Now())
	waitForLog(t, logs, exited, id+" to be synced in "+store, func(string) bool {
		_, err := os.Stat(filepath.Join(store, "conversations", id+".trajectory.json"))
		return err == nil
	})
}

// agy-reader#czcv: a second name of a store leads to another store for a while, and
// the watch syncs that one too. Once the name leads there no more, the watch must
// give the store back, so that a second watch process can sync it.
func TestWatchReleasesStoreItsOtherNameLeft(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, alias string)
	}{
		{"back to the first store", func(t *testing.T, alias string) { pointLink(t, "store-a", alias) }},
		{"to nothing", func(t *testing.T, alias string) {
			if err := os.Remove(alias); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, env := watchStores(t)
			a, b, alias := filepath.Join(base, "store-a"), filepath.Join(base, "store-b"), filepath.Join(base, "alias")
			pointLink(t, "store-a", alias)
			_, first, firstExited := startWatchProcess(t, env, "--watch-interval=20ms", "--root", a, "--root", alias)
			syncs(t, a, "one", first, firstExited)
			pointLink(t, "store-b", alias)
			syncs(t, b, "two", first, firstExited)
			tc.leave(t, alias)
			// Two more syncs, so that a whole poll starts and ends after the change.
			for i := range 2 {
				syncs(t, a, fmt.Sprintf("later%d", i), first, firstExited)
			}

			_, second, secondExited := startWatchProcess(t, env, "--watch-interval=20ms", "--root", b)
			syncs(t, b, "three", second, secondExited)
			// The watch logs a sync only after it saves the sidecar that syncs waits for.
			waitForLog(t, second, secondExited, "the second watch to log the sync", func(s string) bool { return strings.Contains(s, "synced three ") })
			if log := second.String(); strings.Contains(log, "another watcher") {
				t.Errorf("the second watch did not sync the store at once:\n%s", log)
			}
			if log := first.String(); strings.Contains(log, "synced three ") {
				t.Errorf("the first watch still synced the store it left:\n%s", log)
			}
		})
	}
}

// agy-reader#698w, and #czcq, which reported the same fault: the names after the last
// ".." of the root are a chain of 41 links, one more than Linux follows. Watch must say
// so, keep running past its idle timeout, and sync the store once the chain is
// shorter. From then on it can end as idle.
func TestWatchWaitsForRootBeyondLinkLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limit of 40 links is Linux's")
	}
	for _, tc := range []struct{ name, dir, chain string }{
		{"698w", "ok", "hop41"},
		{"czcq", "ready", "store-alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			srv := fakeDaemon(t, nil)
			defer srv.Close()
			store, chain := filepath.Join(base, "store"), filepath.Join(base, tc.chain)
			seedPB(t, store, "conversations", "first", time.Now())
			if err := os.Mkdir(filepath.Join(base, tc.dir), 0o755); err != nil {
				t.Fatal(err)
			}
			pointLink(t, "store", filepath.Join(base, "link01"))
			for i := 2; i <= 40; i++ {
				pointLink(t, fmt.Sprintf("link%02d", i-1), filepath.Join(base, fmt.Sprintf("link%02d", i)))
			}
			pointLink(t, "link40", chain)
			if _, err := os.Stat(chain); !errors.Is(err, syscall.ELOOP) {
				t.Fatalf("a chain of 41 links: %v, want %v", err, syscall.ELOOP)
			}

			root := base + "/" + tc.dir + "/../" + tc.chain
			_, logs, exited := startWatchProcess(t, daemonWatchEnv(t, srv.URL), "--watch-interval=20ms", "--watch-idle-timeout=100ms", "--root", root)
			line := "watch: cannot open " + root + ": " + syscall.ELOOP.Error()
			waitForLog(t, logs, exited, "the link limit", func(s string) bool { return strings.Contains(s, line) })
			select {
			case <-exited:
				t.Fatalf("watch ended before the path was repaired:\n%s", logs.String())
			case <-time.After(500 * time.Millisecond):
			}
			pointLink(t, "store", chain)
			syncs(t, store, "second", logs, exited)
			srv.Close()
			select {
			case <-exited:
			case <-time.After(15 * time.Second):
				t.Fatalf("watch did not end as idle after the daemon stopped:\n%s", logs.String())
			}
			if log := logs.String(); !strings.Contains(log, "all roots idle") || strings.Count(log, line) != 1 {
				t.Errorf("want one line about the link limit, and an exit as idle:\n%s", log)
			}
		})
	}
}

// holdingDaemon is a daemon that answers no fetch of conversation id until release is
// called. asked is closed when the first one arrives.
func holdingDaemon(t *testing.T, id string) (url string, asked <-chan struct{}, release func()) {
	t.Helper()
	arrived, open := make(chan struct{}), make(chan struct{})
	var once, opened sync.Once
	srv := fakeDaemon(t, func(fetched string) {
		if fetched == id {
			once.Do(func() { close(arrived) })
			<-open
		}
	})
	release = func() { opened.Do(func() { close(open) }) }
	t.Cleanup(srv.Close)
	t.Cleanup(release)
	return srv.URL, arrived, release
}

func waitAsked(t *testing.T, asked <-chan struct{}, logs *lockedBuffer) {
	t.Helper()
	select {
	case <-asked:
	case <-time.After(15 * time.Second):
		t.Fatalf("the daemon was never asked:\n%s", logs.String())
	}
}

// agy-reader#1hvz: one watch process owns store-b and is still fetching a new
// conversation there when a link that another process watches comes to lead to it. The
// other process must wait for the store's lock, and keep syncing the store it left
// under that store's own name.
func TestWatchWaitsForOwnerOfStoreItsLinkNowLeadsTo(t *testing.T) {
	base, env := watchStores(t)
	a, b, alias := filepath.Join(base, "store-a"), filepath.Join(base, "store-b"), filepath.Join(base, "alias")
	pointLink(t, "store-a", alias)
	_, first, firstExited := startWatchProcess(t, env, "--watch-interval=20ms", "--watch-idle-timeout=200ms", "--root", alias, "--root", a)
	syncs(t, a, "one", first, firstExited)

	url, asked, release := holdingDaemon(t, "fresh")
	owner, second, secondExited := startWatchProcess(t, daemonWatchEnv(t, url), "--watch-interval=20ms", "--root", b)
	syncs(t, b, "two", second, secondExited)
	fresh := seedPB(t, b, "conversations", "fresh", time.Now())
	waitAsked(t, asked, second)

	pointLink(t, "store-b", alias)
	for i := range 3 {
		syncs(t, a, fmt.Sprintf("later%d", i), first, firstExited)
	}
	if _, err := os.Stat(strings.TrimSuffix(fresh, ".pb") + ".trajectory.json"); err == nil {
		t.Errorf("the first watch wrote to a store that the second one owns:\n%s", first.String())
	}
	release()
	waitForLog(t, second, secondExited, "the owner to sync", func(s string) bool { return strings.Contains(s, "synced fresh ") })
	waitForLog(t, first, firstExited, "the first watch to wait", func(s string) bool { return strings.Contains(s, "another watcher owns this store") })
	if log := first.String(); strings.Contains(log, "synced fresh ") {
		t.Errorf("both watches synced one conversation:\n%s", log)
	}

	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-secondExited
	syncs(t, b, "three", first, firstExited)
	syncs(t, a, "four", first, firstExited)
}

// agy-reader#1hvz, when the link changes during a fetch of the first watch: what it
// fetched for the store that it locked must not be written to the other one, which
// has a conversation of the same name and another owner.
func TestWatchDropsFetchWhenItsLinkLeadsElsewhere(t *testing.T) {
	base, _ := watchStores(t)
	b, alias := filepath.Join(base, "store-b"), filepath.Join(base, "alias")
	pointLink(t, "store-a", alias)
	url, asked, release := holdingDaemon(t, "first")
	_, first, firstExited := startWatchProcess(t, daemonWatchEnv(t, url), "--watch-interval=20ms", "--root", alias)
	ownerURL, ownerAsked, _ := holdingDaemon(t, "first")
	_, second, _ := startWatchProcess(t, daemonWatchEnv(t, ownerURL), "--watch-interval=20ms", "--root", b)
	waitAsked(t, asked, first)
	waitAsked(t, ownerAsked, second)

	pointLink(t, "store-b", alias)
	release()
	waitForLog(t, first, firstExited, "a poll after the change", func(s string) bool {
		return strings.Contains(s, "another watcher owns this store") || strings.Contains(s, "synced first ")
	})
	if log := first.String(); strings.Contains(log, "synced first ") {
		t.Errorf("the first watch wrote to a store that the second one owns:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(b, "conversations", "first.trajectory.json")); err == nil {
		t.Error("the store that is still being fetched has a sidecar")
	}
}
