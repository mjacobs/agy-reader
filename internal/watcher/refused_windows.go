package watcher

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// connectex reports a Winsock code, not Go's synthetic ECONNREFUSED.
func refusedSocket(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, syscall.ECONNREFUSED)
}
