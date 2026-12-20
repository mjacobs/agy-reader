//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func (s sidecarTarget) lockDir() (func(), error) {
	dirName := filepath.Dir(s.path)
	var (
		dir *os.File
		err error
	)
	if s.dir != nil {
		dir, err = s.dir.Open(dirName)
	} else {
		dir, err = os.Open(dirName)
	}
	if err != nil {
		return nil, fmt.Errorf("open sidecar directory for lock: %w", err)
	}
	for {
		err = unix.Flock(int(dir.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("lock sidecar directory: %w", err)
	}
	return func() {
		_ = unix.Flock(int(dir.Fd()), unix.LOCK_UN)
		_ = dir.Close()
	}, nil
}
