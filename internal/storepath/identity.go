package storepath

import (
	"errors"
	"os"
	"runtime"
)

// Identity captures a source before a rename can put another file at path.
// Windows path-based Stat may defer reading the volume and file ID until
// SameFile is first called. File.Stat obtains them from the open handle.
func Identity(path string) (os.FileInfo, error) {
	if runtime.GOOS != "windows" {
		return os.Stat(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// Pin forces identity resolution now for Lstat and Root.Stat results where
// reopening by absolute path would lose no-follow or directory confinement.
func Pin(info os.FileInfo, err error) (os.FileInfo, error) {
	if err == nil && runtime.GOOS == "windows" && !os.SameFile(info, info) {
		return nil, errors.New("cannot capture Windows file identity")
	}
	return info, err
}
