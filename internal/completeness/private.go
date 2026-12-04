package completeness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"time"

	sqlitevfs "modernc.org/sqlite/vfs"
)

const (
	sqliteHeader        = "SQLite format 3\x00"
	sqliteHeaderSize    = 100
	privateSnapshotName = "snapshot.db"
)

// ErrPrivateOpen reports that an in-memory image could not be opened as a
// private WAL-format snapshot, so the caller should fall back to a live read.
var ErrPrivateOpen = errors.New("cannot open snapshot privately")

// privateSnapshotFS exposes a single read-only WAL-format database slice to
// SQLite through a read-only VFS, avoiding a second full-image heap copy while
// patching header bytes 18-19 to 1 in flight so SQLite opens the snapshot in
// rollback mode without touching the source path or mutating caller memory.
type privateSnapshotFS struct {
	data []byte
}

func (f *privateSnapshotFS) Open(name string) (fs.File, error) {
	if name != privateSnapshotName {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &privateSnapshotFile{data: f.data}, nil
}

func (f *privateSnapshotFS) Stat(name string) (fs.FileInfo, error) {
	if name != privateSnapshotName {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return privateSnapshotInfo{size: int64(len(f.data))}, nil
}

type privateSnapshotFile struct {
	data []byte
	off  int64
}

func (f *privateSnapshotFile) Stat() (fs.FileInfo, error) {
	return privateSnapshotInfo{size: int64(len(f.data))}, nil
}

func (f *privateSnapshotFile) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if f.off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	start := f.off
	n := copy(p, f.data[start:])
	for _, pos := range []int64{18, 19} {
		if start <= pos && pos < start+int64(n) {
			p[pos-start] = 1
		}
	}
	f.off += int64(n)
	return n, nil
}

func (f *privateSnapshotFile) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = f.off + offset
	case io.SeekEnd:
		abs = int64(len(f.data)) + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if abs < 0 {
		return 0, errors.New("negative position")
	}
	f.off = abs
	return abs, nil
}

func (f *privateSnapshotFile) Close() error { return nil }

type privateSnapshotInfo struct {
	size int64
}

func (i privateSnapshotInfo) Name() string       { return privateSnapshotName }
func (i privateSnapshotInfo) Size() int64        { return i.size }
func (i privateSnapshotInfo) Mode() fs.FileMode  { return 0o444 }
func (i privateSnapshotInfo) ModTime() time.Time { return time.Time{} }
func (i privateSnapshotInfo) IsDir() bool        { return false }
func (i privateSnapshotInfo) Sys() any           { return nil }

// ReadPrivateSyncSnapshot decodes a WAL-format SQLite image in process memory
// without touching the source path or creating WAL/shared-memory files.
//
// An error wrapping ErrPrivateOpen means the image was not a WAL-format SQLite
// header or could not be opened through the private VFS. Any other error or
// refusal comes from decoding the database itself and carries the same
// classification as ReadSyncSnapshot.
func ReadPrivateSyncSnapshot(ctx context.Context, image []byte) (*Snapshot, error) {
	if len(image) < sqliteHeaderSize || string(image[:len(sqliteHeader)]) != sqliteHeader || image[18] != 2 || image[19] != 2 {
		return nil, ErrPrivateOpen
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	vfsName, vfsFS, err := sqlitevfs.New(&privateSnapshotFS{data: image})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPrivateOpen, err)
	}
	defer func() { _ = vfsFS.Close() }()

	uri := fmt.Sprintf("file:%s?vfs=%s&mode=ro&cache=private", privateSnapshotName, url.QueryEscape(vfsName))
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPrivateOpen, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		if notADatabase(err) {
			return nil, refuse(err)
		}
		return nil, fmt.Errorf("%w: %w", ErrPrivateOpen, err)
	}
	defer func() { _ = conn.Close() }()

	readErr := func(err error) error {
		if notADatabase(err) {
			return refuse(err)
		}
		return err
	}
	// Keep temp storage (including large unindexed ORDER BY sorters) in memory
	// so SQLite never asks the read-only VFS to open an unnamed temporary file.
	for _, stmt := range []string{"PRAGMA temp_store = MEMORY", "PRAGMA query_only=1"} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return nil, readErr(err)
		}
	}
	var tempStore int
	if err := conn.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&tempStore); err != nil {
		return nil, readErr(err)
	}
	if tempStore != 2 {
		return nil, fmt.Errorf("%w: PRAGMA temp_store = %d, want 2", ErrPrivateOpen, tempStore)
	}
	s, err := readSnapshotConn(ctx, conn, true)
	if err != nil {
		return nil, readErr(err)
	}
	return s, nil
}
