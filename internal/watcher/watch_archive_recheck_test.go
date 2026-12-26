package watcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// onLogLook runs fn once, just after the check has looked for the archived log
// for the nth time and before it examines the archived database. It returns the
// number of looks so far.
func onLogLook(t *testing.T, n int, fn func()) *int {
	t.Helper()
	looks := new(int)
	archivedLogHook = func() {
		if *looks++; *looks == n {
			fn()
		}
	}
	t.Cleanup(func() { archivedLogHook = nil })
	return looks
}

// agy-reader#0aj2. A reply that is committed only to a new log beside the
// archived database leaves the database itself as it was. The check must notice
// it although it had just looked for that log and found none.
//
// The last look is not covered: a reply committed after it is missed, because
// SQLite writers are not locked out.
func TestReplyAfterLookForArchivedLogIsNotExported(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup string
		stop  func(t *testing.T, f *archiveFixture)
	}{
		{"cleanly closed without a log", "PRAGMA journal_mode=WAL", func(t *testing.T, f *archiveFixture) {
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		// The log with the newest content stays at the original path, so the
		// new writer starts another one beside the archived database.
		{"newest content only in the log", quietWAL + "; UPDATE steps SET idx=1; UPDATE steps SET idx=0", func(t *testing.T, f *archiveFixture) { f.abandon(t) }},
	} {
		for _, sidecar := range []string{"none", "unverified"} {
			for look := range 4 { // 0 for the control, which has no reply
				t.Run(fmt.Sprintf("%s/%s sidecar/look %d", tc.name, sidecar, look), func(t *testing.T) {
					f := newArchiveFixture(t)
					testfixture.Exec(t, f.db, tc.setup)
					tc.stop(t, f)
					f.age(t)
					var before []byte
					if sidecar == "unverified" {
						raw := completePayload("current")
						if created, err := cache.Capture(f.s.SidecarPath, &daemon.Trajectory{CascadeID: completeID, RawJSON: raw}, completeID, "test", f.s.ModTime); err != nil || !created {
							t.Fatalf("Capture = %v, %v", created, err)
						}
						var err error
						if before, err = os.ReadFile(f.s.SidecarPath); err != nil {
							t.Fatal(err)
						}
					}
					_, export := f.backedUp(t)
					f.move(t, "")
					looks := onLogLook(t, look, func() {
						addReply(t, reopen(t, f.archived))
						if got := fileSize(f.archived + "-wal"); got <= 0 {
							t.Errorf("the new log holds %d bytes, want the reply", got)
						}
					})
					if look == 0 {
						f.requireExported(t, export)
						if *looks != 4 {
							t.Fatalf("the check looked for the log %d times, want 4", *looks)
						}
						return
					}
					replaced, err := export()
					if *looks < look {
						t.Fatalf("the check looked for the log %d times, want at least %d", *looks, look)
					}
					if err == nil || replaced {
						t.Fatalf("exported without the reply (replaced=%v, err=%v)", replaced, err)
					}
					after, err := os.ReadFile(f.s.SidecarPath)
					if before == nil && !os.IsNotExist(err) || !bytes.Equal(before, after) {
						t.Fatalf("sidecar holds %q (err %v), want %q", after, err, before)
					}
					entries, err := os.ReadDir(filepath.Dir(f.s.PBPath))
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range entries {
						if strings.HasPrefix(entry.Name(), ".trajectory-") {
							t.Fatalf("refusal left %s behind", entry.Name())
						}
					}
				})
			}
		}
	}
}

// A verified export that is already there stays, whatever the check finds.
func TestReplyAfterLookForArchivedLogKeepsVerifiedSidecar(t *testing.T) {
	f := newArchiveFixture(t)
	testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL")
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.age(t)
	_, export := f.backedUp(t)
	snapshot, err := completeness.ReadSyncSnapshot(t.Context(), f.s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	raw := completePayload("current")
	attestation, result, _ := snapshot.Verify(raw, raw)
	if result.State != completeness.Verified {
		t.Fatalf("Verify = %+v", result)
	}
	if err := cache.WriteVerified(f.s.SidecarPath, &daemon.Trajectory{RawJSON: raw, Verification: attestation, SourcePath: f.s.PBPath}, time.Now()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.s.SidecarPath)
	info, statErr := os.Lstat(f.s.SidecarPath)
	if err != nil || statErr != nil {
		t.Fatal(err, statErr)
	}
	f.move(t, "")
	onLogLook(t, 2, func() { addReply(t, reopen(t, f.archived)) })
	if replaced, err := export(); err == nil || replaced {
		t.Fatalf("replaced a verified export (replaced=%v, err=%v)", replaced, err)
	}
	after, err := os.ReadFile(f.s.SidecarPath)
	now, statErr := os.Lstat(f.s.SidecarPath)
	if err != nil || statErr != nil || !bytes.Equal(before, after) || !os.SameFile(info, now) || !info.ModTime().Equal(now.ModTime()) {
		t.Fatalf("existing sidecar changed (%v, %v)", err, statErr)
	}
}

// The later looks must not turn an archive that is finished in two steps into a
// refusal: the log, which may be empty, only follows its database.
func TestLogMovedAfterArchiveWasReadIsExported(t *testing.T) {
	logs := []struct{ name, setup string }{
		{"log with content", quietWAL},
		{"empty log", quietWAL + "; PRAGMA wal_checkpoint(TRUNCATE)"}, // agy-reader#b5y2
	}
	for _, log := range logs {
		for _, reply := range []bool{false, true} {
			for look := 1; look <= 3; look++ {
				t.Run(fmt.Sprintf("%s/reply %v/look %d", log.name, reply, look), func(t *testing.T) {
					f := newArchiveFixture(t)
					testfixture.Exec(t, f.db, log.setup)
					f.age(t)
					_, export := f.backedUp(t)
					f.move(t, "")
					// The next look finds the log in its new place.
					onLogLook(t, look, func() {
						if reply {
							addReply(t, f.db)
						}
						f.move(t, "-wal", "-shm")
					})
					if reply {
						f.requireRefused(t, export)
					} else {
						f.requireExported(t, export)
					}
				})
			}
		}
	}
}

// Only the empty log that was seen may follow. Any other change around it can
// mean that something wrote to the conversation.
func TestEmptyLogThatDidNotJustMoveIsNotExported(t *testing.T) {
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		name string
		then func(t *testing.T, f *archiveFixture)
	}{
		{"another empty log", func(t *testing.T, f *archiveFixture) {
			info, err := os.Stat(f.s.PBPath + "-wal")
			check(t, err)
			check(t, os.WriteFile(f.archived+"-wal", nil, 0o600))
			check(t, os.Chtimes(f.archived+"-wal", info.ModTime(), info.ModTime()))
			check(t, os.Remove(f.s.PBPath+"-wal"))
		}},
		{"written and emptied again", func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			now := time.Now().Add(time.Second)
			check(t, os.Chtimes(f.archived+"-wal", now, now))
		}},
		{"removed", func(t *testing.T, f *archiveFixture) { check(t, os.Remove(f.s.PBPath+"-wal")) }},
		{"in both places", func(t *testing.T, f *archiveFixture) {
			check(t, os.Link(f.s.PBPath+"-wal", f.archived+"-wal"))
		}},
		{"reply checkpointed", func(t *testing.T, f *archiveFixture) {
			info, err := os.Stat(f.s.PBPath + "-wal")
			check(t, err)
			addReply(t, f.db)
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(TRUNCATE)")
			check(t, os.Chtimes(f.s.PBPath+"-wal", info.ModTime(), info.ModTime()))
			f.move(t, "-wal", "-shm")
		}},
	} {
		for look := 1; look <= 3; look++ {
			t.Run(fmt.Sprintf("%s/look %d", tc.name, look), func(t *testing.T) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, quietWAL+"; PRAGMA wal_checkpoint(TRUNCATE)")
				f.age(t)
				_, export := f.backedUp(t)
				f.move(t, "")
				onLogLook(t, look, func() { tc.then(t, f) })
				f.requireRefused(t, export)
			})
		}
	}
}
