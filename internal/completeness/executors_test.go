package completeness

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestExecutorLimits(t *testing.T) {
	for _, tc := range []struct {
		count         int
		size, largest int64
		want          bool
	}{
		{10000, 512 << 20, 4 << 20, true},
		{10001, 512 << 20, 4 << 20, false},
		{10000, 512<<20 + 1, 4 << 20, false},
		{10000, 512 << 20, 4<<20 + 1, false},
	} {
		if got := executorsInBounds(tc.count, tc.size, tc.largest); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

// Records that cannot be identified fail the comparison alone. The transcript stays
// usable, and a claim about the records then counts for the transcript only.
func TestUnreadableExecutorsLeaveTranscript(t *testing.T) {
	schema := strings.Replace(testfixture.Schema, "executor_metadata(idx INTEGER,data BLOB)", "executor_metadata(idx INTEGER PRIMARY KEY,data BLOB) WITHOUT ROWID", 1)
	if schema == testfixture.Schema {
		t.Fatal("schema unchanged")
	}
	path := filepath.Join(t.TempDir(), "source.db")
	db := testfixture.SourceWithSchema(t, path, []byte(syntheticRaw), schema)
	for i := range 17 {
		testfixture.Exec(t, db, "INSERT INTO executor_metadata(idx,data) VALUES (?,zeroblob(4194304))", i)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if set, err := ReadExecutorSet(t.Context(), path); err == nil {
		t.Fatalf("read records without row numbers: %+v", set)
	}
	s, err := ReadSyncSnapshot(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	a, r := s.VerifyResponses([]byte(syntheticRaw), []byte(syntheticPresentation))
	if r != (Result{Verified, TranscriptReason}) {
		t.Fatal(r)
	}
	set := &ExecutorSet{Records: make([]string, 17)}
	set.Digest = set.overall()
	claim := a.WithExecutors(set, nil)
	s.ReadExecutors(path, claim)
	if r = s.CheckAttestation([]byte(syntheticPresentation), claim); r != (Result{Verified, TranscriptReason}) {
		t.Fatal(r)
	}
	db = testfixture.OpenSource(t, path)
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET trajectory_id='changed'")
	if s, err = ReadSyncSnapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if r = s.CheckAttestation([]byte(syntheticPresentation), claim); r.State != Incomplete {
		t.Fatalf("a claim about another transcript: %+v", r)
	}
}

// The transcript and settings can each return to their attested bytes at
// different times. A live check and a manifest digest must see them together.
func TestExecutorProofRequiresOneDatabaseState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.db")
	db := testfixture.Source(t, path, []byte(syntheticRaw))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	record := testfixture.Message(t, "exa.cortex_pb.ExecutorMetadata", []byte(testfixture.Large.Record(0)))
	data := testfixture.Binary(t, record.ProtoReflect())
	for i := range testfixture.Large.N {
		testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES (?,?)", i, data)
	}
	read := func() *Snapshot {
		t.Helper()
		s, err := ReadSyncSnapshot(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	initial := read()
	set, err := ReadExecutorSet(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	a, result := initial.VerifyResponses([]byte(syntheticRaw), []byte(syntheticPresentation))
	if result.Reason != TranscriptReason {
		t.Fatal(result)
	}
	claim := a.WithExecutors(set, nil)
	if digest, err := initial.ExecutorsDigest(path); err != nil || digest != claim.SourceDigest {
		t.Fatalf("matching manifest evidence: %q, %v", digest, err)
	}
	if result := initial.CheckAttestation([]byte(syntheticPresentation), claim); result.Reason != ExecutorsReason {
		t.Fatalf("matching live evidence: %+v", result)
	}
	changed := testfixture.Message(t, "exa.cortex_pb.ExecutorMetadata", []byte(testfixture.Large.Record(1)))
	testfixture.Exec(t, db, "UPDATE executor_metadata SET data=? WHERE idx=2", testfixture.Binary(t, changed.ProtoReflect()))
	before := read()
	testfixture.Exec(t, db, "BEGIN; UPDATE trajectory_meta SET trajectory_id='changed'; UPDATE executor_metadata SET data=(SELECT data FROM executor_metadata WHERE idx=0) WHERE idx=2; COMMIT")

	if digest, err := before.ExecutorsDigest(path); err == nil && digest == claim.SourceDigest {
		t.Error("manifest accepted a transcript and executor settings from different database states")
	}
	before.ReadExecutors(path, claim)
	if result := before.CheckAttestation([]byte(syntheticPresentation), claim); result.Reason == ExecutorsReason {
		t.Error("live check accepted the same mixed evidence")
	}
}
