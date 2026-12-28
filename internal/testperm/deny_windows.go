package testperm

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func denyRead(t *testing.T, path string, info os.FileInfo) {
	t.Helper()
	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := original.DACL()
	if err != nil || before == nil {
		t.Fatalf("read fixture ACL: %v", err)
	}
	control, _, err := original.Control()
	if err != nil {
		t.Fatal(err)
	}

	// Chmod sets the read-only attribute, which still allows reads.
	// Keep cleanup and permission repair available to the test user.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	const full = 0x1f01ff
	rights := full &^ windows.FILE_READ_DATA // also FILE_LIST_DIRECTORY
	if info.IsDir() {
		// Following a link into an inaccessible folder must fail at Stat.
		rights &^= windows.FILE_READ_ATTRIBUTES
	}
	restricted, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;0x%x;;;%s)", rights, user.User.Sid))
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := restricted.DACL()
	if err != nil || acl == nil {
		t.Fatalf("create fixture ACL: %v", err)
	}
	set := func(acl *windows.ACL, flags windows.SECURITY_INFORMATION) error {
		return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|flags, nil, nil, acl, nil)
	}
	if err := set(acl, windows.PROTECTED_DACL_SECURITY_INFORMATION); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		flag := windows.SECURITY_INFORMATION(windows.PROTECTED_DACL_SECURITY_INFORMATION)
		if control&windows.SE_DACL_PROTECTED == 0 {
			flag = windows.UNPROTECTED_DACL_SECURITY_INFORMATION
		}
		if err := set(before, flag); err != nil {
			t.Error(err)
		}
	})
}
