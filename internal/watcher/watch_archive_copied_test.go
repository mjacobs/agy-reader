package watcher

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

var copiedArchiveModes = []struct {
	name, setup string
	close       bool // before the backup
}{
	{"rollback journal", "PRAGMA journal_mode=DELETE", true},
	{"closed WAL", "PRAGMA journal_mode=WAL", true},
	{"open WAL with content", quietWAL, false},
	{"open empty WAL", quietWAL + "; PRAGMA wal_checkpoint(TRUNCATE)", false},
	{"rolled-back write in the log", quietWAL + "; " + spill + "; ROLLBACK", false},
}

// copyAway archives files as a move to another filesystem does: each becomes a
// new file with the same bytes and time, and the original is deleted.
func (f *archiveFixture) copyAway(t *testing.T, suffixes ...string) {
	t.Helper()
	for _, suffix := range suffixes {
		copyWithTime(t, f.s.PBPath+suffix, f.archived+suffix)
		if err := os.Remove(f.s.PBPath + suffix); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
	}
}

// copyWithTime does nothing if from does not exist.
func copyWithTime(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if os.IsNotExist(err) {
		return
	}
	info, statErr := os.Stat(from)
	if err := errors.Join(err, statErr); err != nil {
		t.Error(err)
		return
	}
	if err := errors.Join(os.WriteFile(to, data, 0o600), os.Chtimes(to, info.ModTime(), info.ModTime())); err != nil {
		t.Error(err)
	}
}

// editInPlace changes a file's bytes and gives it its old time back.
func editInPlace(t *testing.T, path string, edit func(data []byte) []byte) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Error(err)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return
	}
	if err := errors.Join(os.WriteFile(path, edit(data), 0o600), os.Chtimes(path, info.ModTime(), info.ModTime())); err != nil {
		t.Error(err)
	}
}

func flipLastByte(data []byte) []byte {
	data[len(data)-1] ^= 1
	return data
}

// agy-reader#64nj. An exact copy holds what the backup holds, and showing that
// needs no room for another copy.
func TestArchivedCopyIsExported(t *testing.T) {
	for _, tc := range copiedArchiveModes {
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
			f.copyAway(t, "", "-wal", "-shm")
			f.requireExported(t, export)
		})
	}
}

// Each case takes away one thing that shows the copy is what was backed up. The
// refusal has to say which.
func TestArchivedCopyWithoutProofIsNotExported(t *testing.T) {
	all := []string{"", "-wal", "-shm"}
	for _, tc := range []struct {
		name string
		log  bool // whether the backed-up log had content
		then func(t *testing.T, f *archiveFixture, p *preparedCopy)
		want string
	}{
		{"changed byte", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			editInPlace(t, f.archived, flipLastByte)
		}, "archived database does not hold the bytes"},
		{"shorter database", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			editInPlace(t, f.archived, func(data []byte) []byte { return data[:len(data)-4096] })
		}, "archived database does not hold the bytes"},
		{"longer database", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			editInPlace(t, f.archived, func(data []byte) []byte { return append(data, 0) })
		}, "archived database does not hold the bytes"},
		{"changed byte in the log", true, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			editInPlace(t, f.archived+"-wal", flipLastByte)
		}, "archived write-ahead log does not hold the bytes"},
		{"shorter log", true, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			editInPlace(t, f.archived+"-wal", func(data []byte) []byte { return data[:len(data)-1] })
		}, "archived write-ahead log does not hold the bytes"},
		{"log deleted", true, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, "")
			if err := os.Remove(f.s.PBPath + "-wal"); err != nil {
				t.Fatal(err)
			}
		}, "write-ahead log is not in the archive"},
		// This log may also be older than the copy: see agy-reader#6x1t.
		{"log left behind", true, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, "")
		}, "log is still at the original path"},
		{"log that was not backed up", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			addReply(t, reopen(t, f.archived))
		}, "a write-ahead log that was not backed up"},
		{"exact copy under another name", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			if err := os.Rename(f.archived, f.archived+".old"); err != nil {
				t.Fatal(err)
			}
		}, "not in archive"},
		{"another conversation under its name", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			other := testfixture.Source(t, filepath.Join(f.root, "other", "other.db"), completePayload("updated"))
			if err := errors.Join(other.Close(), os.Rename(f.archived, f.archived+".old"),
				os.Rename(filepath.Join(f.root, "other", "other.db"), f.archived)); err != nil {
				t.Fatal(err)
			}
		}, "archived database does not hold the bytes"},
		{"link to an exact copy", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			f.copyAway(t, all...)
			if err := errors.Join(os.Rename(f.archived, f.archived+".old"), os.Symlink(f.archived+".old", f.archived)); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		{"no record", false, func(t *testing.T, f *archiveFixture, p *preparedCopy) {
			p.evidence, p.noEvidence = nil, errors.New("made-up cause")
			f.copyAway(t, all...)
		}, "no record of the backed-up bytes: made-up cause"},
		{"record of another version", false, func(t *testing.T, f *archiveFixture, p *preparedCopy) {
			p.evidence.mainSum[0] ^= 1
			f.copyAway(t, all...)
		}, "original database does not hold the bytes"},
		{"record of another version of the log", true, func(t *testing.T, f *archiveFixture, p *preparedCopy) {
			p.evidence.walSum[0] ^= 1
			f.copyAway(t, all...)
		}, "original write-ahead log does not hold the bytes"},
		// The copy is then older than the conversation that was deleted.
		{"original changed after it was copied", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			copyWithTime(t, f.s.PBPath, f.archived)
			editInPlace(t, f.s.PBPath, flipLastByte)
			for _, suffix := range all {
				_ = os.Remove(f.s.PBPath + suffix)
			}
		}, "original database does not hold the bytes"},
		{"reply in the original log after it was copied", true, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			copyWithTime(t, f.s.PBPath, f.archived)
			copyWithTime(t, f.s.PBPath+"-wal", f.archived+"-wal")
			addReply(t, f.db)
			for _, suffix := range all {
				_ = os.Remove(f.s.PBPath + suffix)
			}
		}, "original write-ahead log does not hold the bytes"},
		{"reply in an empty log after the database was copied", false, func(t *testing.T, f *archiveFixture, _ *preparedCopy) {
			copyWithTime(t, f.s.PBPath, f.archived)
			addReply(t, f.db)
			for _, suffix := range all {
				_ = os.Remove(f.s.PBPath + suffix)
			}
		}, "original write-ahead log changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			setup := quietWAL
			if !tc.log {
				setup += "; PRAGMA wal_checkpoint(TRUNCATE)"
			}
			testfixture.Exec(t, f.db, setup)
			f.age(t)
			prepared, export := f.backedUp(t)
			if prepared.evidence == nil {
				t.Fatalf("the backup has no record: %v", prepared.noEvidence)
			}
			tc.then(t, f, prepared)
			replaced, err := export()
			if err == nil || replaced || fileSize(f.s.SidecarPath) != -1 {
				t.Fatalf("exported an unproven copy (replaced=%v, err=%v)", replaced, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("refusal says %q, want %q", err, tc.want)
			}
		})
	}
}

// A copy is watched like the original file until the transcript is published. A
// reply whose log is gone again shows in the copy itself, also at the last look.
func TestReplyInArchivedCopyDuringCheckIsNotExported(t *testing.T) {
	for _, tc := range copiedArchiveModes {
		for _, change := range []string{"none", "reply", "reply, then closed", "bytes only"} {
			for look := 1; look <= 4; look++ {
				inLog := change == "reply" && tc.name != "rollback journal"
				if look == 4 && (inLog || change == "bytes only") {
					continue // after the last look for a log, or the last read of the bytes
				}
				t.Run(fmt.Sprintf("%s/%s/look %d", tc.name, change, look), func(t *testing.T) {
					f := newArchiveFixture(t)
					testfixture.Exec(t, f.db, tc.setup)
					if tc.close {
						if err := f.db.Close(); err != nil {
							t.Fatal(err)
						}
					}
					f.age(t)
					_, export := f.backedUp(t)
					f.copyAway(t, "", "-wal", "-shm")
					looks := onLogLook(t, look, func() {
						switch change {
						case "bytes only":
							editInPlace(t, f.archived, flipLastByte)
						case "reply", "reply, then closed":
							db := reopen(t, f.archived)
							addReply(t, db)
							if change != "reply" {
								if err := db.Close(); err != nil {
									t.Error(err)
								}
							}
						}
					})
					if change == "none" {
						f.requireExported(t, export)
					} else {
						f.requireRefused(t, export)
					}
					if *looks < look {
						t.Fatalf("the check looked %d times, want at least %d", *looks, look)
					}
				})
			}
		}
	}
}

// agy-reader#rt15. A filesystem with coarse times can show the same time after a
// reply, and a short reply need not change the size.
func TestReplyThatFileTimesHideIsNotExported(t *testing.T) {
	for _, tc := range []struct {
		name, setup string
		header      bool // whether a commit shows in the database header
		looks       int  // the last look that a reply comes before
	}{
		{"rollback journal", "PRAGMA journal_mode=DELETE", true, 4},
		// Look 4 is the last one for a log, and this reply arrives through one.
		{"closed WAL", "PRAGMA journal_mode=WAL", false, 3},
	} {
		for look := 1; look <= tc.looks; look++ {
			t.Run(fmt.Sprintf("%s/look %d", tc.name, look), func(t *testing.T) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, tc.setup)
				if err := f.db.Close(); err != nil {
					t.Fatal(err)
				}
				f.age(t)
				_, export := f.backedUp(t)
				f.copyAway(t, "")
				for _, suffix := range []string{"-wal", "-shm"} { // empty, from the backup
					_ = os.Remove(f.s.PBPath + suffix)
				}
				looks := onLogLook(t, look, func() {
					before, beforeErr := os.ReadFile(f.archived)
					info, statErr := os.Stat(f.archived)
					if err := errors.Join(beforeErr, statErr); err != nil {
						t.Error(err)
						return
					}
					db := reopen(t, f.archived)
					addReply(t, db)
					if err := errors.Join(db.Close(), os.Chtimes(f.archived, info.ModTime(), info.ModTime())); err != nil {
						t.Error(err)
					}
					after, err := os.ReadFile(f.archived)
					if err != nil || len(after) != len(before) || bytes.Equal(after, before) || fileSize(f.archived+"-wal") != -1 {
						t.Errorf("the reply is not hidden in the database (err %v): %d bytes, then %d", err, len(before), len(after))
						return
					}
					if changed := !bytes.Equal(after[:100], before[:100]); changed != tc.header {
						t.Errorf("header changed: %v, want %v", changed, tc.header)
					}
				})
				f.requireRefused(t, export)
				if *looks < look {
					t.Fatalf("the check looked %d times, want at least %d", *looks, look)
				}
			})
		}
	}
}
