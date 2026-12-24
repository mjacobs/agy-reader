package validation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	validationCorpusDir = "../../testdata/validation"

	offlineSQLiteNotice   = "> Offline SQLite reconstruction; not daemon-verified.\n\n"
	offlineProtobufNotice = "> Offline protobuf reconstruction; not daemon-verified.\n\n"
	offlineImplicitNotice = "> Offline implicit background trajectory; not daemon-verified.\n\n"
)

var generatedOnLine = regexp.MustCompile(`(?m)^- \*\*Generated on:\*\* .*\n`)

func withoutGeneratedOn(t *testing.T, markdown []byte) []byte {
	t.Helper()
	if n := len(generatedOnLine.FindAll(markdown, -1)); n != 1 {
		t.Fatalf("markdown export has %d \"Generated on\" lines, want exactly 1:\n%s", n, markdown)
	}
	return generatedOnLine.ReplaceAll(markdown, nil)
}

func expectedOfflineNotice(sourcePath string, snap *completeness.Snapshot) string {
	var notice string
	switch {
	case snap.Profile == completeness.ImplicitProfile:
		notice = offlineImplicitNotice
	case filepath.Ext(sourcePath) == ".pb":
		notice = offlineProtobufNotice
	default:
		notice = offlineSQLiteNotice
	}
	if snap.OmittedExecutors > 0 {
		notice += fmt.Sprintf("> Transcript only: %d executor metadata records omitted (source size limit).\n\n", snap.OmittedExecutors)
	}
	return notice
}

func decodeObjectWithNumbers(t *testing.T, data []byte, label string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("decode %s JSON: %v", label, err)
	}
	if obj == nil {
		t.Fatalf("%s JSON decoded to nil object", label)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		t.Fatalf("%s JSON has trailing data: %v", label, err)
	}
	return obj
}

func assertOfflineParity(t *testing.T, mc testfixture.MaterializedCase) {
	t.Helper()
	if len(mc.DefaultJSON) == 0 {
		t.Fatalf("case %s: missing default JSON", mc.Case.Slug)
	}
	snap, err := completeness.ReadOfflineSnapshot(context.Background(), mc.SourcePath)
	if err != nil {
		t.Fatalf("case %s: ReadOfflineSnapshot(%s): %v", mc.Case.Slug, mc.SourcePath, err)
	}

	var jsonOut bytes.Buffer
	if err := cli.Run([]string{"export-offline", "--format=json", mc.SourcePath}, &jsonOut, io.Discard); err != nil {
		t.Fatalf("case %s: export-offline --format=json: %v", mc.Case.Slug, err)
	}

	var meta struct {
		AgyReader struct {
			Completeness json.RawMessage `json:"completeness"`
			Offline      struct {
				Version      int    `json:"version"`
				SourceDigest string `json:"sourceDigest"`
				Profile      string `json:"profile"`
			} `json:"offline"`
		} `json:"agyReader"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &meta); err != nil {
		t.Fatalf("case %s: decode offline metadata: %v", mc.Case.Slug, err)
	}
	if meta.AgyReader.Completeness != nil {
		t.Fatalf("case %s: offline export unexpectedly emitted agyReader.completeness: %s", mc.Case.Slug, meta.AgyReader.Completeness)
	}
	if meta.AgyReader.Offline.Version != 1 {
		t.Fatalf("case %s: agyReader.offline.version = %d, want 1", mc.Case.Slug, meta.AgyReader.Offline.Version)
	}
	if meta.AgyReader.Offline.SourceDigest != snap.Digest {
		t.Fatalf("case %s: agyReader.offline.sourceDigest = %q, want %q", mc.Case.Slug, meta.AgyReader.Offline.SourceDigest, snap.Digest)
	}
	if meta.AgyReader.Offline.Profile != snap.Profile {
		t.Fatalf("case %s: agyReader.offline.profile = %q, want %q", mc.Case.Slug, meta.AgyReader.Offline.Profile, snap.Profile)
	}

	got := decodeObjectWithNumbers(t, jsonOut.Bytes(), "offline")
	want := decodeObjectWithNumbers(t, mc.DefaultJSON, "default")
	delete(got, "agyReader")
	delete(want, "agyReader")
	if _, exists := want["steps"]; !exists {
		if gotSteps, ok := got["steps"].([]any); ok && len(gotSteps) == 0 {
			want["steps"] = []any{}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("case %s: offline JSON differs from default JSON\ngot:  %s\nwant: %s", mc.Case.Slug, mustCompactJSON(got), mustCompactJSON(want))
	}

	var trajectory daemon.Trajectory
	if err := json.Unmarshal(mc.DefaultJSON, &trajectory); err != nil {
		t.Fatalf("case %s: unmarshal default trajectory: %v", mc.Case.Slug, err)
	}
	var wantMD bytes.Buffer
	if _, err := render.Markdown(&wantMD, &trajectory, time.Unix(0, 0)); err != nil {
		t.Fatalf("case %s: render.Markdown: %v", mc.Case.Slug, err)
	}

	var mdOut bytes.Buffer
	if err := cli.Run([]string{"export-offline", mc.SourcePath}, &mdOut, io.Discard); err != nil {
		t.Fatalf("case %s: export-offline (md): %v", mc.Case.Slug, err)
	}
	notice := expectedOfflineNotice(mc.SourcePath, snap)
	if !bytes.HasPrefix(mdOut.Bytes(), []byte(notice)) {
		t.Fatalf("case %s: markdown export missing expected notice %q; got prefix %q", mc.Case.Slug, notice, prefixSnippet(mdOut.Bytes(), 120))
	}
	actualMD := bytes.TrimPrefix(mdOut.Bytes(), []byte(notice))
	gotNorm := withoutGeneratedOn(t, actualMD)
	wantNorm := withoutGeneratedOn(t, wantMD.Bytes())
	if !bytes.Equal(gotNorm, wantNorm) {
		t.Fatalf("case %s: offline markdown differs from render.Markdown\ngot:\n%s\nwant:\n%s", mc.Case.Slug, gotNorm, wantNorm)
	}
}

func mustCompactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<marshal error: %v>", err)
	}
	return string(b)
}

func prefixSnippet(b []byte, limit int) string {
	if len(b) > limit {
		return string(b[:limit])
	}
	return string(b)
}

func copyFileWithOptionalWAL(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
	walData, err := os.ReadFile(src + "-wal")
	if err == nil {
		if err := os.WriteFile(dst+"-wal", walData, 0o600); err != nil {
			t.Fatalf("write %s-wal: %v", dst, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read %s-wal: %v", src, err)
	}
}

func firstDistinctiveStepText(raw []byte) string {
	var traj daemon.Trajectory
	if err := json.Unmarshal(raw, &traj); err != nil {
		return ""
	}
	for _, s := range traj.Steps {
		if s.UserInput != nil && strings.TrimSpace(s.UserInput.UserResponse) != "" {
			line, _, _ := strings.Cut(strings.TrimSpace(s.UserInput.UserResponse), "\n")
			return line
		}
		if s.PlannerResponse != nil && strings.TrimSpace(s.PlannerResponse.Response) != "" {
			line, _, _ := strings.Cut(strings.TrimSpace(s.PlannerResponse.Response), "\n")
			return line
		}
	}
	return ""
}

func assertParentChildAndAmbiguousRefusal(t *testing.T, materialize func(storeRoot string) (parent, child testfixture.MaterializedCase), expectInline bool) {
	t.Helper()

	treeRoot := t.TempDir()
	parent, child := materialize(treeRoot)
	snap, err := completeness.ReadOfflineSnapshot(context.Background(), parent.SourcePath)
	if err != nil {
		t.Fatalf("ReadOfflineSnapshot(parent): %v", err)
	}
	var out, stderr bytes.Buffer
	if err := cli.Run([]string{"export-offline", "--with-children", parent.SourcePath}, &out, &stderr); err != nil {
		t.Fatalf("export-offline --with-children failed: %v (stderr: %s)", err, stderr.String())
	}
	md := out.String()
	notice := expectedOfflineNotice(parent.SourcePath, snap)
	if !strings.HasPrefix(md, notice) {
		t.Fatalf("parent --with-children markdown missing expected notice %q", notice)
	}
	lowerMD := strings.ToLower(md)
	needle := strings.ToLower("<details><summary>Subagent transcript: <code>" + child.Case.ID + "</code>")
	idx := strings.Index(lowerMD, needle)
	if idx < 0 {
		t.Fatalf("child %s not nested in parent markdown (stderr: %s):\n%s", child.Case.ID, stderr.String(), md)
	}
	endIdx := strings.Index(md[idx:], "</details>")
	if endIdx < 0 {
		t.Fatalf("child %s missing closing </details>:\n%s", child.Case.ID, md)
	}
	childSection := md[idx : idx+endIdx]
	if snippet := firstDistinctiveStepText(child.DefaultJSON); snippet != "" && !strings.Contains(childSection, snippet) {
		t.Fatalf("child %s nested block missing step text %q:\n%s", child.Case.ID, snippet, childSection)
	}
	if expectInline {
		if strings.Contains(md, "## Subagent Transcripts") {
			t.Fatalf("expected child inline under invoke step, got trailing Subagent Transcripts section:\n%s", md)
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr warnings for inline parent+child fixture: %s", stderr.String())
		}
	}

	// Copy the child under two non-ID filenames in a fresh store and confirm ambiguity fails closed.
	ambigRoot := t.TempDir()
	ambigParent, ambigChild := materialize(ambigRoot)
	childDir := filepath.Dir(ambigParent.SourcePath)
	ext := filepath.Ext(ambigChild.SourcePath)
	copyA := filepath.Join(childDir, "a-child-copy"+ext)
	copyB := filepath.Join(childDir, "b-child-copy"+ext)
	copyFileWithOptionalWAL(t, ambigChild.SourcePath, copyA)
	copyFileWithOptionalWAL(t, ambigChild.SourcePath, copyB)
	if err := os.Remove(ambigChild.SourcePath); err != nil {
		t.Fatalf("remove named child copy: %v", err)
	}
	_ = os.Remove(ambigChild.SourcePath + "-wal")
	if ambigChild.ShadowPath != "" {
		_ = os.Remove(ambigChild.ShadowPath)
	}

	outPath := filepath.Join(t.TempDir(), "ambiguous.md")
	var ambigOut, ambigErr bytes.Buffer
	err = cli.Run([]string{"export-offline", "--with-children", "--out=" + outPath, ambigParent.SourcePath}, &ambigOut, &ambigErr)
	if err == nil {
		t.Fatalf("expected ambiguous duplicate child copies to fail closed")
	}
	if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), filepath.Base(copyA)) || !strings.Contains(err.Error(), filepath.Base(copyB)) {
		t.Fatalf("unexpected ambiguity error: %v", err)
	}
	if ambigOut.Len() != 0 {
		t.Fatalf("ambiguous export wrote stdout: %s", ambigOut.String())
	}
	if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ambiguous export left output file %s (stat err: %v)", outPath, statErr)
	}
}

func assertOfflineRefusal(t *testing.T, sourcePath string) {
	t.Helper()
	for _, format := range []string{"json", "md"} {
		outPath := filepath.Join(t.TempDir(), "refused."+format)
		var out, errBuf bytes.Buffer
		err := cli.Run([]string{"export-offline", "--format=" + format, "--out=" + outPath, sourcePath}, &out, &errBuf)
		if err == nil {
			t.Fatalf("expected export-offline --format=%s to refuse %s", format, sourcePath)
		}
		if out.Len() != 0 {
			t.Fatalf("refused export-offline --format=%s wrote stdout: %s", format, out.String())
		}
		if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("refused export-offline --format=%s left partial file %s (stat err: %v)", format, outPath, statErr)
		}
	}
}

func materializeInlineCase(t *testing.T, storeRoot, id, slug, storage string, payload []byte) testfixture.MaterializedCase {
	t.Helper()
	mc := testfixture.MaterializedCase{
		Case: testfixture.CorpusCase{
			ID:      id,
			Slug:    slug,
			Surface: "cli",
			Storage: storage,
			Origin:  "synthetic",
		},
		FullJSON:    payload,
		DefaultJSON: payload,
	}
	convDir := filepath.Join(storeRoot, "conversations")
	switch storage {
	case "sqlite":
		mc.SourcePath = filepath.Join(convDir, id+".db")
		db := testfixture.Source(t, mc.SourcePath, payload)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		mc.SidecarPath = filepath.Join(convDir, id+".trajectory.json")
	case "sqlite-wal":
		mc.SourcePath = filepath.Join(convDir, id+".db")
		db := testfixture.Source(t, mc.SourcePath, []byte(`{"cascadeId":"`+id+`","metadata":{},"steps":[]}`))
		testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;")
		step := testfixture.Message(t, "gemini_coder.Step", []byte(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"WAL smoke step"}}`))
		testfixture.InsertStep(t, db, 0, step.ProtoReflect())
		t.Cleanup(func() { _ = db.Close() })
		mc.SidecarPath = filepath.Join(convDir, id+".trajectory.json")
	case "sqlite-null158":
		mc.SourcePath = filepath.Join(convDir, id+".db")
		db := testfixture.SourceNullRedundant158(t, mc.SourcePath, payload)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		mc.SidecarPath = filepath.Join(convDir, id+".trajectory.json")
	case "sqlite-planner50":
		mc.SourcePath = filepath.Join(convDir, id+".db")
		db := testfixture.SourceWithPlanner50(t, mc.SourcePath, payload)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		mc.SidecarPath = filepath.Join(convDir, id+".trajectory.json")
	case "legacy-pb":
		mc.SourcePath = filepath.Join(convDir, id+".pb")
		testfixture.LegacySourceDeterministic(t, mc.SourcePath, payload, testfixture.FixedTestNonce)
		mc.SidecarPath = filepath.Join(convDir, id+".trajectory.json")
	case "implicit-pb":
		mc.SourcePath = filepath.Join(storeRoot, "implicit", id+".pb")
		scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "public-validation")
		testfixture.ImplicitSourceDeterministic(t, mc.SourcePath, payload, scope, testfixture.FixedTestNonce)
	case "sqlite-unknown":
		mc.SourcePath = filepath.Join(convDir, id+".db")
		db := testfixture.SourceWithUnknownField(t, mc.SourcePath, payload)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unsupported inline storage %q", storage)
	}
	return mc
}

func TestOfflineParityCorpusAndSmoke(t *testing.T) {
	corpus := testfixture.LoadCorpus(t, validationCorpusDir)
	bySlug := make(map[string]testfixture.CorpusCase, len(corpus.Cases))
	for _, c := range corpus.Cases {
		bySlug[c.Slug] = c
	}

	verifiedCount, refusalCount, treeCount := 0, 0, 0
	t.Run("corpus", func(t *testing.T) {
		for _, c := range corpus.Cases {
			c := c
			switch c.ExpectedVerdict {
			case "verified", "verified-source-only":
				verifiedCount++
				t.Run(c.Slug, func(t *testing.T) {
					t.Parallel()
					mc := testfixture.MaterializeCase(t, validationCorpusDir, t.TempDir(), c)
					assertOfflineParity(t, mc)
				})
				if c.ParentSlug != "" {
					parentCase, ok := bySlug[c.ParentSlug]
					if !ok {
						t.Fatalf("case %s references unknown parentSlug %q", c.Slug, c.ParentSlug)
					}
					if parentCase.ExpectedVerdict == "verified" || parentCase.ExpectedVerdict == "verified-source-only" {
						treeCount++
						t.Run("tree-"+c.Slug, func(t *testing.T) {
							t.Parallel()
							childCase := c
							assertParentChildAndAmbiguousRefusal(t, func(storeRoot string) (testfixture.MaterializedCase, testfixture.MaterializedCase) {
								p := testfixture.MaterializeCase(t, validationCorpusDir, storeRoot, parentCase)
								ch := testfixture.MaterializeCase(t, validationCorpusDir, storeRoot, childCase)
								return p, ch
							}, false)
						})
					}
				}
			case "offline-refusal":
				refusalCount++
				t.Run("refusal-"+c.Slug, func(t *testing.T) {
					t.Parallel()
					mc := testfixture.MaterializeCase(t, validationCorpusDir, t.TempDir(), c)
					assertOfflineRefusal(t, mc.SourcePath)
				})
			case "unknown":
				// RPC-only invalid enum cases have a valid SQLite source; only the daemon
				// presentation is invalid, so export-offline legitimately succeeds on the DB.
				if slices.Contains(c.Features, "invalid-enum") {
					continue
				}
				refusalCount++
				t.Run("refusal-"+c.Slug, func(t *testing.T) {
					t.Parallel()
					mc := testfixture.MaterializeCase(t, validationCorpusDir, t.TempDir(), c)
					assertOfflineRefusal(t, mc.SourcePath)
				})
			}
		}
	})

	t.Run("smoke/sqlite", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000001"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"SQLite smoke input"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z","source":"CORTEX_STEP_SOURCE_MODEL"},"plannerResponse":{"response":"SQLite smoke reply"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-sqlite", "sqlite", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/sqlite-wal", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000002"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"WAL smoke step"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-wal", "sqlite-wal", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/sqlite-null158", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000003"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Null redundant 1.5.8 smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-null158", "sqlite-null158", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/sqlite-planner50", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000004"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Planner 50 source-only smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-planner50", "sqlite-planner50", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/legacy-pb", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000005"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Legacy protobuf smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-legacy-pb", "legacy-pb", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/implicit-pb", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000006"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Implicit background smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-implicit-pb", "implicit-pb", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/empty-steps", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000007"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{}}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-empty-steps", "sqlite", payload)
		assertOfflineParity(t, mc)
	})

	t.Run("smoke/parent-child-tree", func(t *testing.T) {
		const (
			parentID = "20000000-0000-4000-8000-000000000010"
			childID  = "20000000-0000-4000-8000-000000000011"
		)
		parentPayload := []byte(`{"cascadeId":"` + parentID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_MODEL"},"invokeSubagent":{"results":[{"conversationId":"` + childID + `"}]}}]}`)
		childPayload := []byte(`{"cascadeId":"` + childID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Nested child smoke task"}}]}`)
		assertParentChildAndAmbiguousRefusal(t, func(storeRoot string) (testfixture.MaterializedCase, testfixture.MaterializedCase) {
			p := materializeInlineCase(t, storeRoot, parentID, "smoke-parent", "sqlite", parentPayload)
			ch := materializeInlineCase(t, storeRoot, childID, "smoke-child", "sqlite", childPayload)
			return p, ch
		}, true)
	})

	t.Run("smoke/refusals", func(t *testing.T) {
		const id = "20000000-0000-4000-8000-000000000020"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[]}`)
		unk := materializeInlineCase(t, t.TempDir(), id, "smoke-unknown-field", "sqlite-unknown", payload)
		assertOfflineRefusal(t, unk.SourcePath)

		dir := t.TempDir()
		corrupt := filepath.Join(dir, "corrupt.db")
		if err := os.WriteFile(corrupt, []byte("not a sqlite database"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertOfflineRefusal(t, corrupt)

		unsupported := filepath.Join(dir, "unsupported.db")
		db := testfixture.Source(t, unsupported, payload)
		testfixture.Exec(t, db, "PRAGMA user_version=999")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		assertOfflineRefusal(t, unsupported)
	})

	t.Logf("offline parity summary: corpus verified=%d tree=%d refusals=%d (plus inline smoke suite)", verifiedCount, treeCount, refusalCount)
}
