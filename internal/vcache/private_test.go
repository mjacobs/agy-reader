//go:build linux

package vcache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const privateTestID = "11111111-1111-4111-8111-111111111111"

func privateTestPayload(text string) []byte {
	return []byte(`{"cascadeId":"` + privateTestID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"` + text + `"}}]}`)
}

func makeWALFixture(t *testing.T, withSidecar bool) (string, discovery.Session) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", privateTestID+".db")
	sidecarPath := filepath.Join(root, "conversations", privateTestID+".trajectory.json")
	raw := privateTestPayload("current")
	db := testfixture.Source(t, dbPath, raw)
	if withSidecar {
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
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return root, discovery.Session{
		CascadeID:   privateTestID,
		PBPath:      dbPath,
		SidecarPath: sidecarPath,
		Bucket:      "conversations",
		ModTime:     info.ModTime(),
	}
}

func TestQuietImageOutcomes(t *testing.T) {
	_, s := makeWALFixture(t, false)
	settled := time.Now().Add(SettleWindow + time.Second)

	// 1. Cleanly closed WAL-format settled source -> Private.
	img, out := QuietImage(s.PBPath, settled, PrivateSnapshotMax)
	if out != Private || len(img) < sqliteHeaderSize {
		t.Fatalf("quiet WAL settled: outcome=%v len=%d, want Private", out, len(img))
	}

	// 2. Unsettled WAL-format source -> Unsettled.
	files, ok := SourceFingerprint(s.PBPath)
	if !ok {
		t.Fatal("SourceFingerprint failed")
	}
	unsettled := time.Unix(0, files.Source.Ctime)
	if img, out := QuietImage(s.PBPath, unsettled, PrivateSnapshotMax); out != Unsettled || img != nil {
		t.Fatalf("unsettled WAL: outcome=%v len=%d, want Unsettled", out, len(img))
	}

	// 3. Over size cap -> NotEligible.
	if _, out := QuietImage(s.PBPath, settled, int64(len(img)-1)); out != NotEligible {
		t.Fatalf("over size cap: outcome=%v, want NotEligible", out)
	}

	// 4. Empty WAL + pristine index (left by a live RO reader) -> Private.
	if _, err := completeness.ReadSyncSnapshot(t.Context(), s.PBPath); err != nil {
		t.Fatal(err)
	}
	settledAfterRO := time.Now().Add(SettleWindow + time.Second)
	if img, out := QuietImage(s.PBPath, settledAfterRO, PrivateSnapshotMax); out != Private || len(img) == 0 {
		t.Fatalf("empty WAL + index settled: outcome=%v, want Private", out)
	}

	// 5. WAL with content -> NotEligible.
	if err := os.WriteFile(s.PBPath+"-wal", make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := QuietImage(s.PBPath, settledAfterRO, PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("non-empty WAL: outcome=%v, want NotEligible", out)
	}
	_ = os.Remove(s.PBPath + "-wal")
	_ = os.Remove(s.PBPath + "-shm")

	// 6. Rollback journal with content -> NotEligible.
	if err := os.WriteFile(s.PBPath+"-journal", []byte("journal bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := QuietImage(s.PBPath, settledAfterRO, PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("non-empty journal: outcome=%v, want NotEligible", out)
	}
	_ = os.Remove(s.PBPath + "-journal")

	// 7. Rollback-format database (settled and unsettled) -> NotEligible.
	rbPath := filepath.Join(t.TempDir(), "rollback.db")
	rbDB := testfixture.Source(t, rbPath, privateTestPayload("rollback"))
	if err := rbDB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, out := QuietImage(rbPath, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("settled rollback DB: outcome=%v, want NotEligible", out)
	}
	rbFiles, _ := SourceFingerprint(rbPath)
	if _, out := QuietImage(rbPath, time.Unix(0, rbFiles.Source.Ctime), PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("unsettled rollback DB: outcome=%v, want NotEligible", out)
	}

	// 8. Non-database bytes and short header -> NotEligible.
	nonDB := filepath.Join(t.TempDir(), "junk.db")
	if err := os.WriteFile(nonDB, make([]byte, 200), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := QuietImage(nonDB, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("non-database bytes: outcome=%v, want NotEligible", out)
	}
	shortDB := filepath.Join(t.TempDir(), "short.db")
	if err := os.WriteFile(shortDB, []byte("SQLite format 3\x00\x10\x00\x02\x02"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := QuietImage(shortDB, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("short header: outcome=%v, want NotEligible", out)
	}
}

func TestQuietImageSeamsDetectConcurrentChanges(t *testing.T) {
	settled := time.Now().Add(SettleWindow + time.Second)

	t.Run("beforeRead creates empty WAL and index", func(t *testing.T) {
		_, s := makeWALFixture(t, false)
		oldBefore := beforePrivateRead
		beforePrivateRead = func(path string) {
			if path == s.PBPath {
				_, _ = completeness.ReadSyncSnapshot(t.Context(), path)
			}
		}
		t.Cleanup(func() { beforePrivateRead = oldBefore })
		if img, out := QuietImage(s.PBPath, settled, PrivateSnapshotMax); out != Unsettled || img != nil {
			t.Fatalf("beforeRead WAL creation: outcome=%v, want Unsettled", out)
		}
	})

	t.Run("afterRead modifies file metadata", func(t *testing.T) {
		_, s := makeWALFixture(t, false)
		oldAfter := afterPrivateRead
		afterPrivateRead = func(path string) {
			if path == s.PBPath {
				info, err := os.Stat(path)
				if err == nil {
					_ = os.Chmod(path, info.Mode().Perm()^0o040)
				}
			}
		}
		t.Cleanup(func() { afterPrivateRead = oldAfter })
		if img, out := QuietImage(s.PBPath, settled, PrivateSnapshotMax); out != Unsettled || img != nil {
			t.Fatalf("afterRead chmod: outcome=%v, want Unsettled", out)
		}
	})
}

func TestCacheDeferralCapResetPruneAndDarwinMode(t *testing.T) {
	root, s := makeWALFixture(t, true)
	files, ok := SourceFingerprint(s.PBPath)
	if !ok {
		t.Fatal("SourceFingerprint failed")
	}
	unsettledNow := time.Unix(0, files.Source.Ctime)
	settledNow := unsettledNow.Add(SettleWindow + time.Second)

	c := Open(root, t.TempDir(), "test-boot")
	c.SetNow(func() time.Time { return unsettledNow })

	// 1. Three consecutive deferrals; fourth uses live read and resets count.
	for i := 1; i <= 3; i++ {
		c.ResetStats()
		status, _ := c.Check(s, session.IsStaleWith)
		if status != CheckDeferred {
			t.Fatalf("poll %d status = %v, want CheckDeferred", i, status)
		}
		reused, checked, priv, def := c.DetailedStats()
		if reused != 0 || checked != 0 || priv != 0 || def != 1 {
			t.Fatalf("poll %d stats = (%d,%d,%d,%d), want (0,0,0,1)", i, reused, checked, priv, def)
		}
		if c.deferrals[s.PBPath] != i {
			t.Fatalf("poll %d deferrals = %d, want %d", i, c.deferrals[s.PBPath], i)
		}
	}
	// Fourth check uses live read (note live read leaves empty -wal/-shm).
	c.ResetStats()
	status, reason := c.Check(s, session.IsStaleWith)
	if status != CheckFresh {
		t.Fatalf("fourth poll status = %v (%s), want CheckFresh", status, reason)
	}
	reused, checked, priv, def := c.DetailedStats()
	if reused != 0 || checked != 1 || priv != 0 || def != 0 {
		t.Fatalf("fourth poll stats = (%d,%d,%d,%d), want (0,1,0,0)", reused, checked, priv, def)
	}
	if c.deferrals[s.PBPath] != 0 {
		t.Fatalf("deferral count not reset after fourth check: %d", c.deferrals[s.PBPath])
	}
	_ = os.Remove(s.PBPath + "-wal")
	_ = os.Remove(s.PBPath + "-shm")

	// 2. A Private outcome between deferrals resets the count.
	for i := 0; i < 2; i++ {
		if st, _ := c.Check(s, session.IsStaleWith); st != CheckDeferred {
			t.Fatalf("expected deferred, got %v", st)
		}
	}
	if c.deferrals[s.PBPath] != 2 {
		t.Fatalf("deferrals = %d, want 2", c.deferrals[s.PBPath])
	}
	c.SetNow(func() time.Time { return settledNow })
	c.ResetStats()
	if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh {
		t.Fatalf("settled private check = %v (%s), want CheckFresh", st, r)
	}
	if c.deferrals[s.PBPath] != 0 {
		t.Fatalf("deferrals after private check = %d, want 0", c.deferrals[s.PBPath])
	}
	if _, _, priv, _ := c.DetailedStats(); priv != 1 {
		t.Fatalf("private stat = %d, want 1", priv)
	}

	// 3. Held-refusal re-read and expired check in same poll add at most 1.
	delete(c.entries, s.PBPath)
	c.SetNow(func() time.Time { return unsettledNow })
	c.ResetStats()
	poll := c.BeginPoll()
	if _, err := poll.ReadSourceDigest(s.PBPath); !errors.Is(err, ErrDeferred) {
		t.Fatalf("poll ReadSourceDigest err = %v, want ErrDeferred", err)
	}
	if st, _ := poll.Check(s, session.IsStaleWith); st != CheckDeferred {
		t.Fatalf("poll Check status = %v, want CheckDeferred", st)
	}
	if c.deferrals[s.PBPath] != 1 {
		t.Fatalf("same-poll deferrals = %d, want 1", c.deferrals[s.PBPath])
	}
	if _, _, _, def := c.DetailedStats(); def != 1 {
		t.Fatalf("same-poll deferred stat = %d, want 1", def)
	}

	// 4. Prune cleans up memory-only deferral count.
	c.Prune(nil)
	if len(c.deferrals) != 0 {
		t.Fatalf("Prune left deferrals: %v", c.deferrals)
	}

	// 5. No-boot cache (macOS mode: boot == "") takes a private snapshot once,
	// then reuses it in process; see TestEmptyBootReusesInProcess.
	_, s2 := makeWALFixture(t, true)
	darwinCache := Open(filepath.Dir(filepath.Dir(s2.PBPath)), "", "")
	darwinCache.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
	if st, _ := darwinCache.Check(s2, session.IsStaleWith); st != CheckFresh {
		t.Fatalf("darwin check = %v, want CheckFresh", st)
	}
	if r, chk, p, d := darwinCache.DetailedStats(); r != 0 || chk != 1 || p != 1 || d != 0 {
		t.Fatalf("darwin check stats = (%d,%d,%d,%d), want (0,1,1,0)", r, chk, p, d)
	}
	if _, err := os.Stat(s2.PBPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("darwin private check created WAL: %v", err)
	}
}

// agy-reader#wsqy: without a boot ID (macOS), a second check of the same
// unchanged files in one process reuses the first and copies nothing, nothing
// is written to disk, and any change to the files makes the next check a miss.
func TestEmptyBootReusesInProcess(t *testing.T) {
	root, s := makeWALFixture(t, true)
	cacheDir := t.TempDir()
	c := Open(root, cacheDir, "")
	c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
	copies := 0
	c.SetPrivateReadHooks(func(string) { copies++ }, nil)

	if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh {
		t.Fatalf("first check = %v (%s), want CheckFresh", st, r)
	}
	if r, chk, p, d := c.DetailedStats(); r != 0 || chk != 1 || p != 1 || d != 0 || copies != 1 {
		t.Fatalf("first check stats = (%d,%d,%d,%d) copies=%d, want (0,1,1,0) copies=1", r, chk, p, d, copies)
	}
	c.ResetStats()
	if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh || r != "verified-cached" {
		t.Fatalf("second check = %v (%s), want CheckFresh verified-cached", st, r)
	}
	if r, chk, p, d := c.DetailedStats(); r != 1 || chk != 0 || p != 0 || d != 0 || copies != 1 {
		t.Fatalf("second check stats = (%d,%d,%d,%d) copies=%d, want (1,0,0,0) copies=1", r, chk, p, d, copies)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(cacheDir); err != nil || len(entries) != 0 {
		t.Fatalf("empty boot ID wrote to the cache directory: %v %v", entries, err)
	}

	// Control: a metadata change (mtime here) makes the next check a miss.
	info, err := os.Stat(s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(s.PBPath, info.ModTime(), info.ModTime().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
	c.ResetStats()
	if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh {
		t.Fatalf("check after change = %v (%s), want CheckFresh", st, r)
	}
	if r, chk, p, _ := c.DetailedStats(); r != 0 || chk != 1 || p != 1 || copies != 2 {
		t.Fatalf("check after change stats = (%d,%d,%d) copies=%d, want a miss (0,1,1) copies=2", r, chk, p, copies)
	}
}

// olderSidecar returns a sidecar verified against an earlier transcript.
func olderSidecar(t *testing.T) []byte {
	t.Helper()
	oldPath := filepath.Join(t.TempDir(), privateTestID+".db")
	oldRaw := privateTestPayload("old")
	oldDB := testfixture.Source(t, oldPath, oldRaw)
	snap, err := completeness.ReadSnapshot(t.Context(), oldPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = oldDB.Close()
	att, res := snap.VerifyResponses(oldRaw, oldRaw)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses: %+v", res)
	}
	oldSidecar := strings.TrimSuffix(oldPath, ".db") + ".trajectory.json"
	if err := cache.Write(oldSidecar, &daemon.Trajectory{SourcePath: oldPath, RawJSON: oldRaw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(oldSidecar)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// replaceKeepingMtime writes content to a new file, gives it path's mtime and
// renames it over path, as a same-size rewrite that hides its mtime would.
func replaceKeepingMtime(t *testing.T, path string, content []byte) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".replacement"
	if err := os.WriteFile(tmp, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// agy-reader#wsqy: with an empty boot ID, reuse is invalidated as with one. A
// sidecar swapped for a stale one with its mtime restored is found stale, and
// a same-size rewrite of the source with its mtime restored is a miss.
func TestEmptyBootReuseInvalidation(t *testing.T) {
	t.Run("swapped sidecar", func(t *testing.T) {
		root, s := makeWALFixture(t, true)
		c := Open(root, "", "")
		c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
		if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh {
			t.Fatalf("first check = %v (%s), want CheckFresh", st, r)
		}
		replaceKeepingMtime(t, s.SidecarPath, olderSidecar(t))
		c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
		if st, r := c.Check(s, session.IsStaleWith); st != CheckStale {
			t.Fatalf("check after swapped sidecar = %v (%s), want CheckStale", st, r)
		}
	})
	t.Run("same-size source rewrite", func(t *testing.T) {
		root, s := makeWALFixture(t, true)
		c := Open(root, "", "")
		c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
		if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh {
			t.Fatalf("first check = %v (%s), want CheckFresh", st, r)
		}
		content, err := os.ReadFile(s.PBPath)
		if err != nil {
			t.Fatal(err)
		}
		replaceKeepingMtime(t, s.PBPath, content)
		c.SetNow(func() time.Time { return time.Now().Add(SettleWindow + time.Second) })
		c.ResetStats()
		if st, r := c.Check(s, session.IsStaleWith); st != CheckFresh || r == "verified-cached" {
			t.Fatalf("check after rewrite = %v (%s), want a fresh full check", st, r)
		}
		if reused, checked := c.Stats(); reused != 0 || checked != 1 {
			t.Fatalf("check after rewrite stats = (%d reused, %d checked), want a miss", reused, checked)
		}
	})
}

// Test 10: Cache compatibility (v3 cache without Read loads and is reused;
// entries with Read set round-trip; empty Read is omitted).
func TestCacheV3CompatibilityAndReadRoundTrip(t *testing.T) {
	dir, s, _ := dummyFixture(t)
	cacheDir := t.TempDir()
	c := openSettled(dir, cacheDir)

	files, ok := Fingerprint(s)
	if !ok {
		t.Fatal("Fingerprint failed")
	}
	checkedAt := time.Now().UTC().Truncate(time.Second)

	// Write a v3 cache file matching current main (no "Read" field in JSON).
	type legacyEntry struct {
		Files     Files
		CheckedAt time.Time
	}
	type legacyDiskCache struct {
		Version             int
		Profile, Boot, Root string
		Entries             map[string]legacyEntry
	}
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacyDisk := legacyDiskCache{
		Version: Version,
		Profile: cacheProfile,
		Boot:    "test-boot",
		Root:    absRoot,
		Entries: map[string]legacyEntry{
			s.PBPath: {Files: files, CheckedAt: checkedAt},
		},
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(legacyDisk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := Open(dir, cacheDir, "test-boot")
	loaded.SetNow(func() time.Time { return checkedAt.Add(time.Minute) })
	st, reason := loaded.Check(s, func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (bool, bool, string) {
		t.Fatal("legacy v3 cache entry should have been reused without calling check")
		return false, false, ""
	})
	if st != CheckFresh || reason != "verified-cached" {
		t.Fatalf("legacy v3 reuse = (%v, %q), want (CheckFresh, verified-cached)", st, reason)
	}
	if r, chk := loaded.Stats(); r != 1 || chk != 0 {
		t.Fatalf("legacy v3 stats = (%d,%d), want (1,0)", r, chk)
	}

	// Round-trip Entry.Read ("private", "live", and omitted when empty).
	loaded.entries[s.PBPath] = Entry{Files: files, CheckedAt: checkedAt, Read: "private"}
	loaded.entries[s.PBPath+".live"] = Entry{Files: files, CheckedAt: checkedAt, Read: "live"}
	loaded.entries[s.PBPath+".empty"] = Entry{Files: files, CheckedAt: checkedAt}
	loaded.dirty = true
	if err := loaded.Save(); err != nil {
		t.Fatal(err)
	}
	savedBytes, err := os.ReadFile(loaded.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(savedBytes), `"Read":"private"`) || !strings.Contains(string(savedBytes), `"Read":"live"`) {
		t.Fatalf("saved JSON missing Read values: %s", savedBytes)
	}
	var decoded struct {
		Entries map[string]map[string]any
	}
	if err := json.Unmarshal(savedBytes, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, hasRead := decoded.Entries[s.PBPath+".empty"]["Read"]; hasRead {
		t.Fatalf("empty Read was not omitted from JSON: %v", decoded.Entries[s.PBPath+".empty"])
	}

	reloaded := Open(dir, cacheDir, "test-boot")
	if got := reloaded.entries[s.PBPath].Read; got != "private" {
		t.Fatalf("reloaded Read for private = %q, want private", got)
	}
	if got := reloaded.entries[s.PBPath+".live"].Read; got != "live" {
		t.Fatalf("reloaded Read for live = %q, want live", got)
	}
	if got := reloaded.entries[s.PBPath+".empty"].Read; got != "" {
		t.Fatalf("reloaded Read for empty = %q, want empty", got)
	}
}

func readProcVmHWMBytes(t *testing.T) int64 {
	t.Helper()
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			var kb int64
			if _, err := fmt.Sscanf(strings.TrimPrefix(line, "VmHWM:"), "%d kB", &kb); err == nil {
				return kb * 1024
			}
		}
	}
	return 0
}

// Regression test for agy-reader#gp4w: symlinked .db files resolve their target
// before inspecting -wal, -shm, and -journal companion files.
func TestQuietImageSymlinkHandling(t *testing.T) {
	actualDir := t.TempDir()
	actualDB := filepath.Join(actualDir, privateTestID+".db")
	raw := privateTestPayload("current")
	db := testfixture.Source(t, actualDB, raw)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDB := filepath.Join(convDir, privateTestID+".db")
	if err := os.Symlink(actualDB, linkDB); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	settled := time.Now().Add(SettleWindow + time.Second)
	// Cleanly closed symlinked WAL DB -> Private without touching either directory.
	img, out := QuietImage(linkDB, settled, PrivateSnapshotMax)
	if out != Private || len(img) < sqliteHeaderSize {
		t.Fatalf("cleanly closed symlinked WAL: outcome=%v len=%d, want Private", out, len(img))
	}
	for _, base := range []string{linkDB, actualDB} {
		for _, side := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(base + side); !os.IsNotExist(err) {
				t.Fatalf("unexpected %s%s after private check: %v", base, side, err)
			}
		}
	}

	// Open actualDB with autocheckpoint disabled and commit a step change in actualDB-wal.
	wdb, err := sql.Open("sqlite", actualDB)
	if err != nil {
		t.Fatal(err)
	}
	wdb.SetMaxOpenConns(1)
	testfixture.Exec(t, wdb, "PRAGMA wal_autocheckpoint=0")
	updated := privateTestPayload("updated-in-wal")
	m := testfixture.Message(t, "gemini_coder.Trajectory", updated).ProtoReflect()
	steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
	testfixture.Exec(t, wdb, "UPDATE steps SET step_payload=? WHERE idx=0", testfixture.Binary(t, steps.Get(0).Message()))
	t.Cleanup(func() { _ = wdb.Close() })

	if _, out := QuietImage(linkDB, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("symlinked DB with uncheckpointed target WAL: outcome=%v, want NotEligible", out)
	}
	snap, mode, err := ReadSnapshot(t.Context(), linkDB, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax)
	if err != nil {
		t.Fatalf("ReadSnapshot symlinked WAL: %v", err)
	}
	if mode != "live" {
		t.Fatalf("ReadSnapshot mode = %q, want live", mode)
	}
	liveActual, err := completeness.ReadSyncSnapshot(t.Context(), actualDB)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Digest != liveActual.Digest {
		t.Fatalf("symlinked ReadSnapshot digest %s != actual %s", snap.Digest, liveActual.Digest)
	}
	_ = wdb.Close()

	// Broken symlink -> SourceFingerprint false, QuietImage NotEligible, live ReadSnapshot fails.
	broken := filepath.Join(convDir, "broken.db")
	if err := os.Symlink(filepath.Join(actualDir, "missing.db"), broken); err != nil {
		t.Fatal(err)
	}
	if _, ok := SourceFingerprint(broken); ok {
		t.Fatal("SourceFingerprint succeeded on broken symlink")
	}
	if _, out := QuietImage(broken, settled, PrivateSnapshotMax); out != NotEligible {
		t.Fatalf("broken symlink QuietImage = %v, want NotEligible", out)
	}
	if _, mode, err := ReadSnapshot(t.Context(), broken, settled, PrivateSnapshotMax); err == nil || mode != "live" {
		t.Fatalf("broken symlink ReadSnapshot = (mode=%q, err=%v), want live error", mode, err)
	}

	// Swapping symlink target during beforePrivateRead -> Unsettled.
	otherDB := filepath.Join(actualDir, "other.db")
	odb := testfixture.Source(t, otherDB, privateTestPayload("other"))
	testfixture.Exec(t, odb, "PRAGMA journal_mode=WAL")
	_ = odb.Close()
	oldBefore := beforePrivateRead
	beforePrivateRead = func(path string) {
		if path == linkDB {
			_ = os.Remove(linkDB)
			_ = os.Symlink(otherDB, linkDB)
		}
	}
	t.Cleanup(func() { beforePrivateRead = oldBefore })
	if img, out := QuietImage(linkDB, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax); out != Unsettled || img != nil {
		t.Fatalf("raced symlink swap: outcome=%v, want Unsettled", out)
	}
}

// Regression test for agy-reader#rcs4: rollback-format databases must be rejected
// after reading only the 100-byte header, without reading/allocating the whole file.
func TestQuietImageSkipsFullReadForRollbackFormat(t *testing.T) {
	root := t.TempDir()
	rbPath := filepath.Join(root, "conversations", privateTestID+".db")
	sidecarPath := filepath.Join(root, "conversations", privateTestID+".trajectory.json")
	raw := privateTestPayload("rollback-large")
	db := testfixture.Source(t, rbPath, raw)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata(idx, data) VALUES (0, zeroblob(100663296))")
	snap, err := completeness.ReadSyncSnapshot(t.Context(), rbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatal(res)
	}
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: rbPath, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(rbPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 96<<20 {
		t.Fatalf("expected >= 96 MiB rollback DB, got %d", info.Size())
	}
	settled := time.Now().Add(SettleWindow + time.Second)

	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	img, out := QuietImage(rbPath, settled, PrivateSnapshotMax)
	runtime.ReadMemStats(&m1)
	if out != NotEligible || img != nil {
		t.Fatalf("QuietImage rollback = (%v, len=%d), want NotEligible", out, len(img))
	}
	if delta := m1.TotalAlloc - m0.TotalAlloc; delta >= 1<<20 {
		t.Fatalf("QuietImage on 96 MiB rollback DB allocated %d bytes, want < 1 MiB", delta)
	}

	// Verify macOS mode (boot == "") check falls back to live without full buffer allocation.
	s := discovery.Session{
		CascadeID:   privateTestID,
		PBPath:      rbPath,
		SidecarPath: sidecarPath,
		Bucket:      "conversations",
		ModTime:     info.ModTime(),
	}
	darwinCache := Open(root, "", "")
	darwinCache.SetNow(func() time.Time { return settled })
	runtime.GC()
	runtime.ReadMemStats(&m0)
	st, reason := darwinCache.Check(s, session.IsStaleWith)
	runtime.ReadMemStats(&m1)
	if st != CheckFresh {
		t.Fatalf("darwin Check = (%v, %s), want CheckFresh", st, reason)
	}
	if _, checked, priv, def := darwinCache.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
		t.Fatalf("darwin stats = (%d,%d,%d), want (1,0,0)", checked, priv, def)
	}
	if delta := m1.TotalAlloc - m0.TotalAlloc; delta >= 4<<20 {
		t.Fatalf("darwin Check on 96 MiB rollback DB allocated %d bytes, want < 4 MiB", delta)
	}

	// If a WAL DB switches to rollback format during beforeRead, readPrivateBytes
	// also checks the header before allocating the full file size.
	walPath := filepath.Join(t.TempDir(), "switched.db")
	wdb := testfixture.Source(t, walPath, raw)
	testfixture.Exec(t, wdb, "INSERT INTO executor_metadata(idx, data) VALUES (0, zeroblob(100663296))")
	testfixture.Exec(t, wdb, "PRAGMA journal_mode=WAL")
	if err := wdb.Close(); err != nil {
		t.Fatal(err)
	}
	oldBefore := beforePrivateRead
	beforePrivateRead = func(path string) {
		if path == walPath {
			sdb, err := sql.Open("sqlite", walPath)
			if err != nil {
				t.Fatal(err)
			}
			testfixture.Exec(t, sdb, "PRAGMA journal_mode=DELETE")
			_ = sdb.Close()
		}
	}
	t.Cleanup(func() { beforePrivateRead = oldBefore })
	runtime.GC()
	runtime.ReadMemStats(&m0)
	img, out = QuietImage(walPath, time.Now().Add(SettleWindow+time.Second), PrivateSnapshotMax)
	runtime.ReadMemStats(&m1)
	if out != NotEligible || img != nil {
		t.Fatalf("switched-during-hook QuietImage = (%v, len=%d), want NotEligible", out, len(img))
	}
	if delta := m1.TotalAlloc - m0.TotalAlloc; delta >= 1<<20 {
		t.Fatalf("switched-during-hook allocated %d bytes, want < 1 MiB", delta)
	}
}

// Regression test for agy-reader#p78a: checking a 110 MiB WAL DB with omitted
// executor metadata keeps only one copy of the database image in memory.
func TestLargeWALPrivateCheckWithinMemoryLimit(t *testing.T) {
	if os.Getenv("AGY_LARGE_CHECK_CHILD") == "1" {
		dbPath := os.Getenv("AGY_LARGE_CHECK_DB")
		sidecarPath := os.Getenv("AGY_LARGE_CHECK_SIDECAR")
		root := filepath.Dir(filepath.Dir(dbPath))
		c := Open(root, t.TempDir(), "test-boot")
		settled := time.Now().Add(SettleWindow + time.Second)
		c.SetNow(func() time.Time { return settled })
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		s := discovery.Session{
			CascadeID:   privateTestID,
			PBPath:      dbPath,
			SidecarPath: sidecarPath,
			Bucket:      "conversations",
			ModTime:     info.ModTime(),
		}
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		st, reason := c.Check(s, session.IsStaleWith)
		runtime.ReadMemStats(&m1)
		hwm := readProcVmHWMBytes(t)

		if st != CheckFresh {
			t.Fatalf("large Check = (%v, %s), want CheckFresh", st, reason)
		}
		if _, checked, priv, def := c.DetailedStats(); checked != 1 || priv != 1 || def != 0 {
			t.Fatalf("large Check stats = (%d,%d,%d), want (1,1,0)", checked, priv, def)
		}
		for _, side := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(dbPath + side); !os.IsNotExist(err) {
				t.Fatalf("large private check created %s: %v", side, err)
			}
		}
		if delta := m1.TotalAlloc - m0.TotalAlloc; delta >= 160<<20 {
			t.Fatalf("large private check TotalAlloc delta = %d MiB, want < 160 MiB", delta>>20)
		}
		if !raceDetectorEnabled && hwm >= 192<<20 {
			t.Fatalf("large private check peak VmHWM = %d MiB, want < 192 MiB", hwm>>20)
		}
		return
	}

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", privateTestID+".db")
	sidecarPath := filepath.Join(root, "conversations", privateTestID+".trajectory.json")
	raw := privateTestPayload("short")
	db := testfixture.Source(t, dbPath, raw)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata(idx, data) VALUES (0, zeroblob(115343360))")
	snap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatal(res)
	}
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: dbPath, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestLargeWALPrivateCheckWithinMemoryLimit$")
	cmd.Env = append(os.Environ(),
		"AGY_LARGE_CHECK_CHILD=1",
		"AGY_LARGE_CHECK_DB="+dbPath,
		"AGY_LARGE_CHECK_SIDECAR="+sidecarPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("large check child failed: %v\n%s", err, out)
	}
}

func TestPollLiveSourceDigestAvoidsSamePollDeferral(t *testing.T) {
	root, s := makeWALFixture(t, false)
	c := Open(root, t.TempDir(), "test-boot")
	c.deferrals[s.PBPath] = 1

	poll := c.BeginPoll()
	dig, err := poll.LiveSourceDigest(s.PBPath)
	if err != nil || dig == "" {
		t.Fatalf("LiveSourceDigest = (%q, %v), want non-empty digest and nil err", dig, err)
	}
	status, reason := poll.Check(s, session.IsStaleWith)
	if status != CheckStale {
		t.Fatalf("Check status = %v (%q), want CheckStale", status, reason)
	}
	if c.deferrals[s.PBPath] != 0 {
		t.Fatalf("deferrals = %d, want 0", c.deferrals[s.PBPath])
	}
	reused, checked, priv, def := c.DetailedStats()
	if reused != 0 || checked != 1 || priv != 0 || def != 0 {
		t.Fatalf("stats = (%d,%d,%d,%d), want (0,1,0,0)", reused, checked, priv, def)
	}
}

// A cache saved under the same profile but an older verifier rule revision is
// not reused: the newer rule may refuse a session the older one passed
// (review rv-g5tg.5).
func TestCacheFromOlderVerifierRevisionNotReused(t *testing.T) {
	dir, s, _ := dummyFixture(t)
	cacheDir := t.TempDir()
	c := openSettled(dir, cacheDir)
	files, ok := Fingerprint(s)
	if !ok {
		t.Fatal("Fingerprint failed")
	}
	checkedAt := time.Now().UTC().Truncate(time.Second)
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	older := DiskCache{
		Version: Version,
		Profile: completeness.Profile + "\n" + completeness.LegacyProfile,
		Boot:    "test-boot",
		Root:    absRoot,
		Entries: map[string]Entry{s.PBPath: {Files: files, CheckedAt: checkedAt}},
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := Open(dir, cacheDir, "test-boot")
	loaded.SetNow(func() time.Time { return checkedAt.Add(time.Minute) })
	called := false
	loaded.Check(s, func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (bool, bool, string) {
		called = true
		return false, false, ""
	})
	if !called {
		t.Fatal("a check saved under an older verifier revision was reused")
	}
}
