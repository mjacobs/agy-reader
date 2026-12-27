package vcache

import (
	"golang.org/x/sys/windows"
	"os"
	"unsafe"
)

// Keep cross-process reuse off: we do not have a stable Windows boot ID.
func BootID() string { return "" }

// MCP uses this fingerprint before and after copying the SQLite file set.
// Use NTFS change time (not creation time), volume and file ID from one handle.
func pathStat(path string, info os.FileInfo) (File, bool) {
	if !info.Mode().IsRegular() {
		return File{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return File{}, false
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var id windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &id) != nil {
		return File{}, false
	}
	var basic struct {
		Creation, Access, Write, Change windows.Filetime
		Attributes, Padding             uint32
	}
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil || basic.Change == (windows.Filetime{}) {
		return File{}, false
	}
	now, err := f.Stat()
	if err != nil || !now.Mode().IsRegular() || !os.SameFile(now, info) || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		return File{}, false
	}
	return File{Exists: true, Device: uint64(id.VolumeSerialNumber), Inode: uint64(id.FileIndexHigh)<<32 | uint64(id.FileIndexLow), Size: now.Size(), Mtime: now.ModTime().UnixNano(), Ctime: basic.Change.Nanoseconds()}, true
}
