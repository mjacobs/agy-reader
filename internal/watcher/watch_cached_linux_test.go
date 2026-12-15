package watcher

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
	"golang.org/x/sys/unix"
)

func TestCachedTickOpensDatabaseOnlyWhenVerificationExpires(t *testing.T) {
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	w.Tick() // Write the verified sidecar.
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick() // Remember the completed verification.

	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err := unix.InotifyAddWatch(fd, s.PBPath, unix.IN_OPEN); err != nil {
		t.Fatal(err)
	}
	w.Tick()
	if reused, checked := w.Verification.Stats(); reused != 1 || checked != 0 {
		t.Fatalf("unchanged tick: %d reused, %d checked\n%s", reused, checked, logs.String())
	}
	var event [unix.SizeofInotifyEvent]byte
	if _, err := unix.Read(fd, event[:]); err == nil {
		t.Fatal("cached tick opened the database")
	} else if !errors.Is(err, unix.EAGAIN) {
		t.Fatal(err)
	}
	now = now.Add(vcache.MaxLifetime)
	w.Tick()
	if reused, checked := w.Verification.Stats(); reused != 0 || checked != 1 {
		t.Fatalf("expired tick: %d reused, %d checked", reused, checked)
	}
	if _, err := unix.Read(fd, event[:]); err != nil {
		t.Fatalf("expected a database open when verification expired: %v", err)
	}
}

type inotifyRecord struct {
	mask uint32
	name string
}

const dirWatchMask = unix.IN_CREATE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_CLOSE_WRITE

func addDirWatch(t *testing.T, dir string, mask uint32) int {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err := unix.InotifyAddWatch(fd, dir, mask); err != nil {
		t.Fatal(err)
	}
	return fd
}

func drainInotify(t *testing.T, fd int) []inotifyRecord {
	t.Helper()
	var out []inotifyRecord
	buf := make([]byte, 64*1024)
	for {
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		for off := 0; off < n; {
			mask := binary.NativeEndian.Uint32(buf[off+4 : off+8])
			nameLen := int(binary.NativeEndian.Uint32(buf[off+12 : off+16]))
			end := off + unix.SizeofInotifyEvent + nameLen
			name := strings.TrimRight(string(buf[off+unix.SizeofInotifyEvent:end]), "\x00")
			out = append(out, inotifyRecord{mask: mask, name: name})
			off = end
		}
	}
}

func statUnix(t *testing.T, path string) unix.Stat_t {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func assertStatEqual(t *testing.T, path string, want unix.Stat_t) {
	t.Helper()
	got := statUnix(t, path)
	if got.Dev != want.Dev || got.Ino != want.Ino || got.Size != want.Size || got.Mtim != want.Mtim || got.Ctim != want.Ctim {
		t.Fatalf("%s metadata changed:\ngot:  dev=%d ino=%d size=%d mtim=%+v ctim=%+v\nwant: dev=%d ino=%d size=%d mtim=%+v ctim=%+v",
			path, got.Dev, got.Ino, got.Size, got.Mtim, got.Ctim,
			want.Dev, want.Ino, want.Size, want.Mtim, want.Ctim)
	}
}

func walFixtureWithSidecar(t *testing.T, text string) (string, discovery.Session, []byte) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", completeID+".db")
	sidecarPath := strings.TrimSuffix(dbPath, ".db") + ".trajectory.json"
	raw := completePayload(text)
	db := testfixture.Source(t, dbPath, raw)
	snap, err := completeness.ReadSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses: %+v", res)
	}
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: dbPath, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after clean WAL close, got %v", side, err)
		}
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return root, mkSession(completeID, dbPath, sidecarPath, info.ModTime()), raw
}

// Test 1: Zero sidecar creation at expiry, cleanly closed (and control).
func TestExpiredPrivateSnapshotCreatesNoSidecarFiles(t *testing.T) {
	run := func(t *testing.T, disablePrivate bool) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		var logs bytes.Buffer
		w := heldWatcher(t, root, d.URL, &logs)
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		now := time.Now().Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return now })
		w.Tick() // Warm the verification cache privately.

		for _, side := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
				t.Fatalf("cache-warming tick created %s: %v", side, err)
			}
		}

		now = now.Add(vcache.MaxLifetime)
		if disablePrivate {
			w.Verification.SetPrivateSnapshotMax(-1)
		}
		beforeStat := statUnix(t, s.PBPath)
		fd := addDirWatch(t, filepath.Dir(s.PBPath), dirWatchMask)

		w.Tick()

		events := drainInotify(t, fd)
		base := filepath.Base(s.PBPath)
		if disablePrivate {
			if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 0 || def != 0 {
				t.Fatalf("control stats = (%d,%d,%d,%d), want (0,1,0,0)", reused, checked, priv, def)
			}
			var walCreated, shmCreated bool
			for _, ev := range events {
				if ev.mask&unix.IN_CREATE != 0 && ev.name == base+"-wal" {
					walCreated = true
				}
				if ev.mask&unix.IN_CREATE != 0 && ev.name == base+"-shm" {
					shmCreated = true
				}
			}
			if !walCreated || !shmCreated {
				t.Fatalf("control expected -wal and -shm CREATE, got %+v", events)
			}
			return
		}

		for _, ev := range events {
			if strings.HasPrefix(ev.name, base) {
				t.Fatalf("unexpected filesystem event on %q (mask=0x%x): %+v", ev.name, ev.mask, events)
			}
		}
		for _, side := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
				t.Fatalf("expired private check left %s: %v", side, err)
			}
		}
		assertStatEqual(t, s.PBPath, beforeStat)
		reused, checked, priv, def := w.Verification.DetailedStats()
		if reused != 0 || checked != 1 || priv != 1 || def != 0 {
			t.Fatalf("expired stats = (%d,%d,%d,%d), want (0,1,1,0)\n%s", reused, checked, priv, def, logs.String())
		}
		if !strings.Contains(logs.String(), "verification: 0 reused, 1 checked (1 private, 0 deferred)") {
			t.Fatalf("missing private verification count in tick log:\n%s", logs.String())
		}
		if res := session.Completeness(s); res.State != completeness.Verified {
			t.Fatalf("sidecar completeness = %+v, want Verified", res)
		}
	}

	t.Run("private", func(t *testing.T) { run(t, false) })
	t.Run("control-live", func(t *testing.T) { run(t, true) })
}

// Test 2: Zero modification at expiry, empty WAL plus index.
func TestExpiredPrivateSnapshotLeavesEmptyWALAndIndexUntouched(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	// Leave the empty -wal and -shm created by a live read-only connection.
	if _, err := completeness.ReadSyncSnapshot(t.Context(), s.PBPath); err != nil {
		t.Fatal(err)
	}
	walPath, shmPath := s.PBPath+"-wal", s.PBPath+"-shm"
	if info, err := os.Stat(walPath); err != nil || info.Size() != 0 {
		t.Fatalf("expected 0-byte WAL, got %v %v", info, err)
	}
	if _, err := os.Stat(shmPath); err != nil {
		t.Fatalf("expected -shm file, got %v", err)
	}

	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick()

	now = now.Add(vcache.MaxLifetime)
	dbStat := statUnix(t, s.PBPath)
	walStat := statUnix(t, walPath)
	shmStat := statUnix(t, shmPath)
	fd := addDirWatch(t, filepath.Dir(s.PBPath), dirWatchMask)

	w.Tick()

	events := drainInotify(t, fd)
	base := filepath.Base(s.PBPath)
	for _, ev := range events {
		if strings.HasPrefix(ev.name, base) {
			t.Fatalf("unexpected filesystem event on %q (mask=0x%x): %+v", ev.name, ev.mask, events)
		}
	}
	assertStatEqual(t, s.PBPath, dbStat)
	assertStatEqual(t, walPath, walStat)
	assertStatEqual(t, shmPath, shmStat)
	reused, checked, priv, def := w.Verification.DetailedStats()
	if reused != 0 || checked != 1 || priv != 1 || def != 0 {
		t.Fatalf("expired empty-WAL+shm stats = (%d,%d,%d,%d), want (0,1,1,0)", reused, checked, priv, def)
	}
}

// The watcher's own sidecar write does not shorten reuse for a conversation
// whose source has long been quiet (agy-reader#mfkv). The same sidecar touched
// by anything else keeps the short limit.
func TestOwnSidecarWriteKeepsLongReuse(t *testing.T) {
	for _, touched := range []bool{false, true} {
		t.Run(map[bool]string{false: "own write", true: "touched afterwards"}[touched], func(t *testing.T) {
			root, s, _ := completeFixture(t)
			d := newPayloadDaemon(t, completePayload("current"))
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)
			w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
			// The sync stamps the sidecar with the source's mtime, so a source
			// dated ahead for that tick leaves a sidecar written 30 hours after
			// the source's last change.
			written := time.Now().Add(30 * time.Hour)
			if err := os.Chtimes(s.PBPath, written, written); err != nil {
				t.Fatal(err)
			}
			if synced, _, _, _, _ := WatchTickCachedPolicy(t.Context(), w.Client, root, w.Logger, new(int), true, nil, w.Verification); synced != 1 {
				t.Fatalf("synced %d conversations, want 1\n%s", synced, logs.String())
			}
			if err := os.Chtimes(s.PBPath, time.Now(), time.Now()); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(s.SidecarPath); err != nil || !info.ModTime().Equal(written) {
				t.Fatalf("sidecar not stamped with the write time %v: %v, %v", written, info, err)
			}
			if touched {
				written = written.Add(time.Second)
				if err := os.Chtimes(s.SidecarPath, written, written); err != nil {
					t.Fatal(err)
				}
			}
			now := written.Add(time.Minute)
			w.Verification.SetNow(func() time.Time { return now })
			w.Tick()
			if reused, checked := w.Verification.Stats(); reused != 0 || checked != 1 {
				t.Fatalf("tick after the sync: %d reused, %d checked\n%s", reused, checked, logs.String())
			}
			now = now.Add(time.Hour)
			w.Tick()
			wantReused := 1
			if touched {
				wantReused = 0
			}
			if reused, checked := w.Verification.Stats(); reused != wantReused || checked != 1-wantReused {
				t.Fatalf("an hour later: %d reused, %d checked, want %d reused\n%s", reused, checked, wantReused, logs.String())
			}
		})
	}
}
