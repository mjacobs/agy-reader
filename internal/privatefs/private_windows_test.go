package privatefs

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateCreation(t *testing.T) {
	base := t.TempDir()
	dir, err := MkdirTemp(base, "会话 # ")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "记录 %.json"
	f, err := Create(root, name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Create(root, name); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create: %v", err)
	}
	if changed, err := Repair(root, name, info); changed || err != nil {
		t.Fatalf("private no-op %v: %v", changed, err)
	}
	if err = os.Link(filepath.Join(dir, name), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err = Repair(root, name, info); err == nil {
		t.Fatal("accepted hard link")
	}
	for _, bad := range []string{"../escaped", "name:stream", "NUL", "name.", "bad "} {
		if _, err = Create(root, bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
func TestPrivateRepair(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := Repair(nil, path, info)
	if !changed || err != nil {
		sd, _ := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		want, _ := descriptor(false)
		t.Fatalf("repair %v %v: %s vs %s", changed, err, sd, want)
	}
}
