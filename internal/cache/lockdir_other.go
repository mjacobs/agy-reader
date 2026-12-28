//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package cache

func (s sidecarTarget) lockDir() (func(), error) {
	return func() {}, nil
}
