//go:build !linux

package vcache

import "os"

func openPrivateSource(path string) (*os.File, error) {
	return os.Open(path)
}
