//go:build linux

package cache

import (
	"os"
	"syscall"
)

func fileIdentityFromInfo(info os.FileInfo) (FileIdentity, bool) {
	if info == nil || !info.Mode().IsRegular() {
		return FileIdentity{}, false
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileIdentity{}, false
	}
	return FileIdentity{
		Device: uint64(s.Dev),
		Inode:  s.Ino,
		Size:   info.Size(),
		Mtime:  info.ModTime().UnixNano(),
		Ctime:  int64(s.Ctim.Sec)*1e9 + int64(s.Ctim.Nsec),
	}, true
}

func dirIdentityFromInfo(info os.FileInfo) (uint64, uint64, bool) {
	if info == nil || !info.IsDir() {
		return 0, 0, false
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(s.Dev), s.Ino, true
}
