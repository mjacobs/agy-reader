package subagent

import (
	"container/list"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
)

const (
	// DefaultEvidenceCacheMaxEntries bounds the number of cached sidecars, not
	// their bytes. An entry holds the first user prompt, invoke_subagent prompts
	// and run_workflow arguments, so its size follows their length: a sample
	// of real sidecars averaged about 4 KB of prompts, or 32 MiB for a full cache.
	DefaultEvidenceCacheMaxEntries = 8192

	// defaultEvidenceMinAge requires both mtime and ctime to be strictly older
	// than this threshold before caching or serving a cached entry, avoiding
	// same-tick / coarse-timestamp-granularity races and recently-written files.
	defaultEvidenceMinAge = 2 * time.Second
)

type evidenceCacheKey struct {
	path   string
	dirDev uint64
	dirIno uint64
}

type evidenceCacheEntry struct {
	key evidenceCacheKey
	id  cache.FileIdentity
	ev  *cache.ParentEvidence
}

// EvidenceCache is a bounded, concurrency-safe LRU cache of per-sidecar
// ParentEvidence keyed by (clean path, directory dev/inode) and validated
// against full file identity (device, inode, size, mtime, ctime) plus a
// minimum modification/change age.
//
// Invalidation invariants:
//   - A cached entry is reused ONLY when the file's path, directory identity,
//     device, inode, size, mtime (ns), and ctime (ns) all match AND both mtime
//     and ctime are at least minAge older than now (and not in the future).
//   - On a miss, the file is fstat'd before and after reading and path-stat'd
//     after close; it is stored only if all three identities match and are
//     settled.
//   - Corrupt, partial, or unreadable sidecars are never cached, and any prior
//     entry for that key is evicted on error or unsettled miss.
//   - Entries are strictly bounded to maxEntries via LRU eviction.
//   - Cached *cache.ParentEvidence values are treated as immutable.
type EvidenceCache struct {
	mu         sync.Mutex
	maxEntries int
	minAge     time.Duration
	now        func() time.Time
	entries    map[evidenceCacheKey]*list.Element
	lru        *list.List

	hits   int64
	misses int64
}

// NewEvidenceCache creates a bounded EvidenceCache holding at most maxEntries
// sidecar evidence records. A non-positive maxEntries uses DefaultEvidenceCacheMaxEntries.
func NewEvidenceCache(maxEntries int) *EvidenceCache {
	if maxEntries <= 0 {
		maxEntries = DefaultEvidenceCacheMaxEntries
	}
	return &EvidenceCache{
		maxEntries: maxEntries,
		minAge:     defaultEvidenceMinAge,
		now:        time.Now,
		entries:    make(map[evidenceCacheKey]*list.Element),
		lru:        list.New(),
	}
}

// Stats returns cumulative cache hit and miss counts.
func (c *EvidenceCache) Stats() (hits, misses int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses
}

// Len returns the number of entries currently stored in the cache.
func (c *EvidenceCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *EvidenceCache) isSettled(id cache.FileIdentity, now time.Time) bool {
	nowNano := now.UnixNano()
	minAgeNano := c.minAge.Nanoseconds()
	if nowNano-id.Mtime < minAgeNano {
		return false
	}
	if nowNano-id.Ctime < minAgeNano {
		return false
	}
	return true
}

func (c *EvidenceCache) read(root *os.Root, dirDev, dirIno uint64, hasDirID bool, path, name string) (*cache.ParentEvidence, error) {
	if c == nil || !hasDirID {
		if root != nil {
			return cache.ReadParentEvidenceIn(root, name)
		}
		return cache.ReadParentEvidence(path)
	}

	key := evidenceCacheKey{
		path:   filepath.Clean(path),
		dirDev: dirDev,
		dirIno: dirIno,
	}

	var (
		statID  cache.FileIdentity
		statOK  bool
		statErr error
	)
	if root != nil {
		statID, statOK, statErr = cache.StatParentEvidenceIn(root, name)
	} else {
		statID, statOK, statErr = cache.StatParentEvidence(path)
	}

	if statErr == nil && statOK && c.isSettled(statID, c.now()) {
		c.mu.Lock()
		if elem, ok := c.entries[key]; ok {
			ent := elem.Value.(*evidenceCacheEntry)
			if ent.id == statID {
				c.lru.MoveToFront(elem)
				c.hits++
				ev := ent.ev
				c.mu.Unlock()
				return ev, nil
			}
		}
		c.mu.Unlock()
	}

	var (
		ev     *cache.ParentEvidence
		readID cache.FileIdentity
		stable bool
		err    error
	)
	if root != nil {
		ev, readID, stable, err = cache.ReadParentEvidenceCheckedIn(root, name)
	} else {
		ev, readID, stable, err = cache.ReadParentEvidenceChecked(path)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.misses++
	if err != nil {
		c.deleteLocked(key)
		return nil, err
	}
	if stable && c.isSettled(readID, c.now()) {
		c.putLocked(key, readID, ev)
	} else {
		c.deleteLocked(key)
	}
	return ev, nil
}

func (c *EvidenceCache) evict(dirDev, dirIno uint64, hasDirID bool, path string) {
	if c == nil || !hasDirID {
		return
	}
	key := evidenceCacheKey{
		path:   filepath.Clean(path),
		dirDev: dirDev,
		dirIno: dirIno,
	}
	c.mu.Lock()
	c.deleteLocked(key)
	c.mu.Unlock()
}

func (c *EvidenceCache) putLocked(key evidenceCacheKey, id cache.FileIdentity, ev *cache.ParentEvidence) {
	if elem, ok := c.entries[key]; ok {
		ent := elem.Value.(*evidenceCacheEntry)
		ent.id = id
		ent.ev = ev
		c.lru.MoveToFront(elem)
		return
	}
	elem := c.lru.PushFront(&evidenceCacheEntry{key: key, id: id, ev: ev})
	c.entries[key] = elem
	for len(c.entries) > c.maxEntries {
		tail := c.lru.Back()
		if tail == nil {
			break
		}
		ent := tail.Value.(*evidenceCacheEntry)
		delete(c.entries, ent.key)
		c.lru.Remove(tail)
	}
}

func (c *EvidenceCache) deleteLocked(key evidenceCacheKey) {
	if elem, ok := c.entries[key]; ok {
		delete(c.entries, key)
		c.lru.Remove(elem)
	}
}

// BackfillWithCache is Backfill reusing a bounded per-file EvidenceCache for
// unchanged settled sidecars across repeated reconciliation passes.
func BackfillWithCache(dir string, logw io.Writer, evCache *EvidenceCache) (BackfillReport, error) {
	return backfill(nil, dir, logw, BackfillOptions{}, evCache)
}

// BackfillInWithCache is BackfillIn reusing a bounded per-file EvidenceCache
// for unchanged settled sidecars across repeated reconciliation passes.
func BackfillInWithCache(root *os.Root, displayDir string, logw io.Writer, evCache *EvidenceCache) (BackfillReport, error) {
	if root == nil {
		return BackfillReport{}, errors.New("subagent: nil root directory")
	}
	return backfill(root, displayDir, logw, BackfillOptions{}, evCache)
}
