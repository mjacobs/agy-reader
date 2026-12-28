package cache_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/privatefs"
	"github.com/mjacobs/agy-reader/internal/testperm"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestSidecarRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "abc.trajectory.json")

	in := &daemon.Trajectory{
		CascadeID: "abc",
		Source:    "CORTEX_TRAJECTORY_SOURCE_CLI",
		Steps: []daemon.Step{
			{
				Type:      "CORTEX_STEP_TYPE_USER_INPUT",
				Status:    "COMPLETED",
				UserInput: &daemon.UserInput{UserResponse: "hello world"},
			},
			{
				Type:   "CORTEX_STEP_TYPE_RUN_COMMAND",
				Status: "COMPLETED",
				RunCommand: &daemon.RunCommand{
					CommandLine:    "ls",
					Cwd:            "/tmp",
					CombinedOutput: []byte(`"a\nb\n"`),
				},
			},
		},
	}
	if cache.Exists(path) {
		t.Fatal("sidecar should not exist yet")
	}
	if err := cache.Write(path, in); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !cache.Exists(path) {
		t.Fatal("sidecar should exist after write")
	}
	out, err := cache.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if out.CascadeID != "abc" || len(out.Steps) != 2 {
		t.Fatalf("unexpected trajectory: %+v", out)
	}
	if out.Steps[0].UserInput == nil || out.Steps[0].UserInput.UserResponse != "hello world" {
		t.Errorf("user input lost: %+v", out.Steps[0])
	}
	if out.Steps[1].RunCommand == nil || out.Steps[1].RunCommand.CommandLine != "ls" {
		t.Errorf("run command lost: %+v", out.Steps[1])
	}
}

func TestSidecarReadMissing(t *testing.T) {
	_, err := cache.Read(filepath.Join(t.TempDir(), "nope.json"))
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("expected fs.ErrNotExist, got %v", err)
	}
}

func TestWriteNil(t *testing.T) {
	err := cache.Write(filepath.Join(t.TempDir(), "x.json"), nil)
	if err == nil {
		t.Fatal("expected error for nil")
	}
}

func TestWritePreservesRawUnknownFieldsAndLargeNumbers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "raw.trajectory.json")
	raw := []byte(`{"cascadeId":"11111111-1111-1111-1111-111111111111","future":{"large":900719925474099312345678901234567890,"nested":{"unknown":true}},"steps":[]}`)

	traj := &daemon.Trajectory{
		CascadeID: "11111111-1111-1111-1111-111111111111",
		RawJSON:   raw,
	}
	if err := cache.Write(path, traj); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"future"`,
		`900719925474099312345678901234567890`,
		`"unknown":true`,
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("raw sidecar lost %s:\n%s", want, got)
		}
	}

	reread, err := cache.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Contains(reread.RawJSON, []byte(`900719925474099312345678901234567890`)) {
		t.Errorf("Read did not retain raw JSON: %s", reread.RawJSON)
	}
}

func TestWritePreservesExistingReaderMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "refresh.trajectory.json")
	const parent = "11111111-1111-1111-1111-111111111111"
	existing := []byte(`{"cascadeId":"22222222-2222-2222-2222-222222222222","agyReader":{"parentCascadeId":"` + parent + `","future":{"large":900719925474099312345678901234567890}},"steps":[]}`)
	if err := os.WriteFile(path, existing, 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := []byte(`{"cascadeId":"22222222-2222-2222-2222-222222222222","daemonFuture":{"kept":true},"steps":[]}`)
	if err := cache.Write(path, &daemon.Trajectory{RawJSON: fresh}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"parentCascadeId"`, parent, `900719925474099312345678901234567890`, `"daemonFuture"`} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("refreshed sidecar lost %s:\n%s", want, got)
		}
	}
}

// A sidecar left unparseable by a crash or a truncated write holds no
// recoverable agyReader block, so a fresh daemon payload must be allowed to
// replace it. Failing instead would wedge the cache on that file forever.
func TestWriteOverwritesCorruptExistingSidecar(t *testing.T) {
	fresh := []byte(`{"cascadeId":"22222222-2222-2222-2222-222222222222","steps":[]}`)
	for _, tc := range []struct {
		name     string
		existing string
	}{
		{"truncated", `{"cascadeId":"2222222`},
		{"empty", ``},
		{"not an object", `["nope"]`},
		{"json null", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "corrupt.trajectory.json")
			if err := os.WriteFile(path, []byte(tc.existing), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := cache.Write(path, &daemon.Trajectory{RawJSON: fresh}); err != nil {
				t.Fatalf("Write over %s sidecar: %v", tc.name, err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(got, []byte(`"cascadeId"`)) {
				t.Errorf("fresh payload did not replace %s sidecar:\n%s", tc.name, got)
			}
		})
	}
}

func TestWriteRestrictsExistingSidecarEvenWhenBytesMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "same.trajectory.json")
	raw := []byte("{\"cascadeId\":\"11111111-1111-1111-1111-111111111111\",\"steps\":[]}\n")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cache.Write(path, &daemon.Trajectory{RawJSON: raw}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	testperm.Check(t, path, info, true)
}

func TestWriteAdvancesMtimeWhenContentMatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "same.trajectory.json")
	raw := []byte("{\"cascadeId\":\"11111111-1111-1111-1111-111111111111\",\"steps\":[]}\n")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := cache.Write(path, &daemon.Trajectory{RawJSON: raw}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().After(oldTime) {
		t.Fatalf("mtime not advanced: got %v, want > %v", info.ModTime(), oldTime)
	}
}

func TestStampParentCascadeIDPreservesReaderFieldsAndIsIdempotent(t *testing.T) {
	const (
		oldParent = "11111111-1111-1111-1111-111111111111"
		newParent = "22222222-2222-2222-2222-222222222222"
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "child.trajectory.json")
	original := []byte(`{
  "cascadeId": "33333333-3333-3333-3333-333333333333",
  "futureNumber": 900719925474099312345678901234567890,
  "futureObject": {"kept": [1, 2, 3]},
  "agyReader": {"parentCascadeId": "` + oldParent + `", "futureReaderField": {"kept": true}},
  "steps": []
}`)
	if err := os.WriteFile(path, original, 0o640); err != nil {
		t.Fatal(err)
	}

	changed, err := cache.StampParentCascadeID(path, newParent)
	if err != nil {
		t.Fatalf("StampParentCascadeID: %v", err)
	}
	if !changed {
		t.Fatal("first stamp should report a change")
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		newParent,
		`900719925474099312345678901234567890`,
		`"futureReaderField"`,
		`"futureObject"`,
	} {
		if !strings.Contains(string(first), want) {
			t.Errorf("stamped sidecar lost %q:\n%s", want, first)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	testperm.Check(t, path, info, true)
	mtime := info.ModTime()

	// Give a rewrite enough time to produce an observably different mtime.
	time.Sleep(10 * time.Millisecond)
	changed, err = cache.StampParentCascadeID(path, newParent)
	if err != nil {
		t.Fatalf("second StampParentCascadeID: %v", err)
	}
	if changed {
		t.Fatal("same stamp should be a no-op")
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("idempotent stamp changed file bytes")
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Errorf("idempotent stamp changed mtime: %s -> %s", mtime, info.ModTime())
	}
}

func TestStampParentCascadeIDTreatsUUIDCaseAsEquivalent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child.trajectory.json")
	const upper = "AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"
	original := []byte(`{"cascadeId":"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb","agyReader":{"parentCascadeId":"` + upper + `"},"steps":[]}`)
	// Start private on both Windows and Unix so a permission repair is not a stamp.
	f, err := privatefs.Create(nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(original); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mtime := info.ModTime()

	changed, err := cache.StampParentCascadeID(path, strings.ToLower(upper))
	if err != nil {
		t.Fatalf("StampParentCascadeID: %v", err)
	}
	if changed {
		t.Fatal("case-only equivalent stamp should be a no-op")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("case-only equivalent stamp changed bytes")
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Fatal("case-only equivalent stamp changed mtime")
	}
}

func TestClearParentCascadeIDPreservesPayloadAndReaderSiblings(t *testing.T) {
	for _, sibling := range []string{"", `,"futureReaderField":{"kept":true}`} {
		t.Run(sibling, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sidecar.trajectory.json")
			original := `{"cascadeId":"33333333-3333-3333-3333-333333333333","futureNumber":900719925474099312345678901234567890,"futureObject":{"kept":[1,2,3]},"agyReader":{"parentCascadeId":"11111111-1111-1111-1111-111111111111"` + sibling + `},"steps":[]}`
			if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
				t.Fatal(err)
			}
			changed, err := cache.ClearParentCascadeID(path)
			if err != nil || !changed {
				t.Fatalf("clear: %v, %v", changed, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "parentCascadeId") {
				t.Fatal("parent remains")
			}
			if strings.Contains(string(data), "agyReader") != (sibling != "") {
				t.Fatal("wrong reader namespace retention")
			}
			for _, value := range []string{"900719925474099312345678901234567890", "futureObject", "kept"} {
				if !strings.Contains(string(data), value) {
					t.Fatalf("lost payload %s", value)
				}
			}
			if sibling != "" && !strings.Contains(string(data), "futureReaderField") {
				t.Fatal("lost reader sibling")
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			testperm.Check(t, path, info, true)
			changed, err = cache.ClearParentCascadeID(path)
			if err != nil || changed {
				t.Fatalf("second clear: %v, %v", changed, err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(data, after) {
				t.Fatal("no-op changed bytes")
			}
		})
	}
}

// A content-changing write must land the verification stamp, not the rename's
// wall clock. Watch mode passes the source mtime it observed *before* fetching;
// if the rewritten sidecar kept the (newer) rename time, a source write that
// landed during the fetch would look older than the sidecar and the next tick
// would consider the session fresh, hiding the missing turn.
func TestWriteVerifiedStampsRewrittenSidecarWithSourceMtime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rewritten.trajectory.json")
	source := filepath.Join(dir, "rewritten.pb")
	if err := os.WriteFile(path, []byte("{\"cascadeId\":\"11111111-1111-1111-1111-111111111111\",\"steps\":[]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The fetch observed this source mtime before it started.
	verifiedAt := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(source, verifiedAt, verifiedAt); err != nil {
		t.Fatal(err)
	}

	// The source is written again while the fetch is in flight, so its mtime
	// now sits between verifiedAt and the write below.
	duringFetch := verifiedAt.Add(30 * time.Minute)
	if err := os.WriteFile(source, []byte("new turn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(source, duringFetch, duringFetch); err != nil {
		t.Fatal(err)
	}

	fresh := []byte(`{"cascadeId":"11111111-1111-1111-1111-111111111111","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"new turn"}}]}`)
	testfixture.LegacySource(t, source, fresh)
	if err := os.Chtimes(source, duringFetch, duringFetch); err != nil {
		t.Fatal(err)
	}
	snapshot, err := completeness.ReadSnapshot(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	attestation, result := snapshot.VerifyResponses(fresh, fresh)
	if result.State != completeness.Verified {
		t.Fatal(result)
	}
	if err := cache.WriteVerified(path, &daemon.Trajectory{RawJSON: fresh, Verification: attestation}, verifiedAt); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(verifiedAt) {
		t.Fatalf("sidecar mtime = %v, want the verification stamp %v", info.ModTime(), verifiedAt)
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sourceInfo.ModTime().After(info.ModTime()) {
		t.Fatalf("source (%v) is not newer than sidecar (%v): the next tick would not refetch",
			sourceInfo.ModTime(), info.ModTime())
	}
}

// A permission-only repair is not a content rewrite: the file keeps its mtime,
// so the forward-only guard must still apply and an already-newer stamp must
// not be walked backwards.
func TestWriteVerifiedDoesNotRewindMtimeForPermissionOnlyRepair(t *testing.T) {
	path := filepath.Join(t.TempDir(), "same.trajectory.json")
	raw := []byte("{\"cascadeId\":\"11111111-1111-1111-1111-111111111111\",\"steps\":[]}\n")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// os.WriteFile's mode is masked by the process umask, so a restrictive
	// umask would create the file at 0600 and the test would never reach the
	// permission-repair path it exists to cover.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else {
		testperm.Check(t, path, info, false)
	}
	newer := time.Now().Truncate(time.Second)
	if err := os.Chtimes(path, newer, newer); err != nil {
		t.Fatal(err)
	}
	older := newer.Add(-1 * time.Hour)

	if err := cache.WriteVerified(path, &daemon.Trajectory{RawJSON: raw}, older); err != nil {
		t.Fatalf("WriteVerified: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	testperm.Check(t, path, info, true)
	if !info.ModTime().Equal(newer) {
		t.Fatalf("mtime = %v, want the existing newer mtime %v", info.ModTime(), newer)
	}
}

func TestConcurrentCaptureKeepsVerifiedPublication(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.trajectory.json")
	traj := &daemon.Trajectory{CascadeID: "a", RawJSON: []byte(`{"cascadeId":"a","steps":[]}`)}
	stamp := time.Now()
	done := make(chan error)
	go func() { _, err := cache.Capture(p, traj, "a", "unsupported projection", stamp); done <- err }()
	verified := []byte("verified payload")
	tmp := p + ".verified"
	if err := os.WriteFile(tmp, verified, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// A later capture may save a second file, but never touches this one.
	if _, err := cache.Capture(p, traj, "a", "unsupported projection", stamp); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(got, verified) {
		t.Fatal(string(got), err)
	}
}

func TestWriteVerifiedRepairsDuplicateKeysInExistingReaderMetadata(t *testing.T) {
	fresh := []byte(`{"cascadeId":"11111111-1111-4111-8111-111111111111","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hello"}}]}`)
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "session.db")
	testfixture.Source(t, sourcePath, fresh)

	snapshot, err := completeness.ReadSnapshot(t.Context(), sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	attestation, res := snapshot.VerifyResponses(fresh, fresh)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses = %+v", res)
	}
	stamp := time.Now().Truncate(time.Second)

	t.Run("nested duplicate inside agyReader", func(t *testing.T) {
		sidecarPath := filepath.Join(t.TempDir(), "session.trajectory.json")
		if err := cache.WriteVerified(sidecarPath, &daemon.Trajectory{RawJSON: fresh, Verification: attestation, SourcePath: sourcePath}, stamp); err != nil {
			t.Fatalf("initial WriteVerified: %v", err)
		}
		initial, err := os.ReadFile(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := strings.Replace(string(initial), `"completeness":`, `"future":{"label":"old","label":"new"},"completeness":`, 1)
		if corrupt == string(initial) {
			t.Fatal("failed to inject duplicate key into agyReader")
		}
		if err := os.WriteFile(sidecarPath, []byte(corrupt), 0o600); err != nil {
			t.Fatal(err)
		}
		if check := snapshot.CheckAttestation([]byte(corrupt), completeness.ReadAttestation([]byte(corrupt))); check.State != completeness.Unknown {
			t.Fatalf("precondition CheckAttestation = %+v, want Unknown", check)
		}

		if err := cache.WriteVerified(sidecarPath, &daemon.Trajectory{RawJSON: fresh, Verification: attestation, SourcePath: sourcePath}, stamp); err != nil {
			t.Fatalf("refresh WriteVerified: %v", err)
		}
		saved, err := os.ReadFile(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(saved, []byte(`"label"`)) {
			t.Fatalf("malformed agyReader child survived refresh:\n%s", saved)
		}
		if check := snapshot.CheckAttestation(saved, completeness.ReadAttestation(saved)); check != (completeness.Result{State: completeness.Verified}) {
			t.Fatalf("CheckAttestation after refresh = %+v, want Verified", check)
		}
	})

	t.Run("duplicate top-level agyReader", func(t *testing.T) {
		sidecarPath := filepath.Join(t.TempDir(), "session.trajectory.json")
		attJSON, err := json.Marshal(attestation)
		if err != nil {
			t.Fatal(err)
		}
		dup := strings.Replace(
			string(fresh),
			`"metadata":{}`,
			`"agyReader":{"other":1},"agyReader":{"future":{"label":"old"},"completeness":`+string(attJSON)+`},"metadata":{}`,
			1,
		)
		if err := os.WriteFile(sidecarPath, []byte(dup), 0o600); err != nil {
			t.Fatal(err)
		}
		if check := snapshot.CheckAttestation([]byte(dup), completeness.ReadAttestation([]byte(dup))); check.State != completeness.Unknown {
			t.Fatalf("precondition CheckAttestation = %+v, want Unknown", check)
		}

		if err := cache.WriteVerified(sidecarPath, &daemon.Trajectory{RawJSON: fresh, Verification: attestation, SourcePath: sourcePath}, stamp); err != nil {
			t.Fatalf("refresh WriteVerified: %v", err)
		}
		saved, err := os.ReadFile(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(saved, []byte(`"future"`)) {
			t.Fatalf("duplicate agyReader value survived refresh:\n%s", saved)
		}
		if check := snapshot.CheckAttestation(saved, completeness.ReadAttestation(saved)); check != (completeness.Result{State: completeness.Verified}) {
			t.Fatalf("CheckAttestation after refresh = %+v, want Verified", check)
		}
	})

	t.Run("StampParentCascadeID refuses duplicate-key sidecar", func(t *testing.T) {
		dupPath := filepath.Join(t.TempDir(), "dup.trajectory.json")
		dupSidecar := []byte(`{"cascadeId":"33333333-3333-4333-8333-333333333333","metadata":{"a":1},"metadata":{"a":2},"steps":[]}`)
		if err := os.WriteFile(dupPath, dupSidecar, 0o600); err != nil {
			t.Fatal(err)
		}
		changed, err := cache.StampParentCascadeID(dupPath, "11111111-1111-4111-8111-111111111111")
		if err == nil || changed {
			t.Fatalf("StampParentCascadeID = (%v, %v); want (false, error)", changed, err)
		}
		got, readErr := os.ReadFile(dupPath)
		if readErr != nil || !bytes.Equal(got, dupSidecar) {
			t.Fatalf("sidecar modified on refused stamp: readErr=%v got=%s", readErr, got)
		}
	})
}

func TestWriteVerifiedReplacesOverlyNestedReaderMetadata(t *testing.T) {
	fresh := []byte(`{"cascadeId":"11111111-1111-4111-8111-111111111111","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hello"}}]}`)
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "session.db")
	testfixture.Source(t, sourcePath, fresh)

	snapshot, err := completeness.ReadSnapshot(t.Context(), sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	attestation, res := snapshot.VerifyResponses(fresh, fresh)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses = %+v", res)
	}
	stamp := time.Now().Truncate(time.Second)

	writeNestedSidecar := func(t *testing.T, path string, bracketDepth int) {
		t.Helper()
		nested := strings.Repeat("[", bracketDepth) + "0" + strings.Repeat("]", bracketDepth)
		existing := strings.Replace(
			string(fresh),
			`"metadata":{}`,
			`"agyReader":{"future":`+nested+`},"metadata":{}`,
			1,
		)
		if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("depth 10001 sidecar replaced", func(t *testing.T) {
		sidecarPath := filepath.Join(t.TempDir(), "session.trajectory.json")
		writeNestedSidecar(t, sidecarPath, 9999)
		if err := cache.WriteVerified(sidecarPath, &daemon.Trajectory{RawJSON: fresh, Verification: attestation, SourcePath: sourcePath}, stamp); err != nil {
			t.Fatalf("WriteVerified failed on overly nested sidecar: %v", err)
		}
		saved, err := os.ReadFile(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(saved, []byte(`"future"`)) {
			t.Fatalf("overly nested agyReader child survived refresh:\n%s", saved)
		}
		if check := snapshot.CheckAttestation(saved, completeness.ReadAttestation(saved)); check != (completeness.Result{State: completeness.Verified}) {
			t.Fatalf("CheckAttestation after refresh = %+v, want Verified", check)
		}
	})

	t.Run("depth 10000 sidecar preserved", func(t *testing.T) {
		sidecarPath := filepath.Join(t.TempDir(), "session.trajectory.json")
		writeNestedSidecar(t, sidecarPath, 9998)
		if err := cache.WriteVerified(sidecarPath, &daemon.Trajectory{RawJSON: fresh, Verification: attestation, SourcePath: sourcePath}, stamp); err != nil {
			t.Fatalf("WriteVerified failed on depth 10000 sidecar: %v", err)
		}
		saved, err := os.ReadFile(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(saved, []byte(`"future"`)) {
			t.Fatalf("valid depth 10000 agyReader child was dropped")
		}
		if check := snapshot.CheckAttestation(saved, completeness.ReadAttestation(saved)); check != (completeness.Result{State: completeness.Verified}) {
			t.Fatalf("CheckAttestation after refresh = %+v, want Verified", check)
		}
	})
}

func TestWriteRefusesDuplicateKeysInConstructedTrajectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "11111111-1111-4111-8111-111111111111.trajectory.json")
	traj := &daemon.Trajectory{
		CascadeID: "11111111-1111-4111-8111-111111111111",
		Metadata: daemon.TrajectoryMetadata{
			SourceMetadata: json.RawMessage(`{"label":"old","label":"new"}`),
		},
	}
	err := cache.Write(path, traj)
	if err == nil {
		saved, _ := os.ReadFile(path)
		t.Fatalf("Write accepted duplicate keys; saved sidecar:\n%s", saved)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("refused write left a sidecar behind: %v", statErr)
	}
}

// agy-reader#s7fh: damaged sidecars that are valid non-object JSON (such as
// `null` or `[]`) or empty must be rejected by cache.Read rather than parsed
// into an empty Trajectory.
func TestSidecarReadRejectsNonObjectJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"null", "null\n"},
		{"whitespace null", "  null  "},
		{"empty", ""},
		{"array", "[]"},
		{"string", `"hello"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.trajectory.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if traj, err := cache.Read(path); err == nil || traj != nil {
				t.Fatalf("cache.Read(%q) = (%+v, %v), want error", tc.body, traj, err)
			}
		})
	}
}

func TestReplaceVerifiedInRefusesMismatchedSourceDir(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(base, "old")
	newDir := filepath.Join(base, "new")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	convLink := filepath.Join(base, "conversations")
	if err := os.Symlink("old", convLink); err != nil {
		t.Fatal(err)
	}

	const id = "11111111-1111-4111-8111-111111111111"
	raw := []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"new-copy"},"metadata":{}}],"metadata":{}}`)
	dbPath := filepath.Join(newDir, id+".db")
	testfixture.Source(t, dbPath, raw)

	snap, err := completeness.ReadSyncSnapshot(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res, _ := snap.Verify(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("Verify = %+v", res)
	}

	subOld, err := os.OpenRoot(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	defer subOld.Close()

	// Repoint conversations to new while the caller still holds a stale handle to old.
	tmpLink := convLink + ".next"
	if err := os.Symlink("new", tmpLink); err != nil {
		t.Fatal(err)
	}
	// Windows cannot rename a directory link over an existing link.
	if runtime.GOOS == "windows" {
		if err := os.Remove(convLink); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(tmpLink, convLink); err != nil {
		t.Fatal(err)
	}

	traj := &daemon.Trajectory{
		RawJSON:      raw,
		Verification: att,
		SourcePath:   filepath.Join(convLink, id+".db"),
	}
	if _, err := cache.ReplaceVerifiedIn(subOld, id+".trajectory.json", traj, time.Now()); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse publishing when SourcePath dir does not match target dir")
	}
	if _, err := os.Stat(filepath.Join(oldDir, id+".trajectory.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected no sidecar in old dir, got err=%v", err)
	}
}

func TestReplaceVerifiedInSnapshotFallback(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	convDir := filepath.Join(base, "conversations")
	snapDir := filepath.Join(base, "snapshot")
	otherDir := filepath.Join(base, "other")
	for _, dir := range []string{convDir, snapDir, otherDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const id = "11111111-1111-4111-8111-111111111111"
	raw := []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"verified"},"metadata":{}}],"metadata":{}}`)
	snapDB := filepath.Join(snapDir, id+".db")
	testfixture.Source(t, snapDB, raw)
	snap, err := completeness.ReadSyncSnapshot(context.Background(), snapDB)
	if err != nil {
		t.Fatal(err)
	}
	att, res, _ := snap.Verify(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("Verify = %+v", res)
	}

	sub, err := os.OpenRoot(convDir)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Mismatched source dir must still be refused even with SnapshotPath set.
	mismatched := &daemon.Trajectory{
		RawJSON:      raw,
		Verification: att,
		SourcePath:   filepath.Join(otherDir, id+".db"),
		SnapshotPath: snapDB,
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", mismatched, time.Now()); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse mismatched source dir even with SnapshotPath")
	}

	// Modified live source in convDir must still be refused rather than falling back.
	liveDB := filepath.Join(convDir, id+".db")
	changedRaw := []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"changed"},"metadata":{}}],"metadata":{}}`)
	if err := testfixture.Source(t, liveDB, changedRaw).Close(); err != nil {
		t.Fatal(err)
	}
	modified := &daemon.Trajectory{
		RawJSON:      raw,
		Verification: att,
		SourcePath:   liveDB,
		SnapshotPath: snapDB,
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, time.Now()); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse stale attestation when live source still exists")
	}

	// A dangling symlink at SourcePath is still present via Lstat, so it must
	// not fall back to SnapshotPath.
	if err := os.Rename(liveDB, filepath.Join(otherDir, id+".db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("missing", id+".db"), liveDB); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, time.Now()); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse dangling symlink SourcePath even with SnapshotPath")
	}
	if err := os.Remove(liveDB); err != nil {
		t.Fatal(err)
	}

	// When the live source is archived out of convDir and no sidecar exists yet,
	// SnapshotPath satisfies the check and publishes the sidecar.
	stamp := time.Now().Add(-time.Minute)
	replaced, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, stamp)
	if err != nil || !replaced {
		t.Fatalf("ReplaceVerifiedIn after archive = (%v, %v), want (true, nil)", replaced, err)
	}
	sidecarPath := filepath.Join(convDir, id+".trajectory.json")
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("expected published sidecar after archive: %v", err)
	}

	// When a sidecar already exists (even with the same timestamp), SnapshotPath
	// fallback must refuse to overwrite it.
	if err := os.WriteFile(sidecarPath, changedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(sidecarPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, stamp); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse overwriting existing sidecar from SnapshotPath")
	}
	got, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, changedRaw) {
		t.Fatalf("existing sidecar was modified: got %s, want %s", got, changedRaw)
	}

	// A symlink at the sidecar path pointing to an unverified capture must still
	// be refused by SnapshotPath fallback.
	unverifiedTarget := filepath.Join(otherDir, "unverified.json")
	if created, err := cache.Capture(unverifiedTarget, &daemon.Trajectory{
		CascadeID: id,
		RawJSON:   changedRaw,
	}, id, "unsupported projection", stamp); err != nil || !created {
		t.Fatalf("Capture target = (%v, %v), want (true, nil)", created, err)
	}
	if err := os.Remove(sidecarPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unverifiedTarget, sidecarPath); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, stamp); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse overwriting symlink sidecar from SnapshotPath")
	}

	// An existing unverified capture file is replaced with the verified export.
	if err := os.Remove(sidecarPath); err != nil {
		t.Fatal(err)
	}
	if created, err := cache.CaptureIn(sub, id+".trajectory.json", &daemon.Trajectory{
		CascadeID: id,
		RawJSON:   changedRaw,
	}, id, "unsupported projection", stamp); err != nil || !created {
		t.Fatalf("CaptureIn = (%v, %v), want (true, nil)", created, err)
	}
	replaced, err = cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, stamp)
	if err != nil || !replaced {
		t.Fatalf("ReplaceVerifiedIn over unverified capture = (%v, %v), want (true, nil)", replaced, err)
	}
	got, err = os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if a := completeness.ReadAttestation(got); a == nil || a.State != "" {
		t.Fatalf("expected verified attestation after replacing unverified capture, got %+v", a)
	}
	if !bytes.Contains(got, []byte(`"verified"`)) {
		t.Fatalf("expected verified payload in replaced sidecar, got %s", got)
	}

	// When SnapshotFallback reports a changed archived source, missing
	// destinations must not be populated with the stale backup.
	if err := os.Remove(sidecarPath); err != nil {
		t.Fatal(err)
	}
	changedSnapDB := filepath.Join(snapDir, "changed-"+id+".db")
	testfixture.Source(t, changedSnapDB, changedRaw)
	staleFallback := &daemon.Trajectory{
		RawJSON:      raw,
		Verification: att,
		SourcePath:   liveDB,
		SnapshotPath: snapDB,
		SnapshotFallback: func(ctx context.Context) (*completeness.Snapshot, error) {
			return completeness.ReadSyncSnapshot(ctx, changedSnapDB)
		},
	}
	if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", staleFallback, stamp); err == nil {
		t.Fatal("expected ReplaceVerifiedIn to refuse publishing when SnapshotFallback reflects a changed source")
	}
	if _, err := os.Lstat(sidecarPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected missing sidecar after SnapshotFallback refusal, got %v", err)
	}

	// Case-folded duplicate keys in an existing sidecar must never be accepted
	// as an unverified capture for SnapshotPath replacement.
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "agyReader case variant",
			body: `{"cascadeId":"` + id + `","agyreader":{"completeness":{"state":""}},"agyReader":{"completeness":{"state":"unverified","reason":"r"}}}`,
		},
		{
			name: "cascadeId case variant",
			body: `{"cascadeId":"` + id + `","cascadeid":"` + id + `","agyReader":{"completeness":{"state":"unverified","reason":"r"}}}`,
		},
		{
			name: "state case variant",
			body: `{"cascadeId":"` + id + `","agyReader":{"completeness":{"state":"unverified","State":"verified","reason":"r"}}}`,
		},
	} {
		if err := os.WriteFile(sidecarPath, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := cache.ReplaceVerifiedIn(sub, id+".trajectory.json", modified, stamp); err == nil {
			t.Fatalf("%s: expected ReplaceVerifiedIn to refuse case-folded duplicate JSON keys", tc.name)
		}
		_ = os.Remove(sidecarPath)
	}
}

func TestCaptureInRefusesMismatchedSourceDir(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(base, "old")
	newDir := filepath.Join(base, "new")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	convLink := filepath.Join(base, "conversations")
	if err := os.Symlink("old", convLink); err != nil {
		t.Fatal(err)
	}

	const id = "11111111-1111-4111-8111-111111111111"
	raw := []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"old-copy"},"metadata":{}}],"metadata":{}}`)
	testfixture.Source(t, filepath.Join(newDir, id+".db"), raw)

	subOld, err := os.OpenRoot(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	defer subOld.Close()

	// Repoint conversations to new while the caller still holds a stale handle to old.
	tmpLink := convLink + ".next"
	if err := os.Symlink("new", tmpLink); err != nil {
		t.Fatal(err)
	}
	// Windows cannot rename a directory link over an existing link.
	if runtime.GOOS == "windows" {
		if err := os.Remove(convLink); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(tmpLink, convLink); err != nil {
		t.Fatal(err)
	}

	traj := &daemon.Trajectory{
		CascadeID:  id,
		RawJSON:    raw,
		SourcePath: filepath.Join(convLink, id+".db"),
	}
	if created, err := cache.CaptureIn(subOld, id+".trajectory.json", traj, id, "unsupported generic arguments", time.Now()); err == nil || created {
		t.Fatalf("expected CaptureIn to refuse publishing when SourcePath dir does not match target dir (created=%v, err=%v)", created, err)
	}
	if _, err := os.Stat(filepath.Join(oldDir, id+".trajectory.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected no sidecar in old dir, got err=%v", err)
	}
}

// The writer reuses one decoded copy of the payload for every branch below, so
// the exact bytes of each are pinned here.
func TestWriteVerifiedOutputBytes(t *testing.T) {
	const (
		id       = "11111111-1111-4111-8111-111111111111"
		payload  = `"cascadeId":"` + id + `","metadata":{"note":"a<b&c>d","big":90071992547409931234567890},"steps":[]}`
		fresh    = `{` + payload
		reader   = `"note":"x<y&z>","zeta":90071992547409931234567890`
		existing = `{"cascadeId":"` + id + `","agyReader":{` + reader + `},"steps":[1]}`
	)
	att := &completeness.Attestation{
		Profile:        "test-profile",
		SourceDigest:   "src-digest",
		PayloadDigest:  "pay-digest",
		Representation: "supported-daemon-projection",
	}
	attJSON, err := json.Marshal(att)
	if err != nil {
		t.Fatal(err)
	}
	indented := func(compact string) string {
		b, err := json.MarshalIndent(json.RawMessage(compact), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	for _, tc := range []struct {
		name     string
		existing string
		att      *completeness.Attestation
		want     string
	}{
		{"new file, no attestation", "", nil, fresh + "\n"},
		{"new file, attestation", "", att, indented(`{"agyReader":{"completeness":` + string(attJSON) + `},` + payload)},
		{"existing metadata, no attestation", existing, nil, indented(`{"agyReader":{` + reader + `},` + payload)},
		{"existing metadata, attestation", existing, att, indented(`{"agyReader":{"completeness":` + string(attJSON) + `,` + reader + `},` + payload)},
		{"corrupt existing file", existing + "x", nil, fresh + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), id+".trajectory.json")
			if tc.existing != "" {
				if err := os.WriteFile(path, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			traj := &daemon.Trajectory{CascadeID: id, RawJSON: []byte(fresh), Verification: tc.att}
			if err := cache.WriteVerified(path, traj, time.Unix(1700000000, 0)); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			if string(traj.RawJSON) != fresh {
				t.Fatal("WriteVerified changed the caller's payload")
			}
		})
	}
}
