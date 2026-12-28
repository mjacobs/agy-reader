package vcache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

const Version = 3

// Bind persisted reuse to both native verification policies and to the
// verifier's rule revision, so a check an older, looser rule passed is not
// reused (review rv-g5tg.5).
const cacheProfile = completeness.Profile + "\n" + completeness.LegacyProfile + "\n" + completeness.VerifierRevision

// Cache is a disposable watch optimization, not a completeness attestation.
// Doctor and one-shot reads always use the content verifier. Only successful
// checks are remembered, and metadata reuse expires (ReuseLimit): within five
// minutes for a session that changed recently, and always within six hours.
// PrivateSnapshotMax is the largest database file read into memory for a
// guarded private snapshot. Larger files fall back to the live read.
const PrivateSnapshotMax int64 = 128 << 20

const (
	sqliteHeader     = "SQLite format 3\x00"
	sqliteHeaderSize = 100
	maxDeferrals     = 3
)

// ErrDeferred reports that a private snapshot check could not verify the source
// because it was unsettled or raced, and the check was deferred.
var ErrDeferred = session.ErrDeferred

// Outcome reports whether QuietImage produced a guarded in-memory snapshot.
type Outcome int

const (
	NotEligible Outcome = iota
	Private
	Unsettled
)

// CheckStatus reports the result of a verification cache check.
type CheckStatus int

const (
	CheckFresh CheckStatus = iota
	CheckStale
	CheckDeferred
)

var (
	beforePrivateRead func(string)
	afterPrivateRead  func(string)
	errSizeChanged    = errors.New("source size changed during read")
	errNotWALHeader   = errors.New("source header is not WAL format")
)

type Cache struct {
	path      string
	boot      string
	root      string
	entries   map[string]Entry
	deferrals map[string]int
	// stale remembers, in memory only, the fingerprint a source had when its
	// last check found it stale. It is consulted only while the daemon rejects
	// the watcher's credential (agy-reader#mcfe), when a stale conversation
	// cannot be synced anyway and checking it again would only cost CPU. Being
	// in memory, it needs no boot identifier and works where none exists.
	stale map[string]Files
	// written remembers each sidecar this watcher wrote and verified, so that
	// its own write does not count as a change to the session (RecordWrite).
	written           map[string]File
	dirty             bool
	now               func() time.Time
	reused, checked   int
	private, deferred int
	maxPrivateSize    int64
	hasMaxPrivateSize bool
	beforeRead        func(string)
	afterRead         func(string)
}

type File struct {
	Exists             bool
	Device, Inode      uint64
	Size, Mtime, Ctime int64
}

type Files struct {
	Source, WAL, Journal, Sidecar File
	// WALIndex is the WAL-index header SQLite publishes in the source's -shm
	// file, hex-encoded, or "" when it could not be read consistently.
	WALIndex string
}

type Entry struct {
	Files     Files
	CheckedAt time.Time
	Read      string `json:",omitempty"`
	// OwnWrite says that the watcher wrote Files.Sidecar itself (RecordWrite).
	OwnWrite bool `json:",omitempty"`
}

type DiskCache struct {
	Version             int
	Profile, Boot, Root string
	Entries             map[string]Entry
	// Written holds the watcher's own sidecar writes that no entry marks with
	// OwnWrite, so nearly every path is stored once and the file stays about as
	// small as it was without them. It is newer than an entry for the same path.
	Written map[string]File `json:",omitempty"`
}

func New(root string) *Cache {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = ""
	}
	return Open(root, dir, BootID())
}

func Open(root, dir, boot string) *Cache {
	root, err := storepath.Abs(root)
	c := &Cache{
		root:      root,
		boot:      boot,
		entries:   make(map[string]Entry),
		deferrals: make(map[string]int),
		stale:     make(map[string]Files),
		written:   make(map[string]File),
		now:       time.Now,
	}
	if err != nil || dir == "" || boot == "" {
		return c
	}
	key := sha256.Sum256([]byte(root))
	c.path = filepath.Join(dir, "agy-reader", fmt.Sprintf("verification-%x.json", key))
	f, err := os.Open(c.path)
	if err != nil {
		return c
	}
	defer f.Close()
	var disk DiskCache
	// A damaged or unexpectedly large cache is a miss, never a watch failure.
	dec := json.NewDecoder(io.LimitReader(f, 16<<20))
	if dec.Decode(&disk) != nil || dec.Decode(new(any)) != io.EOF || disk.Version != Version || disk.Boot != boot || disk.Root != root {
		return c
	}
	if disk.Entries != nil {
		c.entries = disk.Entries
	}
	if disk.Written != nil {
		c.written = disk.Written
	}
	for path, entry := range c.entries {
		if _, newer := c.written[path]; entry.OwnWrite && !newer {
			c.written[path] = entry.Files.Sidecar
		}
	}
	// Other rules may refuse what these results passed. Who wrote a sidecar does
	// not depend on them, and rules that only refuse more leave it in place, so
	// forgetting that here would bring back the short limit for every session
	// an earlier install had just rewritten (agy-reader#mfkv).
	if disk.Profile != cacheProfile {
		c.entries = make(map[string]Entry)
		c.dirty = true
	}
	return c
}

// SetNow overrides the current time function (useful in tests).
func (c *Cache) SetNow(now func() time.Time) {
	if c != nil {
		c.now = now
	}
}

// SetPrivateSnapshotMax overrides the maximum file size eligible for a private
// snapshot (useful in tests; values below sqliteHeaderSize disable it).
func (c *Cache) SetPrivateSnapshotMax(n int64) {
	if c != nil {
		c.maxPrivateSize = n
		c.hasMaxPrivateSize = true
	}
}

// SetPrivateReadHooks installs test seams called between the first sample and
// the read, and between the read and the second sample.
func (c *Cache) SetPrivateReadHooks(before, after func(string)) {
	if c != nil {
		c.beforeRead = before
		c.afterRead = after
	}
}

func (c *Cache) effectiveMaxPrivate() int64 {
	if c != nil && c.hasMaxPrivateSize {
		return c.maxPrivateSize
	}
	return PrivateSnapshotMax
}

// Stats returns the number of reused and checked entries.
func (c *Cache) Stats() (reused, checked int) {
	if c == nil {
		return 0, 0
	}
	return c.reused, c.checked
}

// DetailedStats returns reused, checked, private, and deferred counts for the
// current tick.
func (c *Cache) DetailedStats() (reused, checked, private, deferred int) {
	if c == nil {
		return 0, 0, 0, 0
	}
	return c.reused, c.checked, c.private, c.deferred
}

// ResetStats resets the per-tick verification counters.
func (c *Cache) ResetStats() {
	if c != nil {
		c.reused, c.checked, c.private, c.deferred = 0, 0, 0, 0
	}
}

// Lifetime is the reuse limit for a source that changed recently; ReuseLimit
// lengthens it for one that has been quiet, up to QuietLifetime. It is spread
// over minute four to five, deterministically per source, so the first scan
// does not create a synchronized five-minute full rescan.
func Lifetime(path string) time.Duration {
	return 4*time.Minute + stagger(path, time.Minute)
}

// MaxLifetime is the longest a checked result is ever reused (agy-reader#5kdz).
const MaxLifetime = 6 * time.Hour

// QuietLifetime is the cap on reuse for a long-quiet source, spread over hour
// five to six like Lifetime, so sessions first checked together are not all
// checked again in the same minute. It is always below MaxLifetime.
func QuietLifetime(path string) time.Duration {
	return MaxLifetime - time.Hour + stagger(path, time.Hour)
}

// stagger returns a fixed fraction of span, below span, chosen by path.
func stagger(path string, span time.Duration) time.Duration {
	h := sha256.Sum256([]byte(path))
	return time.Duration(uint16(h[0])<<8|uint16(h[1])) * span / 65536
}

// ReuseLimit is how long a check made at checkedAt, of a source whose
// fingerprint was files, may stand in for another while the fingerprint stays
// the same. A session that changed recently keeps Lifetime, four to five
// minutes. One that had been quiet for longer when it was checked may be
// reused for a quarter of that quiet time, up to QuietLifetime: quiet for an
// hour, 15 minutes; quiet for a day or more, the cap. Every hole found so far
// (agy-reader#8k4s, agy-reader#q0mh) lay in a session that had just changed,
// and those keep the short limit, while long-quiet sessions, nearly all of an
// idle watcher's cost, are no longer checked in full every few minutes.
//
// The limit only bounds how long a change the fingerprint cannot see goes
// unnoticed: any change it can see (file metadata, the WAL-index header)
// already forces a full check at once.
func ReuseLimit(path string, files Files, checkedAt time.Time) time.Duration {
	limit := Lifetime(path)
	changed, ok := files.changedAt()
	if !ok {
		return limit
	}
	if grown := min(checkedAt.Sub(changed)/4, QuietLifetime(path)); grown > limit {
		limit = grown
	}
	return limit
}

// changedAt returns when the files holding the session's content last changed:
// the source, a WAL or rollback journal with content, and the sidecar (which
// the cache leaves out when the watcher itself wrote it, withoutOwnWrite). Each
// counts the later of its mtime and ctime. Only the kernel sets ctime, to the
// current time, so a timestamp set back with utimes cannot lengthen reuse. An
// empty WAL or journal holds no content; SQLite creates and truncates them as
// connections open, checkpoint and close. ok is false when the source has no
// timestamps, which leaves the short limit.
func (f Files) changedAt() (time.Time, bool) {
	if !f.Source.Exists || f.Source.Ctime == 0 {
		return time.Time{}, false
	}
	latest := max(f.Source.Mtime, f.Source.Ctime)
	for _, file := range []File{f.WAL, f.Journal} {
		if file.Exists && file.Size > 0 {
			latest = max(latest, file.Mtime, file.Ctime)
		}
	}
	if f.Sidecar.Exists {
		latest = max(latest, f.Sidecar.Mtime, f.Sidecar.Ctime)
	}
	return time.Unix(0, latest), true
}

// SettleWindow is how long after a file last changed its metadata is trusted
// to show the next change. The kernel stamps a change with a clock that only
// moves every few milliseconds, and some filesystems keep times to the second
// or two (FAT keeps two). Two writes in the same tick get the same ctime, so a
// write of the same size that lands after a check read the content, in the
// tick of an earlier change, leaves the fingerprint as it was, and the check's
// result would stand in for content it never saw until ReuseLimit ran out.
const SettleWindow = 2 * time.Second

// Settled reports whether metadata of files may stand in for a check that
// starts at at: every file last changed more than SettleWindow earlier, so a
// change made after at gets a later ctime than the one in files. This is Git's
// "racily clean" rule. Only ctime counts: the kernel sets it to the current
// time on every change, while anyone can set mtime with utimes, which also
// sets ctime. A ctime in the future, as from a clock set back, is not settled.
func Settled(files Files, at time.Time) bool {
	limit := at.Add(-SettleWindow).UnixNano()
	for _, file := range []File{files.Source, files.WAL, files.Journal, files.Sidecar} {
		if file.Exists && file.Ctime >= limit {
			return false
		}
	}
	return true
}

func Fingerprint(s discovery.Session) (Files, bool) {
	files, ok := sourceFingerprint(s.PBPath, true)
	if !ok {
		return Files{}, false
	}
	if files.Sidecar, ok = statFile(s.SidecarPath, true); !ok {
		return Files{}, false
	}
	return files, true
}

// staleFingerprint is Fingerprint for a stale verdict: a missing sidecar is
// part of what was found stale, not a reason to forget it.
func staleFingerprint(s discovery.Session) (Files, bool) {
	files, ok := sourceFingerprint(s.PBPath, true)
	if !ok {
		return Files{}, false
	}
	if files.Sidecar, ok = statFile(s.SidecarPath, false); !ok {
		return Files{}, false
	}
	return files, true
}

// SourceFingerprint returns exact source metadata for the watcher's refusal
// handling, including an empty WAL's identity. It does not inspect the sidecar.
func SourceFingerprint(path string) (Files, bool) {
	return sourceFingerprint(path, false)
}

// NormalizedSourceFingerprint is SourceFingerprint with an empty WAL and its
// pristine index treated as no WAL, as in Fingerprint. It returns false for an
// index without a WAL that cannot be trusted.
func NormalizedSourceFingerprint(path string) (Files, bool) {
	return sourceFingerprint(path, true)
}

func sourceFingerprint(path string, normalizeEmptyWAL bool) (Files, bool) {
	var files Files
	if filepath.Ext(path) == ".pb" {
		// A newly created SQLite source supersedes the legacy file even when
		// the encrypted bytes and its sidecar have not changed.
		if _, err := os.Stat(strings.TrimSuffix(path, ".pb") + ".db"); !os.IsNotExist(err) {
			return files, false
		}
		var ok bool
		files.Source, ok = statFile(path, true)
		return files, ok
	}
	// SQLite's Unix VFS resolves symlinks before deriving companion -wal, -shm,
	// and -journal paths, so fingerprint the resolved target path rather than
	// looking beside an unresolved symlink.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Files{}, false
	}
	for _, item := range []struct {
		path     string
		out      *File
		required bool
	}{
		{resolved, &files.Source, true}, {resolved + "-wal", &files.WAL, false}, {resolved + "-journal", &files.Journal, false},
	} {
		state, ok := statFile(item.path, item.required)
		if !ok {
			return Files{}, false
		}
		*item.out = state
	}
	header, emptyIndex := walIndexHeader(resolved)
	files.WALIndex = header
	if normalizeEmptyWAL && files.WAL.Size == 0 {
		switch {
		case emptyIndex:
			// A read-only SQLite connection can create an empty WAL and a
			// pristine index. Neither holds content. Recheck the WAL and DB
			// so a writer growing the WAL or checkpointing it during the
			// sample does not look like harmless creation or removal.
			wal, ok := statFile(resolved+"-wal", false)
			if !ok || wal.Size != 0 {
				return Files{}, false
			}
			source, ok := statFile(resolved, true)
			if !ok || source != files.Source {
				return Files{}, false
			}
			files.WAL = File{}
			files.WALIndex = ""
		case !files.WAL.Exists && header == "":
			// An uncertain index with no WAL must not match the empty state.
			return Files{}, false
		}
	}
	return files, true
}

// The WAL-index header at the start of -shm, as SQLite documents it
// (https://www.sqlite.org/walformat.html, "The WAL-Index Header") and writes it
// (walIndexWriteHdr in src/wal.c): two copies of a 48-byte header at offsets 0
// and 48, then checkpoint information and read marks from offset 96. Only a
// connection holding the write lock rewrites the copies, second copy first:
// to publish a commit (which also increments iChange), to restart the WAL, or
// to rebuild the index during recovery when the database is first opened.
// Readers write only the read marks after offset 96. Fields are in the host's
// byte order.
const (
	walIndexHeaderSize = 48
	walIndexVersion    = 3007000 // iVersion, bytes 0..3
	walIndexIsInit     = 12      // isInit, 1 once the index is initialized
	walIndexChecksum   = 40      // aCksum, two words over bytes 0..39
	walIndexSalt       = 32      // aSalt, two words at bytes 32..39
	walIndexPageSize   = 14      // szPage, or 1 for 65536
	walIndexMxFrame    = 16      // mxFrame, the number of published frames

	walHeaderSize      = 32 // WAL_HDRSIZE
	walHeaderSalt      = 16 // the WAL file header's two salts, bytes 16..23
	walFrameHeaderSize = 24 // WAL_FRAME_HDRSIZE; salts at bytes 8..15
)

// walIndexHeader returns the published WAL-index header of the database at
// path, or "" when there is none to trust:
//   - no -shm file (exclusive locking mode, or no WAL), an unreadable or short
//     one, or an uninitialized or unknown header;
//   - a read torn by a concurrent publish: the copies differ or the checksum
//     fails;
//   - a frame of the current WAL after the published ones. That is a commit
//     still being written or never published, for example because its writer
//     stopped before publishing it. The next connection to open the database
//     after the writer is gone rebuilds the index from the WAL and can make
//     such a commit visible without this header changing first.
//
// emptyIndex is true only for an absent index or SQLite's pristine index,
// with no commit history in its header.
//
// The files are opened and closed with plain file calls. Closing any
// descriptor releases every POSIX lock this process holds on the file, so this
// must not run while this process has the database open through SQLite; the
// watcher only fingerprints a source around a check, never during one.
func walIndexHeader(path string) (headerHex string, emptyIndex bool) {
	f, err := os.Open(path + "-shm")
	if os.IsNotExist(err) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	defer f.Close()
	var buf [2 * walIndexHeaderSize]byte
	// SQLite's own readers retry a torn read; a few tries cover a publish
	// that was in progress.
	for range 3 {
		if _, err := f.ReadAt(buf[:], 0); err != nil {
			return "", false
		}
		header, second := buf[:walIndexHeaderSize], buf[walIndexHeaderSize:]
		if !bytes.Equal(header, second) {
			continue
		}
		if !validWALIndexHeader(header) || unpublishedFrame(path+"-wal", header) {
			return "", false
		}
		// A newly initialized index has only iVersion, isInit and the
		// checksum set. A TRUNCATE checkpoint of the still empty WAL also
		// sets new salts (walRestartHdr in src/wal.c). Once the WAL has held
		// a commit, iChange or nPage stays set, even after a checkpoint or
		// recovery, so retain any other valid header byte in the fingerprint.
		pristine := [8]byte(header[4:walIndexIsInit]) == [8]byte{} &&
			[19]byte(header[walIndexIsInit+1:walIndexSalt]) == [19]byte{}
		return hex.EncodeToString(header), pristine
	}
	return "", false
}

// unpublishedFrame reports whether the WAL holds a frame after the published
// ones that belongs to the current WAL: one whose salts match the salts in the
// WAL file's own header, the test SQLite applies when it rebuilds the index
// (walIndexRecover and walDecodeFrame in src/wal.c). The published header's
// salts are not used: before the first commit in a new WAL is published, they
// are still zero. A frame left over from before the WAL was restarted carries
// older salts and does not count. The test is conservative: frames that a
// rolled-back transaction spilled also count until the next commit overwrites
// them, and a partly written header or frame header counts too.
func unpublishedFrame(walPath string, header []byte) bool {
	f, err := os.Open(walPath)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close()
	var walHeader [walHeaderSize]byte
	switch n, err := f.ReadAt(walHeader[:], 0); {
	case n == 0 && err == io.EOF:
		return false
	case n < len(walHeader):
		return true
	}
	pageSize := int64(binary.NativeEndian.Uint16(header[walIndexPageSize:]))
	if pageSize == 1 {
		pageSize = 65536
	}
	offset := walHeaderSize + int64(binary.NativeEndian.Uint32(header[walIndexMxFrame:]))*(pageSize+walFrameHeaderSize)
	var frame [walFrameHeaderSize]byte
	switch n, err := f.ReadAt(frame[:], offset); {
	case n == 0 && err == io.EOF:
		return false
	case n < len(frame):
		return true
	}
	return bytes.Equal(frame[8:16], walHeader[walHeaderSalt:walHeaderSalt+8])
}

func validWALIndexHeader(h []byte) bool {
	if binary.NativeEndian.Uint32(h[0:]) != walIndexVersion || h[walIndexIsInit] != 1 {
		return false
	}
	s1, s2 := walIndexHeaderChecksum(h[:walIndexChecksum])
	return s1 == binary.NativeEndian.Uint32(h[walIndexChecksum:]) && s2 == binary.NativeEndian.Uint32(h[walIndexChecksum+4:])
}

// walIndexHeaderChecksum is walChecksumBytes in src/wal.c for native byte
// order with no initial value, over a length that is a multiple of 8.
func walIndexHeaderChecksum(b []byte) (s1, s2 uint32) {
	for i := 0; i+8 <= len(b); i += 8 {
		s1 += binary.NativeEndian.Uint32(b[i:]) + s2
		s2 += binary.NativeEndian.Uint32(b[i+4:]) + s1
	}
	return s1, s2
}

// statFile returns the zero File for a missing file that is not required.
func statFile(path string, required bool) (File, bool) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) && !required {
		return File{}, true
	}
	if err != nil || !info.Mode().IsRegular() {
		return File{}, false
	}
	return pathStat(path, info)
}

func lstatFile(path string) (File, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return File{}, false
	}
	return pathStat(path, info)
}

// reusable reports whether file metadata may stand in for a content check.
// SQLite commits in WAL mode in two steps: it writes the new frames to the WAL,
// then publishes them in the WAL-index header in -shm. A check between the two
// steps sees the WAL's new size and mtime but verifies the previous content
// (agy-reader#8k4s). The fingerprint therefore includes the published header,
// which is not trusted while the WAL holds frames after the published ones, so
// nothing is remembered in that gap and any later publish is seen. When there
// is no header to trust, only an empty WAL makes the metadata enough. A
// rollback journal with content means a rollback-mode commit is in progress,
// so its result is never reused.
func reusable(f Files) bool {
	return f.Journal.Size == 0 && (f.WAL.Size == 0 || f.WALIndex != "")
}

// QuietImage returns a guarded in-memory copy of a quiet WAL-format SQLite
// main file when the source is settled and its raw metadata is identical before
// and after the copy.
func QuietImage(path string, now time.Time, maxSize int64) ([]byte, Outcome) {
	return quietImage(path, now, maxSize, beforePrivateRead, afterPrivateRead)
}

func quietImage(path string, now time.Time, maxSize int64, beforeRead, afterRead func(string)) ([]byte, Outcome) {
	if filepath.Ext(path) != ".db" || maxSize < sqliteHeaderSize {
		return nil, NotEligible
	}
	before, ok := SourceFingerprint(path)
	if !ok || before.WAL.Size > 0 || before.Journal.Size > 0 || before.Source.Size < sqliteHeaderSize || before.Source.Size > maxSize {
		return nil, NotEligible
	}
	resolvedBefore, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, NotEligible
	}
	linkBefore, ok := lstatFile(path)
	if !ok {
		return nil, NotEligible
	}
	// Check the 100-byte SQLite header before checking Settled or allocating the
	// full buffer so rollback-format files fall back to live SQLite without a
	// full-file read.
	hdr, err := readPrivateHeader(resolvedBefore)
	if err != nil || !hasWALHeader(hdr[:]) {
		return nil, NotEligible
	}
	if !Settled(before, now) {
		return nil, Unsettled
	}
	if beforeRead != nil {
		beforeRead(path)
	}
	image, err := readPrivateBytes(resolvedBefore, before.Source.Size)
	if err != nil {
		if errors.Is(err, errSizeChanged) {
			return nil, Unsettled
		}
		return nil, NotEligible
	}
	if afterRead != nil {
		afterRead(path)
	}
	resolvedAfter, err := filepath.EvalSymlinks(path)
	if err != nil || resolvedAfter != resolvedBefore {
		return nil, Unsettled
	}
	linkAfter, ok := lstatFile(path)
	if !ok || linkAfter != linkBefore {
		return nil, Unsettled
	}
	after, ok := SourceFingerprint(path)
	if !ok || after != before {
		return nil, Unsettled
	}
	return image, Private
}

func hasWALHeader(b []byte) bool {
	return len(b) >= sqliteHeaderSize && string(b[:len(sqliteHeader)]) == sqliteHeader && b[18] == 2 && b[19] == 2
}

func readPrivateHeader(path string) ([sqliteHeaderSize]byte, error) {
	var hdr [sqliteHeaderSize]byte
	f, err := openPrivateSource(path)
	if err != nil {
		return hdr, err
	}
	defer f.Close()
	_, err = io.ReadFull(f, hdr[:])
	return hdr, err
}

func readPrivateBytes(path string, wantSize int64) ([]byte, error) {
	if wantSize < sqliteHeaderSize {
		return nil, errSizeChanged
	}
	f, err := openPrivateSource(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var hdr [sqliteHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errSizeChanged
		}
		return nil, err
	}
	if !hasWALHeader(hdr[:]) {
		return nil, errNotWALHeader
	}
	buf := make([]byte, wantSize)
	copy(buf[:sqliteHeaderSize], hdr[:])
	if _, err := io.ReadFull(f, buf[sqliteHeaderSize:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errSizeChanged
		}
		return nil, err
	}
	var extra [1]byte
	nExtra, extraErr := f.Read(extra[:])
	if nExtra > 0 {
		return nil, errSizeChanged
	}
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		return nil, extraErr
	}
	return buf, nil
}

func combineHooks(a, b func(string)) func(string) {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(path string) {
		a(path)
		b(path)
	}
}

// ReadSnapshot reads a quiet WAL-format source via QuietImage and
// ReadPrivateSyncSnapshot, falling back to completeness.ReadSyncSnapshot when
// the source is ineligible or cannot be opened privately. It returns ErrDeferred
// when QuietImage reports Unsettled.
func ReadSnapshot(ctx context.Context, path string, now time.Time, maxSize int64) (*completeness.Snapshot, string, error) {
	return readSnapshotGuarded(ctx, path, now, maxSize, beforePrivateRead, afterPrivateRead)
}

// readSnapshotGuarded decodes a private copy under ctx, as main does, so a copy
// that outlasts ctx's deadline fails. Held-refusal digest reads use it: a slow
// held conversation then loses its hold and is fetched, as on main.
func readSnapshotGuarded(ctx context.Context, path string, now time.Time, maxSize int64, beforeRead, afterRead func(string)) (*completeness.Snapshot, string, error) {
	snap, mode, _, err := readSnapshotTimed(ctx, path, now, maxSize, beforeRead, afterRead, false)
	return snap, mode, err
}

// privateDecodeTimeout bounds decoding a private copy. It starts when the copy
// is complete, so a slow copy no longer leaves the decode an expired deadline
// that the check would report as stale (agy-reader#3xjr).
const privateDecodeTimeout = 5 * time.Second

// readSnapshotTimed reads like readSnapshotGuarded. With decodeAfterCopy, only
// a verification check's read, the private copy is decoded under its own
// deadline, and slow reports that the copy and its decode ran past ctx's
// deadline, which main's check treated as stale. The copy itself has no
// deadline, as before; only the SQLite work does.
func readSnapshotTimed(ctx context.Context, path string, now time.Time, maxSize int64, beforeRead, afterRead func(string), decodeAfterCopy bool) (snap *completeness.Snapshot, mode string, slow bool, err error) {
	image, outcome := quietImage(path, now, maxSize, beforeRead, afterRead)
	switch outcome {
	case Private:
		decodeCtx, cancel := ctx, context.CancelFunc(func() {})
		if decodeAfterCopy {
			decodeCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), privateDecodeTimeout)
		}
		snap, err := completeness.ReadPrivateSyncSnapshot(decodeCtx, image)
		cancel()
		if !errors.Is(err, completeness.ErrPrivateOpen) {
			return snap, "private", decodeAfterCopy && ctx.Err() != nil, err
		}
	case Unsettled:
		return nil, "", false, ErrDeferred
	}
	snap, err = completeness.ReadSyncSnapshot(ctx, path)
	return snap, "live", false, err
}

// Poll scopes per-poll deferral limits across held-refusal re-reads and
// verification checks of the same source.
type Poll struct {
	cache           *Cache
	deferred        map[string]bool
	privateReadable map[string]bool
	liveProbed      map[string]bool
	// slow lists sources whose private check this poll finished only after
	// the check's deadline (agy-reader#3xjr).
	slow map[string]bool
}

// Slow reports whether path's check in this poll read a private copy and
// finished after the check's deadline, so main would have reported it stale
// and fetched it.
func (p *Poll) Slow(path string) bool {
	return p != nil && p.slow[path]
}

// BeginPoll starts a poll scope on c. A nil *Cache returns nil.
func (c *Cache) BeginPoll() *Poll {
	if c == nil {
		return nil
	}
	return &Poll{
		cache:           c,
		deferred:        make(map[string]bool),
		privateReadable: make(map[string]bool),
		liveProbed:      make(map[string]bool),
	}
}

// PrivateDecoded reports whether path was decoded cleanly via a private
// snapshot during this poll.
func (p *Poll) PrivateDecoded(path string) bool {
	return p != nil && p.privateReadable != nil && p.privateReadable[path]
}

// readSyncSnapshot reads path within the poll. check is true only for a
// verification check (Poll.Check), whose private copy gets its own decode
// deadline (agy-reader#3xjr); every other read keeps main's single deadline.
func (p *Poll) readSyncSnapshot(ctx context.Context, path string, check bool) (*completeness.Snapshot, string, error) {
	c := p.cache
	if check && p.slow != nil {
		delete(p.slow, path)
	}
	if c == nil || filepath.Ext(path) != ".db" || c.effectiveMaxPrivate() < sqliteHeaderSize {
		if c != nil {
			delete(c.deferrals, path)
		}
		snap, err := completeness.ReadSyncSnapshot(ctx, path)
		return snap, "live", err
	}
	if p.deferred != nil && p.deferred[path] {
		return nil, "", ErrDeferred
	}
	live := c.deferrals != nil && c.deferrals[path] >= maxDeferrals
	if p.liveProbed != nil && p.liveProbed[path] {
		delete(p.liveProbed, path)
		live = true
	}
	if live {
		delete(c.deferrals, path)
		snap, err := completeness.ReadSyncSnapshot(ctx, path)
		return snap, "live", err
	}
	snap, mode, slow, err := readSnapshotTimed(
		ctx,
		path,
		c.now(),
		c.effectiveMaxPrivate(),
		combineHooks(beforePrivateRead, c.beforeRead),
		combineHooks(afterPrivateRead, c.afterRead),
		check,
	)
	if errors.Is(err, ErrDeferred) {
		if c.deferrals == nil {
			c.deferrals = make(map[string]int)
		}
		c.deferrals[path]++
		c.deferred++
		if p.deferred != nil {
			p.deferred[path] = true
		}
		return nil, "", ErrDeferred
	}
	delete(c.deferrals, path)
	if slow && err == nil {
		if p.slow == nil {
			p.slow = make(map[string]bool)
		}
		p.slow[path] = true
	}
	if mode == "private" {
		c.private++
		if err == nil && snap != nil {
			if p.privateReadable == nil {
				p.privateReadable = make(map[string]bool)
			}
			p.privateReadable[path] = true
		}
	}
	return snap, mode, err
}

// ReadSourceDigest reads the snapshot digest of path using the poll's private
// snapshot and deferral state.
func (p *Poll) ReadSourceDigest(path string) (string, error) {
	ctx, cancel := session.CheckContext()
	defer cancel()
	var (
		snap *completeness.Snapshot
		err  error
	)
	if p == nil || p.cache == nil {
		snap, _, err = ReadSnapshot(ctx, path, time.Now(), PrivateSnapshotMax)
	} else {
		snap, _, err = p.readSyncSnapshot(ctx, path, false)
	}
	if err != nil {
		return "", err
	}
	return snap.Digest, nil
}

// LiveSourceDigest reads the snapshot digest of path directly through live
// SQLite so held-refusal re-reads can confirm live readability without leaving
// the same poll's verification check deferred by the empty WAL it creates.
func (p *Poll) LiveSourceDigest(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := completeness.ReadSyncSnapshot(ctx, path)
	if err != nil {
		return "", err
	}
	if p != nil && snap != nil && snap.Digest != "" {
		if p.liveProbed == nil {
			p.liveProbed = make(map[string]bool)
		}
		p.liveProbed[path] = true
	}
	return snap.Digest, nil
}

// Reuse in memory does not need a boot ID: one process never outlives a boot,
// so file identity alone matches as it would with one. Without a boot ID, Open
// leaves the cache path empty, so nothing is saved or loaded (agy-reader#wsqy).
func (c *Cache) lookupEntry(path string, before Files, ok bool, now time.Time) bool {
	if entry, found := c.entries[path]; found {
		age := now.Sub(entry.CheckedAt)
		if ok && reusable(before) && entry.Files == before && !entry.CheckedAt.IsZero() && age >= 0 && age < ReuseLimit(path, c.withoutOwnWrite(path, entry.Files), entry.CheckedAt) {
			c.reused++
			return true
		}
		delete(c.entries, path)
		c.dirty = true
	}
	return false
}

// RecordWrite remembers the sidecar of s as it is now, just after the watcher
// wrote it from a response verified against the source. While the sidecar stays
// exactly that file, its write does not count towards quiet time, so rewriting
// every sidecar after an upgrade does not bring a full check of every unchanged
// session every few minutes for hours (agy-reader#mfkv). It is no verification
// result: the next poll still checks s in full. Any later change to the
// sidecar counts again, unless the watcher made it and recorded it too.
func (c *Cache) RecordWrite(s discovery.Session) {
	if c == nil {
		return
	}
	file, ok := statFile(s.SidecarPath, true)
	if !ok {
		delete(c.written, s.PBPath)
	} else {
		c.written[s.PBPath] = file
	}
	c.dirty = true
}

// OwnsSidecar reports whether the sidecar of s is still exactly the file that
// RecordWrite last remembered.
func (c *Cache) OwnsSidecar(s discovery.Session) bool {
	if c == nil {
		return false
	}
	own, ok := c.written[s.PBPath]
	if !ok {
		return false
	}
	file, ok := statFile(s.SidecarPath, true)
	return ok && file == own
}

// withoutOwnWrite returns files as ReuseLimit should see them: without the
// sidecar when it is still the one the watcher wrote.
func (c *Cache) withoutOwnWrite(path string, files Files) Files {
	if own, ok := c.written[path]; ok && own == files.Sidecar {
		files.Sidecar = File{}
	}
	return files
}

func (c *Cache) storeEntry(s discovery.Session, before Files, ok bool, now time.Time, readMode string) {
	if !ok {
		return
	}
	after, stable := Fingerprint(s)
	if stable && before == after && reusable(after) && Settled(before, now) {
		c.entries[s.PBPath] = Entry{Files: after, CheckedAt: now, Read: readMode, OwnWrite: c.written[s.PBPath] == after.Sidecar}
		c.dirty = true
	}
}

func (c *Cache) IsStale(s discovery.Session, checkStale func(discovery.Session) (bool, string)) (bool, string) {
	if c == nil || (filepath.Ext(s.PBPath) != ".db" && filepath.Ext(s.PBPath) != ".pb") {
		return checkStale(s)
	}
	before, ok := Fingerprint(s)
	now := c.now()
	if c.lookupEntry(s.PBPath, before, ok, now) {
		return false, "verified-cached"
	}
	c.checked++
	stale, reason := checkStale(s)
	// Never remember an incomplete/unknown result, nor pair a result with file
	// metadata captured after a concurrent change. Rewrites after this check
	// invalidate the next lookup, including atomic sidecar replacement, unless
	// they land in the tick of a change just before it, which Settled rules out.
	if !stale {
		c.storeEntry(s, before, ok, now, "")
	}
	return stale, reason
}

// Check verifies s through check, using a guarded private snapshot for quiet
// WAL-format databases and returning CheckDeferred when deferred.
func (c *Cache) Check(s discovery.Session, check func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (stale bool, deferred bool, reason string)) (CheckStatus, string) {
	return c.BeginPoll().Check(s, check)
}

// Check verifies s within poll p, sharing deferral limits with held-refusal
// re-reads in the same poll.
func (p *Poll) Check(s discovery.Session, check func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (stale bool, deferred bool, reason string)) (CheckStatus, string) {
	var c *Cache
	if p != nil {
		c = p.cache
	}
	if c == nil || (filepath.Ext(s.PBPath) != ".db" && filepath.Ext(s.PBPath) != ".pb") {
		stale, deferred, reason := check(s, completeness.ReadSyncSnapshot)
		if deferred {
			return CheckDeferred, reason
		}
		if stale {
			return CheckStale, reason
		}
		return CheckFresh, reason
	}
	before, ok := Fingerprint(s)
	now := c.now()
	if c.lookupEntry(s.PBPath, before, ok, now) {
		return CheckFresh, "verified-cached"
	}
	var readMode string
	read := func(ctx context.Context, path string) (*completeness.Snapshot, error) {
		snap, mode, err := p.readSyncSnapshot(ctx, path, true)
		readMode = mode
		return snap, err
	}
	delete(c.stale, s.PBPath)
	staleBefore, staleOK := staleFingerprint(s)
	stale, deferred, reason := check(s, read)
	if deferred {
		return CheckDeferred, reason
	}
	c.checked++
	// A slow current verdict is not kept for reuse: main found such a check
	// stale and never cached it, so every poll, including the first after a
	// restart, checks it again and the watcher knows it is slow-current
	// (agy-reader#2w4d).
	if !stale && !p.Slow(s.PBPath) {
		c.storeEntry(s, before, ok, now, readMode)
	} else if stale {
		c.storeStale(s, staleBefore, staleOK)
	}
	if stale {
		return CheckStale, reason
	}
	return CheckFresh, reason
}

// storeStale remembers that s was stale when it had fingerprint before,
// provided its files did not change during the check.
func (c *Cache) storeStale(s discovery.Session, before Files, ok bool) {
	if !ok || !reusable(before) {
		return
	}
	if after, stable := staleFingerprint(s); stable && after == before {
		if c.stale == nil {
			c.stale = make(map[string]Files)
		}
		c.stale[s.PBPath] = before
	}
}

// KnownStale reports whether the last check of s in this cache found it stale
// and none of its files, sidecar included, has changed since. It reads only
// file metadata, never the database. The watcher uses it only while the daemon
// rejects its credential (agy-reader#mcfe), to refuse such a conversation
// without reading it; any other answer still gets a full check.
func (p *Poll) KnownStale(s discovery.Session) bool {
	if p == nil || p.cache == nil {
		return false
	}
	c := p.cache
	want, found := c.stale[s.PBPath]
	if !found {
		return false
	}
	if got, ok := staleFingerprint(s); ok && reusable(got) && got == want {
		return true
	}
	delete(c.stale, s.PBPath)
	return false
}

func (c *Cache) Prune(sessions []discovery.Session) {
	if c == nil {
		return
	}
	present := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		present[s.PBPath] = true
	}
	for path := range c.entries {
		if !present[path] {
			delete(c.entries, path)
			c.dirty = true
		}
	}
	for path := range c.written {
		if !present[path] {
			delete(c.written, path)
			c.dirty = true
		}
	}
	for path := range c.deferrals {
		if !present[path] {
			delete(c.deferrals, path)
		}
	}
	for path := range c.stale {
		if !present[path] {
			delete(c.stale, path)
		}
	}
}

// Save once per changed pass. Concurrent watchers may overwrite each other's
// optimization entries; atomic replacement keeps readers safe, and a lost entry
// only costs another full verification. No transcript or credential is stored.
func (c *Cache) Save() error {
	if c == nil || !c.dirty || c.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0700); err != nil {
		return err
	}
	f, err := privatefs.Temp(filepath.Dir(c.path), ".verification-", "")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	written := make(map[string]File)
	for path, file := range c.written {
		if entry := c.entries[path]; !entry.OwnWrite || entry.Files.Sidecar != file {
			written[path] = file
		}
	}
	disk := DiskCache{Version: Version, Profile: cacheProfile, Boot: c.boot, Root: c.root, Entries: c.entries, Written: written}
	if err := json.NewEncoder(f).Encode(disk); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), c.path); err != nil {
		return err
	}
	c.dirty = false
	return nil
}
