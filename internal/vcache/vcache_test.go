//go:build linux

package vcache

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testperm"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	_ "modernc.org/sqlite"
)

func dummyFixture(t *testing.T) (string, discovery.Session, *Cache) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "session.db")
	sidecarPath := filepath.Join(dir, "session.db.json")
	if err := os.WriteFile(dbPath, []byte("database content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecarPath, []byte(`{"version":1,"content":"current"}`), 0600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(dbPath)
	s := discovery.Session{
		PBPath:      dbPath,
		SidecarPath: sidecarPath,
		ModTime:     info.ModTime(),
	}
	c := openSettled(dir, t.TempDir())
	return dir, s, c
}

// settledNow is the clock SettleWindow ahead, so files a fixture has just
// written count as settled (Settled) and a check of them is remembered.
func settledNow() time.Time { return time.Now().Add(SettleWindow) }

// openSettled is Open with the cache's clock at settledNow.
func openSettled(dir, cacheDir string) *Cache {
	c := Open(dir, cacheDir, "test-boot")
	c.SetNow(settledNow)
	return c
}

func alwaysFresh(discovery.Session) (bool, string) {
	return false, "verified"
}

func TestCacheRestartAndIndependentCheck(t *testing.T) {
	dir, s, c := dummyFixture(t)
	if stale, reason := c.IsStale(s, alwaysFresh); stale {
		t.Fatal(reason)
	}
	reused, checked := c.Stats()
	if checked != 1 || len(c.entries) != 1 {
		t.Fatalf("not cached: reused=%d checked=%d entries=%d", reused, checked, len(c.entries))
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(c.path)
	testperm.Check(t, c.path, info, true)
	restarted := openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
	called := false
	stale, reason := restarted.IsStale(s, func(discovery.Session) (bool, string) {
		called = true
		return false, "verified"
	})
	if stale || reason != "verified-cached" || called {
		t.Fatalf("restart missed: stale=%v reason=%s called=%v", stale, reason, called)
	}
	rReused, rChecked := restarted.Stats()
	if rReused != 1 || rChecked != 0 {
		t.Fatalf("unexpected stats: reused=%d checked=%d", rReused, rChecked)
	}
	// A hit must not keep extending the full-verification deadline.
	if !restarted.entries[s.PBPath].CheckedAt.Equal(c.entries[s.PBPath].CheckedAt) {
		t.Fatal("hit renewed verification")
	}
}

// Version 2 could persist checks made in the same filesystem clock tick
// as a change. Even matching legacy metadata must not skip fresh verification.
func TestCacheVersion2RequiresFreshVerification(t *testing.T) {
	dir, session, c := dummyFixture(t)
	files, ok := Fingerprint(session)
	if !ok {
		t.Fatal("fixture fingerprint unavailable")
	}
	now := time.Unix(0, max(files.Source.Ctime, files.Sidecar.Ctime))
	if Settled(files, now) {
		t.Fatal("fixture unexpectedly settled at the historical check time")
	}
	disk := DiskCache{
		// Keep other identity fields compatible to isolate the version gate.
		Version: 2, Profile: cacheProfile, Boot: c.boot, Root: c.root,
		Entries: map[string]Entry{session.PBPath: {Files: files, CheckedAt: now}},
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	restarted := Open(dir, filepath.Dir(filepath.Dir(c.path)), c.boot)
	restarted.SetNow(func() time.Time { return now.Add(time.Second) })
	called := false
	stale, reason := restarted.IsStale(session, func(discovery.Session) (bool, string) {
		called = true
		return true, "fixture requires fresh verification"
	})
	if !called || !stale || reason != "fixture requires fresh verification" {
		t.Fatalf("legacy entry bypassed verification: called=%v stale=%v reason=%q", called, stale, reason)
	}
}

func TestCacheInvalidation(t *testing.T) {
	for _, action := range []string{"same-size-preserved-mtime", "atomic-replacement", "missing-sidecar", "expiry", "clock-backwards"} {
		t.Run(action, func(t *testing.T) {
			_, s, c := dummyFixture(t)
			c.IsStale(s, alwaysFresh)
			awaitTimestampTick(t, s)
			info, _ := os.Stat(s.SidecarPath)
			switch action {
			case "same-size-preserved-mtime", "atomic-replacement":
				raw, _ := os.ReadFile(s.SidecarPath)
				// Alter content preserving length
				copy(raw[len(raw)-5:], []byte("12345"))
				path := s.SidecarPath
				if action == "atomic-replacement" {
					path += ".replacement"
				}
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
				if path != s.SidecarPath {
					if err := os.Rename(path, s.SidecarPath); err != nil {
						t.Fatal(err)
					}
				}
			case "missing-sidecar":
				if err := os.Remove(s.SidecarPath); err != nil {
					t.Fatal(err)
				}
			case "expiry":
				now := c.entries[s.PBPath].CheckedAt.Add(5 * time.Minute)
				c.SetNow(func() time.Time { return now })
			case "clock-backwards":
				now := c.entries[s.PBPath].CheckedAt.Add(-time.Second)
				c.SetNow(func() time.Time { return now })
			}
			stale, _ := c.IsStale(s, func(s discovery.Session) (bool, string) {
				if _, err := os.Stat(s.SidecarPath); err != nil {
					return true, "missing-sidecar"
				}
				return false, "verified"
			})
			reused, checked := c.Stats()
			if reused != 0 || checked != 2 {
				t.Fatalf("missed invalidation: reused=%d checked=%d", reused, checked)
			}
			if action == "missing-sidecar" && !stale {
				t.Fatal("missing sidecar accepted")
			}
		})
	}
}

func TestCacheDiskFailuresAndCompatibility(t *testing.T) {
	for _, action := range []string{"corrupt", "version", "profile", "before-timestamped-images", "boot", "root", "unwritable"} {
		t.Run(action, func(t *testing.T) {
			dir, s, c := dummyFixture(t)
			c.IsStale(s, alwaysFresh)
			if err := c.Save(); err != nil {
				t.Fatal(err)
			}
			cacheDir := filepath.Dir(filepath.Dir(c.path))
			if action == "unwritable" {
				c.path = filepath.Join(s.PBPath, "cannot-create.json")
				c.dirty = true
				if c.Save() == nil {
					t.Fatal("expected save failure")
				}
				if stale, reason := c.IsStale(s, alwaysFresh); stale || reason != "verified-cached" {
					t.Fatal("save failure lost memory cache")
				}
				return
			}
			raw, _ := os.ReadFile(c.path)
			var disk DiskCache
			if err := json.Unmarshal(raw, &disk); err != nil {
				t.Fatal(err)
			}
			switch action {
			case "version":
				disk.Version++
			case "profile":
				disk.Profile = "other-profile"
			case "before-timestamped-images":
				// The image projection added after the first agy 1.5.5
				// qualification must not share persisted checks with it.
				const previous = "sqlite-v1-format0-agy-1.3.4-5b93565c5f04-planner50-permission2-prompt23-tools143-permission1-tools144-skill1-history2-ide225-options145-compaction146-skill146-finish147-replay147-failedread146-subagents148-media149-tools149-sendmessage149-files1411-media1410-parentmsgs1410-paths1410-denied1412-cwd1412-unrun1412-config150-skill150-frontmatter150-bgcancel150-readlines150-config152-tools153-tools154-tools155"
				disk.Profile = previous + "\nlegacy-aes256gcm-v1-agy-1.4.4-337dcde66844/" + previous
			case "boot":
				disk.Boot = "previous-boot"
			case "root":
				disk.Root = "other-root"
			}
			raw, _ = json.Marshal(disk)
			if action == "corrupt" {
				raw = []byte("{")
			}
			if err := os.WriteFile(c.path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			next := openSettled(dir, cacheDir)
			called := false
			stale, reason := next.IsStale(s, func(discovery.Session) (bool, string) {
				called = true
				return false, "verified"
			})
			if stale || reason == "verified-cached" || !called {
				t.Fatalf("bad cache reused: %v %s called=%v", stale, reason, called)
			}
		})
	}
}

func TestCachePruning(t *testing.T) {
	_, s, c := dummyFixture(t)
	c.IsStale(s, alwaysFresh)
	if len(c.entries) != 1 {
		t.Fatal("not entered")
	}
	c.Prune([]discovery.Session{})
	if len(c.entries) != 0 {
		t.Fatal("session not pruned")
	}
}

func TestCacheDoesNotRememberUnstableCheck(t *testing.T) {
	_, s, c := dummyFixture(t)
	// Change metadata between the pre-check fingerprint and full verification.
	c.SetNow(func() time.Time {
		info, err := os.Stat(s.SidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(s.SidecarPath, info.ModTime(), info.ModTime().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		return settledNow()
	})
	if stale, reason := c.IsStale(s, alwaysFresh); stale {
		t.Fatal(reason)
	}
	if len(c.entries) != 0 {
		t.Fatal("unstable check was cached")
	}
}

func TestCacheNonDatabaseSource(t *testing.T) {
	dir := t.TempDir()
	c := Open(dir, t.TempDir(), "test-boot")
	pbSession := discovery.Session{PBPath: filepath.Join(dir, "legacy.pb")}
	called := false
	c.IsStale(pbSession, func(discovery.Session) (bool, string) {
		called = true
		return false, "legacy"
	})
	if !called {
		t.Fatal("legacy .pb bypassed callback")
	}
	if len(c.entries) != 0 {
		t.Fatal("legacy .pb entered sqlite cache")
	}
}

func TestSourceFingerprintNeedsNoSidecar(t *testing.T) {
	_, s, _ := dummyFixture(t)
	if err := os.Remove(s.SidecarPath); err != nil {
		t.Fatal(err)
	}
	files, ok := SourceFingerprint(s.PBPath)
	if !ok || !files.Source.Exists || files.Sidecar.Exists {
		t.Fatalf("source without a sidecar not fingerprinted: ok=%v files=%+v", ok, files)
	}
	if _, ok := Fingerprint(s); ok {
		t.Fatal("Fingerprint accepted a missing sidecar")
	}
}

func TestCacheReusesVerificationAcrossEmptyWALChurn(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}]}`)
	root := t.TempDir()
	s := discovery.Session{
		CascadeID: id, PBPath: filepath.Join(root, id+".db"),
		SidecarPath: filepath.Join(root, id+".trajectory.json"),
	}
	db := testfixture.Source(t, s.PBPath, raw)
	snapshot, err := completeness.ReadSnapshot(t.Context(), s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	attestation, result := snapshot.VerifyResponses(raw, raw)
	if result.State != completeness.Verified {
		t.Fatal(result)
	}
	if err := cache.Write(s.SidecarPath, &daemon.Trajectory{SourcePath: s.PBPath, RawJSON: raw, Verification: attestation}); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	walPath := s.PBPath + "-wal"
	if _, err := os.Stat(walPath); !os.IsNotExist(err) {
		t.Fatalf("WAL before verification: %v, want not exist", err)
	}
	c := openSettled(root, t.TempDir())
	if stale, reason := c.IsStale(s, session.IsStale); stale {
		t.Fatalf("initial verification: %s", reason)
	}
	if info, err := os.Stat(walPath); err != nil || info.Size() != 0 {
		t.Fatalf("verification did not leave an empty WAL: %v, %v", info, err)
	}
	if files, ok := SourceFingerprint(s.PBPath); !ok || !files.WAL.Exists || files.WALIndex == "" {
		t.Fatalf("read did not create a WAL and valid index: %+v", files)
	}
	for _, walPresent := range []bool{true, false, true, false} {
		if walPresent {
			if err := os.WriteFile(walPath, nil, 0600); err != nil {
				t.Fatal(err)
			}
		} else {
			for _, path := range []string{walPath, s.PBPath + "-shm"} {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
		}
		if stale, reason := c.IsStale(s, session.IsStale); stale || reason != "verified-cached" {
			t.Errorf("unchanged verification with WAL present=%v: stale=%v reason=%s", walPresent, stale, reason)
		}
	}
	if reused, checked := c.Stats(); reused != 4 || checked != 1 {
		t.Errorf("verification stats: reused=%d checked=%d, want 4 and 1", reused, checked)
	}

	// Publish a commit just after another verifier reads the old content.
	// Its result must not be admitted, and the old cached result must miss.
	changed := testfixture.Message(t, "gemini_coder.Step", []byte(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"changed"}}`))
	concurrent := openSettled(root, t.TempDir())
	checkWithCommit := func(s discovery.Session) (bool, string) {
		stale, reason := session.IsStale(s)
		writer, err := sql.Open("sqlite", s.PBPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { writer.Close() })
		writer.SetMaxOpenConns(1)
		testfixture.Exec(t, writer, "PRAGMA wal_autocheckpoint=0")
		testfixture.Exec(t, writer, "UPDATE steps SET step_payload=?", testfixture.Binary(t, changed.ProtoReflect()))
		return stale, reason
	}
	if stale, reason := concurrent.IsStale(s, checkWithCommit); stale {
		t.Fatalf("verification before the commit: %s", reason)
	}
	if len(concurrent.entries) != 0 {
		t.Fatal("cached a verification while the WAL gained frames")
	}
	if info, err := os.Stat(walPath); err != nil || info.Size() == 0 {
		t.Fatalf("commit did not publish frames: %v, %v", info, err)
	}
	if stale, reason := c.IsStale(s, session.IsStale); !stale || reason != "persisted source content changed" {
		t.Fatalf("verification after the commit: stale=%v reason=%s", stale, reason)
	}
}

// walFixture replaces the fixture's source with a real WAL-mode database that a
// writer keeps open with automatic checkpoints off, the state of a session agy
// has open: its WAL keeps frames and -shm holds the published WAL-index header.
func walFixture(t *testing.T) (discovery.Session, *Cache, *sql.DB) {
	t.Helper()
	_, s, c := dummyFixture(t)
	if err := os.Remove(s.PBPath); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0", "CREATE TABLE steps(idx INTEGER)", "INSERT INTO steps VALUES(0)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(s.PBPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture WAL has no frames: %v", err)
	}
	return s, c, db
}

func shmHeader(t *testing.T, s discovery.Session) []byte {
	t.Helper()
	f, err := os.Open(s.PBPath + "-shm")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := make([]byte, 2*walIndexHeaderSize)
	if _, err := f.ReadAt(b, 0); err != nil {
		t.Fatal(err)
	}
	return b
}

func writeShmHeader(t *testing.T, s discovery.Session, b []byte) {
	t.Helper()
	f, err := os.OpenFile(s.PBPath+"-shm", os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(b, 0); err != nil {
		t.Fatal(err)
	}
}

// A session agy has open, with frames in its WAL and nothing changing, is
// checked once and then reused while the database, WAL and published
// WAL-index header are unchanged. The real SQLite header also proves the
// header checksum is read correctly: a header that failed it would leave the
// session checked on every lookup.
func TestCacheReusesOpenSessionWhileWALIndexUnchanged(t *testing.T) {
	s, c, db := walFixture(t)
	if files, ok := Fingerprint(s); !ok || files.WALIndex == "" {
		t.Fatalf("real WAL-index header not read: ok=%v files=%+v", ok, files)
	}
	calls := 0
	check := func(discovery.Session) (bool, string) {
		calls++
		return false, "verified"
	}
	for range 4 {
		if stale, _ := c.IsStale(s, check); stale {
			t.Fatal("stale")
		}
	}
	if reused, checked := c.Stats(); reused != 3 || checked != 1 || calls != 1 {
		t.Fatalf("open, unchanged session not reused: reused=%d checked=%d calls=%d", reused, checked, calls)
	}
	// An entry saved by an earlier build, without the header, is not reused.
	entry := c.entries[s.PBPath]
	entry.Files.WALIndex = ""
	c.entries[s.PBPath] = entry
	if _, reason := c.IsStale(s, check); reason != "verified" || calls != 2 {
		t.Fatalf("entry without the header reused: reason=%s calls=%d", reason, calls)
	}
	// A commit is checked in full.
	if _, err := db.Exec("INSERT INTO steps VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	if _, reason := c.IsStale(s, check); reason != "verified" || calls != 3 {
		t.Fatalf("commit not checked: reason=%s calls=%d", reason, calls)
	}
}

// A commit stalled after writing its WAL frames and before publishing them
// (agy-reader#8k4s): a check in the gap verifies the previous content under the
// new WAL size and mtime. That result is never reused. While the writer lives,
// it publishes the commit by changing only the WAL-index header; if it dies
// first, the next connection to open the database rebuilds the index from the
// WAL and makes the commit visible with no change on disk at all.
//
// SQLite cannot be paused at that point from a test, so the stall is
// reproduced with real files: the test commits a row, then writes the header
// from before the commit back into -shm. Readers then see exactly the stalled
// state, the new frames in the WAL but not yet visible. A copy of those files
// with no connection open stands for a writer that died in the gap.
//
// The stall is reproduced twice: after earlier commits, and as the first
// commit in a new WAL, when the published header has no frames and no salts.
func TestCacheNeverReusesAcrossAStalledCommit(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(map[bool]string{false: "after-earlier-commits", true: "first-commit-in-new-wal"}[fresh], func(t *testing.T) {
			stalledCommit(t, fresh)
		})
	}
}

func stalledCommit(t *testing.T, freshWAL bool) {
	s, c, db := walFixture(t)
	if freshWAL {
		// Closing the last connection checkpoints and removes the WAL; the
		// next writer starts a new one.
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		var err error
		if db, err = sql.Open("sqlite", s.PBPath); err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		var n int
		if err := db.QueryRow("PRAGMA wal_autocheckpoint=0").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT count(*) FROM steps").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(s.PBPath + "-wal"); err != nil || info.Size() != 0 {
			t.Fatalf("new WAL not empty: %v", err)
		}
	}
	before := shmHeader(t, s)
	if _, err := db.Exec("INSERT INTO steps VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	published := shmHeader(t, s)
	if bytes.Equal(before, published) {
		t.Fatal("commit did not change the WAL-index header")
	}
	writeShmHeader(t, s, before)
	// The sidecar is verified for the content before the commit: the
	// newest visible step is 0.
	check := func(s discovery.Session) (bool, string) {
		reader, err := sql.Open("sqlite", "file:"+s.PBPath+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		var newest int
		if err := reader.QueryRow("SELECT max(idx) FROM steps").Scan(&newest); err != nil {
			t.Fatal(err)
		}
		if newest != 0 {
			return true, "content-changed"
		}
		return false, "verified"
	}
	for range 2 {
		if stale, reason := c.IsStale(s, check); stale || reason != "verified" {
			t.Fatalf("stalled commit: stale=%v reason=%s, want the previous content checked in full", stale, reason)
		}
	}
	if len(c.entries) != 0 {
		t.Fatalf("result remembered during a stalled commit: %+v", c.entries)
	}
	// A writer that died in the gap: a fresh reader recovers the commit.
	dir := t.TempDir()
	crashed := discovery.Session{PBPath: filepath.Join(dir, "session.db"), SidecarPath: s.SidecarPath}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(s.PBPath + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crashed.PBPath+suffix, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if stale, reason := check(crashed); !stale {
		t.Fatalf("a fresh reader did not recover the unpublished commit: %s", reason)
	}
	// While the writer lives, publishing the commit is seen.
	writeShmHeader(t, s, published)
	if stale, reason := c.IsStale(s, check); !stale || reason != "content-changed" {
		t.Fatalf("published commit missed: stale=%v reason=%s", stale, reason)
	}
}

// testWALIndex builds both copies of a valid WAL-index header.
func testWALIndex(iChange uint32) []byte {
	h := make([]byte, walIndexHeaderSize)
	binary.NativeEndian.PutUint32(h[0:], walIndexVersion)
	binary.NativeEndian.PutUint32(h[8:], iChange)
	h[walIndexIsInit] = 1
	binary.NativeEndian.PutUint16(h[14:], 4096)
	binary.NativeEndian.PutUint32(h[16:], 3) // mxFrame
	s1, s2 := walIndexHeaderChecksum(h[:walIndexChecksum])
	binary.NativeEndian.PutUint32(h[walIndexChecksum:], s1)
	binary.NativeEndian.PutUint32(h[walIndexChecksum+4:], s2)
	return append(h, h...)
}

// testWAL builds a WAL file whose header carries salts and which holds the
// three frames testWALIndex publishes, followed by after.
func testWAL(salts string, after []byte) []byte {
	wal := make([]byte, walHeaderSize+3*(4096+walFrameHeaderSize))
	copy(wal[walHeaderSalt:walHeaderSalt+8], salts)
	return append(wal, after...)
}

// A change to the WAL-index header alone, with the database and WAL files
// untouched, forces a full check; rewriting the same header does not.
func TestCacheRechecksWhenOnlyWALIndexHeaderChanges(t *testing.T) {
	_, s, c := dummyFixture(t)
	if err := os.WriteFile(s.PBPath+"-wal", testWAL("cursalts", nil), 0600); err != nil {
		t.Fatal(err)
	}
	writeShmHeader(t, s, testWALIndex(1))
	c.IsStale(s, alwaysFresh)
	writeShmHeader(t, s, testWALIndex(1))
	if _, reason := c.IsStale(s, alwaysFresh); reason != "verified-cached" {
		t.Fatalf("unchanged header not reused: %s", reason)
	}
	writeShmHeader(t, s, testWALIndex(2))
	if _, reason := c.IsStale(s, alwaysFresh); reason != "verified" {
		t.Fatalf("changed header reused: %s", reason)
	}
}

func TestCacheRechecksWhenEmptyWALHasUnexpectedIndex(t *testing.T) {
	_, s, c := dummyFixture(t)
	c.IsStale(s, alwaysFresh)
	walPath := s.PBPath + "-wal"
	if err := os.WriteFile(walPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// A non-pristine but valid header remains part of the comparison,
	// even when the WAL is empty.
	writeShmHeader(t, s, testWALIndex(1))
	if _, reason := c.IsStale(s, alwaysFresh); reason != "verified" {
		t.Fatalf("unexpected WAL-index header reused: %s", reason)
	}
	writeShmHeader(t, s, testWALIndex(2))
	if _, reason := c.IsStale(s, alwaysFresh); reason != "verified" {
		t.Fatalf("changed WAL-index header reused: %s", reason)
	}
	// A torn index left after WAL removal must not match the cached
	// state in which neither file existed.
	if err := os.Remove(walPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.PBPath + "-shm"); err != nil {
		t.Fatal(err)
	}
	c.IsStale(s, alwaysFresh)
	torn := testWALIndex(1)
	copy(torn[walIndexHeaderSize:], testWALIndex(2))
	writeShmHeader(t, s, torn)
	if _, reason := c.IsStale(s, alwaysFresh); reason != "verified" {
		t.Fatalf("torn WAL-index header without a WAL reused: %s", reason)
	}
}

// A frame after the published ones that carries the salts of the WAL file's
// own header is a commit not yet published, or one whose writer died before
// publishing it, so the header is not trusted. That includes the first commit
// in a new WAL, before the published header has any salts. A frame left over
// from before the WAL was restarted carries older salts and does not count.
func TestWALIndexDistrustsUnpublishedFrames(t *testing.T) {
	frame := func(salts string) []byte {
		f := make([]byte, walFrameHeaderSize)
		copy(f[8:16], salts)
		return f
	}
	// A new WAL: nothing published yet, so mxFrame, szPage and the salts in
	// the WAL-index header are zero.
	fresh := testWALIndex(1)
	for _, h := range [][]byte{fresh, fresh[walIndexHeaderSize:]} {
		binary.NativeEndian.PutUint16(h[14:], 0)
		binary.NativeEndian.PutUint32(h[16:], 0)
		s1, s2 := walIndexHeaderChecksum(h[:walIndexChecksum])
		binary.NativeEndian.PutUint32(h[walIndexChecksum:], s1)
		binary.NativeEndian.PutUint32(h[walIndexChecksum+4:], s2)
	}
	freshWAL := make([]byte, walHeaderSize)
	copy(freshWAL[walHeaderSalt:], "newsalts")
	for name, tc := range map[string]struct {
		shm, wal []byte
		trusted  bool
	}{
		"no-frame-after": {testWALIndex(1), testWAL("cursalts", nil), true},
		"leftover-frame": {testWALIndex(1), testWAL("cursalts", frame("oldsalts")), true},
		"current-frame":  {testWALIndex(1), testWAL("cursalts", frame("cursalts")), false},
		"partial-frame":  {testWALIndex(1), testWAL("cursalts", frame("cursalts")[:10]), false},
		"partial-header": {testWALIndex(1), make([]byte, 10), false},
		"empty-new-wal":  {fresh, nil, true},
		"first-commit":   {fresh, append(freshWAL, frame("newsalts")...), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, s, _ := dummyFixture(t)
			writeShmHeader(t, s, tc.shm)
			if err := os.WriteFile(s.PBPath+"-wal", tc.wal, 0600); err != nil {
				t.Fatal(err)
			}
			if files, _ := Fingerprint(s); (files.WALIndex != "") != tc.trusted {
				t.Fatalf("header trusted=%v, want %v", files.WALIndex != "", tc.trusted)
			}
		})
	}
}

// Without a WAL-index header to trust, the cache falls back to reusing a
// result only while the WAL and journal are empty.
func TestCacheFallsBackWithoutReadableWALIndex(t *testing.T) {
	torn := testWALIndex(1)
	copy(torn[walIndexHeaderSize:], testWALIndex(2))
	badChecksum := testWALIndex(1)
	badChecksum[walIndexChecksum]++
	badChecksum[walIndexHeaderSize+walIndexChecksum]++
	uninitialized := testWALIndex(1)
	uninitialized[walIndexIsInit], uninitialized[walIndexHeaderSize+walIndexIsInit] = 0, 0
	for name, shm := range map[string][]byte{
		"no-shm":          nil,
		"short-shm":       testWALIndex(1)[:walIndexHeaderSize+8],
		"copies-differ":   torn,
		"bad-checksum":    badChecksum,
		"not-initialized": uninitialized,
	} {
		t.Run(name, func(t *testing.T) {
			_, s, c := dummyFixture(t)
			if shm != nil {
				writeShmHeader(t, s, shm)
			}
			if files, _ := Fingerprint(s); files.WALIndex != "" {
				t.Fatalf("header trusted: %s", files.WALIndex)
			}
			// An empty WAL is still reused.
			if err := os.WriteFile(s.PBPath+"-wal", nil, 0600); err != nil {
				t.Fatal(err)
			}
			c.IsStale(s, alwaysFresh)
			if _, reason := c.IsStale(s, alwaysFresh); reason != "verified-cached" {
				t.Fatalf("empty WAL not reused: %s", reason)
			}
			// A WAL with frames is checked on every lookup.
			if err := os.WriteFile(s.PBPath+"-wal", []byte("frames"), 0600); err != nil {
				t.Fatal(err)
			}
			c.ResetStats()
			for range 3 {
				c.IsStale(s, alwaysFresh)
			}
			if reused, checked := c.Stats(); reused != 0 || checked != 3 || len(c.entries) != 0 {
				t.Fatalf("WAL frames reused without a header: reused=%d checked=%d entries=%d", reused, checked, len(c.entries))
			}
		})
	}
}

// The same holds for a rollback journal with content: a check during a
// rollback-mode commit is not remembered.
func TestCacheRechecksWhileJournalHasContent(t *testing.T) {
	_, s, c := dummyFixture(t)
	if err := os.WriteFile(s.PBPath+"-journal", []byte("journal content"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		c.IsStale(s, alwaysFresh)
	}
	if reused, checked := c.Stats(); reused != 0 || checked != 3 || len(c.entries) != 0 {
		t.Fatalf("result reused while the journal has content: reused=%d checked=%d entries=%d", reused, checked, len(c.entries))
	}
}

func TestLegacyCacheReuseAndInvalidation(t *testing.T) {
	for _, change := range []string{"source", "sidecar", "expiry", "migration", "profile"} {
		t.Run(change, func(t *testing.T) {
			dir, s, c := dummyFixture(t)
			old := s.PBPath
			s.PBPath = filepath.Join(dir, "session.pb")
			if err := os.Rename(old, s.PBPath); err != nil {
				t.Fatal(err)
			}
			calls := 0
			check := func(discovery.Session) (bool, string) { calls++; return false, "verified" }
			c.IsStale(s, check)
			for range 10 {
				c.IsStale(s, check)
			}
			if calls != 1 {
				t.Fatalf("idle legacy rechecked %d times", calls)
			}
			if err := c.Save(); err != nil {
				t.Fatal(err)
			}
			c = openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
			c.IsStale(s, check)
			if calls != 1 {
				t.Fatal("legacy restart lost valid reuse")
			}
			switch change {
			case "source", "sidecar":
				path := s.PBPath
				if change == "sidecar" {
					path = s.SidecarPath
				}
				info, _ := os.Stat(path)
				raw, _ := os.ReadFile(path)
				raw[0] ^= 1
				// Atomic replacement preserves size/mtime but must invalidate by inode.
				if err := os.WriteFile(path+".new", raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path+".new", info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path+".new", path); err != nil {
					t.Fatal(err)
				}
			case "expiry":
				now := c.entries[s.PBPath].CheckedAt.Add(MaxLifetime)
				c.SetNow(func() time.Time { return now })
			case "migration":
				if err := os.WriteFile(old, []byte("SQLite migration"), 0600); err != nil {
					t.Fatal(err)
				}
			case "profile":
				raw, _ := os.ReadFile(c.path)
				var disk DiskCache
				if err := json.Unmarshal(raw, &disk); err != nil {
					t.Fatal(err)
				}
				disk.Profile = "prior legacy profile"
				raw, _ = json.Marshal(disk)
				if err := os.WriteFile(c.path, raw, 0600); err != nil {
					t.Fatal(err)
				}
				c = openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
			}
			c.IsStale(s, check)
			if calls != 2 {
				t.Fatal("legacy change reused old result")
			}
			if change == "migration" && len(c.entries) != 0 {
				t.Fatal("migrated source recached")
			}
		})
	}
}

// testSeededEmptyWALIndex builds a valid WAL-index header with zero frames and
// zero iChange, carrying only fresh aSalt bytes as SQLite writes for a TRUNCATE
// checkpoint of an empty WAL.
func testSeededEmptyWALIndex(salt2 uint32) []byte {
	h := make([]byte, walIndexHeaderSize)
	binary.NativeEndian.PutUint32(h[0:], walIndexVersion)
	h[walIndexIsInit] = 1
	copy(h[32:36], []byte{0, 0, 0, 1})
	binary.LittleEndian.PutUint32(h[36:40], salt2)
	s1, s2 := walIndexHeaderChecksum(h[:walIndexChecksum])
	binary.NativeEndian.PutUint32(h[walIndexChecksum:], s1)
	binary.NativeEndian.PutUint32(h[walIndexChecksum+4:], s2)
	return append(h, h...)
}

func TestCacheReusesVerificationAcrossSeededEmptyWALIndex(t *testing.T) {
	_, s, c := dummyFixture(t)
	c.IsStale(s, alwaysFresh)
	walPath := s.PBPath + "-wal"
	if err := os.WriteFile(walPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	writeShmHeader(t, s, testSeededEmptyWALIndex(0x56193b3b))
	if stale, reason := c.IsStale(s, alwaysFresh); stale || reason != "verified-cached" {
		t.Fatalf("empty WAL with freshly seeded salt was not reused: stale=%v reason=%s", stale, reason)
	}
	// A second reopen with a different random salt2 must also reuse.
	writeShmHeader(t, s, testSeededEmptyWALIndex(0x04c0c85d))
	if stale, reason := c.IsStale(s, alwaysFresh); stale || reason != "verified-cached" {
		t.Fatalf("empty WAL with rotated random salt2 was not reused: stale=%v reason=%s", stale, reason)
	}
}

// SQLite itself writes the salts, and a WAL that held a commit never looks
// pristine again, even after the same checkpoint empties it.
func TestSeededWALIndexFromSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; CREATE TABLE t(a)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	quiet, ok := NormalizedSourceFingerprint(path)
	if !ok {
		t.Fatal("no fingerprint of the closed database")
	}
	if db, err = sql.Open("sqlite", path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	testfixture.Exec(t, db, "PRAGMA wal_checkpoint(TRUNCATE)")
	header, pristine := walIndexHeader(path)
	if !pristine || len(header) != 2*walIndexHeaderSize || header[2*walIndexSalt:2*walIndexChecksum] == strings.Repeat("0", 16) {
		t.Fatalf("checkpoint of an empty WAL: pristine=%v header=%s", pristine, header)
	}
	if files, ok := NormalizedSourceFingerprint(path); !ok || files != quiet {
		t.Fatalf("empty WAL changed the normalized fingerprint: %v %+v", ok, files)
	}
	testfixture.Exec(t, db, "INSERT INTO t VALUES(1); PRAGMA wal_checkpoint(TRUNCATE)")
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() != 0 {
		t.Fatalf("WAL not truncated: %v, %v", info, err)
	}
	if header, pristine := walIndexHeader(path); header == "" || pristine {
		t.Fatalf("a truncated WAL that held a commit: pristine=%v header=%s", pristine, header)
	}
}
