package watcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mjacobs/agy-reader/internal/completeness"
)

// archivedReadHook runs between reading an archived source and rechecking that
// nothing wrote or moved it meanwhile. Only tests set it.
var archivedReadHook func()

// archivedLogHook runs after each look for the archived log and before the
// archived database is examined. Only tests set it.
var archivedLogHook func()

// openedFile is an open file and what it looked like when it was examined.
type openedFile struct {
	file *os.File
	info os.FileInfo
}

func (f *openedFile) close() {
	if f != nil {
		_ = f.file.Close()
	}
}

func (f *openedFile) empty() bool { return f == nil || f.info.Size() == 0 }

func (f *openedFile) isFile(other *openedFile) bool {
	return f != nil && other != nil && os.SameFile(f.info, other.info)
}

// archivedState is every file that can hold committed content of a
// conversation whose database left its original path during the poll.
type archivedState struct {
	main   openedFile
	header [100]byte
	// located: archive/ holds a regular file. It is the database that was backed
	// up, by inode, unless copied is set.
	located bool
	// copied is the file in archive/ when it is another one, as it is after a move
	// to another filesystem. main is then the deleted original. copiedHeader is
	// the start of copied, which every commit without a write-ahead log changes.
	copied       *openedFile
	copiedHeader [100]byte
	// left and moved are the write-ahead logs at the original path and beside
	// the archived database; captured is the one open since prepareCopy, which
	// may be either of them or already unlinked. Each is nil when absent.
	left, moved, captured *openedFile
}

func (a *archivedState) close() {
	a.copied.close()
	a.left.close()
	a.moved.close()
}

func (a *archivedState) unchangedSince(b *archivedState) bool {
	same := func(x, y *openedFile) bool {
		return x == nil && y == nil || x.isFile(y) && sameStat(x.info, y.info)
	}
	return a.located == b.located && a.header == b.header && a.copiedHeader == b.copiedHeader && sameStat(a.main.info, b.main.info) &&
		same(a.copied, b.copied) && same(a.left, b.left) && same(a.moved, b.moved) && same(a.captured, b.captured)
}

// logFollowedSince reports whether the only change since b is that the log left
// at the original path was moved beside the archived database. SQLite then reads
// from the archive what was already read from the same two files. An empty log
// counts too: it is the same file and still empty, and a reply that passed
// through it to the database would have changed the database.
func (a *archivedState) logFollowedSince(b *archivedState) bool {
	if a.left != nil || b.left == nil || !b.moved.empty() {
		return false
	}
	before := *b
	before.left, before.moved = nil, b.left
	return a.unchangedSince(&before)
}

func sameStat(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func isWALHeader(header [100]byte) bool { return header[18] == 2 && header[19] == 2 }

// archivedState examines the original path before archive/, so a companion file
// that is moved meanwhile is seen in at least one of them.
func (p *preparedCopy) archivedState() (_ *archivedState, err error) {
	if _, err := os.Lstat(p.source.PBPath); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("persisted source path is in use again")
	}
	a := &archivedState{main: openedFile{file: p.origFile}}
	defer func() {
		if err != nil {
			a.close()
		}
	}()
	if a.left, err = openRegular(p.source.PBPath + "-wal"); err != nil {
		return nil, fmt.Errorf("open source WAL: %w", err)
	}
	archivePath := filepath.Join(filepath.Dir(filepath.Dir(p.source.PBPath)), "archive", filepath.Base(p.source.PBPath))
	if info, statErr := os.Stat(archivePath); statErr == nil {
		if !os.SameFile(info, p.origInfo) {
			if a.copied, err = openRegular(archivePath); err != nil {
				return nil, fmt.Errorf("open archived source: %w", err)
			}
			if a.copied == nil {
				return nil, errors.New("archived source moved while it was examined")
			}
		}
		link, err := os.Lstat(archivePath)
		if err != nil {
			return nil, fmt.Errorf("stat archived source: %w", err)
		}
		// SQLite keeps the log of a linked database beside the link's target.
		a.located = link.Mode().IsRegular()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat archived source: %w", statErr)
	}
	if a.moved, err = openRegular(archivePath + "-wal"); err != nil {
		return nil, fmt.Errorf("open archived WAL: %w", err)
	}
	if archivedLogHook != nil {
		archivedLogHook()
	}
	if p.origWAL != nil {
		info, err := p.origWAL.Stat()
		if err != nil {
			return nil, fmt.Errorf("stat open WAL: %w", err)
		}
		a.captured = &openedFile{p.origWAL, info}
	}
	// The databases come after the logs: a reply that was checkpointed meanwhile,
	// and whose log is gone again, then shows here.
	if a.copied != nil {
		if a.copied.info, err = a.copied.file.Stat(); err != nil {
			return nil, fmt.Errorf("stat archived source: %w", err)
		}
		if _, err = a.copied.file.ReadAt(a.copiedHeader[:], 0); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("read archived source header: %w", err)
		}
	}
	if a.main.info, err = p.origFile.Stat(); err != nil {
		return nil, fmt.Errorf("stat open source: %w", err)
	}
	if _, err = p.origFile.ReadAt(a.header[:], 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read open source header: %w", err)
	}
	return a, nil
}

// openRegular returns nil without an error when path does not exist.
func openRegular(path string) (*openedFile, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info, err = file.Stat(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &openedFile{file, info}, nil
}

// readArchivedWAL reads the archived database with SQLite, from private copies
// of the open files, together with each write-ahead log that may hold committed
// content for it. When more than one reading is possible they must agree: a log
// that is not beside the archived database can hold a newer reply, or pages that
// are older than the database. The caller has checked that a is located.
func (p *preparedCopy) readArchivedWAL(ctx context.Context, a *archivedState) (*completeness.Snapshot, error) {
	var strays []*openedFile
	if !a.left.empty() && !a.left.isFile(a.moved) {
		strays = append(strays, a.left)
	}
	if !a.captured.empty() && !a.captured.isFile(a.moved) && !a.captured.isFile(a.left) {
		strays = append(strays, a.captured)
	}
	mainUnchanged := sameStat(a.main.info, p.origInfo) && a.header == p.origHdr
	var readings []*openedFile
	switch {
	case !a.moved.empty():
		readings = append(readings, a.moved)
	case len(strays) == 0 || !mainUnchanged:
		readings = append(readings, nil)
	default:
		// Nothing was checkpointed since the backup, so the database without
		// the log it was moved away from may lack content the backup has.
	}
	var snapshot *completeness.Snapshot
	for _, wal := range append(readings, strays...) {
		read, err := p.readPrivately(ctx, &a.main, wal)
		if err != nil {
			return nil, fmt.Errorf("read archived source: %w", err)
		}
		if snapshot != nil && (read.Profile != snapshot.Profile || read.Digest != snapshot.Digest) {
			return nil, errors.New("persisted source and its WAL files disagree after archive")
		}
		snapshot = read
	}
	return snapshot, nil
}

// readPrivately lets SQLite recover wal, which may be nil, into a private copy
// of main.
func (p *preparedCopy) readPrivately(ctx context.Context, main, wal *openedFile) (*completeness.Snapshot, error) {
	dir, err := os.MkdirTemp(p.dir, "recheck-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "source.db")
	if err := copyOpenFile(main, path); err != nil {
		return nil, err
	}
	if wal != nil {
		if err := copyOpenFile(wal, path+"-wal"); err != nil {
			return nil, err
		}
	}
	return completeness.ReadSyncSnapshot(ctx, path)
}

func copyOpenFile(src *openedFile, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.NewSectionReader(src.file, 0, src.info.Size())); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	after, err := src.file.Stat()
	if err != nil || !sameStat(after, src.info) {
		return errors.New("source changed while copying")
	}
	return nil
}
