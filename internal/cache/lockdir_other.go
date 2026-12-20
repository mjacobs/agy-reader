//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package cache

func (s sidecarTarget) lockDir() (func(), error) {
	return func() {}, nil
}
