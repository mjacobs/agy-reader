package subagent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
)

const (
	testParentA = "11111111-1111-4111-8111-111111111111"
	testParentB = "22222222-2222-4222-8222-222222222222"
	testChildA  = "33333333-3333-4333-8333-333333333333"
	testChildB  = "44444444-4444-4444-8444-444444444444"
)

func writeEvidenceFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func settledCache(maxEntries int, clock *time.Time) *EvidenceCache {
	c := NewEvidenceCache(maxEntries)
	c.now = func() time.Time { return *clock }
	return c
}

// Only Linux and macOS provide device, inode and change time for parent
// evidence. Without those identities every pass must bypass the cache,
// including its miss counter, and still read the sidecars.
func checkEvidenceCache(t *testing.T, c *EvidenceCache, wantHits, wantMisses int64, wantLen int) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		wantHits, wantMisses, wantLen = 0, 0, 0
	}
	hits, misses := c.Stats()
	if hits != wantHits || misses != wantMisses || c.Len() != wantLen {
		t.Fatalf("hits=%d misses=%d len=%d, want %d,%d,%d", hits, misses, c.Len(), wantHits, wantMisses, wantLen)
	}
}

func scanEvidenceFixtures(t *testing.T, dir string, c *EvidenceCache, count int) {
	t.Helper()
	report, err := BackfillWithCache(dir, nil, c)
	if err != nil || report.Scanned != count || len(report.Diagnostics) != 0 {
		t.Fatalf("scan of %d sidecars: %+v, %v", count, report, err)
	}
}

func TestEvidenceCacheReusesSettledFilesAndSupportsRoot(t *testing.T) {
	dir := t.TempDir()
	writeEvidenceFixture(t, filepath.Join(dir, testParentA+".trajectory.json"),
		`{"cascadeId":"`+testParentA+`","steps":[]}`)
	writeEvidenceFixture(t, filepath.Join(dir, testChildA+".trajectory.json"),
		`{"cascadeId":"`+testChildA+`","metadata":{"parentConversationId":"`+testParentA+`"},"agyReader":{"parentCascadeId":"`+testParentA+`"},"steps":[]}`)

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	// Pass 1: cold misses, populates cache.
	rep1, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if rep1.Scanned != 2 || rep1.Unchanged != 1 || rep1.Unresolved != 1 {
		t.Fatalf("pass 1 report: %+v", rep1)
	}
	checkEvidenceCache(t, evCache, 0, 2, 2)

	// Pass 2: both files unchanged & settled -> 2 hits, 0 new misses.
	rep2, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if rep2.Scanned != 2 || rep2.Unchanged != 1 || rep2.Unresolved != 1 {
		t.Fatalf("pass 2 report: %+v", rep2)
	}
	checkEvidenceCache(t, evCache, 2, 2, 2)

	// Pass 3 via BackfillInWithCache on the same directory reuses the same entries.
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	rep3, err := BackfillInWithCache(root, dir, nil, evCache)
	if err != nil {
		t.Fatalf("pass 3 (In): %v", err)
	}
	if rep3.Scanned != 2 || rep3.Unchanged != 1 || rep3.Unresolved != 1 {
		t.Fatalf("pass 3 report: %+v", rep3)
	}
	checkEvidenceCache(t, evCache, 4, 2, 2)
}

func TestEvidenceCacheSkipsRecentMtimeAndCtimeAndClockRegression(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, testParentA+".trajectory.json")
	writeEvidenceFixture(t, path, `{"cascadeId":"`+testParentA+`","steps":[]}`)

	// Backdate mtime to 1 hour ago, but ctime is still current wall time.
	oldMtime := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}

	// While now is within minAge of ctime, the file must NOT be cached.
	now := time.Now()
	evCache := settledCache(64, &now)
	for range 2 {
		scanEvidenceFixtures(t, dir, evCache, 1)
	}
	checkEvidenceCache(t, evCache, 0, 2, 0)

	// Advance clock past minAge -> now settled and cached.
	now = now.Add(10 * time.Second)
	scanEvidenceFixtures(t, dir, evCache, 1)
	checkEvidenceCache(t, evCache, 0, 3, 1)

	// Simulate clock jumping backwards so cached file looks too recent -> must miss and evict.
	now = time.Now()
	scanEvidenceFixtures(t, dir, evCache, 1)
	checkEvidenceCache(t, evCache, 0, 4, 0)
}

func TestEvidenceCacheInvalidatesOnSameSizeSameMtimeCtimeChange(t *testing.T) {
	dir := t.TempDir()
	writeEvidenceFixture(t, filepath.Join(dir, testParentA+".trajectory.json"), `{"cascadeId":"`+testParentA+`","steps":[]}`)
	writeEvidenceFixture(t, filepath.Join(dir, testParentB+".trajectory.json"), `{"cascadeId":"`+testParentB+`","steps":[]}`)

	childPath := filepath.Join(dir, testChildA+".trajectory.json")
	// Stamp child with testParentA so Backfill does not rewrite it, then change
	// metadata.parentConversationId to testParentB in place with identical size
	// and identical mtime: pass 2 MUST emit DiagnosticStaleStamp!
	stampedA := `{"cascadeId":"` + testChildA + `","agyReader":{"parentCascadeId":"` + testParentA + `"},"metadata":{"parentConversationId":"` + testParentA + `"},"steps":[]}`
	stampedB := `{"cascadeId":"` + testChildA + `","agyReader":{"parentCascadeId":"` + testParentA + `"},"metadata":{"parentConversationId":"` + testParentB + `"},"steps":[]}`
	if len(stampedA) != len(stampedB) {
		t.Fatalf("stamped lengths differ (%d vs %d)", len(stampedA), len(stampedB))
	}
	writeEvidenceFixture(t, childPath, stampedA)

	origInfo, err := os.Stat(childPath)
	if err != nil {
		t.Fatal(err)
	}
	origID, ok, err := cache.StatParentEvidence(childPath)
	if err != nil || !ok {
		t.Skip("platform does not expose inode/ctime metadata")
	}

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	// Warm cache.
	rep1, err := BackfillWithCache(dir, nil, evCache)
	if err != nil || len(rep1.Diagnostics) != 0 {
		t.Fatalf("pass 1: rep=%+v err=%v", rep1, err)
	}
	// Confirm cache hit before mutation.
	if _, err := BackfillWithCache(dir, nil, evCache); err != nil {
		t.Fatal(err)
	}
	if hits, _ := evCache.Stats(); hits != 3 {
		t.Fatalf("expected 3 cache hits on warm pass, got %d", hits)
	}

	// Sleep briefly so kernel ctime advances, then overwrite SAME inode with
	// SAME size and restore SAME mtime.
	time.Sleep(15 * time.Millisecond)
	f, err := os.OpenFile(childPath, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(stampedB); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(childPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	newID, ok, err := cache.StatParentEvidence(childPath)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if newID.Inode != origID.Inode || newID.Size != origID.Size || newID.Mtime != origID.Mtime {
		t.Fatalf("expected same inode/size/mtime: orig=%+v new=%+v", origID, newID)
	}
	if newID.Ctime == origID.Ctime {
		t.Fatalf("expected kernel ctime to advance after write+chtimes: %+v", newID)
	}

	// Advance fake clock so mutated file is settled; cache MUST still miss on ctime!
	now = time.Now().Add(10 * time.Second)
	rep2, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep2.Diagnostics) != 1 || rep2.Diagnostics[0].Kind != DiagnosticStaleStamp {
		t.Fatalf("expected DiagnosticStaleStamp after same-size/same-mtime content change, got %+v", rep2.Diagnostics)
	}
}

func TestEvidenceCacheInvalidatesOnInodeReplacementAndSizeChange(t *testing.T) {
	dir := t.TempDir()
	writeEvidenceFixture(t, filepath.Join(dir, testParentA+".trajectory.json"), `{"cascadeId":"`+testParentA+`","steps":[]}`)
	writeEvidenceFixture(t, filepath.Join(dir, testParentB+".trajectory.json"), `{"cascadeId":"`+testParentB+`","steps":[]}`)

	childPath := filepath.Join(dir, testChildA+".trajectory.json")
	writeEvidenceFixture(t, childPath, `{"cascadeId":"`+testChildA+`","agyReader":{"parentCascadeId":"`+testParentA+`"},"steps":[]}`)

	origInfo, err := os.Stat(childPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	// Warm cache.
	rep1, err := BackfillWithCache(dir, nil, evCache)
	if err != nil || len(rep1.Diagnostics) != 0 {
		t.Fatalf("pass 1: %+v, %v", rep1, err)
	}

	// Atomic rename replacement (new inode, different size, restored mtime).
	tmp := filepath.Join(dir, ".tmp-replace")
	writeEvidenceFixture(t, tmp, `{"cascadeId":"`+testChildA+`","agyReader":{"parentCascadeId":"`+testParentA+`"},"metadata":{"parentConversationId":"`+testParentB+`"},"steps":[]}`)
	if err := os.Chtimes(tmp, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, childPath); err != nil {
		t.Fatal(err)
	}

	now = time.Now().Add(10 * time.Second)
	rep2, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep2.Diagnostics) != 1 || rep2.Diagnostics[0].Kind != DiagnosticStaleStamp {
		t.Fatalf("expected DiagnosticStaleStamp after atomic inode replacement, got %+v", rep2.Diagnostics)
	}
}

func TestEvidenceCacheInvalidatesOnSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "dirA")
	dirB := filepath.Join(base, "dirB")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	writeEvidenceFixture(t, filepath.Join(dirA, testChildA+".trajectory.json"),
		`{"cascadeId":"`+testChildA+`","agyReader":{"parentCascadeId":"`+testParentA+`"},"steps":[]}`)
	writeEvidenceFixture(t, filepath.Join(dirB, testChildA+".trajectory.json"),
		`{"cascadeId":"`+testChildA+`","agyReader":{"parentCascadeId":"`+testParentA+`"},"metadata":{"parentConversationId":"`+testParentB+`"},"steps":[]}`)

	link := filepath.Join(base, "conversations")
	if err := os.Symlink(dirA, link); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	rep1, err := BackfillWithCache(link, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	// Missing parent diagnostic for testParentA only, no stale stamp.
	if len(rep1.Diagnostics) != 1 || rep1.Diagnostics[0].Kind != DiagnosticMissingParent {
		t.Fatalf("dirA diagnostics = %+v", rep1.Diagnostics)
	}

	// Retarget symlink to dirB.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirB, link); err != nil {
		t.Fatal(err)
	}

	rep2, err := BackfillWithCache(link, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	foundStale := false
	for _, d := range rep2.Diagnostics {
		if d.Kind == DiagnosticStaleStamp {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("symlink swap served stale cached evidence: %+v", rep2.Diagnostics)
	}
}

func TestEvidenceCacheNeverCachesCorruptAndEvictsOnCorruption(t *testing.T) {
	dir := t.TempDir()
	goodPath := filepath.Join(dir, testParentA+".trajectory.json")
	corruptPath := filepath.Join(dir, testChildA+".trajectory.json")
	writeEvidenceFixture(t, goodPath, `{"cascadeId":"`+testParentA+`","steps":[]}`)
	writeEvidenceFixture(t, corruptPath, `{"cascadeId":"`+testChildA+`","steps":[`)

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	rep1, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep1.Diagnostics) != 1 || rep1.Diagnostics[0].Kind != DiagnosticUnreadable {
		t.Fatalf("pass 1 diagnostics = %+v", rep1.Diagnostics)
	}
	checkEvidenceCache(t, evCache, 0, 2, 1)

	// Repair the corrupt file -> picked up on next pass and stamped.
	writeEvidenceFixture(t, corruptPath, `{"cascadeId":"`+testChildA+`","metadata":{"parentConversationId":"`+testParentA+`"},"steps":[]}`)
	now = time.Now().Add(10 * time.Second)
	rep2, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Stamped != 1 || len(rep2.Diagnostics) != 0 {
		t.Fatalf("pass 2 after repair: %+v", rep2)
	}

	// Corrupt the previously cached valid file -> must detect corruption & evict.
	writeEvidenceFixture(t, goodPath, `{truncated`)
	now = time.Now().Add(10 * time.Second)
	rep3, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	foundUnreadable := false
	for _, d := range rep3.Diagnostics {
		if d.CascadeID == testParentA && d.Kind == DiagnosticUnreadable {
			foundUnreadable = true
		}
	}
	if !foundUnreadable {
		t.Fatalf("corruption of cached file was not detected: %+v", rep3.Diagnostics)
	}
}

func TestEvidenceCacheBoundedLRUEviction(t *testing.T) {
	dir := t.TempDir()
	ids := []string{
		"10000000-0000-4000-8000-000000000001",
		"10000000-0000-4000-8000-000000000002",
		"10000000-0000-4000-8000-000000000003",
		"10000000-0000-4000-8000-000000000004",
		"10000000-0000-4000-8000-000000000005",
	}
	for _, id := range ids {
		writeEvidenceFixture(t, filepath.Join(dir, id+".trajectory.json"), `{"cascadeId":"`+id+`","steps":[]}`)
	}

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(3, &now)
	scanEvidenceFixtures(t, dir, evCache, len(ids))
	checkEvidenceCache(t, evCache, 0, 5, 3)

	// Reading in the same order evicts the remaining entries before reuse.
	scanEvidenceFixtures(t, dir, evCache, len(ids))
	checkEvidenceCache(t, evCache, 0, 10, 3)

	// If we only read the 3 most recently cached files, all 3 hit.
	dirSmall := t.TempDir()
	for _, id := range ids[:3] {
		writeEvidenceFixture(t, filepath.Join(dirSmall, id+".trajectory.json"), `{"cascadeId":"`+id+`","steps":[]}`)
	}
	evSmall := settledCache(3, &now)
	scanEvidenceFixtures(t, dirSmall, evSmall, 3)
	scanEvidenceFixtures(t, dirSmall, evSmall, 3)
	checkEvidenceCache(t, evSmall, 3, 3, 3)
}

func TestEvidenceCacheEvictsAfterSelfStamp(t *testing.T) {
	dir := t.TempDir()
	writeEvidenceFixture(t, filepath.Join(dir, testParentA+".trajectory.json"), `{"cascadeId":"`+testParentA+`","steps":[]}`)
	writeEvidenceFixture(t, filepath.Join(dir, testChildB+".trajectory.json"),
		`{"cascadeId":"`+testChildB+`","metadata":{"parentConversationId":"`+testParentA+`"},"steps":[]}`)

	now := time.Now().Add(10 * time.Second)
	evCache := settledCache(64, &now)

	rep1, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if rep1.Stamped != 1 || rep1.Unchanged != 0 {
		t.Fatalf("pass 1: %+v", rep1)
	}
	// Child was evicted after stamping; parent stays cached.
	checkEvidenceCache(t, evCache, 0, 2, 1)

	now = time.Now().Add(10 * time.Second)
	rep2, err := BackfillWithCache(dir, nil, evCache)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Stamped != 0 || rep2.Unchanged != 1 {
		t.Fatalf("pass 2 after self-stamp: %+v", rep2)
	}
}
