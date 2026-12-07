//go:build linux || darwin

package discovery

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// readSharedServerInfo reads cli-server.json only when it and its directory
// belong to this user and nobody else can write them, as agy creates them.
// The file holds a credential and chooses where the reader sends it.
func readSharedServerInfo(path string) ([]byte, error) {
	// No file means no published server, whatever the directory's mode.
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSharedServer
	}
	for _, p := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errNoSharedServer
		}
		if err != nil {
			return nil, fmt.Errorf("shared CLI server file: %w", err)
		}
		if err := ownerOnlyWritable(p, info); err != nil {
			return nil, err
		}
	}
	// Non-blocking, so a named pipe swapped in after the check cannot hold
	// discovery; the opened file must still be the regular file checked.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSharedServer
	}
	if err != nil {
		return nil, fmt.Errorf("shared CLI server file: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing shared CLI server path %s: not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("shared CLI server file: %w", err)
	}
	return data, nil
}

func ownerOnlyWritable(path string, info fs.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("refusing shared CLI server path %s: it is a symlink", path)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing shared CLI server path %s: not a regular file", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("refusing shared CLI server path %s: another user owns it", path)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("refusing shared CLI server path %s: others can write it (mode %v)", path, info.Mode().Perm())
	}
	return nil
}
