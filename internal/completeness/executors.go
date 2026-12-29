package completeness

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ExecutorsRepresentation is a verified transcript whose executor records were
// each compared with the daemon and are recorded by digest, not saved.
const ExecutorsRepresentation = "verified-transcript-executors-v1"

// ExecutorsProfile is the profile of an attestation with that representation.
const ExecutorsProfile = Profile + "/" + ExecutorsRepresentation

const ExecutorsReason = "verified; executor metadata checked but not saved"

// ExecutorsSourceOnlyReason is ExecutorsReason for a source that also carries
// declared source-only content, which agy did not send.
const ExecutorsSourceOnlyReason = SourceOnlyReason + "; executor metadata checked but not saved"

// TranscriptTooLargeReason is TranscriptReason for executor records that are over
// a limit of the comparison, so that no command can check them.
const TranscriptTooLargeReason = TranscriptReason + " (too large to check)"

// TranscriptLateReason is TranscriptReason for executor records that were checked,
// but could not be read again within ExecutorReadLimit to see whether they changed.
const TranscriptLateReason = TranscriptReason + " (could not be checked in time)"

const (
	maxExecutorRecord = 4 << 20
	// MaxExecutorJSON bounds one record's RPC JSON.
	MaxExecutorJSON = 2 * maxExecutorRecord
	// maxExecutorBytes bounds what one check of the source reads.
	maxExecutorBytes   int64 = 512 << 20
	maxExecutorRecords       = 10000
)

// ExecutorReadLimit bounds one pass over the stored records when a saved copy is
// checked. It is a variable for tests, which may run on a busy machine.
var ExecutorReadLimit = 15 * time.Second

// ExecutorSet identifies every stored executor record in order. A digest is of
// the stored bytes, so a recheck decodes nothing. Rules is the VerifierRevision
// an attested set was compared under.
type ExecutorSet struct {
	Rules   string   `json:"rules,omitempty"`
	Bytes   int64    `json:"bytes"`
	Digest  string   `json:"digest"`
	Records []string `json:"records"`
	rowids  []int64
}

// ExecutorCheck says why the last comparison did not cover every record, and for
// which stored records and rules that was.
type ExecutorCheck struct {
	Digest string `json:"digest,omitempty"`
	Rules  string `json:"rules"`
	Reason string `json:"reason"`
}

// ExecutorFault is a comparison failure that lies in the content of a record or
// page, so its text can be shown and saved.
type ExecutorFault string

func (e ExecutorFault) Error() string { return string(e) }

func executorFault(i int, reason any) error {
	return ExecutorFault(fmt.Sprintf("executor record %d: %v", i, reason))
}

const ErrExecutorsChanged = ExecutorFault("the conversation changed during the comparison")

func executorsInBounds(count int, size, largest int64) bool {
	return count <= maxExecutorRecords && size <= maxExecutorBytes && largest <= maxExecutorRecord
}

// ReadExecutorSet reads the executor records of the database at path, one at a
// time. It selects by rowid, because a sorted read of the blobs would keep all of
// them when idx has no index.
func ReadExecutorSet(ctx context.Context, path string) (*ExecutorSet, error) {
	return readExecutorSet(ctx, path, nil)
}

// ReadMatchingExecutorSet reads the records only as evidence for the specified
// transcript. Both must belong to the same SQLite read transaction.
func ReadMatchingExecutorSet(ctx context.Context, path, transcriptDigest string) (*ExecutorSet, error) {
	return readExecutorSet(ctx, path, &transcriptDigest)
}

func readExecutorSet(ctx context.Context, path string, transcriptDigest *string) (_ *ExecutorSet, err error) {
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err() // SQLite only says that it was interrupted
		}
	}()
	db, conn, err := openReadOnlySQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	set, err := readExecutorSetTx(ctx, tx)
	if err != nil || transcriptDigest == nil {
		return set, err
	}
	transcript, err := finishSnapshotTx(ctx, tx, true)
	if err != nil {
		return nil, err
	}
	if transcript.Digest != *transcriptDigest {
		return nil, ErrExecutorsChanged
	}
	return set, nil
}

func readExecutorSetTx(ctx context.Context, tx *sql.Tx) (*ExecutorSet, error) {
	rows, err := tx.QueryContext(ctx, "SELECT rowid,idx,length(data) FROM executor_metadata ORDER BY idx")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := &ExecutorSet{}
	var largest int64
	for rows.Next() {
		var rowid, size int64
		var idx int
		if err = rows.Scan(&rowid, &idx, &size); err != nil {
			return nil, err
		}
		if idx != len(set.rowids) {
			return nil, ExecutorFault("unsupported metadata indexing")
		}
		set.rowids = append(set.rowids, rowid)
		set.Bytes += size
		largest = max(largest, size)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !executorsInBounds(len(set.rowids), set.Bytes, largest) {
		return nil, ExecutorFault("executor records exceed the size limit")
	}
	stmt, err := tx.PrepareContext(ctx, "SELECT data FROM executor_metadata WHERE rowid=?")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, rowid := range set.rowids {
		var data []byte
		if err = stmt.QueryRowContext(ctx, rowid).Scan(&data); err != nil {
			return nil, err
		}
		set.Records = append(set.Records, recordDigest(data))
	}
	set.Digest = set.overall()
	return set, nil
}

func recordDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// overall binds the count, the total size and each record's digest, in order.
func (e *ExecutorSet) overall() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d\x00%d\x00", ExecutorsRepresentation, len(e.Records), e.Bytes)
	for _, r := range e.Records {
		_, _ = h.Write([]byte(r))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Equal reports whether both sets hold the same records.
func (e *ExecutorSet) Equal(o *ExecutorSet) bool {
	return e != nil && o != nil && e.Bytes == o.Bytes && e.Digest == o.Digest && slices.Equal(e.Records, o.Records)
}

func bindExecutors(transcript, executors string) string {
	sum := sha256.Sum256([]byte(ExecutorsProfile + "\x00" + transcript + "\x00" + executors))
	return hex.EncodeToString(sum[:])
}

// WithExecutors returns a, an attestation of the transcript alone, with the
// outcome of comparing the records in set: a claim about all of them when err is
// nil, and otherwise why there is none.
func (a *Attestation) WithExecutors(set *ExecutorSet, err error) *Attestation {
	out := *a
	out.Compared, out.ExecutorCheck = nil, nil
	if err != nil {
		out.ExecutorCheck = &ExecutorCheck{Rules: VerifierRevision, Reason: err.Error()}
		if set != nil {
			out.ExecutorCheck.Digest = set.Digest
		}
		return &out
	}
	compared := *set
	compared.Rules = VerifierRevision
	out.Profile, out.Representation, out.Executors = ExecutorsProfile, ExecutorsRepresentation, &compared
	out.SourceDigest = bindExecutors(a.SourceDigest, set.Digest)
	return &out
}

// KeepExecutors returns a, about to replace saved, with what an earlier
// comparison found: its claim while the transcript is still the one it was made
// for, and otherwise the records it covered, so that the next one can skip those.
func (a *Attestation) KeepExecutors(saved *Attestation) *Attestation {
	set := saved.compared()
	if set == nil || a.Representation != TranscriptRepresentation {
		return a
	}
	if a.ExecutorCheck == nil && saved.Executors != nil && len(set.Records) == a.OmittedExecutors &&
		saved.SourceDigest == bindExecutors(a.SourceDigest, set.Digest) {
		return a.WithExecutors(set, nil)
	}
	out := *a
	out.Compared = set
	return &out
}

// compared returns the records that an earlier comparison covered under the
// current rules and profile, whether or not they are still stored.
func (a *Attestation) compared() *ExecutorSet {
	if a == nil || a.State != "" {
		return nil
	}
	var set *ExecutorSet
	switch {
	case a.Representation == ExecutorsRepresentation && a.Profile == ExecutorsProfile:
		set = a.Executors
	case a.Representation == TranscriptRepresentation && a.Profile == Profile+"/"+TranscriptRepresentation:
		set = a.Compared
	}
	if set == nil || set.Rules != VerifierRevision || set.Digest != set.overall() {
		return nil
	}
	return set
}

// ProvenBy is how many leading records an earlier comparison recorded in a
// already covered with exactly the bytes stored now.
func (e *ExecutorSet) ProvenBy(a *Attestation) int {
	n, set := 0, a.compared()
	for set != nil && n < len(e.Records) && n < len(set.Records) && e.Records[n] == set.Records[n] {
		n++
	}
	return n
}

// transcriptClaim is what an attestation of the executor records says about the
// transcript in s. Its source digest is empty when that is another transcript.
func (s *Snapshot) transcriptClaim(a *Attestation) *Attestation {
	if a == nil || a.Representation != ExecutorsRepresentation || a.Profile != ExecutorsProfile || a.Executors == nil || s.OmittedExecutors == 0 {
		return a
	}
	claim := *a
	claim.Profile, claim.Representation, claim.SourceDigest = s.Profile, TranscriptRepresentation, ""
	if a.SourceDigest == bindExecutors(s.Digest, a.Executors.Digest) {
		claim.SourceDigest = s.Digest
	}
	return &claim
}

// ReadExecutors reads the executor records of the database at path that s left
// out, if a claims that they were compared. Without them, CheckAttestation answers
// for the transcript alone.
func (s *Snapshot) ReadExecutors(path string, a *Attestation) {
	if s.OmittedExecutors > 0 && a != nil && a.Executors != nil {
		_, err := s.ExecutorsDigest(path)
		s.executorsLate = errors.Is(err, context.DeadlineExceeded)
	}
}

// ExecutorsDigest is the source digest of an attestation that covers s and the
// executor records of the database at path, which it reads. The caller's deadline
// is meant for the transcript, so this has its own.
func (s *Snapshot) ExecutorsDigest(path string) (_ string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), ExecutorReadLimit)
	defer cancel()
	if s.executors, err = ReadMatchingExecutorSet(ctx, path, s.Digest); err != nil {
		return "", err
	}
	return bindExecutors(s.Digest, s.executors.Digest), nil
}

// transcriptReason is the reason of a verified result for a, which covers the
// transcript in s: whether its executor records are known to be checked too.
func (s *Snapshot) transcriptReason(a *Attestation) string {
	switch {
	case a.Executors != nil && s.executors.Equal(a.compared()):
		return a.ExecutorsVerifiedReason()
	case s.ExecutorsTooLarge:
		return TranscriptTooLargeReason
	case s.executorsLate && a.compared() != nil:
		return TranscriptLateReason
	}
	return TranscriptReason
}

// ExecutorsVerifiedReason is the reason of a result that rests on a's comparison
// of every executor record.
func (a *Attestation) ExecutorsVerifiedReason() string {
	if a.Reason == SourceOnlyReason {
		return ExecutorsSourceOnlyReason
	}
	return ExecutorsReason
}

// ExecutorReader rereads single records outside any long transaction. Each must
// still have the bytes that set saw.
type ExecutorReader struct {
	set  *ExecutorSet
	db   *sql.DB
	conn *sql.Conn
}

func (e *ExecutorSet) Open(ctx context.Context, path string) (*ExecutorReader, error) {
	db, conn, err := openReadOnlySQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	return &ExecutorReader{e, db, conn}, nil
}

func (r *ExecutorReader) Close() { _ = r.conn.Close(); _ = r.db.Close() }

// Compare applies the whole-trajectory comparison to one record, so the same
// rules decide as for a conversation small enough to be compared at once.
func (r *ExecutorReader) Compare(ctx context.Context, i int, raw json.RawMessage) error {
	var data []byte
	err := r.conn.QueryRowContext(ctx, "SELECT data FROM executor_metadata WHERE rowid=? AND idx=?", r.set.rowids[i], i).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || err == nil && recordDigest(data) != r.set.Records[i] {
		return ErrExecutorsChanged
	}
	if err != nil {
		return err
	}
	m, err := newMessage(trajectoryName)
	if err != nil {
		return err
	}
	fd := m.ProtoReflect().Descriptor().Fields().ByName("executor_metadatas")
	value, sourceOnly, err := decodeChild(fd.Message().FullName(), data, true)
	if err != nil {
		return executorFault(i, err)
	}
	if sourceOnly {
		return executorFault(i, "has source-only fields")
	}
	m.ProtoReflect().Mutable(fd).List().Append(protoreflect.ValueOfMessage(value.ProtoReflect()))
	incoming, err := rpcMessage(slices.Concat([]byte(`{"executorMetadatas":[`), raw, []byte(`]}`)))
	if err != nil {
		return executorFault(i, err)
	}
	if !proto.Equal(m, incoming) {
		return executorFault(i, PersistedRPCMismatch)
	}
	return nil
}
