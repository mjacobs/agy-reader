package completeness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

var sourceTables = []struct {
	name    string
	columns []string
}{
	{"trajectory_meta", []string{"trajectory_id", "cascade_id", "trajectory_type", "source"}},
	{"steps", []string{"idx", "step_type", "status", "has_subtrajectory", "metadata", "error_details", "permissions", "task_details", "render_info", "step_payload", "step_format"}},
	{"gen_metadata", []string{"idx", "data", "size"}},
	{"executor_metadata", []string{"idx", "data"}},
	{"parent_references", []string{"idx", "data"}},
	{"trajectory_metadata_blob", []string{"id", "data"}},
	{"battle_mode_infos", []string{"idx", "data"}},
}

// SQLiteSourceURI builds the file URI shared by snapshot, backup and recheck
// connections. Callers supply an absolute path and set their own query flags.
func SQLiteSourceURI(path string) url.URL {
	return sqliteSourceURI(path, runtime.GOOS)
}

// sqliteSourceURI receives an absolute filesystem path. Windows drive paths
// need a leading slash; otherwise URL.String puts the drive in the authority.
// Keep UNC paths in the path component too, with an empty URI authority.
func sqliteSourceURI(path, goos string) url.URL {
	if goos == "windows" {
		path = strings.ReplaceAll(path, `\`, "/")
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
	}
	return url.URL{Scheme: "file", Path: path}
}

// ReadSnapshot opens a private, read-only SQLite connection and reads every
// component in one transaction, including committed WAL content. It never uses
// immutable=1, which would incorrectly hide committed WAL updates.
//
// An error is an *UnsupportedError (IsUnsupported) only when the profile
// refuses the source. Any other error, such as SQLITE_BUSY while the writer
// holds an exclusive lock past the busy timeout, means the source could not be
// read now and says nothing about whether it is supported.
func ReadSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	if filepath.Ext(path) == ".pb" {
		return readLegacySnapshot(ctx, path)
	}
	s, err := readSnapshot(ctx, path, false)
	if err != nil && notADatabase(err) {
		return nil, refuse(err)
	}
	return s, err
}

// ReadOfflineSnapshot reads the explicitly selected file, including a legacy
// conversation preserved alongside its migrated database.
func ReadOfflineSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	if filepath.Ext(path) == ".pb" {
		absolute, err := storepath.Abs(path)
		if err != nil {
			return nil, err
		}
		// The absolute spelling says which folder holds the session. When it is over
		// the system's length limit no path of that form opens the file, so open it
		// as it was given, relative to the working directory (agy-reader#k0nt).
		source := absolute
		if _, err := os.Stat(absolute); errors.Is(err, syscall.ENAMETOOLONG) {
			source = path
		}
		return readLegacyFile(ctx, source, filepath.Base(filepath.Dir(absolute)) == "implicit")
	}
	return readBoundedSnapshot(ctx, path)
}

// ReadSelectedOfflineSnapshot is ReadOfflineSnapshot for the one file a user
// asked to export. A background session is recognized by the name of its folder,
// "implicit", and a bare filename leaves that name out. When the shell entered
// the folder through a link of that name, the file is tried as a background
// session first, and read as any other file when it is not one
// (agy-reader#qvzk).
func ReadSelectedOfflineSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	if filepath.Ext(path) == ".pb" && inLinkedImplicit(path) {
		absolute, err := storepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if s, err := readLegacyFile(ctx, absolute, true); !IsUnsupported(err) {
			return s, err
		}
	}
	return ReadOfflineSnapshot(ctx, path)
}

// inLinkedImplicit reports whether path is a bare filename and $PWD names the
// working directory as a folder "implicit".
func inLinkedImplicit(path string) bool {
	if filepath.Dir(path) != "." {
		return false
	}
	// os.Getwd returns $PWD only when it names the working directory.
	wd, err := os.Getwd()
	return err == nil && filepath.Base(wd) == "implicit"
}

// ReadSyncSnapshot permits a transcript-only snapshot when executor metadata
// would exhaust the source budget.
func ReadSyncSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	if filepath.Ext(path) != ".db" {
		return ReadSnapshot(ctx, path)
	}
	return readBoundedSnapshot(ctx, path)
}

func readBoundedSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	s, err := readSnapshot(ctx, path, true)
	if err != nil && notADatabase(err) {
		return nil, refuse(err)
	}
	return s, err
}

func openReadOnlySQLite(ctx context.Context, path string) (*sql.DB, *sql.Conn, error) {
	return openReadOnlySQLiteWithOptions(ctx, path, false)
}

func openReadOnlySQLiteWithOptions(ctx context.Context, path string, immutable bool) (*sql.DB, *sql.Conn, error) {
	path, err := storepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	uri := sqliteSourceURI(path, runtime.GOOS)
	q := uri.Query()
	q.Set("mode", "ro")
	q.Set("cache", "private")
	if immutable {
		q.Set("immutable", "1")
	}
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "busy_timeout(250)")
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return db, conn, nil
}

// ReadCascadeID reads the persisted cascade_id from trajectory_meta using
// SQLite directly, independent of table rootpage layout. When a cleanly closed
// WAL-mode database lives in a read-only directory without -wal or -shm files,
// SQLite's mode=ro fails trying to create -shm; in that case only, fall back to
// immutable=1. Any existing -wal/-shm/-journal file or lock error fails closed.
func ReadCascadeID(ctx context.Context, path string) (string, error) {
	id, err := readCascadeID(ctx, path, false)
	if err != nil && ctx.Err() == nil && shouldFallbackImmutableCascadeID(path, err) {
		return readCascadeID(ctx, path, true)
	}
	return id, err
}

func readCascadeID(ctx context.Context, path string, immutable bool) (string, error) {
	db, conn, err := openReadOnlySQLiteWithOptions(ctx, path, immutable)
	if err != nil {
		return "", err
	}
	defer db.Close()
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT cascade_id FROM trajectory_meta")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var id string
	count := 0
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return "", err
		}
		id = c
		count++
		if count > 1 {
			return "", nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if count != 1 {
		return "", nil
	}
	return id, nil
}

func shouldFallbackImmutableCascadeID(path string, err error) bool {
	if !isCantOpenOrReadOnly(err) {
		return false
	}
	absPath, absErr := storepath.Abs(path)
	if absErr != nil {
		return false
	}
	resolved, symErr := filepath.EvalSymlinks(absPath)
	if symErr != nil {
		return false
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil || !info.Mode().IsRegular() {
		return false
	}
	paths := []string{absPath}
	if resolved != absPath {
		paths = append(paths, resolved)
	}
	for _, p := range paths {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, lstatErr := os.Lstat(p + suffix); !errors.Is(lstatErr, os.ErrNotExist) {
				return false
			}
		}
	}
	return hasWALHeader(resolved)
}

func isCantOpenOrReadOnly(err error) bool {
	var driver *sqlite.Error
	if !errors.As(err, &driver) {
		return false
	}
	code := driver.Code() & 0xff
	return code == sqlite3.SQLITE_CANTOPEN || code == sqlite3.SQLITE_READONLY
}

func hasWALHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [sqliteHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	return string(hdr[:len(sqliteHeader)]) == sqliteHeader && hdr[18] == 2 && hdr[19] == 2
}

func readSnapshot(ctx context.Context, path string, allowTranscript bool) (*Snapshot, error) {
	db, conn, err := openReadOnlySQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	defer func() { _ = conn.Close() }()
	return readSnapshotConn(ctx, conn, allowTranscript)
}

func readSnapshotConn(ctx context.Context, conn *sql.Conn, allowTranscript bool) (*Snapshot, error) {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("read-only source snapshot: %w", err)
	}
	defer tx.Rollback()
	return finishSnapshotTx(ctx, tx, allowTranscript)
}

// finishSnapshotTx reads the transcript and commits before building its digest.
func finishSnapshotTx(ctx context.Context, tx *sql.Tx, allowTranscript bool) (_ *Snapshot, resultErr error) {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version != 1 {
		return nil, refusal("unsupported SQLite source version")
	}
	if err := checkSchema(ctx, tx); err != nil {
		return nil, err
	}
	m, err := newMessage("gemini_coder.Trajectory")
	if err != nil {
		return nil, err
	}
	out := m.ProtoReflect()
	fields := out.Descriptor().Fields()
	rows, err := tx.QueryContext(ctx, "SELECT trajectory_id,cascade_id,trajectory_type,source FROM trajectory_meta")
	if err != nil {
		return nil, err
	}
	count := 0
	for rows.Next() {
		var id, cascade string
		var typ, source int32
		if err = rows.Scan(&id, &cascade, &typ, &source); err != nil {
			rows.Close()
			return nil, refuseValue(ctx, err)
		}
		count++
		out.Set(fields.ByName("trajectory_id"), protoreflect.ValueOfString(id))
		out.Set(fields.ByName("cascade_id"), protoreflect.ValueOfString(cascade))
		out.Set(fields.ByName("trajectory_type"), protoreflect.ValueOfEnum(protoreflect.EnumNumber(typ)))
		out.Set(fields.ByName("source"), protoreflect.ValueOfEnum(protoreflect.EnumNumber(source)))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, refusal("source must contain exactly one trajectory")
	}
	defer func() {
		if resultErr == nil || !isShapeError(resultErr) {
			return
		}
		cascade := out.Get(fields.ByName("cascade_id")).String()
		if cascade == "" {
			return
		}
		// A decode refusal may interrupt readSteps before the list is complete.
		steps := out.Get(fields.ByName("steps")).List().Len()
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM steps").Scan(&steps); err != nil && !errors.Is(err, sql.ErrTxDone) {
			return
		}
		resultErr = &UnknownShape{resultErr, cascade, steps}
	}()
	budget := maxBytes
	var hasSourceOnly bool
	if err = readSteps(ctx, tx, out, &budget); err != nil {
		return nil, err
	}
	omitted, tooLarge := 0, false
	for _, list := range []struct {
		table string
		field protoreflect.Name
	}{
		{"gen_metadata", "generator_metadata"},
		{"parent_references", "parent_references"},
		{"battle_mode_infos", "battle_mode_infos"},
	} {
		if err = readList(ctx, tx, list.table, out, list.field, &budget, &hasSourceOnly); err != nil {
			return nil, err
		}
	}
	rows, err = tx.QueryContext(ctx, "SELECT id,data FROM trajectory_metadata_blob")
	if err != nil {
		return nil, err
	}
	count = 0
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			rows.Close()
			return nil, refuseValue(ctx, err)
		}
		count++
		if id != "main" {
			rows.Close()
			return nil, refusal("unsupported trajectory metadata key")
		}
		budget -= len(data)
		if budget < 0 {
			rows.Close()
			return nil, refusal("source size limit")
		}
		value, _, e := decodeChild(fields.ByName("metadata").Message().FullName(), data, false)
		if e != nil {
			rows.Close()
			return nil, refuse(e)
		}
		out.Set(fields.ByName("metadata"), protoreflect.ValueOfMessage(value.ProtoReflect()))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, refusal("source must contain one trajectory metadata record")
	}
	// Measure executor records without materializing their blobs. Check them
	// last so the rest of the transcript has already paid its cumulative cost.
	if allowTranscript {
		var count, first, last int
		var size, largest int64
		err = tx.QueryRowContext(ctx, "SELECT count(*), coalesce(min(idx),0), coalesce(max(idx),-1), coalesce(sum(length(data)),0), coalesce(max(length(data)),0) FROM executor_metadata").Scan(&count, &first, &last, &size, &largest)
		if err != nil {
			return nil, err
		}
		if size > int64(budget) {
			if count < 1 || count > 100000 || first != 0 || last != count-1 {
				return nil, refusal("unsupported metadata indexing")
			}
			omitted, tooLarge = count, !executorsInBounds(count, size, largest)
		}
	}
	if omitted == 0 {
		if err = readList(ctx, tx, "executor_metadata", out, "executor_metadatas", &budget, &hasSourceOnly); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// finishSnapshotOwned reads nothing but the content already read.
	profile := Profile
	if omitted > 0 {
		profile = Profile + "/" + TranscriptRepresentation
	}
	snapshot, err := finishSnapshotOwned(m, profile, hasSourceOnly)
	if err != nil {
		return nil, refuse(err)
	}
	snapshot.OmittedExecutors, snapshot.ExecutorsTooLarge = omitted, tooLarge
	return snapshot, nil
}

func checkSchema(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return refuseValue(ctx, err)
		}
		names[n] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(names) != len(sourceTables) {
		return refusal("unsupported SQLite source tables")
	}
	// Check the entire table inventory before looking at any column definitions.
	for _, table := range sourceTables {
		if !names[table.name] {
			return refusal("missing source table")
		}
	}
	for _, table := range sourceTables {
		// The name comes from sourceTables, never from the database.
		rows, err = tx.QueryContext(ctx, "PRAGMA table_xinfo("+table.name+")")
		if err != nil {
			return err
		}
		var got []string
		for rows.Next() {
			var cid, notnull, pk, hidden int
			var n, typ string
			var def any
			if err = rows.Scan(&cid, &n, &typ, &notnull, &def, &pk, &hidden); err != nil {
				rows.Close()
				return refuseValue(ctx, err)
			}
			got = append(got, n)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, table.columns) {
			return refusal("unsupported SQLite source columns")
		}
	}
	return nil
}

func readSteps(ctx context.Context, tx *sql.Tx, out protoreflect.Message, budget *int) error {
	rows, err := tx.QueryContext(ctx, "SELECT idx,step_type,status,has_subtrajectory,metadata,error_details,permissions,permissions IS NOT NULL,task_details,render_info,render_info IS NOT NULL,step_payload,step_format FROM steps ORDER BY idx")
	if err != nil {
		return err
	}
	defer rows.Close()
	list := out.Mutable(out.Descriptor().Fields().ByName("steps")).List()
	index := 0
	for rows.Next() {
		var idx, typ, status, format int32
		var sub, renderPresent, permissionsPresent bool
		var metadata, details, permissions, task, render, payload []byte
		if err = rows.Scan(&idx, &typ, &status, &sub, &metadata, &details, &permissions, &permissionsPresent, &task, &render, &renderPresent, &payload, &format); err != nil {
			return refuseValue(ctx, err)
		}
		if int(idx) != index || index >= 100000 {
			return refusal("unsupported step indexing")
		}
		index++
		if format != 0 {
			return refuse(shapeError("unsupported step format"))
		}
		if sub {
			return refuse(shapeError("unsupported decomposed step representation"))
		}
		*budget -= len(payload) + len(metadata) + len(details) + len(permissions) + len(task) + len(render)
		if *budget < 0 {
			return refusal("source size limit")
		}
		step, _, e := decodeChild("gemini_coder.Step", payload, false)
		if e != nil {
			return refuse(e)
		}
		sm := step.ProtoReflect()
		sf := sm.Descriptor().Fields()
		if sm.Get(sf.ByName("type")).Enum() != protoreflect.EnumNumber(typ) || sm.Get(sf.ByName("status")).Enum() != protoreflect.EnumNumber(status) {
			return refusal("source step header columns disagree")
		}
		if err = checkRenderInfo(sm, render, renderPresent); err != nil {
			return refuse(err)
		}
		for _, column := range []struct {
			name protoreflect.Name
			data []byte
		}{
			{"metadata", metadata},
			{"error", details},
			{"permissions", permissions},
			{"task_details", task},
		} {
			// agy 1.5.8 also leaves the redundant permissions column NULL.
			// The complete payload still supplies and validates the record.
			if column.name == "permissions" && !permissionsPresent {
				continue
			}
			fd := sf.ByName(column.name)
			if len(column.data) == 0 && !sm.Has(fd) {
				continue
			}
			other, e := decode(fd.Message().FullName(), column.data)
			if e != nil {
				return refuse(e)
			}
			if !sm.Has(fd) {
				if proto.Size(other) != 0 {
					return refuse(fmt.Errorf("source step %s column disagrees", column.name))
				}
				continue
			}
			if !proto.Equal(sm.Get(fd).Message().Interface(), other) {
				return refuse(fmt.Errorf("source step %s column disagrees", column.name))
			}
		}
		list.Append(protoreflect.ValueOfMessage(sm))
	}
	return rows.Err()
}

// render_info is a redundant copy of generic.result.step_render_info, not a
// top-level Step field. agy 1.5.8 leaves this column NULL, so the payload is
// authoritative when it is absent. A populated column must still agree exactly,
// including presence of an empty message.
func checkRenderInfo(step protoreflect.Message, data []byte, present bool) error {
	if !present {
		return nil
	}
	var nested protoreflect.Message
	current := step
	for _, name := range []protoreflect.Name{"generic", "result", "step_render_info"} {
		field := current.Descriptor().Fields().ByName(name)
		if !current.Has(field) {
			break
		}
		current = current.Get(field).Message()
		if name == "step_render_info" {
			nested = current
		}
	}
	column, err := decode("exa.cortex_pb.StepRenderInfo", data)
	if err != nil {
		return err
	}
	if nested == nil || !proto.Equal(column, nested.Interface()) {
		return errors.New("source step render_info column disagrees")
	}
	return nil
}

func readList(ctx context.Context, tx *sql.Tx, table string, out protoreflect.Message, field protoreflect.Name, budget *int, hasSourceOnly *bool) error {
	query := "SELECT idx,data FROM " + table + " ORDER BY idx"
	if table == "gen_metadata" {
		query = "SELECT idx,data,size FROM gen_metadata ORDER BY idx"
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	fd := out.Descriptor().Fields().ByName(field)
	list := out.Mutable(fd).List()
	allowSourceOnly := sourceOnlyRecordField(field)
	index := 0
	for rows.Next() {
		var idx int
		var data []byte
		var size int
		if table == "gen_metadata" {
			err = rows.Scan(&idx, &data, &size)
		} else {
			err = rows.Scan(&idx, &data)
		}
		if err != nil {
			return refuseValue(ctx, err)
		}
		if idx != index || index >= 100000 {
			return refusal("unsupported metadata indexing")
		}
		index++
		if table == "gen_metadata" && size != 0 && size != len(data) {
			return refusal("generator metadata size disagrees")
		}
		*budget -= len(data)
		if *budget < 0 {
			return refusal("source size limit")
		}
		value, foundSourceOnly, e := decodeChild(fd.Message().FullName(), data, allowSourceOnly)
		if e != nil {
			return refuse(e)
		}
		if foundSourceOnly && hasSourceOnly != nil {
			*hasSourceOnly = true
		}
		list.Append(protoreflect.ValueOfMessage(value.ProtoReflect()))
	}
	return rows.Err()
}
