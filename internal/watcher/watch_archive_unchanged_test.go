package watcher

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const quietWAL = "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA application_id=1"

// spill writes changes to the log before the open transaction ends, because they
// do not fit in the page cache.
const spill = `PRAGMA cache_size=5; BEGIN;
	WITH RECURSIVE n(i) AS (SELECT 1000 UNION ALL SELECT i+1 FROM n WHERE i<1199)
	INSERT INTO battle_mode_infos(idx, data) SELECT i, zeroblob(1024) FROM n`

// walFrames returns, for each frame of the log after offset, whether it belongs
// to the log's current generation and whether it is the last of a commit.
func walFrames(t *testing.T, path string, offset int64) (current, commit []bool) {
	t.Helper()
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	size := 24 + int64(binary.BigEndian.Uint32(log[8:]))
	for ; offset+size <= int64(len(log)); offset += size {
		current = append(current, bytes.Equal(log[offset+8:offset+16], log[16:24]))
		commit = append(commit, binary.BigEndian.Uint32(log[offset+4:]) != 0)
	}
	return current, commit
}

// denyScratch keeps the check from making another copy of the archived files.
func denyScratch(t *testing.T, prepared *preparedCopy) {
	t.Helper()
	if err := os.Chmod(prepared.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(prepared.dir, 0o700) })
	if dir, err := os.MkdirTemp(prepared.dir, "probe-"); err == nil {
		_ = os.Remove(dir)
		t.Skip("this user can write to a read-only directory")
	}
}

// agy-reader#0s61j. The backup already holds what unchanged files hold, so the
// check needs no room for another copy of them.
func TestUnchangedArchiveNeedsNoSecondCopy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup string
		close bool
		moved []string
	}{
		{"log moved", quietWAL, false, []string{"", "-wal", "-shm"}},
		{"log left behind", quietWAL, false, []string{""}},
		{"empty log", quietWAL + "; PRAGMA wal_checkpoint(TRUNCATE)", false, []string{"", "-wal", "-shm"}},
		{"closed without a log", quietWAL, true, []string{""}},
		{"rollback journal", "PRAGMA journal_mode=DELETE", false, []string{""}},
		// agy-reader#r8zs. The log ends in frames that no commit made valid.
		{"rolled-back write in the log", quietWAL + "; " + spill + "; ROLLBACK", false, []string{"", "-wal", "-shm"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			testfixture.Exec(t, f.db, tc.setup)
			if tc.close {
				if err := f.db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			f.age(t)
			prepared, export := f.backedUp(t)
			denyScratch(t, prepared)
			f.move(t, tc.moved...)
			f.requireExported(t, export)
		})
	}
}

// The control for the test above: a write outside the transcript changes the
// files, so the check must read them again and has no room to.
func TestChangedArchiveIsReadAgain(t *testing.T) {
	for _, roomy := range []bool{true, false} {
		f := newArchiveFixture(t)
		testfixture.Exec(t, f.db, quietWAL)
		f.age(t)
		prepared, export := f.backedUp(t)
		if !roomy {
			denyScratch(t, prepared)
		}
		testfixture.Exec(t, f.db, "PRAGMA application_id=2")
		f.move(t, "", "-wal", "-shm")
		if roomy {
			f.requireExported(t, export)
		} else {
			f.requireRefused(t, export)
		}
	}
}

// Size and time do not show that a file is unchanged: here the log holds a
// different reply in the same number of bytes, with its old time restored.
func TestArchivedWALRewrittenInPlaceIsNotExported(t *testing.T) {
	f := newArchiveFixture(t)
	testfixture.Exec(t, f.db, quietWAL+"; PRAGMA wal_checkpoint(TRUNCATE)")
	main, err := os.ReadFile(f.s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	logOf := func(text string) []byte {
		path := filepath.Join(t.TempDir(), "other.db")
		if err := os.WriteFile(path, main, 0o600); err != nil {
			t.Fatal(err)
		}
		db := reopen(t, path)
		replaceStep(t, db, completePayload("another"))
		replaceStep(t, db, completePayload(text))
		wal, err := os.ReadFile(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		return wal
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	same, changed := logOf("current"), logOf("updated")
	if len(same) != len(changed) || bytes.Equal(same, changed) {
		t.Fatalf("logs of %d and %d bytes, want different ones of one size", len(same), len(changed))
	}
	if err := os.WriteFile(f.s.PBPath, main, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rewrite := range []bool{false, true} {
		if err := os.WriteFile(f.s.PBPath+"-wal", same, 0o600); err != nil {
			t.Fatal(err)
		}
		f.age(t)
		before, err := os.Stat(f.s.PBPath + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		_, export := f.backedUp(t)
		if rewrite {
			if err := os.WriteFile(f.s.PBPath+"-wal", changed, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(f.s.PBPath+"-wal", before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
		f.move(t, "", "-wal")
		if rewrite {
			f.requireRefused(t, export)
			return
		}
		f.requireExported(t, export)
		for _, suffix := range []string{"", "-wal"} {
			if err := os.Rename(f.archived+suffix, f.s.PBPath+suffix); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(f.s.SidecarPath); err != nil {
			t.Fatal(err)
		}
	}
}

// A writer that stops after writing a reply to the log, but before publishing
// it in the shared-memory index, leaves a committed reply that the backup does
// not see. The log never changes afterwards.
func TestReplyMissingFromWALIndexIsNotExported(t *testing.T) {
	for _, reply := range []bool{true, false} {
		f := newArchiveFixture(t)
		testfixture.Exec(t, f.db, quietWAL)
		shm, err := os.OpenFile(f.s.PBPath+"-shm", os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { shm.Close() })
		var index [96]byte
		if _, err := shm.ReadAt(index[:], 0); err != nil {
			t.Fatal(err)
		}
		if reply {
			addReply(t, f.db)
			if _, err := shm.WriteAt(index[:], 0); err != nil {
				t.Fatal(err)
			}
		}
		f.age(t)
		prepared, export := f.backedUp(t)
		copied, err := sql.Open("sqlite", prepared.copySession.PBPath)
		if err != nil {
			t.Fatal(err)
		}
		var steps int
		err = copied.QueryRow("SELECT count(*) FROM steps").Scan(&steps)
		copied.Close()
		if err != nil || steps != 1 {
			t.Fatalf("backup holds %d steps (err %v), want 1", steps, err)
		}
		f.move(t, "", "-wal", "-shm")
		if reply {
			f.requireRefused(t, export)
		} else {
			denyScratch(t, prepared)
			f.requireExported(t, export)
		}
	}
}

// The same when the unpublished commit does not start at its last frame, so that
// the frame after the published ones looks like one of a rolled-back write.
func TestLongReplyMissingFromWALIndexIsNotExported(t *testing.T) {
	for _, end := range []string{"COMMIT", "ROLLBACK"} {
		t.Run(end, func(t *testing.T) {
			f := newArchiveFixture(t)
			testfixture.Exec(t, f.db, quietWAL)
			published := fileSize(f.s.PBPath + "-wal")
			shm, err := os.OpenFile(f.s.PBPath+"-shm", os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { shm.Close() })
			var index [96]byte
			if _, err := shm.ReadAt(index[:], 0); err != nil {
				t.Fatal(err)
			}
			testfixture.Exec(t, f.db, spill)
			addReply(t, f.db)
			testfixture.Exec(t, f.db, "DELETE FROM battle_mode_infos WHERE idx>=1000; "+end)
			if _, err := shm.WriteAt(index[:], 0); err != nil {
				t.Fatal(err)
			}
			current, commit := walFrames(t, f.s.PBPath+"-wal", published)
			if len(current) < 2 || !current[0] || commit[0] || commit[len(commit)-1] != (end == "COMMIT") {
				t.Fatalf("frames after the published ones: current %v, commit %v", current, commit)
			}
			f.age(t)
			prepared, export := f.backedUp(t)
			f.move(t, "", "-wal", "-shm")
			if end == "COMMIT" {
				if prepared.evidence != nil {
					t.Error("the backup counts as complete without the reply")
				}
				f.requireRefused(t, export)
			} else {
				denyScratch(t, prepared)
				f.requireExported(t, export)
			}
		})
	}
}

// The same for the main file, whose first page also stays as it was.
func TestArchivedDatabaseRewrittenInPlaceIsNotExported(t *testing.T) {
	for _, text := range []string{"current", "updated"} {
		f := newArchiveFixture(t)
		testfixture.Exec(t, f.db, "PRAGMA journal_mode=DELETE")
		if err := f.db.Close(); err != nil {
			t.Fatal(err)
		}
		f.age(t)
		_, export := f.backedUp(t)
		main, err := os.ReadFile(f.s.PBPath)
		if err != nil || !bytes.Contains(main[4096:], []byte("current")) {
			t.Fatalf("the reply is not in a later page (err %v)", err)
		}
		if err := os.WriteFile(f.s.PBPath, bytes.ReplaceAll(main, []byte("current"), []byte(text)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f.s.PBPath, f.s.ModTime, f.s.ModTime); err != nil {
			t.Fatal(err)
		}
		f.move(t, "")
		if text == "current" {
			f.requireExported(t, export)
		} else {
			f.requireRefused(t, export)
		}
	}
}
