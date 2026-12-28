//go:build !windows

package watcher

import (
	"errors"
	"syscall"
)

func refusedSocket(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
