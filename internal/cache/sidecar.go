// Package cache reads and writes the <uuid>.trajectory.json sidecar files
// that sit next to session files (.db or legacy .pb). These files provide the
// integration contract for transcript viewers, analysis, and other consumers.
//
// The daemon-owned sidecar contents are the raw trajectory member of the
// GetCascadeTrajectory response. agy-reader may add one namespaced top-level
// block, "agyReader", without decoding or reshaping the daemon-owned values.
package cache

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

const (
	sidecarSuffix = ".trajectory.json"
	// NewerSuffix ends the name of an unverified transcript saved beside a
	// sidecar it must not replace. It does not end in sidecarSuffix, so programs
	// that read every sidecar in a directory do not take it for a second
	// conversation.
	NewerSuffix = ".trajectory.unverified.json"
)

// NewerPath names the unverified transcript kept beside sidecarPath.
func NewerPath(sidecarPath string) string {
	return strings.TrimSuffix(sidecarPath, sidecarSuffix) + NewerSuffix
}

// Capture publishes a provisional transcript and reports whether it wrote one.
// It fills an empty destination and replaces an earlier provisional transcript
// of the same conversation. Any other existing file, such as a verified
// transcript of an earlier state, stays as it is; the provisional one goes to
// NewerPath beside it, unless both hold the same conversation content.
//
// stamp is the source's modification time. A daemon can serve an older copy with
// as many steps as the source, so a transcript with the saved one's number of
// steps never replaces it with less content. That is an error, so that the
// caller asks again.
func Capture(path string, t *daemon.Trajectory, id, reason string, stamp time.Time) (bool, error) {
	return captureTo(sidecarTarget{path: path}, t, id, reason, stamp)
}

// CaptureIn publishes a provisional transcript to name inside the pinned directory dir.
func CaptureIn(dir *os.Root, name string, t *daemon.Trajectory, id, reason string, stamp time.Time) (bool, error) {
	if dir == nil {
		return false, errors.New("cache: nil root directory")
	}
	return captureTo(sidecarTarget{dir: dir, path: name}, t, id, reason, stamp)
}

func captureTo(dst sidecarTarget, t *daemon.Trajectory, id, reason string, stamp time.Time) (bool, error) {
	if t == nil || t.FromCache || id == "" || id != t.CascadeID || reason == "" {
		return false, errors.New("cannot capture unidentified presentation")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(t.RawJSON, &top); err != nil {
		return false, err
	}
	if !completeness.ObjectKeysUnique(t.RawJSON) {
		return false, errors.New("cannot capture trajectory with duplicate JSON object keys")
	}
	if top == nil {
		return false, errors.New("missing presentation")
	}
	reader, err := json.Marshal(map[string]any{"completeness": map[string]string{"state": "unverified", "reason": reason}})
	if err != nil {
		return false, err
	}
	top["agyReader"] = reader
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return false, err
	}
	if err := verifySourceDir(dst, t.SourcePath, false); err != nil {
		return false, err
	}
	data = append(data, '\n')
	info, provisional, err := readUnverifiedSnapshotTarget(dst, data)
	switch {
	case errors.Is(err, errRefuseSnapshotOverwrite):
		return captureNewer(dst, top, data, stamp)
	case err != nil:
		return false, err
	}
	publish := dst.link
	if provisional {
		current, err := dst.readFile()
		if err != nil {
			return false, err
		}
		if bytes.Equal(current, data) {
			return false, nil
		}
		if ok, err := checkReplaceable(info, current, data, stamp); !ok {
			return false, err
		}
		publish = func(tmpPath, dstPath string) error {
			now, err := dst.lstat()
			if err != nil || !os.SameFile(info, now) {
				return fs.ErrExist
			}
			return dst.rename(tmpPath, dstPath)
		}
	}
	err = dst.publishAtomic(data, stamp, dst.chtimes, publish)
	if errors.Is(err, fs.ErrExist) {
		// Another writer published first. The next poll sees its file.
		return false, nil
	}
	return err == nil, err
}

// captureNewer saves a provisional transcript beside a sidecar it must not
// replace.
func captureNewer(dst sidecarTarget, top map[string]json.RawMessage, data []byte, stamp time.Time) (bool, error) {
	current, err := dst.readFile()
	if err != nil {
		return false, fmt.Errorf("read existing sidecar: %w", err)
	}
	newer := dst.newer()
	info := newer.lstatOrNil()
	if sameConversation(current, data) {
		// The sidecar already holds everything this one does. That does not
		// make an earlier newer transcript outdated: this reply is unverified
		// and can be an older copy.
		if info != nil {
			return false, errOlderReply
		}
		return false, nil
	}
	if sameOrEmptyCascadeID(current, data) && unfinished(current, data) {
		return false, errOlderReply
	}
	if parent := parentStamp(current); parent != nil && sameOrEmptyCascadeID(current, data) {
		// The link may be recorded nowhere else.
		reader := map[string]json.RawMessage{}
		if err := json.Unmarshal(top["agyReader"], &reader); err != nil {
			return false, err
		}
		reader["parentCascadeId"] = parent
		if top["agyReader"], err = json.Marshal(reader); err != nil {
			return false, err
		}
		if data, err = json.MarshalIndent(top, "", "  "); err != nil {
			return false, err
		}
		data = append(data, '\n')
	}
	if info != nil {
		saved, err := newer.readFile()
		if err != nil {
			return false, fmt.Errorf("read newer transcript: %w", err)
		}
		if ok, err := checkReplaceable(info, saved, data, stamp); !ok {
			return false, err
		}
	}
	_, rewrote, err := newer.writeAtomicWithStamp(data, stamp, newer.chtimes)
	return rewrote, err
}

// parentStamp returns the parent link the reader recorded in a sidecar, or nil.
func parentStamp(sidecar []byte) json.RawMessage {
	raw, ok := extractReaderMetadata(sidecar)
	if !ok {
		return nil
	}
	var reader map[string]json.RawMessage
	if json.Unmarshal(raw, &reader) != nil {
		return nil
	}
	var parent string
	if json.Unmarshal(reader["parentCascadeId"], &parent) != nil || parent == "" {
		return nil
	}
	return reader["parentCascadeId"]
}

// errOlderReply makes watch ask again later: the daemon can catch up without the
// source changing.
var errOlderReply = errors.New("cache: the daemon's reply holds less than the saved transcript")

// unfinished reports whether data holds as many steps as the saved transcript
// but less content, as when the daemon still has an earlier version of a step.
// A conversation shortened within its last step looks the same; it is saved once
// its number of steps changes.
func unfinished(saved, data []byte) bool {
	before, after := conversation(saved), conversation(data)
	return before != nil && after != nil && stepCount(before) == stepCount(after) && contentSize(after) < contentSize(before)
}

// checkReplaceable reports whether data, fetched for a source last changed at
// stamp, may replace the unverified transcript described by info. A source older
// than the saved one's may not: when a fork's database is gone, only the file
// from before the fork is left. Nor may a reply that is no longer than the
// saved one while the source has not changed.
func checkReplaceable(info os.FileInfo, saved, data []byte, stamp time.Time) (bool, error) {
	if stamp.Before(info.ModTime()) {
		return false, nil
	}
	if unfinished(saved, data) {
		return false, errOlderReply
	}
	before, after := conversation(saved), conversation(data)
	unchanged := !stamp.After(info.ModTime()) && before != nil && after != nil &&
		stepCount(before) == stepCount(after) && contentSize(before) == contentSize(after)
	return !unchanged, nil
}

func contentSize(members map[string]string) int {
	size := 0
	for _, value := range members {
		size += len(value)
	}
	return size
}

func stepCount(members map[string]string) int {
	var steps []json.RawMessage
	if json.Unmarshal([]byte(members["steps"]), &steps) != nil {
		return 0
	}
	return len(steps)
}

// sameConversation reports whether two transcripts hold the same daemon-owned
// members.
func sameConversation(a, b []byte) bool {
	first, second := conversation(a), conversation(b)
	return first != nil && second != nil && maps.Equal(first, second)
}

// conversation returns the daemon-owned members of a transcript without the
// differences that saving makes: spacing, and escapes such as \u003c for "<".
// It returns nil for anything but an object with unique keys.
func conversation(transcript []byte) map[string]string {
	var top map[string]json.RawMessage
	if json.Unmarshal(transcript, &top) != nil || top == nil || !completeness.ObjectKeysUnique(transcript) {
		return nil
	}
	members := make(map[string]string, len(top))
	for key, value := range top {
		if key == "agyReader" {
			continue
		}
		var compact, escaped bytes.Buffer
		if json.Compact(&compact, value) != nil {
			return nil
		}
		json.HTMLEscape(&escaped, compact.Bytes())
		members[key] = escaped.String()
	}
	return members
}

// RemoveNewer deletes the unverified transcript beside a sidecar that has been
// verified against the current conversation, whose source last changed at source.
// A transcript of a later source stays: when a fork's database is gone, its
// sidecar is checked against the older file from before the fork.
func RemoveNewer(sidecarPath string, source time.Time) {
	newer := sidecarTarget{path: sidecarPath}.newer()
	newer.removeIf(newer.lstatOrNil(), source)
}

// RemoveNewerIn is RemoveNewer for name inside the pinned directory dir.
func RemoveNewerIn(dir *os.Root, name string, source time.Time) {
	if dir == nil {
		return
	}
	newer := sidecarTarget{dir: dir, path: name}.newer()
	newer.removeIf(newer.lstatOrNil(), source)
}

func (s sidecarTarget) newer() sidecarTarget {
	return sidecarTarget{dir: s.dir, path: NewerPath(s.path)}
}

func (s sidecarTarget) lstatOrNil() os.FileInfo {
	info, err := s.lstat()
	if err != nil {
		return nil
	}
	return info
}

// removeIf removes the target if it is still the file seen describes and does
// not come from a source changed after source. A file that cannot be removed
// stays until the next check of the conversation.
func (s sidecarTarget) removeIf(seen os.FileInfo, source time.Time) {
	if seen == nil || seen.ModTime().After(source) {
		return
	}
	unlock, err := s.lockDir()
	if err != nil {
		return
	}
	defer unlock()
	if now := s.lstatOrNil(); now != nil && os.SameFile(seen, now) {
		_ = s.remove(s.path)
	}
}

// Write atomically writes a trajectory to sidecarPath. Parent dir must
// already exist (we don't create directories outside the supplied path).
//
// One-shot callers have no source timestamp to preserve, so a sidecar
// verified against the daemon is stamped with the current time.
func Write(sidecarPath string, t *daemon.Trajectory) error {
	return WriteVerified(sidecarPath, t, time.Now())
}

// WriteVerified is Write with an explicit freshness stamp. Watch mode passes
// the source modification time it observed *before* fetching, never the
// post-fetch wall clock: a conversation written while the fetch was in flight
// leaves the source newer than the sidecar, so the next tick still sees the
// session as stale and picks up the missing turn.
func WriteVerified(sidecarPath string, t *daemon.Trajectory, verifiedAt time.Time) error {
	_, err := replaceVerified(sidecarTarget{path: sidecarPath}, t, verifiedAt, false)
	return err
}

// ReplaceVerified writes a Watch export and reports whether it published a new
// file. Watch only polls live conversations, so it must also detect a database
// that left its live path while the transcript was being staged.
func ReplaceVerified(sidecarPath string, t *daemon.Trajectory, verifiedAt time.Time) (replaced bool, err error) {
	return replaceVerified(sidecarTarget{path: sidecarPath}, t, verifiedAt, true)
}

// ReplaceVerifiedIn is ReplaceVerified targeting name inside the pinned directory dir,
// avoiding external symlinks and path-length limits on dir's ancestors.
func ReplaceVerifiedIn(dir *os.Root, name string, t *daemon.Trajectory, verifiedAt time.Time) (replaced bool, err error) {
	if dir == nil {
		return false, errors.New("cache: nil root directory")
	}
	return replaceVerified(sidecarTarget{dir: dir, path: name}, t, verifiedAt, true)
}

func replaceVerified(dst sidecarTarget, t *daemon.Trajectory, verifiedAt time.Time, watch bool) (replaced bool, err error) {
	// The verified transcript supersedes an unverified one saved before this
	// check of the source. One saved during it may be newer, so it stays.
	newer := dst.newer()
	superseded := newer.lstatOrNil()
	verified, verifiedSource := false, ""
	defer func() {
		if err == nil && verified {
			source := verifiedAt
			if filepath.Ext(verifiedSource) == ".pb" {
				// A one-shot sync passes the current time, which says nothing
				// about how old a fork's original file is.
				if info, err := os.Stat(verifiedSource); err == nil {
					source = info.ModTime()
				}
			}
			newer.removeIf(superseded, source)
		}
	}()
	if t == nil {
		return false, errors.New("cache: nil trajectory")
	}
	if t.FromCache {
		return false, errors.New("cache: cached fallback was not reverified; sidecar unchanged")
	}
	sourcePath := t.SourcePath
	if sourcePath == "" {
		// SQLite shadows an older protobuf with the same file ID.
		for _, ext := range []string{".db", ".pb"} {
			candidate := strings.TrimSuffix(dst.path, sidecarSuffix) + ext
			if _, err := dst.statPath(candidate); err == nil {
				if dst.dir != nil {
					sourcePath = filepath.Join(dst.dir.Name(), candidate)
				} else {
					sourcePath = candidate
				}
				break
			} else if !errors.Is(err, fs.ErrNotExist) {
				return false, err
			}
		}
	}
	var checkLive func() error
	usedSnapshot := false
	if sourcePath != "" {
		if err := verifySourceDir(dst, sourcePath, true); err != nil {
			return false, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var snapshot *completeness.Snapshot
		if dst.dir != nil && filepath.Ext(sourcePath) == ".pb" {
			snapshot, err = completeness.ReadLegacySnapshotIn(ctx, dst.dir, filepath.Base(sourcePath))
		} else {
			if watch && filepath.Ext(sourcePath) == ".db" {
				checkLive = dst.liveSourceCheck(sourcePath, t)
			}
			snapshot, err = completeness.ReadSyncSnapshot(ctx, sourcePath)
			if err != nil && (t.SnapshotPath != "" || t.SnapshotFallback != nil) && sourceNotExist(dst, sourcePath) {
				if t.SnapshotFallback != nil {
					snapshot, err = t.SnapshotFallback(ctx)
				} else {
					snapshot, err = completeness.ReadSyncSnapshot(ctx, t.SnapshotPath)
				}
				usedSnapshot = err == nil
			}
		}
		if err != nil {
			return false, fmt.Errorf("cache: completeness unknown: %w", err)
		}
		if result := snapshot.CheckAttestation(t.RawJSON, t.Verification); result.State != completeness.Verified {
			if v := t.Verification; result.State == completeness.Incomplete && (v.Executors != nil || v.ExecutorCheck != nil) {
				return false, completeness.ErrExecutorsChanged
			}
			return false, fmt.Errorf("cache: completeness %s: %s", result.State, result.Reason)
		}
		verified, verifiedSource = true, sourcePath
	}

	var (
		top  map[string]json.RawMessage
		data []byte
	)
	if len(t.RawJSON) > 0 {
		// Validate that the retained payload is a trajectory object before it
		// reaches disk. Its member values remain json.RawMessage bytes; in
		// particular, large JSON numbers never pass through float64.
		if err := json.Unmarshal(t.RawJSON, &top); err != nil {
			return false, fmt.Errorf("cache: invalid raw trajectory: %w", err)
		}
		if !completeness.ObjectKeysUnique(t.RawJSON) {
			return false, errors.New("cache: raw trajectory contains duplicate JSON object keys")
		}
		if top == nil {
			return false, errors.New("cache: raw trajectory is not an object")
		}
	} else {
		var err error
		data, err = json.MarshalIndent(t, "", "  ")
		if err != nil {
			return false, fmt.Errorf("encode sidecar: %w", err)
		}
		// json.RawMessage fields keep repeated keys; refuse them as the raw
		// branch does, so the file passes the parent-link updater's check.
		if !completeness.ObjectKeysUnique(data) {
			return false, errors.New("cache: trajectory contains duplicate JSON object keys")
		}
		data = append(data, '\n')
	}
	var (
		unverifiedInfo    os.FileInfo
		replaceUnverified bool
	)
	if usedSnapshot {
		freshForID := data
		if len(freshForID) == 0 {
			freshForID = t.RawJSON
		}
		unverifiedInfo, replaceUnverified, err = readUnverifiedSnapshotTarget(dst, freshForID)
		if err != nil {
			return false, err
		}
	}
	existingReader, hasExistingReader, err := readExistingReaderMetadata(dst)
	if err != nil {
		return false, err
	}
	if hasExistingReader || t.Verification != nil {
		if top == nil {
			if err := json.Unmarshal(data, &top); err != nil {
				return false, fmt.Errorf("decode fresh sidecar payload: %w", err)
			}
			if top == nil {
				return false, errors.New("cache: fresh trajectory is not an object")
			}
		}
		if hasExistingReader {
			top["agyReader"] = existingReader
		}
		if t.Verification != nil {
			reader := map[string]json.RawMessage{}
			if raw := top["agyReader"]; len(raw) > 0 && string(raw) != "null" {
				if err := json.Unmarshal(raw, &reader); err != nil {
					// A malformed namespace has no recoverable siblings. A fresh
					// verified payload must be able to replace this broken cache.
					reader = map[string]json.RawMessage{}
				}
			}
			if reader == nil {
				reader = map[string]json.RawMessage{}
			}
			var saved *completeness.Attestation
			if json.Unmarshal(reader["completeness"], &saved) != nil {
				saved = nil
			}
			reader["completeness"], err = json.Marshal(t.Verification.KeepExecutors(saved))
			if err != nil {
				return false, err
			}
			top["agyReader"], err = json.Marshal(reader)
			if err != nil {
				return false, err
			}
		}
		data, err = json.MarshalIndent(top, "", "  ")
		if err != nil {
			return false, err
		}
		data = append(data, '\n')
	} else if len(t.RawJSON) > 0 {
		data = append([]byte(nil), t.RawJSON...)
		if len(data) == 0 || data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
	}
	if err := verifySourceDir(dst, sourcePath, false); err != nil {
		return false, err
	}
	if usedSnapshot {
		publish := dst.link
		if replaceUnverified {
			// Replace only the exact unverified capture inode we inspected; if a
			// manual sync replaced it concurrently, fail closed.
			publish = func(tmpPath, dstPath string) error {
				nowInfo, statErr := dst.lstat()
				if statErr != nil || !os.SameFile(unverifiedInfo, nowInfo) {
					return errRefuseSnapshotOverwrite
				}
				return dst.rename(tmpPath, dstPath)
			}
		}
		// Encoding and syncing the sidecar took time in which the archived
		// source may have gained a reply.
		if t.SnapshotFallback != nil && t.SnapshotRecheck != nil {
			put := publish
			publish = func(tmpPath, dstPath string) error {
				if err := t.SnapshotRecheck(); err != nil {
					return fmt.Errorf("recheck archived source: %w", err)
				}
				return put(tmpPath, dstPath)
			}
		}
		// Fail closed if a sidecar appeared concurrently (e.g., manual sync
		// before archiving) so a stale snapshot never replaces a newer export.
		if err := dst.publishAtomic(data, verifiedAt, dst.chtimes, publish); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return false, errRefuseSnapshotOverwrite
			}
			return false, err
		}
		return true, nil
	}
	if t.Verification != nil && t.Verification.Executors != nil {
		checkLive = t.SnapshotRecheck
	}
	_, rewrote, err := dst.writeAtomicChecked(data, verifiedAt, dst.chtimes, checkLive)
	if err != nil {
		return false, err
	}
	// Replacement files already carry verifiedAt before they become visible.
	// Equal content (including permission-only repairs) advances freshness
	// in place, but never rewinds an existing newer verification stamp.
	if rewrote {
		return true, nil
	}
	info, err := dst.stat()
	if err != nil {
		return false, fmt.Errorf("stat written sidecar: %w", err)
	}
	if !verifiedAt.After(info.ModTime()) {
		return false, nil
	}
	if err := dst.chtimes(dst.path, verifiedAt, verifiedAt); err != nil {
		return false, fmt.Errorf("stamp sidecar mtime: %w", err)
	}
	return false, nil
}

// readExistingReaderMetadata reads the reader-owned namespace from an existing
// sidecar so a fresh daemon payload can carry it forward. The daemon never owns
// agyReader, so dropping it during refresh would lose lineage (and any future
// reader fields) before the reconciliation pass has a chance to inspect it.
//
// An existing sidecar that will not decode (truncated by a crash, emptied, or
// otherwise corrupt), or that holds a duplicate top-level `agyReader` key or
// duplicate object keys inside `agyReader`, holds no recoverable `agyReader`
// block, so it is treated as having no metadata to preserve and the fresh
// payload replaces it. Failing here instead would wedge the cache: every later
// refresh would abort on the same corrupt file and the sidecar could only be
// repaired by deleting it by hand. Only read errors (permissions, I/O) stay
// fatal — those say nothing about the content and may well be transient.
func readExistingReaderMetadata(dst sidecarTarget) (json.RawMessage, bool, error) {
	current, err := dst.readFile()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read existing sidecar metadata: %w", err)
	}
	reader, ok := extractReaderMetadata(current)
	return reader, ok, nil
}

func extractReaderMetadata(current []byte) (json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(current))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, false
	}
	var (
		reader json.RawMessage
		count  int
	)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, false
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, false
		}
		if key == "agyReader" {
			count++
			reader = val
		}
	}
	tok, err = dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '}' {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	if count != 1 {
		return nil, false
	}
	trimmed := bytes.TrimSpace(reader)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	wrapped := make([]byte, 0, len(reader)+16)
	wrapped = append(wrapped, `{"agyReader":`...)
	wrapped = append(wrapped, reader...)
	wrapped = append(wrapped, '}')
	if !json.Valid(wrapped) || !completeness.ObjectKeysUnique(wrapped) {
		return nil, false
	}
	return reader, true
}

// StampParentCascadeID inserts or updates agyReader.parentCascadeId without
// decoding any daemon-owned value. Existing sibling fields inside agyReader
// are retained as raw JSON too. It returns changed=false without touching the
// file when the requested value is already present.
func StampParentCascadeID(sidecarPath, parentCascadeID string) (changed bool, err error) {
	if !daemon.IsCascadeID(parentCascadeID) {
		return false, fmt.Errorf("cache: invalid parent cascade id %q", parentCascadeID)
	}
	return setParentCascadeID(sidecarTarget{path: sidecarPath}, strings.ToLower(parentCascadeID))
}

// StampParentCascadeIDIn stamps name inside the pinned directory dir.
func StampParentCascadeIDIn(dir *os.Root, name, parentCascadeID string) (changed bool, err error) {
	if dir == nil {
		return false, errors.New("cache: nil root directory")
	}
	if !daemon.IsCascadeID(parentCascadeID) {
		return false, fmt.Errorf("cache: invalid parent cascade id %q", parentCascadeID)
	}
	return setParentCascadeID(sidecarTarget{dir: dir, path: name}, strings.ToLower(parentCascadeID))
}

// ClearParentCascadeID removes only the reader-owned parent pointer. An empty
// agyReader object is removed too; other reader and daemon fields are retained.
func ClearParentCascadeID(sidecarPath string) (bool, error) {
	return setParentCascadeID(sidecarTarget{path: sidecarPath}, "")
}

// ClearParentCascadeIDIn removes only the reader-owned parent pointer on name inside dir.
func ClearParentCascadeIDIn(dir *os.Root, name string) (bool, error) {
	if dir == nil {
		return false, errors.New("cache: nil root directory")
	}
	return setParentCascadeID(sidecarTarget{dir: dir, path: name}, "")
}

func setParentCascadeID(dst sidecarTarget, parentCascadeID string) (changed bool, err error) {
	info, err := dst.stat()
	if err != nil {
		return false, err
	}
	data, err := dst.readFile()
	if err != nil {
		return false, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return false, fmt.Errorf("unmarshal sidecar for parent stamp: %w", err)
	}
	if !completeness.ObjectKeysUnique(data) {
		return false, errors.New("cache: sidecar contains duplicate JSON object keys")
	}
	// A provisional file may be promoted concurrently. Never republish its
	// bytes from this read-modify-write path.
	if a := completeness.ReadAttestation(data); a != nil && a.State == "unverified" {
		return false, nil
	}
	if top == nil {
		return false, errors.New("cache: sidecar trajectory is not an object")
	}

	reader := map[string]json.RawMessage{}
	if raw, ok := top["agyReader"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &reader); err != nil || reader == nil {
			if err == nil {
				err = errors.New("value is not an object")
			}
			return false, fmt.Errorf("cache: invalid agyReader block: %w", err)
		}
	}
	// A sync can replace the sidecar while we edit it. Check under the
	// publish lock before renaming, even when a matching stamp sent the
	// original bytes to the writer for permission repair.
	check := func() error {
		now, err := dst.stat()
		if err != nil {
			return err
		}
		if !sameSidecarVersion(info, now) {
			return errors.New("cache: sidecar changed before publication")
		}
		return nil
	}
	if raw, ok := reader["parentCascadeId"]; ok {
		var existing string
		if parentCascadeID != "" && json.Unmarshal(raw, &existing) == nil && strings.EqualFold(existing, parentCascadeID) {
			changed, _, err := dst.writeAtomicChecked(data, info.ModTime(), dst.chtimes, check)
			return changed, err
		}
	} else if parentCascadeID == "" {
		return false, nil
	}
	if parentCascadeID == "" {
		delete(reader, "parentCascadeId")
	} else {
		encodedParent, _ := json.Marshal(parentCascadeID) // strings cannot fail
		reader["parentCascadeId"] = encodedParent
	}
	encodedReader, err := json.Marshal(reader)
	if err != nil {
		return false, fmt.Errorf("encode agyReader block: %w", err)
	}
	if len(reader) == 0 {
		delete(top, "agyReader")
	} else {
		top["agyReader"] = encodedReader
	}
	updated, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode stamped sidecar: %w", err)
	}
	updated = append(updated, '\n')
	// Reader-only metadata changes do not verify the daemon payload. Preserve
	// its freshness stamp so a stale conversation still gets fetched.
	changed, _, writeErr := dst.writeAtomicChecked(updated, info.ModTime(), dst.chtimes, check)
	return changed, writeErr
}

// Read loads a previously-written sidecar. Returns os.ErrNotExist when the
// file is missing so callers can fall back to the daemon.
func Read(sidecarPath string) (*daemon.Trajectory, error) {
	return readFrom(sidecarTarget{path: sidecarPath})
}

// ReadIn loads a previously-written sidecar from name inside the pinned directory dir.
func ReadIn(dir *os.Root, name string) (*daemon.Trajectory, error) {
	if dir == nil {
		return nil, errors.New("cache: nil root directory")
	}
	return readFrom(sidecarTarget{dir: dir, path: name})
}

func readFrom(src sidecarTarget) (*daemon.Trajectory, error) {
	data, err := src.readFile()
	if err != nil {
		return nil, err
	}
	t, err := decodeSidecar(data)
	if err != nil {
		return nil, err
	}
	t.RawJSON = append(json.RawMessage(nil), data...)
	t.FromCache = true
	return t, nil
}

func decodeSidecar(data []byte) (*daemon.Trajectory, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("unmarshal sidecar: expected JSON object")
	}
	var t daemon.Trajectory
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("unmarshal sidecar: %w", err)
	}
	return &t, nil
}

// Exists reports whether a sidecar already exists on disk.
func Exists(sidecarPath string) bool {
	_, err := os.Stat(sidecarPath)
	if err == nil {
		return true
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return false
}

var errRefuseSnapshotOverwrite = errors.New("cache: refusing to overwrite existing sidecar from archived snapshot")

func readUnverifiedSnapshotTarget(dst sidecarTarget, fresh []byte) (os.FileInfo, bool, error) {
	info, statErr := dst.lstat()
	if errors.Is(statErr, fs.ErrNotExist) {
		return nil, false, nil
	}
	if statErr != nil {
		return nil, false, fmt.Errorf("stat existing sidecar: %w", statErr)
	}
	if !info.Mode().IsRegular() {
		return nil, false, errRefuseSnapshotOverwrite
	}
	current, err := dst.readFile()
	if err != nil {
		return nil, false, errRefuseSnapshotOverwrite
	}
	afterInfo, err := dst.lstat()
	if err != nil || !os.SameFile(info, afterInfo) {
		return nil, false, errRefuseSnapshotOverwrite
	}
	if !objectKeysUniqueFold(current) {
		return nil, false, errRefuseSnapshotOverwrite
	}
	a := completeness.ReadAttestation(current)
	if a == nil || a.State != "unverified" {
		return nil, false, errRefuseSnapshotOverwrite
	}
	if !sameOrEmptyCascadeID(current, fresh) {
		return nil, false, errRefuseSnapshotOverwrite
	}
	return info, true, nil
}

func objectKeysUniqueFold(b []byte) bool {
	const maxDepth = 10000
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	type frame struct {
		seen      map[string]bool
		expectKey bool
	}
	var open []frame
	valueDone := func() {
		if n := len(open); n > 0 && open[n-1].seen != nil {
			open[n-1].expectKey = true
		}
	}
	for {
		tok, err := decoder.Token()
		if err != nil {
			return err == io.EOF && len(open) == 0
		}
		if n := len(open); n > 0 && open[n-1].seen != nil && open[n-1].expectKey {
			if d, isDelim := tok.(json.Delim); isDelim && d == '}' {
				open = open[:n-1]
				valueDone()
				continue
			}
			key, ok := tok.(string)
			if !ok {
				return false
			}
			low := strings.ToLower(key)
			if open[n-1].seen[low] {
				return false
			}
			open[n-1].seen[low] = true
			open[n-1].expectKey = false
			continue
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			switch d {
			case '{':
				if len(open) >= maxDepth {
					return false
				}
				open = append(open, frame{seen: map[string]bool{}, expectKey: true})
			case '[':
				if len(open) >= maxDepth {
					return false
				}
				open = append(open, frame{})
			case ']':
				if len(open) == 0 || open[len(open)-1].seen != nil {
					return false
				}
				open = open[:len(open)-1]
				valueDone()
			case '}':
				return false
			}
			continue
		}
		valueDone()
	}
}

func sameOrEmptyCascadeID(current, fresh []byte) bool {
	var curObj, freshObj struct {
		CascadeID string `json:"cascadeId"`
	}
	if json.Unmarshal(current, &curObj) != nil {
		return false
	}
	if curObj.CascadeID == "" {
		return true
	}
	if json.Unmarshal(fresh, &freshObj) != nil || freshObj.CascadeID == "" {
		return false
	}
	return strings.EqualFold(curObj.CascadeID, freshObj.CascadeID)
}

func sameSidecarVersion(previous, current os.FileInfo) bool {
	return os.SameFile(previous, current) && previous.Size() == current.Size() && previous.ModTime().Equal(current.ModTime())
}

// liveSourceCheck records the file SQLite is about to read. The database
// may be a symlink outside the pinned sidecar directory, so follow the same
// source path both times. Only the destination is confined to the handle.
func (s sidecarTarget) liveSourceCheck(path string, t *daemon.Trajectory) func() error {
	before, statErr := storepath.Identity(path)
	previous, prevErr := s.lstat()
	sameSidecar := func() bool {
		current, err := s.lstat()
		if errors.Is(prevErr, fs.ErrNotExist) && errors.Is(err, fs.ErrNotExist) {
			return true
		}
		return prevErr == nil && err == nil && previous.Mode().IsRegular() && sameSidecarVersion(previous, current)
	}
	return func() error {
		if statErr != nil {
			return fmt.Errorf("stat live conversation: %w", statErr)
		}
		if err := verifySourceDir(s, path, false); err != nil {
			return err
		}
		now, err := storepath.Identity(path)
		if err == nil {
			if !os.SameFile(before, now) {
				return errors.New("cache: live conversation replaced before publication")
			}
			// A manual sync may have added an executor check since watch read the sidecar.
			if t.Verification != nil && t.Verification.OmittedExecutors > 0 && !sameSidecar() {
				return errors.New("cache: sidecar changed before publication")
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) || !sourceNotExist(s, path) {
			return fmt.Errorf("recheck live conversation: %w", err)
		}

		// The live read succeeded, but the database moved during staging.
		// A pre-existing export can be updated only if it is still ours to
		// replace. Never clobber a manual sync that won the directory lock.
		if !sameSidecar() {
			return errRefuseSnapshotOverwrite
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if t.SnapshotFallback == nil || t.SnapshotRecheck == nil {
			return completeness.CheckMovedArchive(ctx, path, before, t.RawJSON, t.Verification)
		}
		snapshot, err := t.SnapshotFallback(ctx)
		if err != nil {
			return fmt.Errorf("read archived source: %w", err)
		}
		if result := snapshot.CheckAttestation(t.RawJSON, t.Verification); result.State != completeness.Verified {
			return fmt.Errorf("cache: completeness %s: %s", result.State, result.Reason)
		}
		return t.SnapshotRecheck()
	}
}

func sourceNotExist(dst sidecarTarget, sourcePath string) bool {
	if dst.dir != nil {
		_, err := dst.dir.Lstat(filepath.Base(sourcePath))
		return errors.Is(err, fs.ErrNotExist)
	}
	_, err := os.Lstat(sourcePath)
	return errors.Is(err, fs.ErrNotExist)
}

func verifySourceDir(dst sidecarTarget, sourcePath string, allowMissing bool) error {
	if dst.dir == nil || sourcePath == "" || filepath.Ext(sourcePath) == ".pb" {
		return nil
	}
	srcDirInfo, err := os.Stat(filepath.Dir(sourcePath))
	if err != nil {
		if allowMissing {
			return nil
		}
		return fmt.Errorf("cache: stat source directory %s: %w", filepath.Dir(sourcePath), err)
	}
	dstDirInfo, err := dst.dir.Stat(".")
	if err != nil {
		return fmt.Errorf("cache: stat target directory: %w", err)
	}
	if !os.SameFile(srcDirInfo, dstDirInfo) {
		return fmt.Errorf("cache: source directory %s does not match target directory", filepath.Dir(sourcePath))
	}
	return nil
}

type sidecarTarget struct {
	dir  *os.Root
	path string
}

func (s sidecarTarget) readFile() ([]byte, error) {
	if s.dir != nil {
		return s.dir.ReadFile(s.path)
	}
	return os.ReadFile(s.path)
}

func (s sidecarTarget) stat() (os.FileInfo, error) {
	return s.statPath(s.path)
}

func (s sidecarTarget) lstat() (os.FileInfo, error) {
	if s.dir != nil {
		return storepath.Pin(s.dir.Lstat(s.path))
	}
	return storepath.Pin(os.Lstat(s.path))
}

func (s sidecarTarget) statPath(name string) (os.FileInfo, error) {
	if s.dir != nil {
		return storepath.Pin(s.dir.Stat(name))
	}
	return storepath.Pin(os.Stat(name))
}

func (s sidecarTarget) chtimes(name string, atime, mtime time.Time) error {
	if s.dir != nil {
		return s.dir.Chtimes(name, atime, mtime)
	}
	return os.Chtimes(name, atime, mtime)
}

func (s sidecarTarget) remove(name string) error {
	if s.dir != nil {
		return s.dir.Remove(name)
	}
	return os.Remove(name)
}

func (s sidecarTarget) rename(oldname, newname string) error {
	if s.dir != nil {
		return s.dir.Rename(oldname, newname)
	}
	return os.Rename(oldname, newname)
}

func (s sidecarTarget) link(oldname, newname string) error {
	if s.dir != nil {
		return s.dir.Link(oldname, newname)
	}
	return os.Link(oldname, newname)
}

func (s sidecarTarget) createTemp() (*os.File, string, error) {
	if s.dir == nil {
		f, err := privatefs.Temp(filepath.Dir(s.path), ".trajectory-", ".json.tmp")
		if err != nil {
			return nil, "", err
		}
		return f, f.Name(), nil
	}
	dir := filepath.Dir(s.path)
	for range 1000 {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, "", err
		}
		name := ".trajectory-" + hex.EncodeToString(buf[:]) + ".json.tmp"
		if dir != "." {
			name = filepath.Join(dir, name)
		}
		f, err := privatefs.Create(s.dir, name)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, name, nil
	}
	return nil, "", fmt.Errorf("exhausted temporary filenames in %s", dir)
}

// writeAtomicWithStamp writes data and its freshness stamp beside the destination,
// then renames them into place together.
// Sidecars contain decrypted conversation data and are always owner-only.
// Equal bytes are a true content no-op; an insecure existing mode is still
// tightened without replacing the file or changing its mtime.
//
// changed reports that the file was touched at all, rewrote only that its
// contents were replaced. A permission repair is changed but not rewrote: it
// leaves the mtime alone, so callers that bypass a forward-only mtime guard
// must key off rewrote.
// The stamp callback permits testing failures before the atomic replacement.
func writeAtomicWithStamp(path string, data []byte, mtime time.Time, stamp func(string, time.Time, time.Time) error) (changed, rewrote bool, err error) {
	return sidecarTarget{path: path}.writeAtomicWithStamp(data, mtime, stamp)
}

func (s sidecarTarget) writeAtomicWithStamp(data []byte, mtime time.Time, stamp func(string, time.Time, time.Time) error) (changed, rewrote bool, err error) {
	return s.writeAtomicChecked(data, mtime, stamp, nil)
}

func (s sidecarTarget) writeAtomicChecked(data []byte, mtime time.Time, stamp func(string, time.Time, time.Time) error, check func() error) (changed, rewrote bool, err error) {
	if check == nil {
		check = func() error { return nil }
	}
	if current, readErr := s.readFile(); readErr == nil {
		if bytes.Equal(current, data) {
			if err := check(); err != nil {
				return false, false, err
			}
			info, statErr := s.stat()
			if statErr != nil {
				return false, false, fmt.Errorf("stat existing sidecar: %w", statErr)
			}
			changed, err := privatefs.Repair(s.dir, s.path, info)
			if err != nil {
				return false, false, fmt.Errorf("restrict existing sidecar: %w", err)
			}
			return changed, false, nil
		}
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return false, false, fmt.Errorf("read existing sidecar: %w", readErr)
	}

	err = s.publishAtomic(data, mtime, stamp, func(tmp, path string) error {
		if err := check(); err != nil {
			return err
		}
		return s.rename(tmp, path)
	})
	return err == nil, err == nil, err
}

// beforePublishHook is a test seam invoked right before publishAtomic
// executes its final link/rename.
var beforePublishHook func(path string)

func (s sidecarTarget) publishAtomic(data []byte, mtime time.Time, stamp func(string, time.Time, time.Time) error, publish func(string, string) error) error {
	tmp, tmpPath, err := s.createTemp()
	if err != nil {
		return fmt.Errorf("create temp sidecar: %w", err)
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = s.remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp sidecar: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp sidecar: %w", err)
	}
	if err := stamp(tmpPath, mtime, mtime); err != nil {
		cleanup()
		return fmt.Errorf("stamp temp sidecar mtime: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp sidecar: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = s.remove(tmpPath)
		return fmt.Errorf("close temp sidecar: %w", err)
	}
	unlock, err := s.lockDir()
	if err != nil {
		_ = s.remove(tmpPath)
		return err
	}
	if beforePublishHook != nil {
		beforePublishHook(s.path)
	}
	err = publish(tmpPath, s.path)
	unlock()
	if err != nil {
		_ = s.remove(tmpPath)
		return fmt.Errorf("publish sidecar: %w", err)
	}
	_ = s.remove(tmpPath)
	return nil
}
