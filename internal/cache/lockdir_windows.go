package cache

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"runtime"
)

// A kernel mutex serializes manual exports and watcher publication without
// leaving lock files in the store. Directory IDs also cover alias paths.
func (s sidecarTarget) lockDir() (func(), error) {
	name := filepath.Dir(s.path)
	var dir *os.File
	var err error
	if s.dir != nil {
		dir, err = s.dir.Open(name)
	} else {
		dir, err = os.Open(name)
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var id windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(windows.Handle(dir.Fd()), &id); err != nil {
		return nil, err
	}
	key, err := windows.UTF16PtrFromString(fmt.Sprintf(`Global\agy-reader-publish-%08x-%08x%08x`, id.VolumeSerialNumber, id.FileIndexHigh, id.FileIndexLow))
	if err != nil {
		return nil, err
	}
	mutex, err := windows.CreateMutex(nil, false, key)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	// Mutex ownership is attached to the acquiring thread, not the goroutine.
	runtime.LockOSThread()
	status, err := windows.WaitForSingleObject(mutex, 30000)
	if err != nil || (status != windows.WAIT_OBJECT_0 && status != windows.WAIT_ABANDONED) {
		runtime.UnlockOSThread()
		windows.CloseHandle(mutex)
		return nil, errors.Join(fmt.Errorf("publish lock wait status %d", status), err)
	}
	return func() { windows.ReleaseMutex(mutex); runtime.UnlockOSThread(); windows.CloseHandle(mutex) }, nil
}
