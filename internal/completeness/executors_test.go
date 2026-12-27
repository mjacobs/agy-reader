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
