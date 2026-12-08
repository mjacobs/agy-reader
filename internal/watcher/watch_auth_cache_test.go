package watcher

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

// rejectedWatcher returns a cached watcher whose token the daemon rejects with
// status. The verification cache has no boot identifier, as on macOS: the
// in-memory stale verdicts do not need one.
func rejectedWatcher(t *testing.T, root string, status int) (*Watcher, *authDaemon, *bytes.Buffer) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	d := newAuthDaemon(t, "fresh-token", status)
	logs := &bytes.Buffer{}
	w := authWatcher(t, root, authClient(t, d, false), logs)
	w.IdleTimeout = 0
	w.Verification = vcache.Open(root, "", "")
	return w, d, logs
}

// rejectedPoll runs one poll and checks how many rejected requests it sent and
// how many conversations it checked in full.
func rejectedPoll(t *testing.T, w *Watcher, d *authDaemon, logs *bytes.Buffer, label string, wantRejects int32, wantChecked, wantFailures int) {
	t.Helper()
	before := d.rejects.Load()
	logs.Reset()
	assertTick(t, w, logs, label, false, wantFailures)
	if !w.AuthBlocked {
		t.Fatalf("%s: watch is no longer authentication-blocked\n%s", label, logs.String())
	}
	if n := d.rejects.Load() - before; n != wantRejects {
		t.Fatalf("%s: %d rejected requests, want %d\n%s", label, n, wantRejects, logs.String())
	}
	if _, checked := w.Verification.Stats(); checked != wantChecked {
		t.Fatalf("%s: %d conversations checked, want %d\n%s", label, checked, wantChecked, logs.String())
	}
}

// agy-reader#mcfe: while the daemon rejects the credential, an unchanged stale
// conversation is checked once, on the poll that finds the rejection. Later
// polls still send it one request, which the daemon refuses, but do not read
// its database. A changed conversation is checked again, and an accepted
// credential syncs every conversation in one poll.
func TestWatchRejectedCredentialDoesNotRecheckUnchangedConversations(t *testing.T) {
	isolateTestHome(t)
	root := t.TempDir()
	ids := []string{"a", "b", "c", "d"}
	now := time.Now()
	for i, id := range ids {
		seedPB(t, root, "conversations", id, now.Add(-time.Hour-time.Duration(i)*time.Minute))
	}
	w, d, logs := rejectedWatcher(t, root, http.StatusUnauthorized)

	rejectedPoll(t, w, d, logs, "first rejected poll", 4, 4, 1)
	rejectedPoll(t, w, d, logs, "second rejected poll", 4, 0, 2)
	if !strings.Contains(logs.String(), "4 unchanged stale conversation(s) refused without re-reading") {
		t.Fatalf("second poll did not report the conversations it left unread:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "4 failed") {
		t.Fatalf("tick line does not count every conversation as failed:\n%s", logs.String())
	}
	rejectedPoll(t, w, d, logs, "third rejected poll", 4, 0, 3)

	changed := filepath.Join(root, "conversations", "c.pb")
	if err := os.Chtimes(changed, now, now); err != nil {
		t.Fatal(err)
	}
	rejectedPoll(t, w, d, logs, "rejected poll after a change", 4, 1, 4)
	rejectedPoll(t, w, d, logs, "rejected poll after the change was checked", 4, 0, 5)

	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fresh-token")
	logs.Reset()
	assertTick(t, w, logs, "recovery poll", false, 0)
	if w.AuthBlocked {
		t.Fatalf("an accepted credential left the watch blocked\n%s", logs.String())
	}
	for _, id := range ids {
		if _, err := os.Stat(filepath.Join(root, "conversations", id+".trajectory.json")); err != nil {
			t.Fatalf("recovery poll did not sync %s: %v\n%s", id, err, logs.String())
		}
	}
}

// Review rv-x7x9: when the daemon starts serving one conversation while still
// refusing another, the same poll syncs the served one and judges the other's
// refusal as specific to it, as without the cache.
func TestWatchRejectedCredentialStillTriesEveryConversation(t *testing.T) {
	isolateTestHome(t)
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "denied", now.Add(-time.Hour))
	seedPB(t, root, "conversations", "restored", now.Add(-2*time.Hour))
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fresh-token")
	d := newAuthDaemon(t, "fresh-token", http.StatusForbidden)
	d.forbid("denied", "restored")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	w.IdleTimeout = 0
	w.Verification = vcache.Open(root, "", "")

	assertTick(t, w, &logs, "both refused", false, 1)
	if !w.AuthBlocked {
		t.Fatalf("refusing every conversation did not block the watch\n%s", logs.String())
	}
	d.forbid("denied")
	logs.Reset()
	assertTick(t, w, &logs, "one restored", false, 0)
	if _, err := os.Stat(filepath.Join(root, "conversations", "restored.trajectory.json")); err != nil {
		t.Fatalf("restored conversation was not synced: %v\n%s", err, logs.String())
	}
	if w.AuthBlocked || !w.forbiddenOnly.has(filepath.Join(root, "conversations", "denied.pb"), refusalKey(w.Client)) {
		t.Fatalf("denied conversation was not judged forbidden-only: blocked=%v %v\n%s", w.AuthBlocked, w.forbiddenOnly, logs.String())
	}
}

// Without a verification cache nothing is known to be stale, so every
// conversation is checked and fetched each poll, as before agy-reader#mcfe.
func TestWatchRejectedCredentialWithoutCacheFetchesEveryConversation(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	for _, id := range []string{"a", "b"} {
		seedPB(t, root, "conversations", id, time.Now().Add(-time.Hour))
	}
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	w.IdleTimeout = 0
	for i := 1; i <= 2; i++ {
		before := d.rejects.Load()
		logs.Reset()
		assertTick(t, w, &logs, "rejected poll", false, i)
		if n := d.rejects.Load() - before; n != 2 {
			t.Fatalf("poll %d: %d rejected requests, want 2", i, n)
		}
		if strings.Contains(logs.String(), "without re-reading") {
			t.Fatalf("poll %d skipped a check without a cache:\n%s", i, logs.String())
		}
	}
}

// The same holds for SQLite conversation databases, the CLI's current store
// format, read through the cache's private snapshots.
func TestWatchRejectedCredentialDoesNotRecheckUnchangedDatabases(t *testing.T) {
	isolateTestHome(t)
	root := t.TempDir()
	for _, id := range []string{"a", "b", "c"} {
		db := testfixture.Source(t, filepath.Join(root, "conversations", id+".db"), completePayload("current"))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	w, d, logs := rejectedWatcher(t, root, http.StatusUnauthorized)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	rejectedPoll(t, w, d, logs, "first rejected poll", 3, 3, 1)
	rejectedPoll(t, w, d, logs, "second rejected poll", 3, 0, 2)
	rejectedPoll(t, w, d, logs, "third rejected poll", 3, 0, 3)
}
