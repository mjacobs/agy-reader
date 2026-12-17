//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package watcher

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// acpDaemon is a fake daemon that discovery also accepts for a T3 Code store: it
// lists its conversations.
func acpDaemon(t *testing.T) *httptest.Server {
	t.Helper()
	srv := fakeDaemon(t, nil)
	t.Cleanup(srv.Close)
	conversation := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
			return
		}
		conversation.ServeHTTP(w, r)
	})
	return srv
}

// newAliasedStore makes a store with the conversation "aaa" and a daemon, and the
// link "alias" to it in another folder.
func newAliasedStore(t *testing.T) (store, alias string, srv *httptest.Server) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store = filepath.Join(t.TempDir(), "store")
	seedPB(t, store, "conversations", "aaa", time.Now())
	srv = fakeDaemon(t, nil)
	t.Cleanup(srv.Close)
	advertiseCLIDaemon(t, store, srv.URL)
	alias = filepath.Join(t.TempDir(), "alias")
	symlinkT(t, store, alias)
	return store, alias, srv
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// ownStore holds the lock of store in another process until release is called.
func ownStore(t *testing.T, store string) (release func()) {
	t.Helper()
	owner := exec.Command(os.Args[0], "-test.run=^TestWatchLockProcess$")
	owner.Env = append(os.Environ(), "AGY_READER_TEST_LOCK_ROOT="+store)
	stdin, err := owner.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := owner.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			_ = stdin.Close()
			_, _ = io.Copy(io.Discard, stdout)
			_ = owner.Wait()
		}
	}
	t.Cleanup(release)
	line := make([]byte, len("locked\n"))
	if _, err := io.ReadFull(stdout, line); err != nil || string(line) != "locked\n" {
		t.Fatalf("the other process did not take the lock: %q, %v", line, err)
	}
	return release
}

// agy-reader#225d: the default IDE path needs 41 links to reach a T3 Code store,
// one more than Linux follows, so it never opens. It must not stop watch from
// syncing the store under its own path, which does.
func TestRunLoopSyncsStoreBehindUnusableIDEAlias(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limit of 40 links is Linux's")
	}
	home, sandbox := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	for _, name := range []string{"ANTIGRAVITY_CLI_ROOT", "ANTIGRAVITY_DAEMON_URL", "ANTIGRAVITY_CSRF_TOKEN"} {
		t.Setenv(name, "")
	}
	store := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "one", "antigravity-acp")
	seedPB(t, store, "conversations", "t3-session", time.Now())
	srv := acpDaemon(t)
	advertiseACPLog(t, store, srv.URL)
	gemini := filepath.Join(sandbox, "gemini")
	if err := os.Mkdir(gemini, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkT(t, gemini, filepath.Join(home, ".gemini"))
	symlinkT(t, "hop02", filepath.Join(gemini, "antigravity"))
	for i := 2; i < 40; i++ {
		symlinkT(t, fmt.Sprintf("hop%02d", i+1), filepath.Join(gemini, fmt.Sprintf("hop%02d", i)))
	}
	symlinkT(t, store, filepath.Join(gemini, "hop40"))
	if _, err := os.Stat(filepath.Join(home, discovery.DefaultIDERootSubpath)); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("the IDE path: %v, want %v", err, syscall.ELOOP)
	}

	w := startWatch(t, 50*time.Millisecond, true, discovery.DefaultStoreRootsUnder(home)...)
	waitForSync(t, store, "t3-session")
	w.runsOn("while the daemon was up")
	srv.Close()
	w.ends("after the daemon stopped")
}

// Two names of a store are one store only while both open it. When the one that
// syncs it closes, the other goes on, and gives the store back when the first
// opens again.
func TestRunLoopOtherNameTakesOverClosedRoot(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	w := startWatch(t, 50*time.Millisecond, false, alias, store)
	waitForSync(t, store, "aaa")
	remove(t, alias)
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	w.runsOn("while the daemon was up")

	symlinkT(t, store, alias)
	waitForWatchFile(t, w.logs, "["+store+"] ")
	seedPB(t, store, "conversations", "ccc", time.Now())
	waitForSync(t, store, "ccc")
	if log := w.log(); strings.Contains(log, "another watcher") {
		t.Error("the watch waited for its own lock")
	}
	for _, id := range []string{"aaa", "bbb", "ccc"} {
		if n := strings.Count(w.log(), "synced "+id+" "); n != 1 {
			t.Errorf("%s was synced %d times, want once", id, n)
		}
	}
	srv.Close()
	w.ends("after the daemon stopped")
}

// The same, when the first name closes before it got the lock.
func TestRunLoopOtherNameTakesOverWaitingRoot(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	release := ownStore(t, store)
	w := startWatch(t, 50*time.Millisecond, false, alias, store)
	waitForWatchFile(t, w.logs, "another watcher owns this store")
	remove(t, alias)
	w.runsOn("while another process held the store of its open root")
	release()
	waitForSync(t, store, "aaa")
	// The first name takes the store back with its lock.
	symlinkT(t, store, alias)
	waitForWatchFile(t, w.logs, "["+alias+"] ")
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	srv.Close()
	w.ends("after the daemon stopped")
	if n := strings.Count(w.log(), "synced bbb "); n != 1 {
		t.Errorf("bbb was synced %d times, want once", n)
	}
}

// A link that comes to lead to another store is followed there, as ever, and the
// store it led to goes on under its other name.
func TestRunLoopOtherNameKeepsStoreOfMovedRoot(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	moved := filepath.Join(t.TempDir(), "moved")
	seedPB(t, moved, "conversations", "new", time.Now())
	advertiseCLIDaemon(t, moved, srv.URL)
	w := startWatch(t, 50*time.Millisecond, false, alias, store)
	waitForSync(t, store, "aaa")
	remove(t, alias)
	symlinkT(t, moved, alias)
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	waitForSync(t, moved, "new")
	w.runsOn("while the daemon was up")
}

// A root that opened late and stands by takes over when the root that synced the
// store closes.
func TestRunLoopLateRootTakesOverClosedRoot(t *testing.T) {
	store, alias, _ := newAliasedStore(t)
	late := filepath.Join(t.TempDir(), "late")
	w := startWatch(t, 50*time.Millisecond, false, alias, late)
	waitForSync(t, store, "aaa")
	symlinkT(t, store, late)
	waitForWatchFile(t, w.logs, "already synced")
	remove(t, alias)
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	w.runsOn("while the daemon was up")
}

// Nothing about another name of a store may end a watch or keep it going: it only
// helps when it can sync.
func TestRunLoopOtherNameThatCannotOpenIsIgnored(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	w := startWatch(t, 50*time.Millisecond, false, store, alias)
	waitForSync(t, store, "aaa")
	remove(t, alias)
	// Its name now leads to a folder whose lock file cannot be opened.
	if err := os.MkdirAll(filepath.Join(alias, watchLockName), 0o755); err != nil {
		t.Fatal(err)
	}
	w.runsOn("while the daemon was up")
	srv.Close()
	w.ends("after the daemon stopped")
}

// A root that held a store's lock keeps the watch running when its path comes to lead
// to a store that it cannot lock, or then to none, as it did when it polled that store
// without the lock (agy-reader#1hvz). It syncs the store once it can lock it.
func TestRunLoopMovedRootKeepsWatchRunning(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	owned, unlockable := filepath.Join(t.TempDir(), "owned"), filepath.Join(t.TempDir(), "unlockable")
	seedPB(t, owned, "conversations", "new", time.Now())
	if err := os.MkdirAll(filepath.Join(unlockable, watchLockName), 0o755); err != nil {
		t.Fatal(err)
	}
	release := ownStore(t, owned)
	w := startWatch(t, 50*time.Millisecond, false, alias)
	waitForSync(t, store, "aaa")
	move := func(target string) {
		t.Helper()
		remove(t, alias)
		symlinkT(t, target, alias)
	}

	move(unlockable)
	waitForWatchFile(t, w.logs, "cannot lock the store at "+alias)
	w.runsOn("when its root led to a store that cannot be locked")
	move(owned)
	waitForWatchFile(t, w.logs, "another watcher owns this store")
	// The store it left is free for another process.
	lock, err := acquireWatchLock(store)
	if err != nil || lock == nil {
		t.Fatalf("the store that the watch left is still locked: %v", err)
	}
	_ = lock.Close()
	w.runsOn("when its root led to a store of another process")
	remove(t, alias)
	w.runsOn("when its root then led to nothing")
	symlinkT(t, owned, alias)
	release()
	waitForSync(t, owned, "new")
	srv.Close()
	w.ends("after the daemon stopped")
}

// The same root does not keep the watch from ending once no daemon answers, whether the
// store that it leads to cannot be locked or is missing.
func TestRunLoopMovedRootCanEndAsIdle(t *testing.T) {
	for _, target := range []string{"unlockable", "missing"} {
		t.Run(target, func(t *testing.T) {
			store, alias, srv := newAliasedStore(t)
			base := t.TempDir()
			if err := os.MkdirAll(filepath.Join(base, "unlockable", watchLockName), 0o755); err != nil {
				t.Fatal(err)
			}
			w := startWatch(t, 50*time.Millisecond, false, alias)
			waitForSync(t, store, "aaa")
			remove(t, alias)
			symlinkT(t, filepath.Join(base, "unlockable"), alias)
			waitForWatchFile(t, w.logs, "cannot lock the store at "+alias)
			if target == "missing" {
				remove(t, alias)
			}
			// Neither place names the daemon, but the one that the root had answers.
			w.runsOn("while the daemon was up")
			srv.Close()
			w.ends("after the daemon stopped")
		})
	}
}

// Two roots that exchange their stores sync both, each under its own lock, with the
// daemon that they had: neither store here names one.
func TestRunLoopRootsThatSwapStores(t *testing.T) {
	store, alias, srv := newAliasedStore(t)
	other, otherAlias := filepath.Join(t.TempDir(), "other"), filepath.Join(t.TempDir(), "other-alias")
	seedPB(t, other, "conversations", "bbb", time.Now())
	advertiseCLIDaemon(t, other, srv.URL)
	symlinkT(t, other, otherAlias)
	w := startWatch(t, 50*time.Millisecond, false, alias, otherAlias)
	waitForSync(t, store, "aaa")
	waitForSync(t, other, "bbb")
	remove(t, filepath.Join(store, "cli.log"))
	remove(t, filepath.Join(other, "cli.log"))
	remove(t, alias)
	remove(t, otherAlias)
	symlinkT(t, other, alias)
	symlinkT(t, store, otherAlias)
	w.runsOn("after its roots exchanged their stores")
	seedPB(t, store, "conversations", "ccc", time.Now())
	seedPB(t, other, "conversations", "ddd", time.Now())
	waitForSync(t, store, "ccc")
	waitForSync(t, other, "ddd")
	if log := w.log(); strings.Contains(log, "another watcher") {
		t.Error("the watch waited for its own lock")
	}
	srv.Close()
	w.ends("after the daemon stopped")
}
