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

// agy-reader#0s61j. The verifier works on a 2 MiB filesystem, and repeated
// changes to one page have made the log larger than that.
func TestArchiveWithLogLargerThanWorkFolder(t *testing.T) {
	const marker = "AGY_READER_TEST_SMALL_WORK_FOLDER"
	if os.Getenv(marker) == "" {
		// Mounts need a private user and mount namespace, so run in a child.
		child := exec.Command(os.Args[0], "-test.run=^TestArchiveWithLogLargerThanWorkFolder$", "-test.v")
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

	const space = 2 << 20
	work := t.TempDir()
	if err := unix.Mount("tmpfs", work, "tmpfs", 0, fmt.Sprintf("size=%d", space)); err != nil {
		t.Skipf("tmpfs mounts unavailable: %v", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(work, unix.MNT_DETACH) })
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
