package watcher

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// archiveFixture is a one-step conversation whose files a test moves into
// archive/ after watch has backed it up.
type archiveFixture struct {
	root     string
	s        discovery.Session
	db       *sql.DB
	archived string
	// onLive, if set, runs whenever the live daemon is asked for the
	// conversation that is about to be archived.
	onLive func()
	// workDir, if set, replaces the directory the verifier works in.
	workDir string
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	root, s, db := completeFixture(t)
	if err := os.MkdirAll(filepath.Join(root, "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &archiveFixture{root: root, s: s, db: db, archived: filepath.Join(root, "archive", filepath.Base(s.PBPath))}
}

// age gives the database an old modification time, as a conversation that has
// been idle has, and records it as the session's.
func (f *archiveFixture) age(t *testing.T) {
	t.Helper()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(f.s.PBPath, old, old); err != nil {
		t.Fatal(err)
	}
	f.s.ModTime = old
}

func (f *archiveFixture) move(t *testing.T, suffixes ...string) {
	t.Helper()
	for _, suffix := range suffixes {
		if err := os.Rename(f.s.PBPath+suffix, f.archived+suffix); err != nil && !os.IsNotExist(err) {
			t.Errorf("archive %q: %v", suffix, err)
		}
	}
}

// addReply commits a second step that the backup does not have.
func addReply(t *testing.T, db *sql.DB) {
	t.Helper()
	raw := fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID)
	m := testfixture.Message(t, "gemini_coder.Trajectory", []byte(raw)).ProtoReflect()
	testfixture.InsertStep(t, db, 1, m.Get(m.Descriptor().Fields().ByName("steps")).List().Get(0).Message())
}

func fileSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

// pollWhileArchiving runs one poll in which archive runs after watch has backed
// the conversation up and before the isolated verifier starts. It then polls
// again and requires that later polls leave the sidecar, or its absence, alone.
func (f *archiveFixture) pollWhileArchiving(t *testing.T, locked bool, archive func()) (synced int, logs string) {
	t.Helper()
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	seedPB(t, f.root, "conversations", "denied", time.Now().Add(-2*time.Hour))
	var archived atomic.Bool
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == "denied" {
			if archived.CompareAndSwap(false, true) {
				archive()
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if f.onLive != nil && !archived.Load() {
			f.onLive()
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(live.Close)
	isolated := newPayloadDaemon(t, completePayload("current"))
	var buf bytes.Buffer
	w := authWatcher(t, f.root, daemon.NewClient(live.URL), &buf)
	w.IdleTimeout = time.Hour
	w.verifier = readyVerifier(t, isolated.URL)
	if locked {
		info, err := os.Stat(f.root)
		if err != nil {
			t.Fatal(err)
		}
		w.polled = info
	}
	_, synced = oneTick(t, w, &buf)
	if !archived.Load() {
		t.Fatalf("the refused conversation did not archive the other one; logs:\n%s", buf.String())
	}
	logs = buf.String()
	before, beforeErr := os.Lstat(f.s.SidecarPath)
	content, _ := os.ReadFile(f.s.SidecarPath)
	for range 2 {
		if _, again := oneTick(t, w, &buf); again != 0 {
			t.Fatalf("a later poll exported the transcript again; logs:\n%s", buf.String())
		}
	}
	after, afterErr := os.Lstat(f.s.SidecarPath)
	if os.IsNotExist(beforeErr) && os.IsNotExist(afterErr) {
		return synced, logs
	}
	if beforeErr != nil || afterErr != nil {
		t.Fatalf("stat sidecar: %v, then %v", beforeErr, afterErr)
	}
	again, err := os.ReadFile(f.s.SidecarPath)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || !bytes.Equal(content, again) {
		t.Fatalf("a later poll rewrote the sidecar (err %v): %v, then %v", err, before.ModTime(), after.ModTime())
	}
	return synced, logs
}

func (f *archiveFixture) requireExport(t *testing.T, synced int, logs string) {
	t.Helper()
	if synced != 1 || strings.Contains(logs, "write sidecar") {
		t.Fatalf("synced=%d, want 1 export without a write failure; logs:\n%s", synced, logs)
	}
	raw, err := os.ReadFile(f.s.SidecarPath)
	if err != nil {
		t.Fatalf("sidecar was not published: %v; logs:\n%s", err, logs)
	}
	if att := completeness.ReadAttestation(raw); att == nil || att.State != "" {
		t.Fatalf("sidecar is not verified: %+v", att)
	}
	traj, err := cache.Read(f.s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "current" {
		t.Fatalf("unexpected sidecar payload: %+v", traj.Steps)
	}
}

func eachStoreLock(t *testing.T, run func(t *testing.T, locked bool)) {
	t.Run("unlocked store", func(t *testing.T) { run(t, false) })
	t.Run("locked store", func(t *testing.T) { run(t, true) })
}

// agy-reader#gvf8. The backup includes committed WAL pages. A full checkpoint
// then copies them into the main database, which changes it without changing
// the conversation, and all three files are archived with the writer open.
func TestDeferredVerifierPublishesAfterFullCheckpointAndArchive(t *testing.T) {
	eachStoreLock(t, func(t *testing.T, locked bool) {
		f := newArchiveFixture(t)
		testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA application_id=123")
		f.age(t)
		wal := fileSize(f.s.PBPath + "-wal")
		if wal <= 0 {
			t.Fatalf("WAL holds %d bytes before the poll, want committed pages", wal)
		}
		synced, logs := f.pollWhileArchiving(t, locked, func() {
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
			if got := fileSize(f.s.PBPath + "-wal"); got != wal {
				t.Errorf("full checkpoint changed the WAL from %d to %d bytes", wal, got)
			}
			f.move(t, "", "-wal", "-shm")
		})
		f.requireExport(t, synced, logs)
	})
}

// agy-reader#n7bb. A truncating checkpoint empties the WAL that watch backed
// up, and only the database is archived. The empty WAL stays behind.
func TestDeferredVerifierPublishesAfterTruncateCheckpointAndArchive(t *testing.T) {
	eachStoreLock(t, func(t *testing.T, locked bool) {
		f := newArchiveFixture(t)
		testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
		f.age(t)
		if wal := fileSize(f.s.PBPath + "-wal"); wal <= 0 {
			t.Fatalf("WAL holds %d bytes before the poll, want committed pages", wal)
		}
		synced, logs := f.pollWhileArchiving(t, locked, func() {
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(TRUNCATE)")
			f.move(t, "")
			if got := fileSize(f.s.PBPath + "-wal"); got != 0 {
				t.Errorf("WAL left at the original path holds %d bytes, want 0", got)
			}
		})
		f.requireExport(t, synced, logs)
	})
}

// agy-reader#cf2m. A cleanly closed WAL-mode database has no WAL when watch
// backs it up: the daemon opened it for the live request and closed it again.
// It is archived unchanged, with or without the empty companion files that the
// backup left behind.
func TestDeferredVerifierPublishesAfterClosedWALArchive(t *testing.T) {
	for _, tc := range []struct {
		name       string
		companions bool
	}{{"companions moved", true}, {"database only", false}} {
		t.Run(tc.name, func(t *testing.T) {
			eachStoreLock(t, func(t *testing.T, locked bool) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_checkpoint(TRUNCATE)")
				if err := f.db.Close(); err != nil {
					t.Fatal(err)
				}
				f.age(t)
				header, err := os.ReadFile(f.s.PBPath)
				if err != nil || header[18] != 2 || header[19] != 2 {
					t.Fatalf("database is not in WAL mode (err %v)", err)
				}
				f.onLive = func() {
					db, err := sql.Open("sqlite", f.s.PBPath)
					if err != nil {
						t.Error(err)
						return
					}
					var steps int
					if err := db.QueryRow("SELECT count(*) FROM steps").Scan(&steps); err != nil {
						t.Error(err)
					}
					if err := db.Close(); err != nil {
						t.Error(err)
					}
					if got := fileSize(f.s.PBPath + "-wal"); got != -1 {
						t.Errorf("closed database has a WAL of %d bytes, want none", got)
					}
				}
				synced, logs := f.pollWhileArchiving(t, locked, func() {
					if got := fileSize(f.s.PBPath + "-wal"); got > 0 {
						t.Errorf("backup left a WAL of %d bytes, want an empty one or none", got)
					}
					f.move(t, "")
					if tc.companions {
						f.move(t, "-wal", "-shm")
					} else {
						_ = os.Remove(f.s.PBPath + "-wal")
						_ = os.Remove(f.s.PBPath + "-shm")
					}
				})
				f.requireExport(t, synced, logs)
			})
		})
	}
}

// backedUp backs the conversation up as watch does. The returned function
// verifies the copy and tries to export it, as the end of the poll does.
func (f *archiveFixture) backedUp(t *testing.T) (prepared *preparedCopy, export func() (bool, error)) {
	t.Helper()
	isolated := newPayloadDaemon(t, completePayload("current"))
	verifier := readyVerifier(t, isolated.URL)
	if f.workDir != "" {
		verifier.config.Directory = f.workDir
	}
	prepared, err := prepareCopy(t.Context(), verifier.config, f.s)
	if err != nil {
		t.Fatalf("prepareCopy: %v", err)
	}
	t.Cleanup(prepared.close)
	return prepared, func() (bool, error) {
		t.Helper()
		traj, err := prepared.verify(t.Context(), verifier.config)
		if err != nil {
			t.Fatalf("verify the backup: %v", err)
		}
		return cache.ReplaceVerified(f.s.SidecarPath, traj, f.s.ModTime)
	}
}

func (f *archiveFixture) requireRefused(t *testing.T, export func() (bool, error)) {
	t.Helper()
	replaced, err := export()
	if err == nil || replaced {
		t.Fatalf("exported a transcript that is not proven current (replaced=%v, err=%v)", replaced, err)
	}
	if got := fileSize(f.s.SidecarPath); got != -1 {
		t.Fatalf("refusal (%v) left a sidecar of %d bytes", err, got)
	}
}

func (f *archiveFixture) requireExported(t *testing.T, export func() (bool, error)) {
	t.Helper()
	if replaced, err := export(); err != nil || !replaced {
		t.Fatalf("did not export an unchanged transcript (replaced=%v, err=%v)", replaced, err)
	}
}

func reopen(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
	return db
}

// walStart is the write-ahead log that watch finds when it backs up.
type walStart int

const (
	fullWAL      walStart = iota // committed pages, with the writer open
	emptyWAL                     // no pages, with the writer open
	abandonedWAL                 // committed pages, after the writer was killed
)

// abandon leaves the database and its log as a killed writer would: the log
// keeps its committed pages and no connection is left.
func (f *archiveFixture) abandon(t *testing.T) {
	t.Helper()
	saved := map[string][]byte{}
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(f.s.PBPath + suffix)
		if err != nil {
			t.Fatal(err)
		}
		saved[suffix] = data
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	for suffix, data := range saved {
		if err := os.WriteFile(f.s.PBPath+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A reply that the backup does not have must keep the backup from being
// exported, wherever SQLite put it. The control makes the same moves with a
// write outside the transcript, so a refusal comes from the reply.
func TestArchivedWALWithNewerReplyIsNotExported(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start walStart
		// run archives f. write commits the reply, or the control's change.
		run func(t *testing.T, f *archiveFixture, write func(*sql.DB))
	}{
		{"in the main file, with an older WAL left behind", abandonedWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			// SQLite finds no log beside the archived database, so the new
			// writer starts another one. Replaying the old log over its
			// checkpointed pages could bring the earlier transcript back.
			f.move(t, "")
			db := reopen(t, f.archived)
			write(db)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{"in a new WAL that replaced an empty one", emptyWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
			write(reopen(t, f.s.PBPath))
			f.move(t, "", "-wal", "-shm")
		}},
		{"in a reused WAL of the same size and time", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
			before, err := os.Stat(f.s.PBPath + "-wal")
			if err != nil {
				t.Fatal(err)
			}
			write(f.db)
			if got := fileSize(f.s.PBPath + "-wal"); got != before.Size() {
				t.Fatalf("WAL went from %d to %d bytes, want it reused", before.Size(), got)
			}
			if err := os.Chtimes(f.s.PBPath+"-wal", before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
			f.move(t, "", "-wal", "-shm")
		}},
		{"in the captured WAL", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			write(f.db)
			f.move(t, "", "-wal", "-shm")
		}},
		{"in the main file after a full checkpoint", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			write(f.db)
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
			f.move(t, "", "-wal", "-shm")
		}},
		{"in the main file after a truncating checkpoint", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			write(f.db)
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(TRUNCATE)")
			f.move(t, "")
		}},
		{"between moving the files", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			f.move(t, "")
			write(f.db)
			f.move(t, "-wal", "-shm")
		}},
		{"after the move", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			f.move(t, "", "-wal", "-shm")
			write(f.db)
		}},
		{"in the WAL left behind after a truncating checkpoint", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(TRUNCATE)")
			f.move(t, "")
			write(f.db)
		}},
		{"in a deleted WAL", fullWAL, func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
			write(f.db)
			f.move(t, "")
			if err := os.Remove(f.s.PBPath + "-wal"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		for _, reply := range []bool{true, false} {
			name := tc.name + "/control"
			if reply {
				name = tc.name + "/reply"
			}
			t.Run(name, func(t *testing.T) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0")
				// The log also holds the page the reply will change, so
				// replaying it over a newer database hides the reply.
				testfixture.Exec(t, f.db, "UPDATE steps SET idx=1; UPDATE steps SET idx=0")
				for i := range 4 {
					testfixture.Exec(t, f.db, fmt.Sprintf("PRAGMA application_id=%d", i+1))
				}
				switch tc.start {
				case emptyWAL:
					testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(TRUNCATE)")
				case abandonedWAL:
					f.abandon(t)
				}
				f.age(t)
				_, export := f.backedUp(t)
				tc.run(t, f, func(db *sql.DB) {
					if reply {
						addReply(t, db)
					} else {
						testfixture.Exec(t, db, "PRAGMA application_id=99")
					}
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

// A database that is not the one backed up says nothing about the backup, even
// when the backed-up file itself is still open and unchanged.
func TestArchivedSourceWithAnotherDatabaseIsNotExported(t *testing.T) {
	for _, mode := range []string{"DELETE", "WAL"} {
		for _, place := range []string{"archive", "original path"} {
			t.Run(mode+"/"+place, func(t *testing.T) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, "PRAGMA journal_mode="+mode)
				f.age(t)
				prepared, export := f.backedUp(t)
				other := testfixture.Source(t, filepath.Join(f.root, "other", completeID+".db"), completePayload("current"))
				addReply(t, other)
				if err := other.Close(); err != nil {
					t.Fatal(err)
				}
				target := f.s.PBPath
				if place == "archive" {
					target = f.archived
					if err := os.Rename(f.s.PBPath, filepath.Join(f.root, "elsewhere.db")); err != nil {
						t.Fatal(err)
					}
				} else {
					f.move(t, "", "-wal", "-shm")
				}
				if err := os.Rename(filepath.Join(f.root, "other", completeID+".db"), target); err != nil {
					t.Fatal(err)
				}
				f.requireRefused(t, export)
				// The cache asks only once it finds the original path empty, so
				// a database can also arrive there just before this call.
				if _, err := prepared.snapshotForArchivedSource(t.Context()); err == nil {
					t.Fatal("read the archived source although another database took its place")
				}
			})
		}
	}
}

// What happens between reading the archived files and publishing must not be
// missed: a write or a move makes the reading stale, and a sidecar that appears
// belongs to whoever wrote it.
func TestArchivedWALChangedDuringReadIsNotExported(t *testing.T) {
	newer := []byte("written by a manual sync\n")
	for _, tc := range []struct {
		name   string
		during func(t *testing.T, f *archiveFixture)
		want   []byte // the sidecar afterwards; nil for none
	}{
		{"reply committed", func(t *testing.T, f *archiveFixture) { addReply(t, f.db) }, nil},
		{"original path reused", func(t *testing.T, f *archiveFixture) {
			if err := os.Rename(f.archived, f.s.PBPath); err != nil {
				t.Error(err)
			}
		}, nil},
		{"sidecar appeared", func(t *testing.T, f *archiveFixture) {
			if err := os.WriteFile(f.s.SidecarPath, newer, 0o600); err != nil {
				t.Error(err)
			}
		}, newer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA application_id=1")
			f.age(t)
			_, export := f.backedUp(t)
			testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
			f.move(t, "", "-wal", "-shm")
			ran := false
			archivedReadHook = func() { ran = true; tc.during(t, f) }
			t.Cleanup(func() { archivedReadHook = nil })
			replaced, err := export()
			if !ran {
				t.Fatalf("the archived files were not read (err=%v)", err)
			}
			if err == nil || replaced {
				t.Fatalf("exported after the change (replaced=%v, err=%v)", replaced, err)
			}
			got, err := os.ReadFile(f.s.SidecarPath)
			if tc.want == nil && !os.IsNotExist(err) || !bytes.Equal(got, tc.want) {
				t.Fatalf("sidecar holds %q (err %v), want %q", got, err, tc.want)
			}
		})
	}
}

// Archiving moves the database first and its log in a second step, which can
// come between reading the archived files and checking them again. Only that
// move of the same, unchanged log is accepted.
func TestArchivedWALThatFollowsDuringRead(t *testing.T) {
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	// replace puts another file with the same bytes and time at path.
	replace := func(t *testing.T, path string) {
		data, err := os.ReadFile(path)
		check(t, err)
		info, err := os.Stat(path)
		check(t, err)
		check(t, os.WriteFile(path+".new", data, 0o600))
		check(t, os.Chtimes(path+".new", info.ModTime(), info.ModTime()))
		check(t, os.Rename(path+".new", path))
	}
	for _, tc := range []struct {
		name string
		// emptyBeside puts an empty log beside the archived database before the
		// first read.
		emptyBeside bool
		during      func(t *testing.T, f *archiveFixture)
		exported    bool
	}{
		{name: "the log followed", exported: true, during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
		}},
		{name: "another file", during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			replace(t, f.archived+"-wal")
		}},
		{name: "another size", during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			path := f.archived + "-wal"
			info, err := os.Stat(path)
			check(t, err)
			check(t, os.Truncate(path, info.Size()+1))
			check(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
		}},
		{name: "another time", during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			now := time.Now()
			check(t, os.Chtimes(f.archived+"-wal", now, now))
		}},
		{name: "other contents with the same size and time", during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			path := f.archived + "-wal"
			info, err := os.Stat(path)
			check(t, err)
			// SQLite ignores a log whose header it cannot read, and the steps
			// are only in the log.
			log, err := os.OpenFile(path, os.O_WRONLY, 0)
			check(t, err)
			_, err = log.WriteAt(make([]byte, 32), 0)
			check(t, err)
			check(t, log.Close())
			check(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
		}},
		{name: "a log in both places", during: func(t *testing.T, f *archiveFixture) {
			check(t, os.Link(f.s.PBPath+"-wal", f.archived+"-wal"))
		}},
		{name: "the log vanished", during: func(t *testing.T, f *archiveFixture) {
			check(t, os.Remove(f.s.PBPath+"-wal"))
		}},
		{name: "a new log at the original path", during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
			check(t, os.WriteFile(f.s.PBPath+"-wal", []byte("new"), 0o600))
		}},
		{name: "over an empty log", emptyBeside: true, during: func(t *testing.T, f *archiveFixture) {
			f.move(t, "-wal", "-shm")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			// Leave the steps in the log alone: the database file has none.
			testfixture.Exec(t, f.db, `PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
				CREATE TEMP TABLE kept AS SELECT * FROM steps; DELETE FROM steps; PRAGMA wal_checkpoint(TRUNCATE);
				INSERT INTO steps SELECT * FROM kept`)
			f.age(t)
			_, export := f.backedUp(t)
			f.move(t, "")
			if tc.emptyBeside {
				check(t, os.WriteFile(f.archived+"-wal", nil, 0o600))
			}
			ran := false
			archivedReadHook = func() { ran = true; tc.during(t, f) }
			t.Cleanup(func() { archivedReadHook = nil })
			if tc.exported {
				f.requireExported(t, export)
			} else {
				f.requireRefused(t, export)
			}
			if !ran {
				t.Fatal("the archived files were not read")
			}
		})
	}
}

// An export that is already there may be newer than the backup, so an archived
// source never replaces it.
func TestArchivedWALDoesNotReplaceVerifiedSidecar(t *testing.T) {
	f := newArchiveFixture(t)
	testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA application_id=1")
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
	if err := cache.WriteVerified(f.s.SidecarPath, &daemon.Trajectory{RawJSON: raw, Verification: attestation, SourcePath: f.s.PBPath}, f.s.ModTime); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(f.s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, f.db, "PRAGMA wal_checkpoint(FULL)")
	f.move(t, "", "-wal", "-shm")
	if replaced, err := export(); err == nil || replaced {
		t.Fatalf("replaced an existing export (replaced=%v, err=%v)", replaced, err)
	}
	after, err := os.ReadFile(f.s.SidecarPath)
	now, statErr := os.Lstat(f.s.SidecarPath)
	if err != nil || statErr != nil || !bytes.Equal(before, after) || !os.SameFile(info, now) || !info.ModTime().Equal(now.ModTime()) {
		t.Fatalf("existing sidecar changed (%v, %v)", err, statErr)
	}
}

// The database had no WAL when watch backed it up, and nothing wrote to the
// main file afterwards. That does not make the backup current: a writer that
// opened the conversation later keeps its reply in a new WAL.
func TestArchivedClosedWALWithNewerReplyIsNotExported(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, f *archiveFixture, write func(*sql.DB))
	}{
		{"in a new WAL that moved", func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			write(reopen(t, f.s.PBPath))
			f.move(t, "", "-wal", "-shm")
		}},
		{"in a new WAL left behind", func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			write(reopen(t, f.s.PBPath))
			f.move(t, "")
		}},
		{"in a new WAL beside the archived database", func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			f.move(t, "")
			write(reopen(t, f.archived))
		}},
		{"in the main file after closing again", func(t *testing.T, f *archiveFixture, write func(*sql.DB)) {
			db := reopen(t, f.s.PBPath)
			write(db)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			f.move(t, "")
		}},
	} {
		for _, reply := range []bool{true, false} {
			name := tc.name + "/control"
			if reply {
				name = tc.name + "/reply"
			}
			t.Run(name, func(t *testing.T) {
				f := newArchiveFixture(t)
				testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL")
				if err := f.db.Close(); err != nil {
					t.Fatal(err)
				}
				f.age(t)
				if got := fileSize(f.s.PBPath + "-wal"); got != -1 {
					t.Fatalf("closed database has a WAL of %d bytes, want none", got)
				}
				_, export := f.backedUp(t)
				tc.run(t, f, func(db *sql.DB) {
					if reply {
						addReply(t, db)
					} else {
						testfixture.Exec(t, db, "PRAGMA application_id=99")
					}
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

// A WAL-mode database that went somewhere other than archive/ may have taken a
// log with it that watch cannot find.
func TestClosedWALMovedElsewhereIsNotExported(t *testing.T) {
	f := newArchiveFixture(t)
	testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL")
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.age(t)
	_, export := f.backedUp(t)
	f.archived = filepath.Join(f.root, "elsewhere.db")
	db := reopen(t, f.s.PBPath)
	addReply(t, db)
	f.move(t, "", "-wal", "-shm")
	f.requireRefused(t, export)
}

// Recover a WAL created after the backup, with and without a new reply.
// On Windows we move the saved file image and reopen the same database,
// so this covers recovery even when moving open files is impossible.
func TestWatchMovedWALImage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps int
	}{{"unchanged", 1}, {"new reply", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t)
			f.age(t)
			p, err := prepareCopy(t.Context(), verifierConfig{Directory: t.TempDir()}, f.s)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			backup, err := completeness.ReadSyncSnapshot(t.Context(), p.copySession.PBPath)
			if err != nil || backup.StepCount != 1 {
				t.Fatalf("backup = %+v, err %v, want one step", backup, err)
			}
			testfixture.Exec(t, f.db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA application_id=99")
			if tc.steps == 2 {
				addReply(t, f.db)
			}
			if fileSize(f.s.PBPath+"-wal") <= 0 {
				t.Fatal("expected a nonempty WAL")
			}
			if runtime.GOOS == "windows" {
				if err := p.origFile.Close(); err != nil {
					t.Fatal(err)
				}
			}
			testfixture.FreezeForMove(t, f.db, f.s.PBPath)
			f.move(t, "", "-wal", "-shm")
			if runtime.GOOS == "windows" {
				p.origFile, err = os.Open(f.archived)
				if err != nil {
					t.Fatal(err)
				}
				if info, err := p.origFile.Stat(); err != nil || !os.SameFile(info, p.origInfo) {
					t.Fatalf("did not reopen the original database: %v", err)
				}
			}
			got, err := p.snapshotForArchivedSource(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			direct, err := completeness.ReadSyncSnapshot(t.Context(), f.archived)
			if err != nil || direct.StepCount != tc.steps || direct.Digest != got.Digest || (got.Digest == backup.Digest) != (tc.steps == 1) {
				t.Fatalf("archive = %+v, SQLite = %+v (err %v), backup = %+v, want %d archived steps", got, direct, err, backup, tc.steps)
			}
		})
	}
}

// TestArchivedSourceAgreesWithSQLite combines the journal mode, the WAL watch
// backs up, the writes and checkpoints that follow, and which files are moved.
// The archived source must match the backup exactly when no reply was committed,
// and agree with what SQLite reads from the archive when every file was moved.
func TestArchivedSourceAgreesWithSQLite(t *testing.T) {
	if runtime.GOOS == "windows" {
		f := newArchiveFixture(t)
		if err := os.Rename(f.s.PBPath, f.archived); errors.Is(err, syscall.Errno(32)) { // ERROR_SHARING_VIOLATION
			t.Skipf("cannot move a live SQLite database: %v; TestWatchMovedWALImage covers recovery", err)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	const useWAL = "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; "
	starts := map[string]string{
		"rollback":         "PRAGMA journal_mode=DELETE",
		"empty WAL":        useWAL + "PRAGMA wal_checkpoint(TRUNCATE)",
		"full WAL":         useWAL + "PRAGMA application_id=1; PRAGMA application_id=2; PRAGMA application_id=3",
		"checkpointed WAL": useWAL + "PRAGMA application_id=1; PRAGMA application_id=2; PRAGMA application_id=3; PRAGMA wal_checkpoint(FULL)",
	}
	// Each letter is one step. An R is the reply, and "|" moves the files.
	statements := map[rune]string{
		'F': "PRAGMA wal_checkpoint(FULL)",
		'T': "PRAGMA wal_checkpoint(TRUNCATE)",
		'm': "PRAGMA application_id=99",
		'W': useWAL,
		'D': "PRAGMA journal_mode=DELETE",
	}
	sequences := []string{
		"|", "F|", "T|", "m|", "mF|", "mT|", "Fm|", "Tm|", "FmF|", "W|", "Wm|", "D|",
		"R|", "RF|", "RT|", "FR|", "TR|", "FRF|", "FRT|", "FmR|", "WR|", "DR|",
		"|m", "|F", "|T", "|mF", "|R", "|RF", "|RT", "F|m", "F|R", "F|RF", "T|m", "T|R", "T|RT", "R|m", "R|T",
	}
	// Every combination starts from a copy of one database: creating it takes
	// longer than the rest of a case.
	_, template, db := completeFixture(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(template.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	current, replied := 0, 0
	for start, setup := range starts {
		for _, sequence := range sequences {
			for _, suffixes := range [][]string{{"", "-wal", "-shm"}, {""}} {
				t.Run(fmt.Sprintf("%s/%s/%d moved", start, sequence, len(suffixes)), func(t *testing.T) {
					root := t.TempDir()
					for _, dir := range []string{"conversations", "archive"} {
						if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
							t.Fatal(err)
						}
					}
					path := filepath.Join(root, "conversations", filepath.Base(template.PBPath))
					if err := os.WriteFile(path, source, 0o600); err != nil {
						t.Fatal(err)
					}
					f := &archiveFixture{root: root, s: mkSession(completeID, path, "", time.Now()), db: reopen(t, path), archived: filepath.Join(root, "archive", filepath.Base(path))}
					testfixture.Exec(t, f.db, setup)
					f.age(t)
					prepared, err := prepareCopy(t.Context(), verifierConfig{Directory: t.TempDir()}, f.s)
					if err != nil {
						t.Fatal(err)
					}
					defer prepared.close()
					backup, err := completeness.ReadSyncSnapshot(t.Context(), prepared.copySession.PBPath)
					if err != nil {
						t.Fatal(err)
					}
					for i, step := range sequence {
						switch step {
						case '|':
							f.move(t, suffixes...)
							if start == "rollback" && i < len(sequence)-1 {
								t.Skip("SQLite refuses to write a moved rollback-mode database")
							}
						case 'R':
							addReply(t, f.db)
						default:
							testfixture.Exec(t, f.db, statements[step])
						}
					}
					want := 1 + strings.Count(sequence, "R")
					got, err := prepared.snapshotForArchivedSource(t.Context())
					matches := err == nil && got.Digest == backup.Digest
					if matches != (want == backup.StepCount) {
						t.Fatalf("archived source matches the backup: %v (err %v); %d steps were committed and the backup has %d", matches, err, want, backup.StepCount)
					}
					if len(suffixes) > 1 {
						direct, err := completeness.ReadSyncSnapshot(t.Context(), f.archived)
						if err != nil || direct.StepCount != want || (direct.Digest == backup.Digest) != matches {
							t.Fatalf("SQLite reads %+v from the archive (err %v), want %d steps", direct, err, want)
						}
					}
					if matches {
						current++
					} else {
						replied++
					}
				})
			}
		}
	}
	t.Logf("%d archives match their backup, %d hold a newer reply", current, replied)
	if current == 0 || replied == 0 {
		t.Fatal("the combinations do not cover both outcomes")
	}
}
