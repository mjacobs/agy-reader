package discovery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// failProvidersRead replaces the providers-directory read. The listing for
// dir returns what os.ReadDir found, cut to the first keep entries, then EIO,
// the way os.ReadDir reports a directory whose read fails partway. Every
// other path reads normally.
func failProvidersRead(t *testing.T, dir string, keep int) {
	t.Helper()
	orig := readProvidersDir
	readProvidersDir = func(name string) ([]os.DirEntry, error) {
		entries, err := orig(name)
		if name != dir || err != nil {
			return entries, err
		}
		return entries[:min(keep, len(entries))], &fs.PathError{Op: "readdirent", Path: name, Err: syscall.EIO}
	}
	t.Cleanup(func() { readProvidersDir = orig })
}

// A providers-directory read that yields an instance and then fails must keep
// that instance's store when the store itself is still accessible.
func TestDefaultStoreRootsUnderKeepsStoresListedBeforeReadError(t *testing.T) {
	home := t.TempDir()
	providers := filepath.Join(home, acpProvidersSubpath)
	store := filepath.Join(providers, "abcd", "antigravity-acp")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	failProvidersRead(t, providers, 1)

	got := DefaultStoreRootsUnder(home)
	if want := []string{store}; !slices.Equal(got, want) {
		t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
	}
}

// A providers-directory read that fails before yielding anything still lists
// nothing, so a home with no other store falls back to the CLI default.
func TestDefaultStoreRootsUnderProvidersReadErrorBeforeAnyEntry(t *testing.T) {
	home := t.TempDir()
	providers := filepath.Join(home, acpProvidersSubpath)
	if err := os.MkdirAll(filepath.Join(providers, "abcd", "antigravity-acp"), 0o755); err != nil {
		t.Fatal(err)
	}
	failProvidersRead(t, providers, 0)

	got := DefaultStoreRootsUnder(home)
	if want := []string{filepath.Join(home, DefaultRootSubpath)}; !slices.Equal(got, want) {
		t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
	}
}

// Even when an ACP store directory is mode 000, a searchable parent still lets
// os.Stat succeed so DefaultStoreRootsUnder returns it alongside the CLI store;
// listing/watching then handle skipping it on default roots.
func TestDefaultStoreRootsUnderKeepsUnreadableListedStoreBeforeReadError(t *testing.T) {
	home := t.TempDir()
	cli := filepath.Join(home, DefaultRootSubpath)
	if err := os.MkdirAll(cli, 0o755); err != nil {
		t.Fatal(err)
	}
	providers := filepath.Join(home, acpProvidersSubpath)
	store := filepath.Join(providers, "abcd", "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(store, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(store, 0o755) })
	failProvidersRead(t, providers, 1)

	got := DefaultStoreRootsUnder(home)
	if want := []string{cli, store}; !slices.Equal(got, want) {
		t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
	}
}

// When the ACP instance directory (abcd) itself is mode 000, os.Stat on
// abcd/antigravity-acp returns EACCES. DefaultStoreRootsUnder must retain the
// candidate so default-root callers warn instead of silently dropping it,
// while still skipping missing stores and non-directory provider entries.
func TestDefaultStoreRootsUnderKeepsUnstatableACPInstanceDir(t *testing.T) {
	home := t.TempDir()
	cli := filepath.Join(home, DefaultRootSubpath)
	if err := os.MkdirAll(cli, 0o755); err != nil {
		t.Fatal(err)
	}
	providers := filepath.Join(home, acpProvidersSubpath)
	instanceDir := filepath.Join(providers, "abcd")
	store := filepath.Join(instanceDir, "antigravity-acp")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(providers, "missing-acp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(providers, ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(instanceDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(instanceDir, 0o755) })
	if _, err := os.Stat(store); err == nil {
		t.Skip("the current account can stat through a mode-000 directory")
	}

	got := DefaultStoreRootsUnder(home)
	if want := []string{cli, store}; !slices.Equal(got, want) {
		t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
	}
}

// agy-reader#tj5e: when neither ~/.gemini/antigravity-cli nor
// ~/.gemini/antigravity exists yet and the only T3 Code ACP candidate is
// unreadable (mode 000 on the instance dir or store dir), DefaultStoreRootsUnder
// must still include the CLI fallback root alongside the unreadable T3 store so
// --watch picks up the first CLI session and --list warns about the T3 store.
func TestDefaultStoreRootsUnderKeepsCLIFallbackWhenOnlyUnreadableT3StoresExist(t *testing.T) {
	for _, tc := range []struct {
		name      string
		chmodSelf bool
	}{
		{name: "unstatable instance dir", chmodSelf: false},
		{name: "unreadable store dir", chmodSelf: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cli := filepath.Join(home, DefaultRootSubpath)
			instanceDir := filepath.Join(home, acpProvidersSubpath, "abcd")
			store := filepath.Join(instanceDir, "antigravity-acp")
			if err := os.MkdirAll(store, 0o755); err != nil {
				t.Fatal(err)
			}
			target := instanceDir
			if tc.chmodSelf {
				target = store
			}
			if err := os.Chmod(target, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(target, 0o755) })
			if tc.chmodSelf {
				if f, err := os.Open(store); err == nil {
					_ = f.Close()
					t.Skip("the current account can open a mode-000 directory")
				}
			} else {
				if _, err := os.Stat(store); err == nil {
					t.Skip("the current account can stat through a mode-000 directory")
				}
			}

			got := DefaultStoreRootsUnder(home)
			if want := []string{cli, store}; !slices.Equal(got, want) {
				t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
			}
		})
	}
}

// A T3 Code store whose top level opens but whose conversations/ does not is
// not a readable store, so the default CLI root is still watched.
func TestDefaultStoreRootsUnderKeepsCLIFallbackWhenT3ConversationsUnreadable(t *testing.T) {
	home := t.TempDir()
	cli := filepath.Join(home, DefaultRootSubpath)
	store := filepath.Join(home, acpProvidersSubpath, "abcd", "antigravity-acp")
	conv := filepath.Join(store, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conv, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if f, err := os.Open(conv); err == nil {
		_ = f.Close()
		t.Skip("the current account can open a mode-000 directory")
	}

	got := DefaultStoreRootsUnder(home)
	if want := []string{cli, store}; !slices.Equal(got, want) {
		t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
	}
}

// A file where conversations/ belongs, or a store that can be read but not
// searched, cannot stand in for the default CLI root either.
func TestDefaultStoreRootsUnderKeepsCLIFallbackWhenT3StoreUnusable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, store string)
	}{
		{"conversations is a file", func(t *testing.T, store string) {
			if err := os.WriteFile(filepath.Join(store, "conversations"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"conversations readable but not searchable", func(t *testing.T, store string) {
			conv := filepath.Join(store, "conversations")
			if err := os.Mkdir(conv, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(conv, "example.pb"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(conv, 0o400); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
			if _, err := os.Lstat(filepath.Join(conv, "example.pb")); err == nil {
				t.Skip("the current account can search a mode-0400 directory")
			}
		}},
		{"empty conversations readable but not searchable", func(t *testing.T, store string) {
			conv := filepath.Join(store, "conversations")
			if err := os.Mkdir(conv, 0o400); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
			if _, err := os.Lstat(conv + string(filepath.Separator) + "."); err == nil {
				t.Skip("the current account can search a mode-0400 directory")
			}
		}},
		{"store readable but not searchable", func(t *testing.T, store string) {
			if err := os.Mkdir(filepath.Join(store, "conversations"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(store, 0o400); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(store, 0o755) })
			if _, err := os.ReadDir(filepath.Join(store, "conversations")); err == nil {
				t.Skip("the current account can search a mode-0400 directory")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cli := filepath.Join(home, DefaultRootSubpath)
			store := filepath.Join(home, acpProvidersSubpath, "abcd", "antigravity-acp")
			if err := os.MkdirAll(store, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, store)
			got := DefaultStoreRootsUnder(home)
			if want := []string{cli, store}; !slices.Equal(got, want) {
				t.Fatalf("DefaultStoreRootsUnder = %v, want %v", got, want)
			}
		})
	}
}

// A providers directory that cannot be listed hides every T3 Code store in
// it, so it is reported as a problem whether the read fails at once or
// partway, from the same read that lists the stores. A missing or readable
// providers directory is not a problem.
func TestDefaultStoreRootsAndProblemsUnderReportsUnlistableProviders(t *testing.T) {
	home := t.TempDir()
	if _, got := DefaultStoreRootsAndProblemsUnder(home); got != nil {
		t.Errorf("no providers directory: problems = %v", got)
	}
	providers := filepath.Join(home, acpProvidersSubpath)
	store := filepath.Join(providers, "abcd", "antigravity-acp")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, got := DefaultStoreRootsAndProblemsUnder(home); got != nil {
		t.Errorf("readable providers directory: problems = %v", got)
	}
	for _, keep := range []int{0, 1} {
		t.Run(fmt.Sprintf("fails after %d entries", keep), func(t *testing.T) {
			calls := 0
			failProvidersRead(t, providers, keep)
			inner := readProvidersDir
			readProvidersDir = func(name string) ([]os.DirEntry, error) {
				if name == providers {
					calls++
				}
				return inner(name)
			}
			roots, got := DefaultStoreRootsAndProblemsUnder(home)
			if len(got) != 1 || !strings.HasPrefix(got[0], providers+": ") {
				t.Errorf("problems = %v", got)
			}
			if hasStore := slices.Contains(roots, store); hasStore != (keep == 1) {
				t.Errorf("roots = %v, store listed = %v, want %v", roots, hasStore, keep == 1)
			}
			if calls != 1 {
				t.Errorf("providers directory read %d times, want once", calls)
			}
		})
	}
}

// agy-reader#wbhp (the rest of agy-reader#dvt9): a conversations folder that
// lists names but cannot be searched makes every entry unstatable. That is an
// unreadable store, not an empty one; an entry that merely vanished is skipped.
func TestListSessionsFailsWhenConversationEntriesUnstatable(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "example.pb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conv, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.Stat(filepath.Join(conv, "example.pb")); err == nil {
		t.Skip("the current account can search a mode-0400 directory")
	}
	for name, list := range map[string]func(string) ([]Session, error){
		"ListSessions":             ListSessions,
		"ListConversationSessions": ListConversationSessions,
		"ListConversationFiles":    ListConversationFiles,
	} {
		got, err := list(root)
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s = %v, %v; want a permission error", name, got, err)
		}
	}
}

// An entry that disappears between the directory read and the stat is not an
// error: a dangling symlink stands in for it.
func TestListSessionsSkipsEntryThatVanished(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "gone"), filepath.Join(conv, "gone.pb")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "kept.pb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ListConversationFiles(root)
	if err != nil {
		t.Fatalf("ListConversationFiles = %v", err)
	}
	if len(got) != 1 || got[0].CascadeID != "kept" {
		t.Fatalf("ListConversationFiles = %+v, want only kept", got)
	}
}

// seedMixedConversations writes good.pb plus one unreadable entry of the given
// kind: "loop" is a symlink to itself (ELOOP), "denied" a symlink into a
// mode-000 folder (EACCES). It skips when the account ignores permissions.
func seedMixedConversations(t *testing.T, root, kind string) {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "good.pb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	switch kind {
	case "loop":
		if err := os.Symlink(filepath.Join(conv, "loop.pb"), filepath.Join(conv, "loop.pb")); err != nil {
			t.Fatal(err)
		}
	case "denied":
		locked := filepath.Join(root, "locked")
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(locked, "t.pb"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := os.Stat(filepath.Join(locked, "t.pb")); err == nil {
			t.Skip("the current account can search a mode-000 directory")
		}
		if err := os.Symlink(filepath.Join(locked, "t.pb"), filepath.Join(conv, "link.pb")); err != nil {
			t.Fatal(err)
		}
	}
}

// One unreadable entry must not hide the readable ones: the listing returns
// good.pb together with an error naming the bad entry.
func TestListSessionsKeepsReadableEntriesBesideUnreadableOne(t *testing.T) {
	for _, kind := range []string{"loop", "denied"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			seedMixedConversations(t, root, kind)
			for name, list := range map[string]func(string) ([]Session, error){
				"ListConversationSessions": ListConversationSessions,
				"ListConversationFiles":    ListConversationFiles,
			} {
				got, err := list(root)
				if len(got) != 1 || got[0].CascadeID != "good" {
					t.Errorf("%s = %+v, want only good", name, got)
				}
				if err == nil || !IsPartialList(err) {
					t.Errorf("%s error = %v, want a partial-list error", name, err)
				}
			}
		})
	}
}
