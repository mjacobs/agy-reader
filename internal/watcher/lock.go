package watcher

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Keep this file in the store, rather than a user cache or runtime directory:
// watchers with different HOME/XDG settings must contend on the same inode.
// Never unlink it, even on exit, since a replacement inode would let a third
// watcher acquire a second lock while another process still holds the first.
const watchLockName = ".agy-reader-watch.lock"

// Only a denied write-open is recoverable here. Failures of the locking
// primitive itself must still be reported to the caller.
func unwritableLockFile(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && pe.Op == "open" &&
		(errors.Is(pe.Err, os.ErrPermission) || errors.Is(pe.Err, syscall.EROFS))
}

// For default roots, an unreadable or unstatable store (such as a mode-000
// directory, circular symlink ELOOP, or non-directory component) is warned and
// retried instead of aborting monitoring for healthy stores. Locking primitive
// failures on a reachable store still fail fast.
func retryableDefaultLockError(root string, err error) bool {
	if unwritableLockFile(err) {
		return true
	}
	var pe *os.PathError
	if !errors.As(err, &pe) || pe.Op != "open" {
		return false
	}
	if errors.Is(pe.Err, syscall.ELOOP) || errors.Is(pe.Err, syscall.ENOTDIR) {
		return true
	}
	_, statErr := os.Stat(root)
	return statErr != nil && !errors.Is(statErr, os.ErrNotExist)
}

// acquireWatchLock returns nil, nil when another process owns the store.
// Ownership lasts until the returned file is closed or the process exits.
// A per-tick lock would still let different verification profiles repeatedly
// replace each other's sidecars between ticks.
func acquireWatchLock(root string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(root, watchLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	locked, err := tryWatchLock(f)
	if err != nil || !locked {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
