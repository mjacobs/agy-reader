package watcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

// backupEvidence identifies the exact file contents that a backup was made
// from. While the archived files still match it, the backup holds everything
// they do and need not be compared with another full copy of them.
type backupEvidence struct {
	main    os.FileInfo
	mainSum [sha256.Size]byte
	// wal is nil when no write-ahead log had any content.
	wal    os.FileInfo
	walSum [sha256.Size]byte
	// snapshot is what the backup held before the isolated daemon opened it.
	snapshot *completeness.Snapshot
}

// recordSource hashes the open source files. It must run before the backup: a
// write that lands in between then makes the files differ from the record,
// rather than making the record vouch for content the backup may lack.
func (p *preparedCopy) recordSource(ctx context.Context) (*backupEvidence, error) {
	e := &backupEvidence{main: p.origInfo}
	var err error
	if e.mainSum, err = hashOpenFile(ctx, &openedFile{p.origFile, p.origInfo}); err != nil {
		return nil, err
	}
	if p.origWAL == nil {
		return e, nil
	}
	info, err := p.origWAL.Stat()
	if err != nil {
		return nil, err
	}
	wal := &openedFile{p.origWAL, info}
	if wal.empty() {
		return e, nil
	}
	e.wal = info
	if e.walSum, err = hashOpenFile(ctx, wal); err != nil {
		return nil, err
	}
	return e, sqliteSeesWholeWAL(ctx, p.source.PBPath, wal)
}

// matches reports whether a holds the recorded files and no other log content.
func (e *backupEvidence) matches(ctx context.Context, a *archivedState) (bool, error) {
	if e == nil || !os.SameFile(a.main.info, e.main) || !sameStat(a.main.info, e.main) {
		return false, nil
	}
	var wal *openedFile
	for _, log := range []*openedFile{a.left, a.moved, a.captured} {
		if log.empty() {
			continue
		}
		if e.wal == nil || !os.SameFile(log.info, e.wal) || !sameStat(log.info, e.wal) {
			return false, nil
		}
		wal = log
	}
	if (wal == nil) != (e.wal == nil) {
		return false, nil
	}
	if wal != nil {
		if sum, err := hashOpenFile(ctx, wal); err != nil || sum != e.walSum {
			return false, err
		}
	}
	sum, err := hashOpenFile(ctx, &a.main)
	return err == nil && sum == e.mainSum, err
}

// matchesCopy returns nil only if archive/ holds, in other files, exactly the
// bytes that were backed up. Another file has no identity to go by, so it is
// accepted only while everything else is as recorded: the deleted originals did
// not change, and the log is beside the copy or there was none. A log left at the
// original path may be older than a database that has the same bytes.
func (e *backupEvidence) matchesCopy(ctx context.Context, a *archivedState) error {
	switch {
	case !sameStat(a.main.info, e.main):
		return errors.New("the original database changed after the backup")
	case !a.left.empty():
		return errors.New("a write-ahead log is still at the original path")
	case e.wal == nil && !a.captured.empty():
		return errors.New("the original write-ahead log changed after the backup")
	case e.wal == nil && !a.moved.empty():
		return errors.New("the archive has a write-ahead log that was not backed up")
	case e.wal != nil && a.moved.empty():
		return errors.New("the write-ahead log is not in the archive")
	}
	check := func(name string, file *openedFile, want [sha256.Size]byte) error {
		sum, err := hashOpenFile(ctx, file)
		if err != nil {
			return fmt.Errorf("read the %s: %w", name, err)
		}
		if sum != want {
			return fmt.Errorf("the %s does not hold the bytes that were backed up", name)
		}
		return nil
	}
	if e.wal != nil {
		if err := check("original write-ahead log", a.captured, e.walSum); err != nil {
			return err
		}
		if err := check("archived write-ahead log", a.moved, e.walSum); err != nil {
			return err
		}
	}
	if err := check("original database", &a.main, e.mainSum); err != nil {
		return err
	}
	return check("archived database", a.copied, e.mainSum)
}

func hashOpenFile(ctx context.Context, src *openedFile) (sum [sha256.Size]byte, err error) {
	h := sha256.New()
	buf := make([]byte, 1<<20)
	in := io.NewSectionReader(src.file, 0, src.info.Size())
	for {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		n, err := in.Read(buf)
		_, _ = h.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sum, err
		}
	}
	after, err := src.file.Stat()
	if err != nil {
		return sum, err
	}
	if !sameStat(after, src.info) {
		return sum, errors.New("source changed while hashing")
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}

// sqliteSeesWholeWAL returns nil only if SQLite's readers already see every
// commit that wal holds for its current generation.
//
// A writer commits by writing frames to the log and then publishing them in the
// shared-memory index. If it stops between the two, the log holds a committed
// reply that a backup made through the index does not have, and that SQLite
// brings back when it next recovers the log. An unchanged log would then not
// mean a complete backup.
//
// The fields read here are described in https://www.sqlite.org/walformat.html.
func sqliteSeesWholeWAL(ctx context.Context, path string, wal *openedFile) error {
	absolute, err := storepath.Abs(path)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro&_pragma=busy_timeout%28250%29"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	// Closing any descriptor of the index drops this process's locks on it, so
	// it stays open until SQLite has closed its own.
	var shm *os.File
	defer func() {
		_ = db.Close()
		if shm != nil {
			_ = shm.Close()
		}
	}()
	// The first read creates or recovers the index if no writer has it open.
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
		return err
	}
	if shm, err = os.Open(path + "-shm"); err != nil {
		return err
	}
	var index [96]byte
	if _, err := shm.ReadAt(index[:], 0); err != nil {
		return fmt.Errorf("read WAL index: %w", err)
	}
	const (
		indexVersion   = 3007000
		walHeaderSize  = 32
		walFrameHeader = 24
	)
	if !bytes.Equal(index[:48], index[48:]) || binary.NativeEndian.Uint32(index[0:]) != indexVersion || index[12] != 1 {
		return errors.New("WAL index is not settled")
	}
	pageSize := int64(binary.NativeEndian.Uint16(index[14:]))
	if pageSize == 1 {
		pageSize = 65536
	}
	frames := int64(binary.NativeEndian.Uint32(index[16:]))
	salts := index[32:40]
	var header [walHeaderSize]byte
	if _, err := wal.file.ReadAt(header[:], 0); err != nil {
		return fmt.Errorf("read WAL header: %w", err)
	}
	if !bytes.Equal(header[16:24], salts) || int64(binary.BigEndian.Uint32(header[8:])) != pageSize {
		return errors.New("WAL index describes another log")
	}
	end := walHeaderSize + frames*(walFrameHeader+pageSize)
	if end > wal.info.Size() {
		return errors.New("WAL is shorter than its index")
	}
	// A rolled-back write can leave frames after the published ones. When SQLite
	// rebuilds the index it stops at the first frame of an older log, and it keeps
	// only frames up to the last one that ends a commit.
	for ; ; end += walFrameHeader + pageSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		var next [walFrameHeader]byte
		switch _, err := wal.file.ReadAt(next[:], end); {
		case errors.Is(err, io.EOF):
			return nil // nothing, or too little for a frame, follows
		case err != nil:
			return fmt.Errorf("read WAL frame: %w", err)
		case !bytes.Equal(next[8:16], salts):
			return nil
		case binary.BigEndian.Uint32(next[4:]) != 0:
			return errors.New("WAL holds a commit that its index does not")
		}
	}
}
