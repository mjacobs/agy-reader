//go:build !windows

// Package privatefs creates private transcript files and scratch directories.
package privatefs

import "os"

func Create(root *os.Root, path string) (*os.File, error) {
	const flags = os.O_RDWR | os.O_CREATE | os.O_EXCL
	if root != nil {
		return root.OpenFile(path, flags, 0600)
	}
	return os.OpenFile(path, flags, 0600)
}
func Temp(dir, prefix, suffix string) (*os.File, error) { return os.CreateTemp(dir, prefix+"*"+suffix) }
func Mkdir(path string) error                           { return os.Mkdir(path, 0700) }
func MkdirTemp(dir, prefix string) (string, error)      { return os.MkdirTemp(dir, prefix) }
func Repair(root *os.Root, path string, info os.FileInfo) (bool, error) {
	if info.Mode().Perm() == 0600 {
		return false, nil
	}
	var err error
	if root == nil {
		err = os.Chmod(path, 0600)
	} else {
		err = root.Chmod(path, 0600)
	}
	return err == nil, err
}
