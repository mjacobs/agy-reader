// Package privatefs creates transcript files and scratch directories with
// access restricted at creation, before any sensitive content is written.
package privatefs

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A protected DACL avoids inheriting grants from a shared output folder.
func descriptor(dir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	flags := ""
	if dir {
		flags = "OICI"
	}
	return windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + user.User.Sid.String() + ")")
}

// Open only a single child relative to a held parent handle. This also keeps
// the os.Root confinement guarantee for a watcher publishing into a moved store.
func open(root *os.Root, path string, dir, existing bool) (*os.File, error) {
	parent, leaf := filepath.Split(path)
	if !filepath.IsLocal(leaf) || leaf == "." || strings.Contains(leaf, ":") || strings.TrimRight(leaf, ". ") != leaf {
		return nil, os.ErrInvalid
	}
	if parent == "" {
		parent = "."
	}
	var d *os.File
	var err error
	if root != nil {
		d, err = root.Open(parent)
	} else {
		d, err = os.Open(parent)
	}
	if err != nil {
		return nil, err
	}
	defer d.Close()
	name, err := windows.NewNTUnicodeString(leaf)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(d.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	access := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE)
	disposition := uint32(windows.FILE_CREATE)
	kind := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if dir {
		kind = windows.FILE_DIRECTORY_FILE
	}
	if existing {
		disposition = windows.FILE_OPEN
		access = windows.FILE_GENERIC_READ | windows.WRITE_DAC
	} else {
		oa.SecurityDescriptor, err = descriptor(dir)
		if err != nil {
			return nil, err
		}
	}
	var h windows.Handle
	var ios windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &ios, nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, disposition, kind|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			err = status.Errno()
		}
		return nil, &os.PathError{Op: "open private", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	if !existing {
		ok, err := private(h, oa.SecurityDescriptor)
		if err != nil || !ok {
			f.Close()
			return nil, errors.Join(errors.New("private Windows DACL not applied"), err)
		}
	}
	return f, nil
}

func private(h windows.Handle, want *windows.SECURITY_DESCRIPTOR) (bool, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	// SetSecurityInfo can retain SE_DACL_AUTO_INHERITED (AI), which
	// records history, not an inherited ACE. Keep P and every ACE exact.
	actual := sd.String()
	if actual == "" {
		return false, errors.New("cannot read Windows DACL")
	}
	return strings.Replace(actual, "D:PAI(", "D:P(", 1) == want.String(), nil
}

func Create(root *os.Root, path string) (*os.File, error) { return open(root, path, false, false) }

func Temp(dir, prefix, suffix string) (*os.File, error) {
	return Create(nil, filepath.Join(dir, fmt.Sprintf("%s%x%s", prefix, randBytes(), suffix)))
}
func randBytes() [12]byte { var buf [12]byte; rand.Read(buf[:]); return buf }

func Mkdir(path string) error {
	f, err := open(nil, path, true, false)
	if err != nil {
		return err
	}
	return f.Close()
}

func MkdirTemp(dir, prefix string) (string, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	path := filepath.Join(dir, fmt.Sprintf("%s%x", prefix, randBytes()))
	f, err := open(nil, path, true, false)
	if err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// Repair changes only the inspected file, never a symlink target or a second
// hard link. Use the same handle for inspection, update and readback.
func Repair(root *os.Root, path string, info os.FileInfo) (bool, error) {
	f, err := open(root, path, false, true)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var data windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &data); err != nil {
		return false, err
	}
	now, err := f.Stat()
	if err != nil {
		return false, err
	}
	if data.NumberOfLinks != 1 || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !os.SameFile(info, now) {
		return false, errors.New("unsafe sidecar for permission repair")
	}
	want, err := descriptor(false)
	if err != nil {
		return false, err
	}
	if ok, err := private(h, want); err != nil || ok {
		return false, err
	}
	acl, _, err := want.DACL()
	if err != nil {
		return false, err
	}
	if err = windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return false, err
	}
	if ok, err := private(h, want); err != nil || !ok {
		return false, errors.Join(errors.New("private Windows DACL not applied"), err)
	}
	return true, nil
}
