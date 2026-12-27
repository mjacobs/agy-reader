// Package testperm checks access independently of the production SDDL comparison.
package testperm

import (
	"golang.org/x/sys/windows"
	"os"
	"testing"
	"unsafe"
)

func CheckTree(t *testing.T, path string, info os.FileInfo) { t.Helper(); check(t, path, true, true) }
func Check(t *testing.T, path string, _ os.FileInfo, want bool) {
	t.Helper()
	check(t, path, want, false)
}
func check(t *testing.T, path string, want, tree bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	private := (tree || control&windows.SE_DACL_PROTECTED != 0) && acl != nil && acl.AceCount == 1
	if private {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			t.Fatal(err)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, 0, &ace); err != nil {
			t.Fatal(err)
		}
		private = ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (ace.Header.AceFlags == 0 || tree && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0) && ace.Mask == 0x1f01ff && user.User.Sid.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart)))
	}
	if private != want {
		t.Fatalf("private ACL = %v, want %v", private, want)
	}
}
