package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
)

// deniedLink writes conversations/<name> in root as a symbolic link to a copy
// in a mode-000 folder: the link lists, but following it fails with EACCES. It
// skips when the account can search a mode-000 folder (root).
func deniedLink(t *testing.T, root, name string) string {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	archive := filepath.Join(root, "archive-"+name)
	for _, dir := range []string{conv, archive} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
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

// loopLink writes conversations/<name> as a symbolic link to itself (ELOOP).
func loopLink(t *testing.T, root, name string) string {
	t.Helper()
	conv := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(conv, name)
	if err := os.Symlink(link, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func plainConversation(t *testing.T, root, name string) {
	t.Helper()
	writeFileT(t, filepath.Join(root, "conversations", name), []byte("x"))
}

func listRoots(t *testing.T, roots ...string) (stdout, stderr string, err error) {
	t.Helper()
	args := []string{"--list"}
	for _, r := range roots {
		args = append(args, "--root", r)
	}
	var out, msg bytes.Buffer
	err = Run(args, &out, &msg)
	return out.String(), msg.String(), err
}

// agy-reader#aj6w: with --root given twice, an entry that cannot be read in
// one root does not hide the other root's rows, in either order. The listing is
// still incomplete (the entry may be a conversation), so the command fails
// after printing them.
func TestRunListExplicitRootsKeepRowsBesideUnreadableEntryInEitherOrder(t *testing.T) {
	for _, kind := range []string{"loop", "denied"} {
		t.Run(kind, func(t *testing.T) {
			good, bad := t.TempDir(), t.TempDir()
			plainConversation(t, good, "good.pb")
			var link string
			if kind == "loop" {
				link = loopLink(t, bad, "loop.pb")
			} else {
				link = deniedLink(t, bad, "loop.pb")
			}
			for name, roots := range map[string][]string{"good first": {good, bad}, "bad first": {bad, good}} {
				t.Run(name, func(t *testing.T) {
					out, msg, err := listRoots(t, roots...)
					if !strings.Contains(out, "good") {
						t.Fatalf("good root's row missing from stdout:\n%s\nstderr:\n%s", out, msg)
					}
					if err == nil || !strings.Contains(err.Error(), link) {
						t.Fatalf("error = %v, want one naming %s", err, link)
					}
				})
			}
		})
	}
}

// The same holds for a root that cannot be listed at all: the roots after it
// are still read, and the command fails once they are printed.
func TestRunListExplicitRootsKeepRowsBesideUnreadableStoreInEitherOrder(t *testing.T) {
	good, bad := t.TempDir(), t.TempDir()
	plainConversation(t, good, "good.pb")
	conv := filepath.Join(bad, "conversations")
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
	for name, roots := range map[string][]string{"good first": {good, bad}, "bad first": {bad, good}} {
		t.Run(name, func(t *testing.T) {
			out, msg, err := listRoots(t, roots...)
			if !strings.Contains(out, "good") {
				t.Fatalf("good root's row missing from stdout:\n%s\nstderr:\n%s", out, msg)
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("error = %v, want permission denied", err)
			}
		})
	}
}

// With default roots an unreadable entry is a warning, and the other store's
// rows are listed whichever store it is in.
func TestRunListToPolicyDefaultRootsKeepRowsBesideUnreadableEntryInEitherOrder(t *testing.T) {
	good, bad := t.TempDir(), t.TempDir()
	plainConversation(t, good, "good.pb")
	link := loopLink(t, bad, "loop.pb")
	for name, roots := range map[string][]string{"good first": {good, bad}, "bad first": {bad, good}} {
		t.Run(name, func(t *testing.T) {
			var out, msg bytes.Buffer
			if err := RunListToPolicy(&out, &msg, roots, false, true); err != nil {
				t.Fatalf("RunListToPolicy = %v\nstderr:\n%s", err, msg.String())
			}
			if !strings.Contains(out.String(), "good") || !strings.Contains(msg.String(), link) {
				t.Fatalf("want good listed and %s named:\nstdout:\n%s\nstderr:\n%s", link, out.String(), msg.String())
			}
		})
	}
}

// agy-reader#nqvr: one entry whose link target cannot be searched does not
// discard the root's other sessions, and the entry is named on stderr.
func TestRunListKeepsSessionsBesideInaccessibleLink(t *testing.T) {
	root := t.TempDir()
	plainConversation(t, root, "good.pb")
	link := deniedLink(t, root, "old.pb")

	out, msg, err := listRoots(t, root)
	if !strings.Contains(out, "good") {
		t.Fatalf("readable session missing from stdout:\n%s\nstderr:\n%s", out, msg)
	}
	if err == nil || !strings.Contains(err.Error(), link) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("explicit --root error = %v, want a permission error naming %s (the entry may be a conversation)", err, link)
	}

	var defOut, defMsg bytes.Buffer
	if err := RunListToPolicy(&defOut, &defMsg, []string{root}, false, true); err != nil {
		t.Fatalf("default roots: %v", err)
	}
	if !strings.Contains(defOut.String(), "good") || !strings.Contains(defMsg.String(), link) {
		t.Fatalf("default roots: want good listed and %s named:\nstdout:\n%s\nstderr:\n%s", link, defOut.String(), defMsg.String())
	}
}

// agy-reader#nqvr: a database beside an unreadable old .pb of the same
// conversation still wins. The .pb cannot be the source of any conversation,
// so it is named on stderr but does not change the exit status.
func TestRunListDatabaseBesideInaccessibleOldPBSucceeds(t *testing.T) {
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	root := t.TempDir()
	plainConversation(t, root, id+".db")
	plainConversation(t, root, "other.pb")
	link := deniedLink(t, root, id+".pb")

	out, msg, err := listRoots(t, root)
	if err != nil {
		t.Fatalf("--root --list = %v, want success: the readable database wins\nstderr:\n%s", err, msg)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "other") {
		t.Fatalf("stdout missing rows:\n%s", out)
	}
	if strings.Count(out, id) != 1 {
		t.Fatalf("conversation listed more than once:\n%s", out)
	}
	if !strings.Contains(msg, link) {
		t.Fatalf("stderr does not name the unreadable entry %s:\n%s", link, msg)
	}
}

// agy-reader#nqvr: fetching a readable conversation reaches the daemon even
// though another entry in the store cannot be read, and so does a conversation
// whose database sits beside an unreadable old .pb.
func TestFetchByIDReachesDaemonBesideUnreadableEntries(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	const dbID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	root := t.TempDir()
	seedPB(t, root, "conversations", "good", time.Now())
	seedSQLite(t, root, dbID, "hi")
	deniedLink(t, root, "other.pb")
	deniedLink(t, root, dbID+".pb")
	loopLink(t, root, "loop.pb")
	fetched := map[string]bool{}
	srv := fakeDaemon(t, func(id string) { fetched[id] = true })
	defer srv.Close()
	advertiseCLIDaemon(t, root, srv.URL)

	for _, id := range []string{"good", dbID} {
		var warn bytes.Buffer
		traj, _, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &warn)
		if err != nil || traj == nil || traj.CascadeID != id {
			t.Fatalf("FetchByID(%s) = %+v, %v\nstderr:\n%s", id, traj, err, warn.String())
		}
		if !fetched[id] {
			t.Fatalf("the daemon was not asked for %s", id)
		}
	}
}

// agy-reader#nqvr: when the unreadable entry is the requested ID's only source,
// the fetch fails and names it. It does not hand the ID to a daemon with no
// disk copy to check the answer against.
func TestFetchByIDNamesInaccessibleOnlySource(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	seedPB(t, root, "conversations", "good", time.Now())
	link := deniedLink(t, root, "bad.pb")
	fetched := map[string]bool{}
	srv := fakeDaemon(t, func(id string) { fetched[id] = true })
	defer srv.Close()
	advertiseCLIDaemon(t, root, srv.URL)

	var warn bytes.Buffer
	traj, _, err := FetchByIDPolicy(t.Context(), []string{root}, "bad", false, &warn)
	if err == nil || traj != nil {
		t.Fatalf("FetchByID(bad) = %+v, %v; want an error", traj, err)
	}
	if !strings.Contains(err.Error(), link) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("FetchByID(bad) error = %v; want a permission error naming %s", err, link)
	}
	if fetched["bad"] {
		t.Fatal("the daemon was asked for a conversation whose source could not be read")
	}
}

// With default roots a store whose entry may be the requested ID is warned
// about and skipped, as an unreadable store is; another store that holds the
// ID readably serves it, and when none does the error names the entry.
func TestFetchByIDDefaultRootsSkipStoreWhoseUnreadableEntryMayBeTheID(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	first, second := t.TempDir(), t.TempDir()
	link := deniedLink(t, first, "shared.pb")
	seedPB(t, second, "conversations", "shared", time.Now())
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, second, srv.URL)

	var warn bytes.Buffer
	traj, _, err := FetchByIDPolicy(t.Context(), []string{first, second}, "shared", true, &warn)
	if err != nil || traj == nil || traj.CascadeID != "shared" {
		t.Fatalf("FetchByID = %+v, %v\nstderr:\n%s", traj, err, warn.String())
	}
	if !strings.Contains(warn.String(), link) {
		t.Fatalf("no warning naming %s:\n%s", link, warn.String())
	}

	warn.Reset()
	_, _, err = FetchByIDPolicy(t.Context(), []string{first}, "shared", true, &warn)
	if err == nil || !strings.Contains(err.Error(), link) {
		t.Fatalf("FetchByID with only the bad store = %v; want an error naming %s", err, link)
	}
}

// syncLiveSidecar writes the sidecar a daemon-backed sync would, so
// audit-qualify's live mode has an attestation to read.
func syncLiveSidecar(t *testing.T, root, id string) {
	t.Helper()
	sessions, err := discovery.ListConversationSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	client := daemon.NewClient(os.Getenv("ANTIGRAVITY_DAEMON_URL"))
	for _, s := range sessions {
		if s.CascadeID != id {
			continue
		}
		traj, err := session.Fetch(t.Context(), client, s)
		if err != nil {
			t.Fatal(err)
		}
		if err := cache.Write(s.SidecarPath, traj); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no session %s under %s", id, root)
}

func qualifyLive(root string, ids ...string) (string, error) {
	var out bytes.Buffer
	err := RunAuditQualifyTo(append([]string{"--root", root}, ids...), &out)
	return out.String(), err
}

func qualifyFromManifest(root, manifest string, ids ...string) (string, error) {
	var out bytes.Buffer
	err := RunAuditQualifyTo(append([]string{"--root", root, "--manifest", manifest}, ids...), &out)
	return out.String(), err
}

// agy-reader#91je: an unreadable entry that cannot be a source of the
// requested conversation does not stop it from qualifying, in live and in
// manifest mode.
func TestAuditQualifyIgnoresUnrelatedUnreadableEntry(t *testing.T) {
	for _, kind := range []string{"loop", "denied"} {
		t.Run(kind+"/live", func(t *testing.T) {
			root := qualifyStore(t)
			syncLiveSidecar(t, root, qualifyVerifiedID)
			if out, err := qualifyLive(root, qualifyVerifiedID); err != nil {
				t.Fatalf("baseline refused: %v\n%s", err, out)
			}
			if kind == "loop" {
				loopLink(t, root, "loop.pb")
			} else {
				deniedLink(t, root, "denied.pb")
			}
			out, err := qualifyLive(root, qualifyVerifiedID)
			if err != nil || !strings.Contains(out, qualifyVerifiedID+" VERIFIED (live sidecar attestation)") {
				t.Fatalf("an unrelated unreadable entry stopped qualification: %v\n%s", err, out)
			}
		})
		t.Run(kind+"/manifest", func(t *testing.T) {
			root := qualifyStore(t)
			dest, _ := runQualifySweep(t, root)
			manifest := filepath.Join(dest, "manifest.json")
			if kind == "loop" {
				loopLink(t, root, "loop.pb")
			} else {
				deniedLink(t, root, "denied.pb")
			}
			out, err := qualifyFromManifest(root, manifest, qualifyVerifiedID, qualifyLegacyID)
			if err != nil || !strings.Contains(out, qualifyVerifiedID+" VERIFIED (audit-sweep manifest)") {
				t.Fatalf("an unrelated unreadable entry stopped qualification: %v\n%s", err, out)
			}
		})
	}
}

// A database beside an unreadable old .pb of the same ID is the source whatever
// the .pb is, so the .pb does not stop the ID from qualifying.
func TestAuditQualifyDatabaseBesideUnreadableOldPB(t *testing.T) {
	root := qualifyStore(t)
	syncLiveSidecar(t, root, qualifyVerifiedID)
	deniedLink(t, root, qualifyVerifiedID+".pb")
	out, err := qualifyLive(root, qualifyVerifiedID)
	if err != nil || !strings.Contains(out, qualifyVerifiedID+" VERIFIED (live sidecar attestation)") {
		t.Fatalf("a shadowed unreadable .pb stopped qualification: %v\n%s", err, out)
	}
}

// Negative control for agy-reader#91je. The gate is relaxed only for entries
// that cannot be a source of a requested ID. An unreadable entry with the
// requested ID's stem still fails qualification, and the output names it:
// the conversation is not known to be what the sweep or sidecar attested.
func TestAuditQualifyStillFailsWhenUnreadableEntryMayBeRequestedSource(t *testing.T) {
	// The requested ID's legacy .pb is readable and attested, but its .db,
	// which would win, cannot be read: the .pb is not known to be the source.
	t.Run("unreadable database beside readable pb/live", func(t *testing.T) {
		root := qualifyStore(t)
		syncLiveSidecar(t, root, qualifyLegacyID)
		if out, err := qualifyLive(root, qualifyLegacyID); err != nil {
			t.Fatalf("baseline refused: %v\n%s", err, out)
		}
		link := deniedLink(t, root, qualifyLegacyID+".db")
		out, err := qualifyLive(root, qualifyLegacyID)
		if err == nil || !strings.Contains(out, qualifyLegacyID+" NOT VERIFIED") || !strings.Contains(out, link) {
			t.Fatalf("qualified past an unreadable same-stem entry: %v\n%s", err, out)
		}
	})
	t.Run("unreadable database beside readable pb/manifest", func(t *testing.T) {
		root := qualifyStore(t)
		dest, _ := runQualifySweep(t, root)
		manifest := filepath.Join(dest, "manifest.json")
		if out, err := qualifyFromManifest(root, manifest, qualifyLegacyID); err != nil {
			t.Fatalf("baseline refused: %v\n%s", err, out)
		}
		link := deniedLink(t, root, qualifyLegacyID+".db")
		out, err := qualifyFromManifest(root, manifest, qualifyLegacyID)
		if err == nil || !strings.Contains(out, qualifyLegacyID+" NOT VERIFIED") || !strings.Contains(out, link) {
			t.Fatalf("qualified past an unreadable same-stem entry: %v\n%s", err, out)
		}
	})
	// The requested ID's only entry cannot be read: the failure names the
	// entry rather than saying no such conversation exists.
	t.Run("only source unreadable/live", func(t *testing.T) {
		root := qualifyStore(t)
		const id = "88888888-8888-4888-8888-888888888888"
		link := loopLink(t, root, id+".pb")
		out, err := qualifyLive(root, id)
		if err == nil || !strings.Contains(out, id+" NOT VERIFIED") || !strings.Contains(out, link) {
			t.Fatalf("an unreadable only source was not reported: %v\n%s", err, out)
		}
	})
	t.Run("only source unreadable/manifest", func(t *testing.T) {
		root := qualifyStore(t)
		dest, _ := runQualifySweep(t, root)
		const id = "88888888-8888-4888-8888-888888888888"
		link := loopLink(t, root, id+".pb")
		out, err := qualifyFromManifest(root, filepath.Join(dest, "manifest.json"), id)
		if err == nil || !strings.Contains(out, id+" NOT VERIFIED") || !strings.Contains(out, link) {
			t.Fatalf("an unreadable only source was not reported: %v\n%s", err, out)
		}
	})
	// One requested ID is unaffected, one is not: only the second fails.
	t.Run("mixed request", func(t *testing.T) {
		root := qualifyStore(t)
		syncLiveSidecar(t, root, qualifyVerifiedID)
		link := loopLink(t, root, "88888888-8888-4888-8888-888888888888.pb")
		out, err := qualifyLive(root, qualifyVerifiedID, "88888888-8888-4888-8888-888888888888")
		if err == nil || !strings.Contains(out, qualifyVerifiedID+" VERIFIED") || !strings.Contains(out, link) ||
			!strings.Contains(err.Error(), "1 of 2 required conversation(s) not verified") {
			t.Fatalf("want the unaffected ID verified and the other refused: %v\n%s", err, out)
		}
	})
}

// The sweep covers every conversation in the root, so an unreadable entry that
// may be one still fails it. An old .pb that a readable .db of the same ID
// shadows is never read, and does not.
func TestAuditSweepFailsOnUnreadableEntryButNotOnShadowedOldPB(t *testing.T) {
	root := qualifyStore(t)
	deniedLink(t, root, qualifyVerifiedID+".pb")
	dest, _ := runQualifySweep(t, root)
	if m := readSweepManifest(t, dest); !m.Complete || m.Selected != 3 {
		t.Fatalf("sweep beside a shadowed old .pb: %+v", m)
	}

	link := loopLink(t, root, "loop.pb")
	var out bytes.Buffer
	err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", filepath.Join(t.TempDir(), "sweep")}, &out)
	if err == nil || !strings.Contains(err.Error(), link) {
		t.Fatalf("sweep beside an unreadable entry = %v, want an error naming %s", err, link)
	}
}

// countingDaemon answers like a daemon that still holds a conversation: it
// accepts LoadTrajectory with {} and returns a two-step transcript carrying the
// requested ID for every other call. requests counts every call it receives.
func countingDaemon(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			CascadeID string `json:"cascadeId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"trajectory":{"cascadeId":%q,"steps":[`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"first"}},`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}}`, req.CascadeID)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

// aqdwHome builds the home of agy-reader#aqdw: an empty IDE store beside a CLI
// store whose conversation has a readable legacy .pb and a .db that cannot be
// read ("loop" is a link to itself, "denied" a link into a mode-000 folder).
// The daemon is pinned to one that holds a different transcript for the ID.
func aqdwHome(t *testing.T, id, kind string) (home, cliRoot, link string, requests *atomic.Int64) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	cliRoot = filepath.Join(home, ".gemini", "antigravity-cli")
	seedPB(t, cliRoot, "conversations", id, time.Now())
	if kind == "loop" {
		link = loopLink(t, cliRoot, id+".db")
	} else {
		link = deniedLink(t, cliRoot, id+".db")
	}
	srv, requests := countingDaemon(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	return home, cliRoot, link, requests
}

// agy-reader#aqdw: a readable <id>.pb beside an <id>.db that cannot be read is
// not known to be the conversation's source (the .db would have won). Main
// refuses such a fetch before it calls the daemon. With default roots the
// store holding the entry is skipped, and the empty IDE store must not turn
// that into an unchecked answer from the pinned daemon: the fetch fails naming
// the entry and the daemon is never asked. Explicit roots fail the same way.
func TestRunFetchRefusesWhenTheUnreadableDatabaseMayBeTheSourceBesideReadablePB(t *testing.T) {
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for _, kind := range []string{"loop", "denied"} {
		for _, mode := range []string{"default roots", "explicit roots"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				home, cliRoot, link, requests := aqdwHome(t, id, kind)
				args := []string{"--format=json", id}
				if mode == "explicit roots" {
					args = []string{"--format=json", "--root", cliRoot, "--root", filepath.Join(home, ".gemini", "antigravity"), id}
				}
				var out, msg bytes.Buffer
				err := Run(args, &out, &msg)
				if err == nil || !strings.Contains(err.Error(), link) {
					t.Fatalf("Run(%v) = %v, want an error naming %s\nstdout:\n%s\nstderr:\n%s", args, err, link, out.String(), msg.String())
				}
				if out.Len() != 0 {
					t.Fatalf("a transcript was exported although its source could not be checked:\n%s", out.String())
				}
				if n := requests.Load(); n != 0 {
					t.Fatalf("the daemon received %d request(s) for a conversation whose source could not be read", n)
				}
			})
		}
	}
}

// The same holds one level down: with default roots, a store holding an
// unreadable entry that may be the ID and a store with nothing to check
// against fail the fetch, and a daemon that answers any ID is not asked.
func TestFetchByIDDefaultRootsFailsRatherThanProbeDaemonAfterUnreadableSource(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	first, second := t.TempDir(), t.TempDir()
	link := deniedLink(t, first, "gone.pb")
	srv, requests := countingDaemon(t)
	advertiseCLIDaemon(t, first, srv.URL)
	advertiseCLIDaemon(t, second, srv.URL)

	var warn bytes.Buffer
	traj, _, err := FetchByIDPolicy(t.Context(), []string{first, second}, "gone", true, &warn)
	if err == nil || traj != nil || !strings.Contains(err.Error(), link) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("FetchByID = %+v, %v; want a permission error naming %s\nstderr:\n%s", traj, err, link, warn.String())
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("the daemon received %d request(s)", n)
	}

	// A store that cannot be listed at all is not this case: it is skipped,
	// as before, and another store's daemon may still serve an ID found on
	// no disk.
	third := t.TempDir()
	conv := filepath.Join(third, "conversations")
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(conv, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(conv, 0o755) })
	if _, err := os.ReadDir(conv); err != nil {
		warn.Reset()
		traj, _, err := FetchByIDPolicy(t.Context(), []string{third, second}, "nowhere", true, &warn)
		if err != nil || traj == nil || traj.CascadeID != "nowhere" {
			t.Fatalf("FetchByID past an unlistable store = %+v, %v\nstderr:\n%s", traj, err, warn.String())
		}
	}
}

// Controls for agy-reader#aqdw: a readable <id>.db is the conversation's source
// whatever else in the store cannot be read, so the fetch is checked against it
// and succeeds under the same default roots and pinned daemon.
func TestRunFetchStillSucceedsWithReadableDatabaseBesideUnreadableEntries(t *testing.T) {
	const id = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	for _, kind := range []string{"unrelated loop", "unrelated denied", "shadowed old pb"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
			if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755); err != nil {
				t.Fatal(err)
			}
			cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
			seedSQLite(t, cliRoot, id, "hi")
			switch kind {
			case "unrelated loop":
				loopLink(t, cliRoot, "other.pb")
			case "unrelated denied":
				deniedLink(t, cliRoot, "other.pb")
			default:
				deniedLink(t, cliRoot, id+".pb")
			}
			var fetched atomic.Int64
			srv := fakeDaemon(t, func(got string) {
				if got == id {
					fetched.Add(1)
				}
			})
			defer srv.Close()
			t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)

			var out, msg bytes.Buffer
			if err := Run([]string{"--format=json", id}, &out, &msg); err != nil {
				t.Fatalf("Run(%s) = %v\nstderr:\n%s", id, err, msg.String())
			}
			if fetched.Load() == 0 || !strings.Contains(out.String(), id) {
				t.Fatalf("daemon fetches = %d, stdout:\n%s", fetched.Load(), out.String())
			}
		})
	}
}

func TestCaseVariantLinkBesideExactDatabase(t *testing.T) {
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	root := t.TempDir()
	qualifySource(t, root, id, false, time.Now())
	t.Setenv("ANTIGRAVITY_DAEMON_URL", qualifyDaemon(t, id).URL)
	syncLiveSidecar(t, root, id)
	dest, _ := runQualifySweep(t, root)
	loopLink(t, root, strings.ToUpper(id)+".pb")

	t.Run("fetch", func(t *testing.T) {
		var out, msg bytes.Buffer
		err := Run([]string{"--root", root, "--format=json", id}, &out, &msg)
		if err != nil || !strings.Contains(out.String(), "fixture "+id[:8]) {
			t.Fatalf("fetch returned %v, stdout %q, stderr %q", err, &out, &msg)
		}
	})
	t.Run("live", func(t *testing.T) {
		out, err := qualifyLive(root, id)
		if err != nil || !strings.Contains(out, id+" VERIFIED (") {
			t.Fatalf("live qualification returned %v, output %q", err, out)
		}
	})
	t.Run("manifest", func(t *testing.T) {
		out, err := qualifyFromManifest(root, filepath.Join(dest, "manifest.json"), id)
		if err != nil || !strings.Contains(out, id+" VERIFIED (") {
			t.Fatalf("manifest qualification returned %v, output %q", err, out)
		}
	})
}

func TestExplicitListKeepsReadableBucket(t *testing.T) {
	for _, unavailable := range []string{"implicit", "conversations"} {
		t.Run(unavailable, func(t *testing.T) {
			first, second := t.TempDir(), t.TempDir()
			for _, bucket := range []string{"conversations", "implicit"} {
				writeFileT(t, filepath.Join(first, bucket, "inside-"+bucket+".pb"), []byte("x"))
			}
			plainConversation(t, second, "other.pb")
			dir := filepath.Join(first, unavailable)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			if _, err := os.ReadDir(dir); err == nil {
				t.Skip("the current account can list a mode-000 directory")
			}
			var out, msg bytes.Buffer
			err := Run([]string{"--list", "--include-implicit", "--root", first, "--root", second}, &out, &msg)
			if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), dir) {
				t.Fatalf("list returned %v, want a permission error naming %s", err, dir)
			}
			if !strings.Contains(out.String(), "other") || !strings.Contains(out.String(), "inside-") ||
				strings.Contains(out.String(), "inside-"+unavailable) {
				t.Fatalf("want both readable rows, got %q", &out)
			}
		})
	}
}

func TestExplicitListReportsDatabaseOpenError(t *testing.T) {
	root := t.TempDir()
	const id = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	qualifySource(t, root, id, false, time.Now())
	plainConversation(t, root, "other.pb")
	path := filepath.Join(root, "conversations", id+".db")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		t.Skip("the current account can open a mode-000 file")
	}
	out, _, err := listRoots(t, root)
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), path) {
		t.Fatalf("list returned %v, want a permission error naming %s; stdout %q", err, path, out)
	}
	if !strings.Contains(out, "other") || strings.Contains(out, id) {
		t.Fatalf("want only the readable row, got %q", out)
	}
}
