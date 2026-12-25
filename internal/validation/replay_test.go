package validation_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

const corpusRelDir = "../../testdata/validation"

const (
	inlineBaseFull = `{"cascadeId":"10000000-0000-4000-8000-000000000101","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"hello fixture"}}]}`
	inlineBaseDef  = inlineBaseFull

	inlineGenericFull = `{"cascadeId":"10000000-0000-4000-8000-000000000102","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"result":{"result":"outer-only result","fullOutputUri":"scratch://output","payload":{"@type":"type.googleapis.com/gemini_coder.Step","type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}}}}]}`
	inlineGenericDef  = `{"cascadeId":"10000000-0000-4000-8000-000000000102","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}]}`

	inlineIncompleteDef = `{"cascadeId":"10000000-0000-4000-8000-000000000102","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo altered"}}]}`
)

func inlineReplayCases(t *testing.T) (string, []testfixture.CorpusCase) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	baseFull := write("base_full.json", inlineBaseFull)
	baseDef := write("base_def.json", inlineBaseDef)
	genFull := write("generic_full.json", inlineGenericFull)
	genDef := write("generic_def.json", inlineGenericDef)
	incDef := write("incomplete_def.json", inlineIncompleteDef)

	cases := []testfixture.CorpusCase{
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-sqlite",
			Surface:         "cli",
			Storage:         "sqlite",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000102",
			Slug:            "inline-sqlite-generic",
			Surface:         "cli",
			Storage:         "sqlite",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        genFull,
			DefaultFile:     genDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-sqlite-wal",
			Surface:         "cli",
			Storage:         "sqlite-wal",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-sqlite-null158",
			Surface:         "cli",
			Storage:         "sqlite-null158",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:                 "10000000-0000-4000-8000-000000000101",
			Slug:               "inline-sqlite-planner50",
			Surface:            "cli",
			Storage:            "sqlite-planner50",
			Origin:             "synthetic",
			ExpectedVerdict:    "verified-source-only",
			ExpectedReason:     completeness.SourceOnlyReason,
			ExpectedSourceOnly: []string{completeness.SourceOnlyPlannerPath},
			FullFile:           baseFull,
			DefaultFile:        baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-sqlite-unknown",
			Surface:         "cli",
			Storage:         "sqlite-unknown",
			Origin:          "synthetic",
			ExpectedVerdict: "unknown",
			ExpectedReason:  "unknown persisted protobuf fields",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-sqlite-shadowed-pb",
			Surface:         "cli",
			Storage:         "sqlite-shadowed-pb",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-legacy-pb",
			Surface:         "cli",
			Storage:         "legacy-pb",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
			DefaultFile:     baseDef,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000101",
			Slug:            "inline-implicit-pb",
			Surface:         "cli",
			Storage:         "implicit-pb",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        baseFull,
		},
		{
			ID:              "10000000-0000-4000-8000-000000000102",
			Slug:            "inline-incomplete-mismatch",
			Surface:         "cli",
			Storage:         "sqlite",
			Origin:          "synthetic",
			ExpectedVerdict: "incomplete",
			ExpectedReason:  completeness.PresentationDiffers,
			FullFile:        genFull,
			DefaultFile:     incDef,
		},
	}
	return dir, cases
}

func TestCorpusReplay(t *testing.T) {
	inlineDir, inlineCases := inlineReplayCases(t)
	t.Run("inline", func(t *testing.T) {
		for _, c := range inlineCases {
			c := c
			t.Run(c.Slug, func(t *testing.T) {
				t.Parallel()
				replayOneCase(t, inlineDir, c)
			})
		}
	})

	manifest := testfixture.LoadCorpus(t, corpusRelDir)
	t.Run("corpus", func(t *testing.T) {
		for _, c := range manifest.Cases {
			c := c
			t.Run(c.Slug, func(t *testing.T) {
				t.Parallel()
				replayOneCase(t, corpusRelDir, c)
			})
		}
	})
	t.Logf("replayed %d corpus cases and %d inline cases", len(manifest.Cases), len(inlineCases))
}

func replayOneCase(t *testing.T, corpusDir string, c testfixture.CorpusCase) {
	t.Helper()
	storeRoot := t.TempDir()
	mc := testfixture.MaterializeCase(t, corpusDir, storeRoot, c)
	ctx := t.Context()

	if c.Storage == "implicit-pb" {
		replayImplicitCase(t, ctx, c, mc)
		return
	}

	snap, err := completeness.ReadSyncSnapshot(ctx, mc.SourcePath)
	switch c.ExpectedVerdict {
	case "unknown":
		if err != nil {
			if c.ExpectedReason != "" && !strings.Contains(err.Error(), c.ExpectedReason) {
				t.Fatalf("case %s: ReadSyncSnapshot error %q does not contain %q", c.Slug, err.Error(), c.ExpectedReason)
			}
			return
		}
		if len(mc.FullJSON) == 0 {
			t.Fatalf("case %s: expected unknown snapshot error, got snapshot with profile %s", c.Slug, snap.Profile)
		}
		att, res := snap.VerifyResponses(mc.FullJSON, mc.DefaultJSON)
		if res.State != completeness.Unknown || att != nil {
			t.Fatalf("case %s: expected unknown verdict with nil attestation, got state=%s reason=%q att=%+v", c.Slug, res.State, res.Reason, att)
		}
		if c.ExpectedReason != "" && !strings.Contains(res.Reason, c.ExpectedReason) {
			t.Fatalf("case %s: unknown reason %q does not contain %q", c.Slug, res.Reason, c.ExpectedReason)
		}
		return

	case "offline-refusal":
		snap, offErr := completeness.ReadOfflineSnapshot(ctx, mc.SourcePath)
		if offErr == nil {
			_, offErr = snap.OfflineJSON()
		}
		if offErr == nil {
			t.Fatalf("case %s: expected offline-refusal error, got nil", c.Slug)
		}
		if c.ExpectedReason != "" && !strings.Contains(offErr.Error(), c.ExpectedReason) {
			t.Fatalf("case %s: offline-refusal error %q does not contain %q", c.Slug, offErr.Error(), c.ExpectedReason)
		}
		return

	case "incomplete":
		if err != nil {
			t.Fatalf("case %s: unexpected ReadSyncSnapshot error for incomplete case: %v", c.Slug, err)
		}
		att, res := snap.VerifyResponses(mc.FullJSON, mc.DefaultJSON)
		if res.State != completeness.Incomplete || att != nil {
			t.Fatalf("case %s: expected incomplete verdict with nil attestation, got state=%s reason=%q att=%+v", c.Slug, res.State, res.Reason, att)
		}
		if c.ExpectedReason != "" && !strings.Contains(res.Reason, c.ExpectedReason) {
			t.Fatalf("case %s: incomplete reason %q does not contain %q", c.Slug, res.Reason, c.ExpectedReason)
		}
		return

	case "verified", "verified-source-only":
		if err != nil {
			t.Fatalf("case %s: ReadSyncSnapshot failed: %v", c.Slug, err)
		}
		att, res := snap.VerifyResponses(mc.FullJSON, mc.DefaultJSON)
		if res.State != completeness.Verified || att == nil {
			t.Fatalf("case %s: expected verified with attestation, got state=%s reason=%q att=%+v", c.Slug, res.State, res.Reason, att)
		}
		if c.ExpectedVerdict == "verified" {
			if att.OmittedExecutors == 0 && (att.Reason != "" || len(att.SourceOnly) > 0 || res.Reason != "") {
				t.Fatalf("case %s: expected plain verified without source-only reason, got res.Reason=%q att.Reason=%q sourceOnly=%d", c.Slug, res.Reason, att.Reason, len(att.SourceOnly))
			}
		} else {
			if att.Reason != completeness.SourceOnlyReason && att.OmittedExecutors == 0 {
				t.Fatalf("case %s: expected source-only reason %q, got att.Reason=%q res.Reason=%q", c.Slug, completeness.SourceOnlyReason, att.Reason, res.Reason)
			}
			if len(att.SourceOnly) == 0 {
				t.Fatalf("case %s: expected non-empty att.SourceOnly", c.Slug)
			}
			assertSourceOnlyPaths(t, c.Slug, c.ExpectedSourceOnly, att.SourceOnly)
		}
		if c.ExpectedReason != "" && !strings.Contains(res.Reason, c.ExpectedReason) {
			t.Fatalf("case %s: verified reason %q does not contain %q", c.Slug, res.Reason, c.ExpectedReason)
		}
		check := snap.CheckAttestation(mc.DefaultJSON, att)
		if check.State != completeness.Verified {
			t.Fatalf("case %s: CheckAttestation failed: state=%s reason=%q", c.Slug, check.State, check.Reason)
		}
		if check.Reason != res.Reason {
			t.Fatalf("case %s: CheckAttestation reason %q != VerifyResponses reason %q", c.Slug, check.Reason, res.Reason)
		}
		if c.Storage == "legacy-pb" && att.Profile != completeness.LegacyProfile {
			t.Fatalf("case %s: legacy-pb profile = %q, want %q", c.Slug, att.Profile, completeness.LegacyProfile)
		}

	default:
		t.Fatalf("case %s: unsupported expectedVerdict %q", c.Slug, c.ExpectedVerdict)
	}
}

func replayImplicitCase(t *testing.T, ctx context.Context, c testfixture.CorpusCase, mc testfixture.MaterializedCase) {
	t.Helper()
	snap, err := completeness.ReadOfflineSnapshot(ctx, mc.SourcePath)
	switch c.ExpectedVerdict {
	case "unknown":
		if err == nil {
			t.Fatalf("case %s: expected implicit ReadOfflineSnapshot error, got snapshot %s", c.Slug, snap.Profile)
		}
		if c.ExpectedReason != "" && !strings.Contains(err.Error(), c.ExpectedReason) {
			t.Fatalf("case %s: implicit error %q does not contain %q", c.Slug, err.Error(), c.ExpectedReason)
		}
	case "verified", "verified-source-only":
		if err != nil {
			t.Fatalf("case %s: ReadOfflineSnapshot failed: %v", c.Slug, err)
		}
		if snap.Profile != completeness.ImplicitProfile {
			t.Fatalf("case %s: implicit profile = %q, want %q", c.Slug, snap.Profile, completeness.ImplicitProfile)
		}
		out, err := snap.OfflineJSON()
		if err != nil {
			t.Fatalf("case %s: OfflineJSON failed: %v", c.Slug, err)
		}
		var doc struct {
			AgyReader struct {
				Offline struct {
					Version          int                            `json:"version"`
					Profile          string                         `json:"profile"`
					SourceDigest     string                         `json:"sourceDigest"`
					ImplicitScope    json.RawMessage                `json:"implicitScope"`
					SourceOnlyFields []completeness.SourceOnlyField `json:"sourceOnlyFields"`
				} `json:"offline"`
			} `json:"agyReader"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("case %s: parse OfflineJSON: %v", c.Slug, err)
		}
		off := doc.AgyReader.Offline
		if off.Version != 1 || off.Profile != completeness.ImplicitProfile || off.SourceDigest != snap.Digest {
			t.Fatalf("case %s: unexpected offline metadata: %+v", c.Slug, off)
		}
		if len(off.ImplicitScope) == 0 {
			t.Fatalf("case %s: implicit OfflineJSON missing implicitScope", c.Slug)
		}
		if c.ExpectedVerdict == "verified-source-only" {
			assertSourceOnlyPaths(t, c.Slug, c.ExpectedSourceOnly, off.SourceOnlyFields)
		}
	default:
		t.Fatalf("case %s: unsupported implicit expectedVerdict %q", c.Slug, c.ExpectedVerdict)
	}
}

func assertSourceOnlyPaths(t *testing.T, slug string, want []string, got []completeness.SourceOnlyField) {
	t.Helper()
	if len(want) == 0 {
		return
	}
	paths := make([]string, 0, len(got))
	for _, f := range got {
		paths = append(paths, f.Path)
	}
	for _, w := range want {
		if !slices.Contains(paths, w) {
			t.Fatalf("case %s: missing expected source-only path %q in %v", slug, w, paths)
		}
	}
}

func TestVCacheHitAndWALInvalidation(t *testing.T) {
	if os.Geteuid() == 0 {
		// As root, every read of the store updates the WAL's ctime, which the
		// cache correctly treats as a change, so a warm hit never happens.
		t.Skip("reading a WAL database as root changes the WAL's ctime")
	}
	storeRoot := t.TempDir()
	cacheDir := t.TempDir()
	id := "10000000-0000-4000-8000-000000000199"
	dbPath := filepath.Join(storeRoot, "conversations", id+".db")
	sidecarPath := filepath.Join(storeRoot, "conversations", id+".trajectory.json")
	raw := `{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"turn one"}}]}`

	db := testfixture.SourceWAL(t, dbPath, []byte(raw))
	defer db.Close()
	if err := os.WriteFile(sidecarPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	sess := discovery.Session{
		CascadeID:   id,
		PBPath:      dbPath,
		SidecarPath: sidecarPath,
		Bucket:      "conversations",
	}

	// Ensure a valid WAL-index header is published in -shm before caching.
	initSnap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("initial ReadSyncSnapshot: %v", err)
	}
	att, res := initSnap.VerifyResponses([]byte(raw), []byte(raw))
	if res.State != completeness.Verified || att == nil {
		t.Fatalf("initial VerifyResponses: state=%s reason=%q", res.State, res.Reason)
	}

	// Advance fake clock past SettleWindow so just-written files are settled without sleeping.
	now := time.Now().Add(vcache.SettleWindow + 10*time.Second)
	cache := vcache.Open(storeRoot, cacheDir, "test-boot-id")
	cache.SetNow(func() time.Time { return now })

	calls := 0
	checkFn := func(s discovery.Session, read func(context.Context, string) (*completeness.Snapshot, error)) (bool, bool, string) {
		calls++
		snap, err := read(t.Context(), s.PBPath)
		if err != nil {
			return true, false, err.Error()
		}
		sc, err := os.ReadFile(s.SidecarPath)
		if err != nil {
			return true, false, err.Error()
		}
		r := snap.CheckAttestation(sc, att)
		return r.State != completeness.Verified, false, r.Reason
	}

	// 1. Cold miss verifies and stores entry.
	status, reason := cache.Check(sess, checkFn)
	if status != vcache.CheckFresh || calls != 1 {
		t.Fatalf("cold check: status=%v reason=%q calls=%d, want CheckFresh/1", status, reason, calls)
	}
	if reused, checked := cache.Stats(); reused != 0 || checked != 1 {
		t.Fatalf("cold stats: reused=%d checked=%d, want 0/1", reused, checked)
	}

	// 2. Repeated check at same timestamp hits the cache without invoking checkFn.
	cache.ResetStats()
	status, reason = cache.Check(sess, checkFn)
	if status != vcache.CheckFresh || reason != "verified-cached" || calls != 1 {
		t.Fatalf("warm check: status=%v reason=%q calls=%d, want CheckFresh/verified-cached/1", status, reason, calls)
	}
	if reused, checked := cache.Stats(); reused != 1 || checked != 0 {
		t.Fatalf("warm stats: reused=%d checked=%d, want 1/0", reused, checked)
	}

	// 3. Advancing past MaxLifetime forces a full recheck even with unchanged files.
	cache.ResetStats()
	now = now.Add(vcache.MaxLifetime + time.Minute)
	status, reason = cache.Check(sess, checkFn)
	if status != vcache.CheckFresh || calls != 2 {
		t.Fatalf("expired check: status=%v reason=%q calls=%d, want CheckFresh/2", status, reason, calls)
	}
	if reused, checked := cache.Stats(); reused != 0 || checked != 1 {
		t.Fatalf("expired stats: reused=%d checked=%d, want 0/1", reused, checked)
	}

	// 4. Write a new step into the uncheckpointed WAL; cache must invalidate immediately.
	step2 := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"userInput":{"userResponse":"turn two"}}`
	testfixture.InsertStep(t, db, 1, testfixture.Message(t, "gemini_coder.Step", []byte(step2)).ProtoReflect())
	// Advance fake clock past SettleWindow for the newly written WAL/SHM.
	now = now.Add(time.Second)

	cache.ResetStats()
	status, reason = cache.Check(sess, checkFn)
	if status != vcache.CheckStale || calls != 3 {
		t.Fatalf("post-WAL-write check: status=%v reason=%q calls=%d, want CheckStale/3", status, reason, calls)
	}
	if reused, checked := cache.Stats(); reused != 0 || checked != 1 {
		t.Fatalf("post-WAL-write stats: reused=%d checked=%d, want 0/1", reused, checked)
	}
}
