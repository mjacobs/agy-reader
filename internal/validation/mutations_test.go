package validation_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	_ "modernc.org/sqlite"
)

const inlineMutationMultiStep = `{"cascadeId":"10000000-0000-4000-8000-000000000201","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"executorMetadatas":[{"terminationReason":"EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"first prompt"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"userInput":{"userResponse":"second prompt"}}]}`

func TestMutationControlsRefused(t *testing.T) {
	inlineDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(inlineDir, "multi.json"), []byte(inlineMutationMultiStep), 0o600); err != nil {
		t.Fatal(err)
	}
	inlineCases := []testfixture.CorpusCase{
		{
			ID:              "10000000-0000-4000-8000-000000000201",
			Slug:            "inline-multi-step-sqlite",
			Surface:         "cli",
			Storage:         "sqlite",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        "multi.json",
			DefaultFile:     "multi.json",
		},
		{
			ID:                 "10000000-0000-4000-8000-000000000201",
			Slug:               "inline-multi-step-planner50",
			Surface:            "cli",
			Storage:            "sqlite-planner50",
			Origin:             "synthetic",
			ExpectedVerdict:    "verified-source-only",
			ExpectedReason:     completeness.SourceOnlyReason,
			ExpectedSourceOnly: []string{completeness.SourceOnlyPlannerPath},
			FullFile:           "multi.json",
			DefaultFile:        "multi.json",
		},
	}

	var totalMutations atomic.Int64
	var casesTested atomic.Int64

	t.Run("cases", func(t *testing.T) {
		for _, c := range inlineCases {
			c := c
			t.Run("inline/"+c.Slug, func(t *testing.T) {
				t.Parallel()
				store := t.TempDir()
				mc := testfixture.MaterializeCase(t, inlineDir, store, c)
				totalMutations.Add(int64(assertAllMutationsRefused(t, c.Slug, mc)))
				casesTested.Add(1)
			})
		}

		manifest := testfixture.LoadCorpus(t, corpusRelDir)
		for _, c := range manifest.Cases {
			if c.ExpectedVerdict != "verified" && c.ExpectedVerdict != "verified-source-only" {
				continue
			}
			if c.Storage == "implicit-pb" {
				continue
			}
			c := c
			t.Run("corpus/"+c.Slug, func(t *testing.T) {
				t.Parallel()
				store := t.TempDir()
				mc := testfixture.MaterializeCase(t, corpusRelDir, store, c)
				totalMutations.Add(int64(assertAllMutationsRefused(t, c.Slug, mc)))
				casesTested.Add(1)
			})
		}
	})

	if totalMutations.Load() == 0 || casesTested.Load() == 0 {
		t.Fatalf("expected mutations to execute, got %d mutations across %d cases", totalMutations.Load(), casesTested.Load())
	}
	t.Logf("verified %d mutations across %d cases: 100%% refused", totalMutations.Load(), casesTested.Load())
}

func assertAllMutationsRefused(t *testing.T, caseName string, mc testfixture.MaterializedCase) int {
	t.Helper()
	ctx := t.Context()
	snap, err := completeness.ReadSyncSnapshot(ctx, mc.SourcePath)
	if err != nil {
		t.Fatalf("%s: baseline ReadSyncSnapshot failed: %v", caseName, err)
	}
	att, res := snap.VerifyResponses(mc.FullJSON, mc.DefaultJSON)
	if res.State != completeness.Verified || att == nil {
		t.Fatalf("%s: baseline VerifyResponses failed: state=%s reason=%q", caseName, res.State, res.Reason)
	}

	count := 0
	refuse := func(name string, full, def []byte) {
		t.Helper()
		count++
		a, r := snap.VerifyResponses(full, def)
		if r.State == completeness.Verified || a != nil {
			t.Fatalf("%s: mutation %q was NOT refused (state=%s reason=%q att=%+v)", caseName, name, r.State, r.Reason, a)
		}
	}

	// --- Full raw RPC mutations ---
	if mutated, ok := mutateFirstStepText(t, mc.FullJSON); ok {
		refuse("full/tamper-step-text", mutated, mc.DefaultJSON)
	}
	if mutated, ok := mutateFirstStepStatus(t, mc.FullJSON); ok {
		refuse("full/tamper-step-status", mutated, mc.DefaultJSON)
	}
	if mutated, ok := dropLastStep(t, mc.FullJSON); ok {
		refuse("full/drop-step", mutated, mc.DefaultJSON)
	}
	if mutated, ok := duplicateFirstStep(t, mc.FullJSON); ok {
		refuse("full/duplicate-step", mutated, mc.DefaultJSON)
	}
	refuse("full/inject-agyReader", injectTopLevelRaw(t, mc.FullJSON, "agyReader", `{}`), mc.DefaultJSON)
	refuse("full/duplicate-json-key", injectDuplicateKey(t, mc.FullJSON), mc.DefaultJSON)
	if mutated, ok := renameKeySnakeCase(mc.FullJSON, "cascadeId", "cascade_id"); ok {
		refuse("full/snake_case-cascade_id", mutated, mc.DefaultJSON)
	}
	refuse("full/unknown-enum", injectBogusEnum(t, mc.FullJSON), mc.DefaultJSON)

	// --- Ordinary (default) RPC mutations ---
	if mutated, ok := mutateFirstStepText(t, mc.DefaultJSON); ok {
		refuse("default/tamper-step-text", mc.FullJSON, mutated)
	}
	if mutated, ok := mutateFirstStepStatus(t, mc.DefaultJSON); ok {
		refuse("default/tamper-step-status", mc.FullJSON, mutated)
	}
	refuse("default/inject-agyReader", mc.FullJSON, injectTopLevelRaw(t, mc.DefaultJSON, "agyReader", `{}`))
	refuse("default/duplicate-json-key", mc.FullJSON, injectDuplicateKey(t, mc.DefaultJSON))
	refuse("default/unknown-enum", mc.FullJSON, injectBogusEnum(t, mc.DefaultJSON))

	// --- Stale prefix ("earlier daemon copy") ---
	if staleFull, okF := dropLastStep(t, mc.FullJSON); okF {
		staleDef := mc.DefaultJSON
		if d, okD := dropLastStep(t, mc.DefaultJSON); okD {
			staleDef = d
		}
		count++
		a, r := snap.VerifyResponses(staleFull, staleDef)
		if r.State != completeness.Incomplete || a != nil || r.Reason != completeness.StaleDaemonCopy {
			t.Fatalf("%s: stale prefix mutation expected Incomplete/%q with nil att, got state=%s reason=%q att=%+v", caseName, completeness.StaleDaemonCopy, r.State, r.Reason, a)
		}
	}

	// --- Native SQLite mutations ---
	if strings.HasSuffix(mc.SourcePath, ".db") {
		count += assertSQLiteMutationsRefused(t, caseName, mc.SourcePath)
	}
	return count
}

func assertSQLiteMutationsRefused(t *testing.T, caseName, srcPath string) int {
	t.Helper()
	count := 0
	mutateDB := func(name string, fn func(t *testing.T, db *sql.DB) bool) {
		t.Helper()
		copyPath := copySQLiteSet(t, srcPath)
		db, err := sql.Open("sqlite", copyPath)
		if err != nil {
			t.Fatalf("%s: open copy for %s: %v", caseName, name, err)
		}
		db.SetMaxOpenConns(1)
		applied := fn(t, db)
		if err := db.Close(); err != nil {
			t.Fatalf("%s: close copy for %s: %v", caseName, name, err)
		}
		if !applied {
			return
		}
		count++
		if snap, err := completeness.ReadSyncSnapshot(t.Context(), copyPath); err == nil {
			t.Fatalf("%s: sqlite mutation %q was NOT refused (profile=%s digest=%s)", caseName, name, snap.Profile, snap.Digest)
		}
	}

	mutateDB("unknown-executor-field", func(t *testing.T, db *sql.DB) bool {
		unknown := []byte{0xc2, 0x3e, 0x00}
		var existing []byte
		if err := db.QueryRow("SELECT data FROM executor_metadata WHERE idx=0").Scan(&existing); err == nil {
			testfixture.Exec(t, db, "UPDATE executor_metadata SET data=?1 WHERE idx=0", append(append([]byte(nil), existing...), unknown...))
		} else {
			testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,?)", unknown)
		}
		return true
	})

	mutateDB("altered-step-status-header", func(t *testing.T, db *sql.DB) bool {
		var status int
		if err := db.QueryRow("SELECT status FROM steps WHERE idx=0").Scan(&status); err != nil {
			return false
		}
		testfixture.Exec(t, db, "UPDATE steps SET status=?1 WHERE idx=0", status+1)
		return true
	})

	mutateDB("altered-step-type-header", func(t *testing.T, db *sql.DB) bool {
		var stepType int
		if err := db.QueryRow("SELECT step_type FROM steps WHERE idx=0").Scan(&stepType); err != nil {
			return false
		}
		testfixture.Exec(t, db, "UPDATE steps SET step_type=?1 WHERE idx=0", stepType+1)
		return true
	})

	mutateDB("wrong-gen-metadata-size", func(t *testing.T, db *sql.DB) bool {
		var n int
		if err := db.QueryRow("SELECT length(data) FROM gen_metadata WHERE idx=0").Scan(&n); err != nil {
			return false
		}
		testfixture.Exec(t, db, "UPDATE gen_metadata SET size=?1 WHERE idx=0", n+1)
		return true
	})

	return count
}

func copySQLiteSet(t *testing.T, srcPath string) string {
	t.Helper()
	dstDir := t.TempDir()
	dstPath := filepath.Join(dstDir, filepath.Base(srcPath))
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		src := srcPath + suffix
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		copyFile(t, src, dstPath+suffix)
	}
	return dstPath
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func decodeObj(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		t.Fatalf("decode json object: err=%v", err)
	}
	return obj
}

func marshalNoEscape(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(buf.Bytes())
}

func mutateFirstStepText(t *testing.T, raw []byte) ([]byte, bool) {
	t.Helper()
	obj := decodeObj(t, raw)
	steps, ok := obj["steps"].([]any)
	if !ok || len(steps) == 0 {
		return nil, false
	}
	preferred := []string{"userResponse", "commandLine", "response", "result", "text", "content", "message", "output", "title", "summary"}
	for _, key := range preferred {
		for _, s := range steps {
			if mutateKeyString(s, key) {
				return marshalNoEscape(t, obj), true
			}
		}
	}
	for _, s := range steps {
		if mutateAnyString(s) {
			return marshalNoEscape(t, obj), true
		}
	}
	return nil, false
}

func mutateKeyString(v any, target string) bool {
	switch x := v.(type) {
	case map[string]any:
		if s, ok := x[target].(string); ok {
			x[target] = s + " [MUTATED]"
			return true
		}
		for _, child := range x {
			if mutateKeyString(child, target) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if mutateKeyString(child, target) {
				return true
			}
		}
	}
	return false
}

func mutateAnyString(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == "type" || k == "status" || k == "@type" || k == "createdAt" || k == "updatedAt" || k == "completedAt" {
				continue
			}
			if s, ok := child.(string); ok && s != "" && !strings.HasPrefix(s, "CORTEX_") {
				x[k] = s + " [MUTATED]"
				return true
			}
		}
		for _, child := range x {
			if mutateAnyString(child) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if mutateAnyString(child) {
				return true
			}
		}
	}
	return false
}

func mutateFirstStepStatus(t *testing.T, raw []byte) ([]byte, bool) {
	t.Helper()
	obj := decodeObj(t, raw)
	steps, ok := obj["steps"].([]any)
	if !ok || len(steps) == 0 {
		return nil, false
	}
	for _, s := range steps {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		st, ok := m["status"].(string)
		if !ok || st == "" {
			continue
		}
		if st == "CORTEX_STEP_STATUS_ERROR" {
			m["status"] = "CORTEX_STEP_STATUS_DONE"
		} else {
			m["status"] = "CORTEX_STEP_STATUS_ERROR"
		}
		return marshalNoEscape(t, obj), true
	}
	return nil, false
}

func dropLastStep(t *testing.T, raw []byte) ([]byte, bool) {
	t.Helper()
	obj := decodeObj(t, raw)
	steps, ok := obj["steps"].([]any)
	if !ok || len(steps) == 0 {
		return nil, false
	}
	obj["steps"] = steps[:len(steps)-1]
	return marshalNoEscape(t, obj), true
}

func duplicateFirstStep(t *testing.T, raw []byte) ([]byte, bool) {
	t.Helper()
	obj := decodeObj(t, raw)
	steps, ok := obj["steps"].([]any)
	if !ok || len(steps) == 0 {
		return nil, false
	}
	obj["steps"] = append(steps, steps[0])
	return marshalNoEscape(t, obj), true
}

func injectTopLevelRaw(t *testing.T, raw []byte, key, valueJSON string) []byte {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj[key] = json.RawMessage(valueJSON)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func injectDuplicateKey(t *testing.T, raw []byte) []byte {
	t.Helper()
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		t.Fatalf("expected JSON object, got %q", string(trimmed))
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		t.Fatal(err)
	}
	key := "cascadeId"
	val, ok := top[key]
	if !ok {
		keys := make([]string, 0, len(top))
		for k := range top {
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			t.Fatal("cannot inject duplicate key into empty JSON object")
		}
		slices.Sort(keys)
		key = keys[0]
		val = top[key]
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	buf.WriteString(`"` + key + `":`)
	buf.Write(val)
	buf.WriteByte(',')
	buf.Write(trimmed[1:])
	return buf.Bytes()
}

func renameKeySnakeCase(raw []byte, from, to string) ([]byte, bool) {
	needle := []byte(`"` + from + `":`)
	if !bytes.Contains(raw, needle) {
		needle = []byte(`"` + from + `" :`)
		if !bytes.Contains(raw, needle) {
			return nil, false
		}
	}
	return bytes.Replace(raw, needle, []byte(`"`+to+`":`), 1), true
}

func injectBogusEnum(t *testing.T, raw []byte) []byte {
	t.Helper()
	obj := decodeObj(t, raw)
	if steps, ok := obj["steps"].([]any); ok && len(steps) > 0 {
		if m, ok := steps[0].(map[string]any); ok {
			m["status"] = "CORTEX_STEP_STATUS_BOGUS"
			return marshalNoEscape(t, obj)
		}
	}
	obj["trajectoryType"] = "CORTEX_STEP_STATUS_BOGUS"
	return marshalNoEscape(t, obj)
}
