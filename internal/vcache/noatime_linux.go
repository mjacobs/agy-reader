//go:build linux

package vcache

import (
	"errors"
	"os"
	"syscall"
)

func openPrivateSource(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOATIME, 0)
	if errors.Is(err, syscall.EPERM) {
		return os.Open(path)
	}
	return f, err
}
