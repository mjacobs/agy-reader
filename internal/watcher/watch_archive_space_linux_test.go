package watcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// inMountNamespace runs the calling test again in a child with a private user and
// mount namespace, where it may mount. It returns true in that child.
func inMountNamespace(t *testing.T) bool {
	t.Helper()
	const marker = "AGY_READER_TEST_MOUNT_NAMESPACE"
	if os.Getenv(marker) != "" {
		return true
	}
	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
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
	return false
}

// mountTmpfs puts another, empty filesystem of the given size at dir.
func mountTmpfs(t *testing.T, dir string, size int) {
	t.Helper()
	if err := unix.Mount("tmpfs", dir, "tmpfs", 0, fmt.Sprintf("size=%d", size)); err != nil {
		t.Skipf("tmpfs mounts unavailable: %v", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(dir, unix.MNT_DETACH) })
}

// agy-reader#64nj. A move to another filesystem copies each file and deletes the
// original, so what is in archive/ is not the file that was backed up.
func TestDeferredVerifierPublishesAfterArchiveOnAnotherFilesystem(t *testing.T) {
	if !inMountNamespace(t) {
		return
	}
	for _, tc := range copiedArchiveModes {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			mountTmpfs(t, filepath.Dir(f.archived), 8<<20)
			testfixture.Exec(t, f.db, tc.setup)
			if tc.close {
				if err := f.db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			f.age(t)
			synced, logs := f.pollWhileArchiving(t, false, func() {
				if err := os.Rename(f.s.PBPath, f.archived); !errors.Is(err, syscall.EXDEV) {
					t.Errorf("rename = %v, want another filesystem", err)
				}
				for _, suffix := range []string{"", "-wal", "-shm"} {
					if fileSize(f.s.PBPath+suffix) < 0 {
						continue
					}
					if out, err := exec.Command("mv", f.s.PBPath+suffix, f.archived+suffix).CombinedOutput(); err != nil {
						t.Errorf("mv: %v\n%s", err, out)
					}
				}
			})
			f.requireExport(t, synced, logs)
		})
	}
}

// agy-reader#0s61j. The verifier works on a 2 MiB filesystem, and repeated
// changes to one page have made the log larger than that.
func TestArchiveWithLogLargerThanWorkFolder(t *testing.T) {
	if !inMountNamespace(t) {
		return
	}

	const space = 2 << 20
	work := t.TempDir()
	mountTmpfs(t, work, space)
	for _, tc := range []struct {
		name   string
		before string // the backup
		change string // after it
	}{
		{"unchanged", "", ""},
		{"rolled-back write", spill + "; ROLLBACK", ""}, // agy-reader#r8zs
		{"changed", "", "PRAGMA application_id=-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			f.workDir = work
			testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA synchronous=OFF")
			for i := range 600 {
				testfixture.Exec(t, f.db, fmt.Sprintf("PRAGMA application_id=%d", i+1))
			}
			if tc.before != "" {
				testfixture.Exec(t, f.db, tc.before)
			}
			f.age(t)
			wal := fileSize(f.s.PBPath + "-wal")
			if wal <= space {
				t.Fatalf("log holds %d bytes, want more than %d", wal, space)
			}
			prepared, export := f.backedUp(t)
			if tc.change != "" {
				testfixture.Exec(t, f.db, tc.change)
			}
			f.move(t, "", "-wal", "-shm")
			if tc.change == "" {
				f.requireExported(t, export)
			} else {
				// This log has to be read, and it does not fit.
				replaced, err := export()
				if replaced || !errors.Is(err, syscall.ENOSPC) || fileSize(f.s.SidecarPath) != -1 {
					t.Fatalf("replaced=%v, err=%v, want no space for a copy", replaced, err)
				}
			}
			if left, err := filepath.Glob(filepath.Join(prepared.dir, "recheck-*")); err != nil || len(left) != 0 {
				t.Fatalf("the check left %v (err %v)", left, err)
			}
			prepared.close()
			if left, err := os.ReadDir(work); err != nil || len(left) != 0 {
				t.Fatalf("the work folder still holds %v (err %v)", left, err)
			}
			t.Logf("work folder %d bytes, log %d bytes", space, wal)
		})
	}
}
