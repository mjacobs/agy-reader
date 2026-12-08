package discovery

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linkToDeniedArchive writes conversations/<name> as a symbolic link to a copy
// in a mode-000 archive folder: the link lists, but following it fails with
// EACCES. It skips when the account can search a mode-000 folder (root).
func linkToDeniedArchive(t *testing.T, root, name string) string {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	archive := filepath.Join(root, "archive-"+name)
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(archive, name)
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(archive, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(archive, 0o755) })
	if _, err := os.Stat(target); err == nil {
		t.Skip("the current account can search a mode-000 directory")
	}
	link := filepath.Join(conv, name)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func writeConversation(t *testing.T, root, name string) {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// agy-reader#nqvr: a fetch by ID of a readable conversation does not depend on
// an unrelated entry whose link target cannot be searched.
func TestFindByIDFindsReadableConversationBesideInaccessibleLink(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.pb")
	link := linkToDeniedArchive(t, root, "other.pb")

	s, ok, err := FindByID(root, "good")
	if err != nil || !ok || s.CascadeID != "good" {
		t.Fatalf("FindByID(good) = %+v, %v, %v; want good found without error (unrelated bad entry %s)", s, ok, err, link)
	}
	if _, ok, err := FindByID(root, "absent"); err != nil || ok {
		t.Fatalf("FindByID(absent) = %v, %v; want not found without error", ok, err)
	}
}

// agy-reader#nqvr: when the unreadable entry is the only source of the ID that
// was asked for, the lookup fails and names it instead of reporting the
// conversation absent (which would send the caller to a daemon with no disk
// copy to verify against).
func TestFindByIDNamesInaccessibleOnlySource(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.pb")
	link := linkToDeniedArchive(t, root, "bad.pb")

	_, ok, err := FindByID(root, "bad")
	if err == nil || ok {
		t.Fatalf("FindByID(bad) = %v, %v; want an error", ok, err)
	}
	if !strings.Contains(err.Error(), link) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("FindByID(bad) error = %v; want a permission error naming %s", err, link)
	}
	// The stem is compared as typed, with or without the suffix, the way
	// FindByID trims it.
	if _, _, err := FindByID(root, "bad.pb"); err == nil {
		t.Fatal("FindByID(bad.pb) found nothing wrong with the only source")
	}
}

// A conversation whose database is readable is found even though its older
// .pb copy cannot be read: the .db wins whatever the .pb is.
func TestFindByIDDatabaseBesideInaccessibleOldPB(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.db")
	link := linkToDeniedArchive(t, root, "good.pb")

	s, ok, err := FindByID(root, "good")
	if err != nil || !ok || filepath.Base(s.PBPath) != "good.db" {
		t.Fatalf("FindByID(good) = %+v, %v, %v; want the database beside the bad link %s", s, ok, err, link)
	}
	got, err := ListConversationSessions(root)
	if len(got) != 1 || filepath.Base(got[0].PBPath) != "good.db" {
		t.Fatalf("ListConversationSessions = %+v, %v; want only good.db", got, err)
	}
}

// The reverse is not harmless: the .db would have won, so a readable .pb of the
// same id is not known to be the conversation's source.
func TestFindByIDNamesInaccessibleDatabaseBesideReadablePB(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.pb")
	link := linkToDeniedArchive(t, root, "good.db")

	_, _, err := FindByID(root, "good")
	if err == nil || !strings.Contains(err.Error(), link) {
		t.Fatalf("FindByID(good) error = %v; want it to name the unreadable database %s", err, link)
	}
}
