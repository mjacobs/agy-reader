package watcher

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The default IDE path can be a read-only mount of a T3 Code store that its own
// path can write. Both are the same folder to the operating system, but only one
// of them can sync it.
func TestRunLoopSyncsStoreBehindReadOnlyMount(t *testing.T) {
	const marker = "AGY_READER_TEST_MOUNTS"
	if os.Getenv(marker) == "" {
		// Mounts need a private user and mount namespace, so run in a child.
		child := exec.Command(os.Args[0], "-test.run=^TestRunLoopSyncsStoreBehindReadOnlyMount$", "-test.v")
		child.Env = append(os.Environ(), marker+"=1")
		child.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		}
		out, err := child.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Skipf("this host has no unprivileged user namespaces: %v", err)
		}
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := t.TempDir()
	store, mount := filepath.Join(base, "store"), filepath.Join(base, "mount")
	seedPB(t, store, "conversations", "aaa", time.Now())
	if err := os.Mkdir(mount, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount(store, mount, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("bind mounts unavailable: %v", err)
	}
	// Before the folder is removed, and after the watch has stopped.
	t.Cleanup(func() { _ = unix.Unmount(mount, unix.MNT_DETACH) })
	if err := unix.Mount("", mount, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		t.Skipf("read-only bind mounts unavailable: %v", err)
	}
	if f, err := os.OpenFile(filepath.Join(mount, watchLockName), os.O_CREATE|os.O_RDWR, 0o600); !errors.Is(err, syscall.EROFS) {
		_ = f.Close()
		t.Fatalf("the mount is writable: %v", err)
	}
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, store, srv.URL)

	w := startWatch(t, 50*time.Millisecond, true, mount, store)
	waitForSync(t, store, "aaa")
	seedPB(t, store, "conversations", "bbb", time.Now())
	waitForSync(t, store, "bbb")
	w.runsOn("while the daemon was up")
	srv.Close()
	w.ends("after the daemon stopped")
}
