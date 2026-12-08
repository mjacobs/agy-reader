package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// Single-root --list output is a live contract with existing CLI users'
// scripts: no surface column, exact line shape unchanged.
func TestRunListSingleRootFormatUnchanged(t *testing.T) {
	root := t.TempDir()
	markCLIRoot(t, root)
	mtime := time.Date(2026, 7, 8, 12, 0, 0, 0, time.UTC)
	seedPB(t, root, "conversations", "aaa", mtime)

	var out, msg bytes.Buffer
	if err := RunListTo(&out, &msg, []string{root}, false); err != nil {
		t.Fatalf("RunListTo: %v", err)
	}
	// Stat round-trips the mtime through the filesystem in the local zone.
	want := "  aaa  " + mtime.Local().Format(time.RFC3339) + "  (conversations)\n"
	if out.String() != want {
		t.Fatalf("single-root line format changed:\ngot:  %q\nwant: %q", out.String(), want)
	}
}

// With more than one root, --list aggregates sessions across all roots,
// newest first, and gains a surface column so IDE and CLI sessions are
// distinguishable.
func TestRunListMultiRootAggregatesWithSurfaceColumn(t *testing.T) {
	cliRoot := t.TempDir()
	markCLIRoot(t, cliRoot)
	ideRoot := t.TempDir()
	markIDERoot(t, ideRoot)

	older := time.Date(2026, 7, 8, 10, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 7, 8, 11, 0, 0, 0, time.UTC)
	seedPB(t, cliRoot, "conversations", "cli-session", older)
	seedPB(t, ideRoot, "conversations", "ide-session", newer)

	var out, msg bytes.Buffer
	if err := RunListTo(&out, &msg, []string{cliRoot, ideRoot}, false); err != nil {
		t.Fatalf("RunListTo: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 aggregated lines, got %d:\n%s", len(lines), out.String())
	}
	// Newest first across roots: the IDE session (newer) leads.
	if !strings.Contains(lines[0], "ide-session") || !strings.HasSuffix(lines[0], "ide") {
		t.Errorf("first line should be the newer ide session with an ide surface column, got %q", lines[0])
	}
	if !strings.Contains(lines[1], "cli-session") || !strings.HasSuffix(lines[1], "cli") {
		t.Errorf("second line should be the cli session with a cli surface column, got %q", lines[1])
	}
}

// An empty multi-root listing must name every root it looked under, so the
// "nothing found" message stays actionable when two stores are in play.
func TestRunListMultiRootEmptyNamesAllRoots(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()

	var out, msg bytes.Buffer
	if err := RunListTo(&out, &msg, []string{rootA, rootB}, false); err != nil {
		t.Fatalf("RunListTo: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no session lines, got %q", out.String())
	}
	for _, root := range []string{rootA, rootB} {
		if !strings.Contains(msg.String(), root) {
			t.Errorf("empty-list message should name %s, got %q", root, msg.String())
		}
	}
}

func TestListSessionsForDisplayRequiresExplicitImplicitOptIn(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "conversation", now.Add(-time.Hour))
	seedPB(t, root, "implicit", "implicit", now)

	got, err := ListSessionsForDisplay(root, false)
	if err != nil {
		t.Fatalf("ListSessionsForDisplay default: %v", err)
	}
	if len(got) != 1 || got[0].CascadeID != "conversation" {
		t.Fatalf("default list should include only conversations, got %+v", got)
	}

	got, err = ListSessionsForDisplay(root, true)
	if err != nil {
		t.Fatalf("ListSessionsForDisplay include implicit: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("include implicit should include both buckets, got %+v", got)
	}
	if got[0].CascadeID != "implicit" || got[0].Bucket != "implicit" {
		t.Fatalf("expected newest implicit session first with opt-in, got %+v", got)
	}
}

// agy-reader#q2by: bare --list (default roots) warns and skips unreadable
// stores so healthy stores remain listed, while explicit --root and
// ANTIGRAVITY_CLI_ROOT keep failing.
func TestRunListDefaultRootsWarnsAndSkipsUnreadableStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")

	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	seedPB(t, cliRoot, "conversations", "cli-session", time.Now())

	t3Root := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(t3Root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(t3Root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(t3Root, 0o755) })
	if _, err := os.ReadDir(filepath.Join(t3Root, "conversations")); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}

	var out, msg bytes.Buffer
	if err := Run([]string{"--list"}, &out, &msg); err != nil {
		t.Fatalf("bare --list failed on unreadable default store: %v\nstderr:\n%s", err, msg.String())
	}
	if !strings.Contains(out.String(), "cli-session") {
		t.Fatalf("healthy CLI session missing from stdout:\n%s", out.String())
	}
	if !strings.Contains(msg.String(), "warning:") || !strings.Contains(msg.String(), t3Root) {
		t.Fatalf("expected warning naming unreadable store %s, got:\n%s", t3Root, msg.String())
	}

	for _, pin := range []string{"--root", "ANTIGRAVITY_CLI_ROOT"} {
		t.Run(pin, func(t *testing.T) {
			var pinOut, pinMsg bytes.Buffer
			args := []string{"--list"}
			if pin == "--root" {
				args = append(args, "--root", cliRoot, "--root", t3Root)
			} else {
				t.Setenv(pin, t3Root)
			}
			err := Run(args, &pinOut, &pinMsg)
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("explicit %s --list error = %v, want permission denied", pin, err)
			}
		})
	}
}

func TestRunListToPolicyUnreadableStore(t *testing.T) {
	healthy := t.TempDir()
	seedPB(t, healthy, "conversations", "healthy-session", time.Now())

	unreadable := t.TempDir()
	convDir := filepath.Join(unreadable, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(convDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(convDir, 0o755) })
	if _, err := os.ReadDir(convDir); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}

	var out, msg bytes.Buffer
	if err := RunListToPolicy(&out, &msg, []string{healthy, unreadable}, false, true); err != nil {
		t.Fatalf("RunListToPolicy(skipUnreadable=true): %v", err)
	}
	if !strings.Contains(out.String(), "healthy-session") {
		t.Fatalf("missing healthy session:\n%s", out.String())
	}
	if !strings.Contains(msg.String(), unreadable) {
		t.Fatalf("missing warning for unreadable store %s:\n%s", unreadable, msg.String())
	}

	var strictOut, strictMsg bytes.Buffer
	if err := RunListTo(&strictOut, &strictMsg, []string{healthy, unreadable}, false); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("RunListTo error = %v, want permission denied", err)
	}

	// When every store is skipped, nothing was listed: fail instead of
	// reporting an empty store.
	var allOut, allMsg bytes.Buffer
	if err := RunListToPolicy(&allOut, &allMsg, []string{unreadable}, false, true); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("RunListToPolicy with only unreadable stores = %v, want permission denied", err)
	}
	if !strings.Contains(allMsg.String(), unreadable) {
		t.Fatalf("missing warning for unreadable store %s:\n%s", unreadable, allMsg.String())
	}
}

// rv-kkpy.4: when an ACP instance directory (abcd) itself is mode 000,
// DefaultRoots must still report its antigravity-acp path so bare --list
// warns to stderr about the unreadable store instead of silently dropping it.
func TestRunListDefaultRootsWarnsWhenACPInstanceDirUnreadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")

	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	seedPB(t, cliRoot, "conversations", "cli-session", time.Now())

	instanceDir := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd")
	t3Root := filepath.Join(instanceDir, "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(t3Root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(instanceDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(instanceDir, 0o755) })
	if _, err := os.Stat(t3Root); err == nil {
		t.Skip("the current account can stat through a mode-000 directory")
	}

	var out, msg bytes.Buffer
	if err := Run([]string{"--list"}, &out, &msg); err != nil {
		t.Fatalf("bare --list failed on unreadable ACP instance dir: %v\nstderr:\n%s", err, msg.String())
	}
	if !strings.Contains(out.String(), "cli-session") {
		t.Fatalf("healthy CLI session missing from stdout:\n%s", out.String())
	}
	if !strings.Contains(msg.String(), "warning:") || !strings.Contains(msg.String(), t3Root) {
		t.Fatalf("expected warning naming unreadable store %s, got:\n%s", t3Root, msg.String())
	}
}

// agy-reader#tj5e: when no CLI/IDE store exists yet and only an unreadable T3
// Code instance exists, bare --list still warns about the unreadable T3 store.
func TestRunListDefaultRootsWarnsOnUnreadableT3WhenCLINotCreatedYet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")

	instanceDir := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd")
	t3Root := filepath.Join(instanceDir, "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(t3Root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(instanceDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(instanceDir, 0o755) })
	if _, err := os.Stat(t3Root); err == nil {
		t.Skip("the current account can stat through a mode-000 directory")
	}

	// The CLI root does not exist yet, so no store was read: the listing
	// fails instead of reporting an empty store, after warning about the
	// unreadable one.
	var out, msg bytes.Buffer
	if err := Run([]string{"--list"}, &out, &msg); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("bare --list = %v, want permission denied\nstderr:\n%s", err, msg.String())
	}
	if !strings.Contains(msg.String(), "warning:") || !strings.Contains(msg.String(), t3Root) {
		t.Fatalf("expected warning naming unreadable store %s, got:\n%s", t3Root, msg.String())
	}
}

// A T3 Code-only install whose conversations/ cannot be read lists nothing:
// the absent CLI root kept for watch mode does not count as a readable store.
func TestRunListDefaultRootsFailsWhenOnlyT3ConversationsUnreadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	conv := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp", "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conv, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.ReadDir(conv); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}

	var out, msg bytes.Buffer
	if err := Run([]string{"--list"}, &out, &msg); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("bare --list = %v, want permission denied\nstderr:\n%s", err, msg.String())
	}
}

// A store that listed sessions was read, even if it is gone by the time the
// listing finishes.
func TestRunListToPolicyCountsStoreThatMovedAfterListing(t *testing.T) {
	healthy := t.TempDir()
	seedPB(t, healthy, "conversations", "moved-session", time.Now())
	moved := healthy + ".moved"
	orig := listSessionsForDisplayHook
	t.Cleanup(func() { listSessionsForDisplayHook = orig })
	listSessionsForDisplayHook = func(root string, includeImplicit bool) ([]discovery.Session, error) {
		found, err := orig(root, includeImplicit)
		if err == nil && root == healthy {
			if renameErr := os.Rename(healthy, moved); renameErr != nil {
				t.Fatal(renameErr)
			}
			t.Cleanup(func() { _ = os.Rename(moved, healthy) })
		}
		return found, err
	}
	unreadable := filepath.Join(t.TempDir(), "absent-then-error")
	listSessionsForDisplayHook = wrapUnreadable(listSessionsForDisplayHook, unreadable)

	var out, msg bytes.Buffer
	if err := RunListToPolicy(&out, &msg, []string{healthy, unreadable}, false, true); err != nil {
		t.Fatalf("RunListToPolicy = %v, want the listed session\nstderr:\n%s", err, msg.String())
	}
	if !strings.Contains(out.String(), "moved-session") {
		t.Fatalf("missing listed session:\n%s", out.String())
	}
}

func wrapUnreadable(next func(string, bool) ([]discovery.Session, error), unreadable string) func(string, bool) ([]discovery.Session, error) {
	return func(root string, includeImplicit bool) ([]discovery.Session, error) {
		if root == unreadable {
			return nil, fmt.Errorf("stat root: %w", os.ErrPermission)
		}
		return next(root, includeImplicit)
	}
}

// agy-reader#wbhp: a T3 Code-only home whose conversations/ folder lists names
// but cannot be searched is an unreadable store, not a healthy empty one. With
// a healthy CLI store beside it, bare --list warns and still lists that store.
func TestRunListDefaultRootsFailsWhenT3ConversationEntriesUnstatable(t *testing.T) {
	for _, withCLI := range []bool{false, true} {
		name := "t3 only"
		if withCLI {
			name = "with healthy cli store"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
			if withCLI {
				seedPB(t, filepath.Join(home, ".gemini", "antigravity-cli"), "conversations", "cli-session", time.Now())
			}
			conv := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp", "conversations")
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

			var out, msg bytes.Buffer
			err := Run([]string{"--list"}, &out, &msg)
			if !withCLI {
				if !errors.Is(err, os.ErrPermission) {
					t.Fatalf("bare --list = %v, want permission denied\nstderr:\n%s", err, msg.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("bare --list = %v, want success\nstderr:\n%s", err, msg.String())
			}
			if !strings.Contains(out.String(), "cli-session") {
				t.Fatalf("healthy CLI session missing:\n%s", out.String())
			}
			if !strings.Contains(msg.String(), "warning:") || !strings.Contains(msg.String(), "antigravity-acp") {
				t.Fatalf("expected warning naming the T3 store, got:\n%s", msg.String())
			}
		})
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

// An unreadable entry is reported but the readable sessions are still listed;
// default roots warn and succeed, an explicit root lists then fails.
func TestRunListToPolicyListsReadableEntriesBesideUnreadableOne(t *testing.T) {
	for _, kind := range []string{"loop", "denied"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			seedMixedConversations(t, root, kind)
			var out, msg bytes.Buffer
			if err := RunListToPolicy(&out, &msg, []string{root}, false, true); err != nil {
				t.Fatalf("default-root list = %v\n%s", err, msg.String())
			}
			if !strings.Contains(out.String(), "good") || !strings.Contains(msg.String(), "warning:") {
				t.Fatalf("want good listed and a warning:\nout=%s\nmsg=%s", out.String(), msg.String())
			}
			out.Reset()
			msg.Reset()
			if err := RunListToPolicy(&out, &msg, []string{root}, false, false); err == nil {
				t.Fatal("explicit root list = nil, want an error for the unreadable entry")
			}
			if !strings.Contains(out.String(), "good") {
				t.Fatalf("explicit root did not list the readable session:\n%s", out.String())
			}
		})
	}
}
