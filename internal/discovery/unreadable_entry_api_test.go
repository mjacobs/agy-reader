package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ListProblem keeps the part of a listing error that can change a result.
func TestListProblemIgnoresOnlyEntriesAReadableDatabaseShadows(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.db")
	shadowed := linkToDeniedArchive(t, root, "good.pb")
	loop := filepath.Join(root, "conversations", "loop.pb")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}

	sessions, err := ListConversationSessions(root)
	if len(sessions) != 1 || !IsPartialList(err) {
		t.Fatalf("ListConversationSessions = %+v, %v; want good.db and a partial-list error", sessions, err)
	}
	if !strings.Contains(err.Error(), shadowed) || !strings.Contains(err.Error(), loop) {
		t.Fatalf("listing error does not name both entries: %v", err)
	}
	problem := ListProblem(err)
	if problem == nil || strings.Contains(problem.Error(), shadowed) || !strings.Contains(problem.Error(), loop) {
		t.Fatalf("ListProblem = %v; want only the loop", problem)
	}
	if notes := AsPartialList(err).Shadowed(); len(notes) != 1 || notes[0].Path != shadowed {
		t.Fatalf("Shadowed = %+v; want the old .pb", notes)
	}
	if ListProblem(nil) != nil {
		t.Fatal("ListProblem(nil) != nil")
	}
	whole := errors.New("read dir: boom")
	if ListProblem(whole) != whole {
		t.Fatal("ListProblem changed an error that is not a partial listing")
	}

	only := t.TempDir()
	writeConversation(t, only, "good.db")
	linkToDeniedArchive(t, only, "good.pb")
	_, err = ListConversationSessions(only)
	if !IsPartialList(err) || ListProblem(err) != nil {
		t.Fatalf("a database beside an unreadable .pb: err = %v, ListProblem = %v; want a note and no problem", err, ListProblem(err))
	}
}

// Without an exact readable filename, a case variant can still be the source.
func TestMayBeSourceOf(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.db")
	linkToDeniedArchive(t, root, "good.pb")
	linkToDeniedArchive(t, root, "Bad.pb")
	_, err := ListConversationSessions(root)
	p := AsPartialList(err)
	if p == nil {
		t.Fatalf("err = %v, want a partial-list error", err)
	}
	if got := p.MayBeSourceOf("bad"); len(got) != 1 || got[0].ID != "Bad" {
		t.Fatalf("MayBeSourceOf(bad) = %+v; want the Bad.pb entry", got)
	}
	for _, id := range []string{"good", "other", ""} {
		if got := p.MayBeSourceOf(id); len(got) != 0 {
			t.Fatalf("MayBeSourceOf(%q) = %+v; want none", id, got)
		}
	}
}

func TestCaseVariantDatabaseBesideExactPB(t *testing.T) {
	root := t.TempDir()
	writeConversation(t, root, "good.pb")
	linkToDeniedArchive(t, root, "GOOD.db")
	_, err := ListConversationSessions(root)
	p := AsPartialList(err)
	if p == nil {
		t.Fatalf("want the unreadable database reported, got %v", err)
	}
	// On a case-insensitive filesystem the same database is reachable at
	// good.db and takes precedence over good.pb. Otherwise it is distinct.
	_, statErr := os.Lstat(filepath.Join(root, "conversations", "good.db"))
	if got := p.MayBeSourceOf("good"); (len(got) == 0) != errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("MayBeSourceOf(good) = %+v with good.db lookup %v", got, statErr)
	}
	if got := p.MayBeSourceOf("GOOD"); len(got) != 1 || got[0].ID != "GOOD" {
		t.Fatalf("MayBeSourceOf(GOOD) = %+v, want the unreadable database", got)
	}
}
