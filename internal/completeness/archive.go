package completeness

import (
	"context"
	"errors"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"os"
	"path/filepath"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// CheckMovedArchive handles an ordinary Watch read whose database moved
// during publication. Unlike the isolated verifier we have no backup or
// open log handles. Verify the archived contents without writing beside them.
func CheckMovedArchive(ctx context.Context, live string, original os.FileInfo, raw []byte, att *Attestation) error {
	archive := filepath.Join(filepath.Dir(filepath.Dir(live)), "archive", filepath.Base(live))
	before, err := inspectArchive(live, archive, original)
	if err != nil {
		return err
	}
	return before.verify(ctx, live, archive, raw, att)
}

func (before archiveFiles) verify(ctx context.Context, live, archive string, raw []byte, att *Attestation) error {
	snapshot, err := before.read(ctx, archive)
	if err != nil {
		return err
	}
	if result := snapshot.CheckAttestation(raw, att); result.State != Verified {
		return fmt.Errorf("archived source %s: %s", result.State, result.Reason)
	}
	// A clean close can checkpoint the WAL before the move. Require stable
	// metadata across the archive read itself. Look twice in case a new log
	// appeared while we were checking the other files.
	for range 2 {
		after, err := inspectArchive(live, archive, before.db)
		if err != nil {
			return err
		}
		if !sameArchiveFile(before.db, after.db) || !before.sameLog(after, archive) {
			return errors.New("archived database changed while being read")
		}
		before = after
	}
	return nil
}

type archiveFiles struct {
	db, log         os.FileInfo
	logPath, suffix string
}

func sameArchiveFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// The same log may follow the database between any two observations.
func (a archiveFiles) sameLog(b archiveFiles, archive string) bool {
	if a.log == nil || b.log == nil {
		return a.log == b.log
	}
	return a.suffix == b.suffix && sameArchiveFile(a.log, b.log) &&
		(a.logPath == b.logPath || b.logPath == archive+b.suffix)
}

func inspectArchive(live, archive string, original os.FileInfo) (archiveFiles, error) {
	var files archiveFiles
	if _, err := os.Lstat(live); !errors.Is(err, os.ErrNotExist) {
		return files, errors.New("live database path is in use again")
	}
	db, err := os.Lstat(archive)
	if err != nil || !db.Mode().IsRegular() || !os.SameFile(original, db) {
		return files, errors.New("cannot identify archived database")
	}
	files.db = db
	// Look at the old path first so a companion moving with the database
	// cannot pass between the two checks unnoticed.
	for _, path := range []string{live, archive} {
		for _, suffix := range []string{"-wal", "-journal"} {
			log, err := storepath.Pin(os.Lstat(path + suffix))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !log.Mode().IsRegular() {
				return files, errors.New("cannot identify archived database log")
			}
			if log.Size() == 0 {
				continue
			}
			next := archiveFiles{db: db, log: log, logPath: path + suffix, suffix: suffix}
			if (files.log != nil && !files.sameLog(next, archive)) || (path == live && !sameArchiveFile(original, db)) {
				return files, errors.New("ambiguous logs for archived database")
			}
			files = next
		}
	}
	return files, nil
}

func (a archiveFiles) read(ctx context.Context, archive string) (*Snapshot, error) {
	if a.log == nil {
		db, conn, err := openReadOnlySQLiteWithOptions(ctx, archive, true)
		if err != nil {
			return nil, err
		}
		defer db.Close()
		defer func() { _ = conn.Close() }()
		return readSnapshotConn(ctx, conn, true)
	}
	// Immutable reads ignore the WAL. Let SQLite recover committed frames
	// in a private directory, without using the writer's shared memory.
	dir, err := privatefs.MkdirTemp("", "agy-reader-archive-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "source.db")
	if err := copyArchiveFile(archive, path, a.db); err != nil {
		return nil, err
	}
	err = copyArchiveFile(a.logPath, path+a.suffix, a.log)
	if errors.Is(err, os.ErrNotExist) && a.logPath != archive+a.suffix {
		// It moved after inspection. The open file must still match our
		// original observation, including its identity.
		err = copyArchiveFile(archive+a.suffix, path+a.suffix, a.log)
	}
	if err != nil {
		return nil, err
	}
	return ReadSyncSnapshot(ctx, path)
}

func copyArchiveFile(src, dst string, expected os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil || !sameArchiveFile(expected, info) {
		return errors.New("archive file changed before copying")
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(out, in, expected.Size()); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
