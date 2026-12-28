package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testperm"
	"time"

	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const offlineFixture = `{"cascadeId":"offline-fixture","metadata":{},"generatorMetadata":[{"plannerConfig":{"planExecuteConfig":{"executionModel":1669}}}],"executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"planExecuteConfig":{"executionModel":1669}}}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{},"userInput":{"userResponse":"Offline hello"}}]}`

func TestExportOfflineStandalone(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", filepath.Join(t.TempDir(), "missing"))
	dir := t.TempDir()
	path := filepath.Join(dir, "session.db")
	db := testfixture.Source(t, path, []byte(offlineFixture))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// Adjacent cached content must never supply the offline transcript.
	if err := os.WriteFile(filepath.Join(dir, "session.trajectory.json"), []byte(`{"cascadeId":"wrong","steps":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"json", "md"} {
		var out, diagnostics bytes.Buffer
		if err := Run([]string{"export-offline", "--format=" + format, path}, &out, &diagnostics); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Offline hello") || strings.Contains(out.String(), "wrong") {
			t.Fatal("missing source text or used sidecar")
		}
		if format == "json" {
			var value map[string]json.RawMessage
			if err := json.Unmarshal(out.Bytes(), &value); err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(value["agyReader"], []byte(`"offline"`)) || bytes.Contains(value["agyReader"], []byte(`"completeness"`)) {
				t.Fatal("incorrect provenance")
			}
		} else if !strings.HasPrefix(out.String(), offlineMarkdownNotice) {
			t.Fatal("missing offline notice")
		}
	}
	if requests.Load() != 0 {
		t.Fatal("offline command contacted a daemon")
	}
	target := filepath.Join(dir, "export.json")
	if err := Run([]string{"export-offline", "--format=json", "--out=" + target, path}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	testperm.Check(t, target, info, true)
}

func TestExportOfflineCommittedWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.db")
	db := testfixture.Source(t, path, []byte(`{"cascadeId":"wal-fixture","steps":[]}`))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;")
	step := testfixture.Message(t, "gemini_coder.Step", []byte(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{},"userInput":{"userResponse":"Committed only in WAL"}}`))
	testfixture.InsertStep(t, db, 0, step.ProtoReflect())
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatal("fixture has no WAL")
	}
	var out bytes.Buffer
	if err := Run([]string{"export-offline", "--format=json", path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Committed only in WAL") {
		t.Fatal("committed WAL step omitted")
	}
}

func TestExportOfflineSystemMessageText(t *testing.T) {
	const trajectory = `{"cascadeId":"fixture","metadata":{},"steps":[
		{"type":"CORTEX_STEP_TYPE_SYSTEM_MESSAGE","systemMessage":{"agentMessage":{
			"content":"Child finished the file read","sourceMetadata":{"conversationId":"child","stepIndex":0}}}},
		{"type":"CORTEX_STEP_TYPE_SYSTEM_MESSAGE","systemMessage":{"message":"From child: read complete",
			"agentMessage":{"content":"read complete"}}}
	]}`
	path := filepath.Join(t.TempDir(), "source.db")
	testfixture.Source(t, path, []byte(trajectory))

	var out bytes.Buffer
	if err := Run([]string{"export-offline", "--format=md", path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"> Child finished the file read\n", "> From child: read complete\n", "read complete"} {
		if got := strings.Count(out.String(), text); got != 1 {
			t.Errorf("Markdown contains %q %d times, want once", text, got)
		}
	}
}

func TestExportOfflineRefusesExistingOutputs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.db")
	db := testfixture.Source(t, path, []byte(offlineFixture))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(dir, "hard")
	if err := os.Link(path, hard); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{path, link, dangling, hard, dir} {
		if err := Run([]string{"export-offline", "--out=" + target, path}, io.Discard, io.Discard); err == nil {
			t.Fatalf("overwrote %s", target)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("changed source")
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".agy-export-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatal("temporary export leaked")
	}
}

func TestExportOfflineErrorsAndEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.db")
	db := testfixture.Source(t, path, []byte(`{"cascadeId":"empty","steps":[]}`))
	var out bytes.Buffer
	if err := Run([]string{"export-offline", "--format=json", path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Steps []json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Steps == nil || len(result.Steps) != 0 {
		t.Fatal("empty steps not encoded as array")
	}
	sentinel := errors.New("write failed")
	if err := Run([]string{"export-offline", path}, offlineErrorWriter{sentinel}, io.Discard); !errors.Is(err, sentinel) {
		t.Fatalf("write error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RunExportOffline(ctx, []string{path}, io.Discard, io.Discard); err == nil {
		t.Fatal("ignored cancellation")
	}
	for _, args := range [][]string{nil, {"--format=both", path}, {path, path}, {filepath.Join(dir, "missing.db")}, {dir}, {"session.pb"}} {
		out.Reset()
		if err := RunExportOffline(context.Background(), args, &out, io.Discard); err == nil || out.Len() != 0 {
			t.Fatalf("invalid input accepted: %v", args)
		}
	}
	testfixture.Exec(t, db, "PRAGMA user_version=999")
	target := filepath.Join(dir, "unsupported.json")
	if err := Run([]string{"export-offline", "--out=" + target, path}, io.Discard, io.Discard); err == nil {
		t.Fatal("unsupported schema accepted")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("unsupported input created output")
	}
}

type offlineErrorWriter struct{ err error }

func (w offlineErrorWriter) Write([]byte) (int, error) { return 0, w.err }

func TestNewExportRemovesFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.json")
	failure := errors.New("input read failed")
	reader := io.MultiReader(strings.NewReader("partial content"), offlineErrorReader{failure})
	if err := writeNewExport(path, reader); !errors.Is(err, failure) {
		t.Fatalf("lost write error: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("failed export left partial output")
	}
}

type offlineErrorReader struct{ err error }

func (r offlineErrorReader) Read([]byte) (int, error) { return 0, r.err }

func writeOfflineTestDB(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, path, raw)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func offlineUserStep(text, createdAt string) map[string]any {
	return map[string]any{
		"type":      "CORTEX_STEP_TYPE_USER_INPUT",
		"status":    "CORTEX_STEP_STATUS_DONE",
		"metadata":  map[string]any{"createdAt": createdAt},
		"userInput": map[string]any{"userResponse": text},
	}
}

func offlinePlannerStep(text, createdAt string, toolCalls ...map[string]any) map[string]any {
	resp := map[string]any{"response": text}
	if len(toolCalls) > 0 {
		resp["toolCalls"] = toolCalls
	}
	return map[string]any{
		"type":            "CORTEX_STEP_TYPE_PLANNER_RESPONSE",
		"status":          "CORTEX_STEP_STATUS_DONE",
		"metadata":        map[string]any{"createdAt": createdAt},
		"plannerResponse": resp,
	}
}

func TestExportOfflineWithChildrenRejectsJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.db")
	db := testfixture.Source(t, path, []byte(offlineFixture))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "out.json")
	var out bytes.Buffer
	err := Run([]string{"export-offline", "--with-children", "--format=json", "--out=" + target, path}, &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--with-children") {
		t.Fatalf("expected explicit --with-children error, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected stdout: %s", out.String())
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatal("rejected invocation created output file")
	}
}

func TestExportOfflineWithChildrenNestsSubagentSwarmAndWorkflow(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", filepath.Join(t.TempDir(), "missing"))

	const (
		rootID          = "11111111-1111-4111-8111-111111111111"
		rootUpperID     = "11111111-1111-4111-8111-111111111111"
		subagentChildID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		swarmChildID    = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		workflowChildID = "44444444-4444-4444-8444-444444444444"
		grandchildID    = "55555555-5555-4555-8555-555555555555"
		unrelatedID     = "66666666-6666-4666-8666-666666666666"
	)

	dir := t.TempDir()
	rootPath := filepath.Join(dir, rootID+".db")

	swarmArgs := map[string]any{"action": "add", "name": "worker", "brief": "Swarm child brief", "workspace": "inherit"}
	swarmArgsJSON, _ := json.Marshal(swarmArgs)
	swarmResult, _ := json.Marshal(map[string]any{"status": "added", "name": "worker", "conversation_id": strings.ToUpper(swarmChildID)})

	wfCallArgs := `{"Description":"Workflow test","ScriptPath":"/fixture/work/wf.py","WaitMsBeforeAsync":10000}`
	wfCall := map[string]any{"id": "call-wf", "name": "run_workflow", "argumentsJson": wfCallArgs}

	writeOfflineTestDB(t, rootPath, map[string]any{
		"cascadeId": strings.ToUpper(rootUpperID),
		"metadata":  map[string]any{},
		"steps": []any{
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:00Z"},
				"invokeSubagent": map[string]any{
					"subagents": []any{map[string]any{"typeName": "research", "role": "Researcher", "initialPrompt": "Inspect child", "inherit": true}},
					"results":   []any{map[string]any{"conversationId": subagentChildID}},
				},
			},
			map[string]any{
				"type":   "CORTEX_STEP_TYPE_GENERIC",
				"status": "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{
					"createdAt": "2026-11-16T00:00:01Z",
					"toolCall":  map[string]any{"name": "swarm", "argumentsJson": string(swarmArgsJSON)},
				},
				"generic": map[string]any{
					"args": swarmArgs,
					"result": map[string]any{
						"result":         "Created At: 2026-11-16T00:00:01Z\nCompleted At: 2026-11-16T00:00:02Z\n" + string(swarmResult),
						"fullOutputUri":  "file:///fixture/swarm.txt",
						"stepRenderInfo": map[string]any{},
					},
				},
			},
			map[string]any{
				"type":   "CORTEX_STEP_TYPE_GENERIC",
				"status": "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{
					"createdAt": "2026-11-16T00:00:02Z",
					"toolCall":  wfCall,
				},
				"generic": map[string]any{
					"args": map[string]any{
						"Description":       "Workflow test",
						"ScriptPath":        "/fixture/work/wf.py",
						"WaitMsBeforeAsync": "10000",
					},
					"result": map[string]any{
						"result":         "Created At: 2026-11-16T00:00:02Z\nCompleted At: 2026-11-16T00:00:03Z\nWorkflow \"Workflow test\" completed.\nOutput:\nOK",
						"fullOutputUri":  "file:///fixture/wf.txt",
						"stepRenderInfo": map[string]any{},
					},
				},
			},
		},
	})

	// Subagent child invokes a grandchild using legacy prompt + UUID correlation.
	writeOfflineTestDB(t, filepath.Join(dir, subagentChildID+".db"), map[string]any{
		"cascadeId": strings.ToUpper(subagentChildID),
		"metadata":  map[string]any{},
		"steps": []any{
			offlineUserStep("Inspect child", "2026-11-16T00:00:01Z"),
			offlinePlannerStep("Delegating grandchild", "2026-11-16T00:00:02Z", map[string]any{
				"name":          "spawn_agents",
				"argumentsJson": `{"subagents":[{"prompt":"Run grandchild check"}]}`,
			}),
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:02.5Z"},
			},
			offlinePlannerStep("Grandchild finished: "+grandchildID, "2026-11-16T00:00:04Z"),
		},
	})

	writeOfflineTestDB(t, filepath.Join(dir, grandchildID+".db"), map[string]any{
		"cascadeId": grandchildID,
		"metadata":  map[string]any{},
		"steps": []any{
			offlineUserStep("Run grandchild check", "2026-11-16T00:00:03Z"),
			offlinePlannerStep("GRANDCHILD_OK", "2026-11-16T00:00:03.5Z"),
		},
	})

	// Swarm child links via parentConversationId (and overrides an inherited agentPath).
	writeOfflineTestDB(t, filepath.Join(dir, swarmChildID+".db"), map[string]any{
		"cascadeId": swarmChildID,
		"metadata":  map[string]any{"parentConversationId": rootID},
		"executorMetadatas": []any{map[string]any{
			"cascadeConfig": map[string]any{"plannerConfig": map[string]any{"customizationConfig": map[string]any{
				"agentPath": "file:///fixture/brain/" + unrelatedID + "/.agents/agents/worker",
			}}},
		}},
		"steps": []any{
			offlinePlannerStep("SWARM_CHILD_OK", "2026-11-16T00:00:01.5Z"),
		},
	})

	// Workflow child links via sourceMetadata.tool.
	writeOfflineTestDB(t, filepath.Join(dir, workflowChildID+".db"), map[string]any{
		"cascadeId": workflowChildID,
		"metadata": map[string]any{
			"sourceMetadata": map[string]any{
				"tool": map[string]any{
					"conversationId": rootID,
					"stepIndex":      2,
					"toolCall":       wfCall,
					"title":          "Workflow worker",
				},
			},
		},
		"steps": []any{
			offlinePlannerStep("WORKFLOW_CHILD_OK", "2026-11-16T00:00:02.5Z"),
		},
	})

	// Unrelated sibling must never appear in the exported transcript.
	writeOfflineTestDB(t, filepath.Join(dir, unrelatedID+".db"), map[string]any{
		"cascadeId": unrelatedID,
		"metadata":  map[string]any{},
		"steps":     []any{offlinePlannerStep("UNRELATED_SECRET", "2026-11-16T00:00:00Z")},
	})

	// Adjacent sidecar files must be ignored and never modified.
	sidecarPath := filepath.Join(dir, rootID+".trajectory.json")
	sidecarContent := []byte(`{"cascadeId":"wrong-sidecar","steps":[]}`)
	if err := os.WriteFile(sidecarPath, sidecarContent, 0600); err != nil {
		t.Fatal(err)
	}

	var plainOut bytes.Buffer
	if err := Run([]string{"export-offline", rootPath}, &plainOut, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainOut.String(), "GRANDCHILD_OK") || strings.Contains(plainOut.String(), "SWARM_CHILD_OK") {
		t.Fatal("plain export-offline nested children without --with-children")
	}

	var out, stderr bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", rootPath}, &out, &stderr); err != nil {
		t.Fatalf("export-offline --with-children failed: %v (stderr: %s)", err, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr warnings: %s", stderr.String())
	}
	md := out.String()
	if !strings.HasPrefix(md, offlineMarkdownNotice) {
		t.Fatal("missing offline notice")
	}
	for _, want := range []string{
		"<code>" + strings.ToUpper(subagentChildID) + "</code>",
		"<code>" + swarmChildID + "</code>",
		"<code>" + workflowChildID + "</code>",
		"<code>" + grandchildID + "</code>",
		"GRANDCHILD_OK",
		"SWARM_CHILD_OK",
		"WORKFLOW_CHILD_OK",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing %q in markdown output:\n%s", want, md)
		}
	}
	for _, unwanted := range []string{"UNRELATED_SECRET", "wrong-sidecar", "## Subagent Transcripts"} {
		if strings.Contains(md, unwanted) {
			t.Fatalf("unexpected %q in markdown output:\n%s", unwanted, md)
		}
	}
	// Verify relative step placement: subagent (and nested grandchild) before swarm before workflow.
	swarmIndex := strings.Index(md, "SWARM_CHILD_OK")
	if strings.Index(md, "GRANDCHILD_OK") >= swarmIndex ||
		swarmIndex >= strings.Index(md, "WORKFLOW_CHILD_OK") {
		t.Fatalf("children not placed under their respective invoking steps:\n%s", md)
	}

	// Verify no files on disk were created or modified.
	afterSidecar, err := os.ReadFile(sidecarPath)
	if err != nil || !bytes.Equal(afterSidecar, sidecarContent) {
		t.Fatal("export-offline modified existing sidecar")
	}
	sidecars, err := filepath.Glob(filepath.Join(dir, "*.trajectory.json"))
	if err != nil || len(sidecars) != 1 {
		t.Fatalf("export-offline created unexpected sidecars: %v", sidecars)
	}
	if requests.Load() != 0 {
		t.Fatal("offline command contacted a daemon")
	}
}

// TestExportOfflineWithChildrenParentAfterLink is agy-reader#aq1p: the children
// are searched for in the folder the session is read from, so an export through
// "link/.." is the export of the session's own path, not one without children.
func TestExportOfflineWithChildrenParentAfterLink(t *testing.T) {
	p := newStorePaths(t)
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	p.mkdir("archive/live", "staging", "twin")
	for id, data := range map[string]string{
		root:  `{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + child + `"}]}}]}`,
		child: `{"cascadeId":"` + child + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved child"}}]}`,
	} {
		if err := testfixture.Source(t, p.at("archive/"+id+".db"), []byte(data)).Close(); err != nil {
			t.Fatal(err)
		}
	}
	p.link(p.at("archive/live"), "staging/link")
	// Here the session's own name exists beside the link, but no child does.
	p.link(p.at("archive/live"), "twin/link")
	p.link(p.at("archive/"+root+".db"), "twin/"+root+".db")
	export := func(path string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if err := Run([]string{"export-offline", "--with-children", path}, &out, &stderr); err != nil || stderr.Len() != 0 {
			t.Errorf("export %s: %v, warnings %q", path, err, stderr.String())
		}
		// The export carries the time in whole seconds: compare without it.
		return string(withoutGeneratedOn(t, out.Bytes()))
	}
	want := export(p.at("archive/" + root + ".db"))
	if !strings.Contains(want, "saved child") {
		t.Fatalf("the export has no child:\n%s", want)
	}
	for _, dir := range []string{"staging", "twin"} {
		if got := export(p.at(dir + "/link/../" + root + ".db")); got != want {
			t.Errorf("export through %s/link/.. differs:\n%s", dir, got)
		}
		t.Chdir(p.at(dir + "/link"))
		if got := export("../" + root + ".db"); got != want {
			t.Errorf("export of ../ from %s/link differs:\n%s", dir, got)
		}
	}
}

func TestExportOfflineWithChildrenMigratedSiblings(t *testing.T) {
	dir := t.TempDir()
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	rootJSON := []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + child + `"}]}}]}`)
	childJSON := []byte(`{"cascadeId":"` + child + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"migrated child"}}]}`)
	for id, data := range map[string][]byte{root: rootJSON, child: childJSON} {
		if err := testfixture.Source(t, filepath.Join(dir, id+".db"), data).Close(); err != nil {
			t.Fatal(err)
		}
		testfixture.LegacySource(t, filepath.Join(dir, id+".pb"), bytes.ReplaceAll(data, []byte("migrated child"), []byte("archived child")))
	}
	for _, ext := range []string{".db", ".pb"} {
		var out, warnings bytes.Buffer
		if err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+ext)}, &out, &warnings); err != nil {
			t.Fatal(err)
		}
		if warnings.Len() != 0 || !strings.Contains(out.String(), "migrated child") || strings.Contains(out.String(), "archived child") {
			t.Errorf("root %s: expected the SQLite child and no warnings, got %s and %s", ext, out.String(), warnings.String())
		}
	}
	if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("invalid SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	// A damaged <child-id>.db is the child's named copy, so it fails the
	// export, naming it, as any other refused copy does (agy-reader#z3dm). The
	// legacy archive of the same name never takes its place.
	var out, warnings bytes.Buffer
	err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+".db")}, &out, &warnings)
	if err == nil || !strings.Contains(err.Error(), child+".db") || strings.Contains(err.Error(), child+".pb") || out.Len() != 0 {
		t.Fatalf("export-offline = %v, wrote %q; want a failure naming the damaged database and no child transcript", err, out.String())
	}
}

func TestExportOfflineWithChildrenImplicitSiblings(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "implicit")
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	for id, steps := range map[string]string{
		root:  `[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + child + `"}]}}]`,
		child: `[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"implicit child"}}]`,
	} {
		raw, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+id+`","steps":`+steps+`}`)))
		if err != nil {
			t.Fatal(err)
		}
		envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), raw)
		scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "test branch")
		envelope = protowire.AppendBytes(protowire.AppendTag(envelope, 5, protowire.BytesType), scope)
		testfixture.LegacyBytes(t, filepath.Join(dir, id+".pb"), envelope)
	}
	var out, warnings bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+".pb")}, &out, &warnings); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() != 0 || !strings.Contains(out.String(), "implicit child") {
		t.Errorf("expected nested implicit child and no warnings, got %s and %s", out.String(), warnings.String())
	}
}

// TestExportOfflineFromLinkedImplicitFolder is agy-reader#qvzk: "implicit" is a
// link to a moved folder, the shell entered it by that name, and the session is
// given by its filename alone. Only that session is read as a background session,
// and only if it is one.
func TestExportOfflineFromLinkedImplicitFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not report the working directory through $PWD")
	}
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	p := newStorePaths(t)
	p.mkdir("archive", "store", "elsewhere/implicit")
	p.link(p.at("archive"), "store/implicit")
	archive, link := p.at("archive"), p.at("store/implicit")
	writeLegacySource(t, filepath.Join(archive, "activity.pb"), "background", true, time.Now())
	writeLegacySource(t, filepath.Join(archive, "chat.pb"), "regular", false, time.Now())
	writeOfflineSessions(t, archive, map[string][]byte{root + ".db": offlineRootSession(root, child)})
	testfixture.LegacySource(t, filepath.Join(archive, child+".pb"), offlineChildSession(t, child, "OLDER_CHILD", "", ""))
	if err := os.WriteFile(filepath.Join(archive, "damaged.pb"), []byte("not a session"), 0o600); err != nil {
		t.Fatal(err)
	}
	export := func(args ...string) (string, string, error) {
		var out, msg bytes.Buffer
		err := Run(append([]string{"export-offline"}, args...), &out, &msg)
		return out.String(), msg.String(), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, msg, err := export(args...)
		if err != nil || msg != "" {
			t.Fatalf("export-offline %q: %v, warnings %q", args, err, msg)
		}
		return out
	}
	background := must("--format=json", filepath.Join(link, "activity.pb"))
	if !strings.Contains(background, "restored") {
		t.Fatalf("the full path loses the workspace scope: %s", background)
	}
	regular := must("--format=json", filepath.Join(archive, "chat.pb"))

	t.Chdir(link)
	for _, path := range []string{"activity.pb", "./activity.pb"} {
		if got, _, err := export("--format=json", path); got != background {
			t.Errorf("%s exports %q (%v), want %q", path, got, err, background)
		}
	}
	// A regular conversation in the same folder, and the older children of one.
	if got := must("--format=json", "chat.pb"); got != regular {
		t.Errorf("chat.pb exports %s, want %s", got, regular)
	}
	if got, msg, err := export("--with-children", root+".db"); err != nil || !strings.Contains(got, "OLDER_CHILD") {
		t.Errorf("the older child is missing (%v, warnings %q):\n%s", err, msg, got)
	}
	if _, _, err := export("damaged.pb"); err == nil || strings.Contains(err.Error(), "implicit") {
		t.Errorf("a file of neither format: %v, want the error of a regular one", err)
	}

	// A $PWD that names another folder says nothing about this one.
	t.Chdir(archive)
	t.Setenv("PWD", p.at("elsewhere/implicit"))
	if got, _, err := export("--format=json", "activity.pb"); err == nil {
		t.Errorf("activity.pb was read by a $PWD of another folder: %s", got)
	}
}

func TestExportOfflineWithChildrenSkipsBadSiblingsWithWarning(t *testing.T) {
	const (
		rootID  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)
	dir := t.TempDir()
	rootPath := filepath.Join(dir, rootID+".db")
	writeOfflineTestDB(t, rootPath, map[string]any{
		"cascadeId": rootID,
		"metadata":  map[string]any{},
		"steps": []any{
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:00Z"},
				"invokeSubagent": map[string]any{
					"results": []any{map[string]any{"conversationId": childID}},
				},
			},
		},
	})
	writeOfflineTestDB(t, filepath.Join(dir, childID+".db"), map[string]any{
		"cascadeId": childID,
		"metadata":  map[string]any{},
		"steps":     []any{offlinePlannerStep("VALID_CHILD_OK", "2026-11-16T00:00:01Z")},
	})

	if err := os.WriteFile(filepath.Join(dir, "corrupt.db"), []byte("not sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	unsupportedDB := testfixture.Source(t, filepath.Join(dir, "unsupported.db"), []byte(`{"cascadeId":"cccccccc-cccc-4ccc-8ccc-cccccccccccc","steps":[]}`))
	testfixture.Exec(t, unsupportedDB, "PRAGMA user_version=999")
	if err := unsupportedDB.Close(); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "nested")
	if err := os.Mkdir(subDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(subDir, filepath.Join(dir, "dirlink.db")); err != nil {
		t.Fatal(err)
	}

	var out, stderr bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", rootPath}, &out, &stderr); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out.String(), "VALID_CHILD_OK") {
		t.Fatalf("valid child omitted:\n%s", out.String())
	}
	warnings := stderr.String()
	for _, bad := range []string{"corrupt.db", "unsupported.db", "dirlink.db"} {
		if !strings.Contains(warnings, bad) {
			t.Fatalf("expected warning for %s in stderr:\n%s", bad, warnings)
		}
	}
}

func TestExportOfflineWithChildrenRejectsConflictsAndCycles(t *testing.T) {
	const (
		rootID     = "10101010-1010-4010-8010-101010101010"
		conflictID = "20202020-2020-4020-8020-202020202020"
		otherID    = "30303030-3030-4030-8030-303030303030"
		cycleA     = "40404040-4040-4040-8040-404040404040"
		cycleB     = "50505050-5050-4050-8050-505050505050"
	)
	dir := t.TempDir()
	rootPath := filepath.Join(dir, rootID+".db")

	writeOfflineTestDB(t, rootPath, map[string]any{
		"cascadeId": rootID,
		"metadata":  map[string]any{},
		"steps": []any{
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:00Z"},
				"invokeSubagent": map[string]any{
					"results": []any{map[string]any{"conversationId": conflictID}},
				},
			},
		},
	})
	// Conflict: parentConversationId names otherID while rootID invokes conflictID.
	writeOfflineTestDB(t, filepath.Join(dir, conflictID+".db"), map[string]any{
		"cascadeId": conflictID,
		"metadata":  map[string]any{"parentConversationId": otherID},
		"steps":     []any{offlinePlannerStep("CONFLICT_HIDDEN", "2026-11-16T00:00:01Z")},
	})
	writeOfflineTestDB(t, filepath.Join(dir, otherID+".db"), map[string]any{
		"cascadeId": otherID,
		"metadata":  map[string]any{},
		"steps":     []any{},
	})

	var out, stderr bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", rootPath}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "CONFLICT_HIDDEN") {
		t.Fatal("conflicting child leaked into transcript")
	}
	if !strings.Contains(stderr.String(), conflictID) {
		t.Fatalf("expected conflict warning for %s, got: %s", conflictID, stderr.String())
	}

	// Cycle: cycleA <-> cycleB via parentConversationId.
	cycleDir := t.TempDir()
	cycleAPath := filepath.Join(cycleDir, cycleA+".db")
	writeOfflineTestDB(t, cycleAPath, map[string]any{
		"cascadeId": cycleA,
		"metadata":  map[string]any{"parentConversationId": cycleB},
		"steps":     []any{offlinePlannerStep("CYCLE_A_BODY", "2026-11-16T00:00:00Z")},
	})
	writeOfflineTestDB(t, filepath.Join(cycleDir, cycleB+".db"), map[string]any{
		"cascadeId": cycleB,
		"metadata":  map[string]any{"parentConversationId": cycleA},
		"steps":     []any{offlinePlannerStep("CYCLE_B_BODY", "2026-11-16T00:00:01Z")},
	})

	out.Reset()
	stderr.Reset()
	if err := Run([]string{"export-offline", "--with-children", cycleAPath}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CYCLE_A_BODY") || strings.Contains(out.String(), "CYCLE_B_BODY") {
		t.Fatalf("cycle not excluded cleanly:\n%s", out.String())
	}
	if !strings.Contains(stderr.String(), "cycle") {
		t.Fatalf("expected cycle warning, got: %s", stderr.String())
	}
}

func TestExportOfflineWithChildrenIgnoresForkedHistoryInvocations(t *testing.T) {
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
		forkID   = "33333333-3333-4333-8333-333333333333"
	)
	dir := t.TempDir()
	parentPath := filepath.Join(dir, parentID+".db")
	copiedInvoke := map[string]any{
		"type":   "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
		"status": "CORTEX_STEP_STATUS_DONE",
		"metadata": map[string]any{
			"createdAt":                "2026-11-16T00:00:00Z",
			"sourceTrajectoryStepInfo": map[string]any{"trajectoryId": parentID, "stepIndex": 0, "cascadeId": parentID},
		},
		"invokeSubagent": map[string]any{
			"results": []any{map[string]any{"conversationId": childID}},
		},
	}

	writeOfflineTestDB(t, parentPath, map[string]any{
		"cascadeId": parentID,
		"metadata":  map[string]any{},
		"steps": []any{
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:00Z"},
				"invokeSubagent": map[string]any{
					"results": []any{map[string]any{"conversationId": childID}},
				},
			},
		},
	})
	writeOfflineTestDB(t, filepath.Join(dir, childID+".db"), map[string]any{
		"cascadeId": childID,
		"metadata":  map[string]any{"parentConversationId": parentID},
		"steps":     []any{offlinePlannerStep("ORIGINAL_CHILD_BODY", "2026-11-16T00:00:01Z")},
	})
	writeOfflineTestDB(t, filepath.Join(dir, forkID+".db"), map[string]any{
		"cascadeId": forkID,
		"metadata":  map[string]any{"parentConversationId": parentID},
		"steps": []any{
			copiedInvoke,
			offlinePlannerStep("FORK_BODY", "2026-11-16T00:00:02Z"),
		},
	})

	var out, stderr bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", parentPath}, &out, &stderr); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr warnings: %s", stderr.String())
	}
	md := out.String()
	childIdx := strings.Index(md, "ORIGINAL_CHILD_BODY")
	trailingIdx := strings.Index(md, "## Subagent Transcripts")
	if childIdx < 0 {
		t.Fatalf("original child omitted due to forked invocation:\n%s", md)
	}
	if trailingIdx >= 0 && childIdx > trailingIdx {
		t.Fatalf("original child misplaced into trailing section:\n%s", md)
	}
}

func TestExportOfflineWithChildrenPlacesForkChildAtLocalInvoke(t *testing.T) {
	const (
		originalID = "11111111-1111-4111-8111-111111111111"
		forkID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		childID    = "22222222-2222-4222-8222-222222222222"
		workflowID = "33333333-3333-4333-8333-333333333333"
	)
	for _, name := range []string{"payload-free fallback", "explicit result", "inherited workflow"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			forkPath := filepath.Join(dir, forkID+".db")
			inherited := map[string]any{
				"type":   "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status": "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{
					"createdAt": "2026-11-16T00:00:00Z",
					"sourceTrajectoryStepInfo": map[string]any{
						"trajectoryId": originalID, "cascadeId": originalID,
					},
				},
			}
			local := map[string]any{
				"type":   "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status": "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{
					"createdAt": "2026-11-16T00:00:02Z",
					"sourceTrajectoryStepInfo": map[string]any{
						"trajectoryId": forkID, "cascadeId": strings.ToUpper(forkID), "stepIndex": 2,
					},
				},
			}
			if name == "explicit result" {
				result := map[string]any{"results": []any{map[string]any{"conversationId": childID}}}
				inherited["invokeSubagent"] = result
				local["invokeSubagent"] = result
			}
			steps := []any{
				inherited,
				offlinePlannerStep("FORK_LOCAL_PLANNER", "2026-11-16T00:00:01Z"),
				local,
				offlinePlannerStep("FORK_LOCAL_END", "2026-11-16T00:00:04Z"),
			}
			if name == "inherited workflow" {
				call := map[string]any{
					"id": "copied-workflow", "name": "run_workflow",
					"argumentsJson": `{"Description":"Copied workflow","ScriptPath":"/fixture/wf.py"}`,
				}
				steps = append(steps, map[string]any{
					"type":   "CORTEX_STEP_TYPE_GENERIC",
					"status": "CORTEX_STEP_STATUS_DONE",
					"metadata": map[string]any{
						"toolCall": call,
						"sourceTrajectoryStepInfo": map[string]any{
							"trajectoryId": originalID, "cascadeId": originalID, "stepIndex": 1,
						},
					},
					"generic": map[string]any{
						"args": map[string]string{"Description": "Copied workflow", "ScriptPath": "/fixture/wf.py"},
						"result": map[string]string{
							"result":        "Created At: 2026-11-16T00:00:00Z\nCompleted At: 2026-11-16T00:00:01Z\nWorkflow \"Copied workflow\" completed.\nOutput:\nOK",
							"fullOutputUri": "file:///fixture/wf.txt",
						},
					},
				})
				writeOfflineTestDB(t, filepath.Join(dir, workflowID+".db"), map[string]any{
					"cascadeId": workflowID,
					"metadata": map[string]any{"sourceMetadata": map[string]any{"tool": map[string]any{
						"conversationId": forkID, "stepIndex": 4, "toolCall": call,
					}}},
					"steps": []any{offlinePlannerStep("COPIED_WORKFLOW_CHILD", "2026-11-16T00:00:05Z")},
				})
			}
			writeOfflineTestDB(t, forkPath, map[string]any{
				"cascadeId": forkID,
				"metadata":  map[string]any{"parentConversationId": originalID},
				"steps":     steps,
			})
			writeOfflineTestDB(t, filepath.Join(dir, childID+".db"), map[string]any{
				"cascadeId": childID,
				"metadata":  map[string]any{"parentConversationId": forkID},
				"steps":     []any{offlinePlannerStep("FORK_CHILD_BODY", "2026-11-16T00:00:03Z")},
			})

			var out, stderr bytes.Buffer
			if err := Run([]string{"export-offline", "--with-children", forkPath}, &out, &stderr); err != nil {
				t.Fatalf("export failed: %v (stderr: %s)", err, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr warnings: %s", stderr.String())
			}
			md := out.String()
			marker := strings.Index(md, "FORK_LOCAL_PLANNER")
			invoke := strings.Index(md, "## Step 3: INVOKE_SUBAGENT")
			child := strings.Index(md, "FORK_CHILD_BODY")
			end := strings.Index(md, "FORK_LOCAL_END")
			if marker < 0 || marker >= invoke || invoke >= child || child >= end ||
				strings.Count(md, "FORK_CHILD_BODY") != 1 || strings.Contains(md, "## Subagent Transcripts") {
				t.Fatalf("expected the fork's child once under its local invoke:\n%s", md)
			}
			if strings.Contains(md, "COPIED_WORKFLOW_CHILD") {
				t.Fatalf("an inherited workflow established a child link:\n%s", md)
			}
		})
	}
}

func TestExportOfflineWithChildrenSortsTimestampsChronologically(t *testing.T) {
	const (
		primaryID = "12121212-1212-4212-8212-121212121212"
		childAID  = "34343434-3434-4434-8434-343434343434"
		childBID  = "56565656-5656-4656-8656-565656565656"
	)
	dir := t.TempDir()
	primaryPath := filepath.Join(dir, primaryID+".db")
	writeOfflineTestDB(t, primaryPath, map[string]any{
		"cascadeId": primaryID,
		"metadata":  map[string]any{},
		"steps": []any{
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:02Z"},
			},
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:02.400Z"},
			},
		},
	})
	agentPathMeta := []any{map[string]any{
		"cascadeConfig": map[string]any{"plannerConfig": map[string]any{"customizationConfig": map[string]any{
			"agentPath": "file:///fixture/brain/" + primaryID + "/.agents/agents/worker",
		}}},
	}}
	writeOfflineTestDB(t, filepath.Join(dir, childAID+".db"), map[string]any{
		"cascadeId":         childAID,
		"metadata":          map[string]any{},
		"executorMetadatas": agentPathMeta,
		"steps":             []any{offlinePlannerStep("CHILD_A", "2026-11-16T00:00:02Z")},
	})
	writeOfflineTestDB(t, filepath.Join(dir, childBID+".db"), map[string]any{
		"cascadeId":         childBID,
		"metadata":          map[string]any{},
		"executorMetadatas": agentPathMeta,
		"steps":             []any{offlinePlannerStep("CHILD_B", "2026-11-16T00:00:02.500Z")},
	})

	var out, stderr bytes.Buffer
	if err := Run([]string{"export-offline", "--with-children", primaryPath}, &out, &stderr); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr warnings: %s", stderr.String())
	}
	md := out.String()
	idxA := strings.Index(md, "CHILD_A")
	idxB := strings.Index(md, "CHILD_B")
	if idxA < 0 || idxB < 0 || idxA > idxB {
		t.Fatalf("children attached in wrong chronological order (A=%d, B=%d):\n%s", idxA, idxB, md)
	}
}

// With --with-children, a linked child whose saved terminal record contradicts
// its reconstructed command fails the whole export and writes no file, as the
// offline export guide says; an unrelated sibling with the same conflict is
// still only reported (agy-reader#tf3m, review rv-1d0d).
func TestExportOfflineWithChildrenRefusesChildTerminalConflict(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	const stranger = "33333333-3333-4333-8333-333333333333"
	source, err := os.ReadFile(filepath.Join("..", "completeness", "testdata", "acp1516", "command.full.json"))
	if err != nil {
		t.Fatal(err)
	}
	session := func(t *testing.T, id, before, after string) []byte {
		t.Helper()
		if bytes.Count(source, []byte(before)) != 1 {
			t.Fatalf("fixture text %q must occur once", before)
		}
		raw := bytes.Replace(source, []byte(`"cascadeId": "fixture-parent"`), []byte(`"cascadeId": "`+id+`"`), 1)
		return bytes.Replace(raw, []byte(before), []byte(after), 1)
	}
	rootJSON := []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + child + `"}]}}]}`)
	for _, tc := range []struct{ name, before, after, want string }{
		{"exit code", `"exitCode": 0,`, `"exitCode": 7,`, "saved terminal exit code differs"},
		{"command line", `"command": "fixture text 2",`, `"command": "rm -rf /fixture",`, "saved terminal command line differs"},
		{"working directory", `"cwd": "/fixture/path8",`, `"cwd": "/fixture/elsewhere",`, "saved terminal working directory differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rootPath := filepath.Join(dir, root+".db")
			if err := testfixture.Source(t, rootPath, rootJSON).Close(); err != nil {
				t.Fatal(err)
			}
			write := func(id string, data []byte) {
				t.Helper()
				path := filepath.Join(dir, id+".db")
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if err := testfixture.Source(t, path, data).Close(); err != nil {
					t.Fatal(err)
				}
			}
			// An agreeing child is nested and exported.
			write(child, session(t, child, tc.before, tc.before))
			var out, warnings bytes.Buffer
			if err := Run([]string{"export-offline", "--with-children", rootPath}, &out, &warnings); err != nil {
				t.Fatalf("agreeing child: %v (%s)", err, warnings.String())
			}
			if !strings.Contains(out.String(), "fixture text 2") {
				t.Fatalf("agreeing child not nested:\n%s", out.String())
			}
			// An unrelated sibling with the conflict is reported only.
			write(stranger, session(t, stranger, tc.before, tc.after))
			out.Reset()
			warnings.Reset()
			if err := Run([]string{"export-offline", "--with-children", rootPath}, &out, &warnings); err != nil {
				t.Fatalf("unrelated sibling stopped the export: %v", err)
			}
			if !strings.Contains(warnings.String(), stranger) || !strings.Contains(warnings.String(), tc.want) {
				t.Fatalf("unrelated sibling not reported: %s", warnings.String())
			}
			// The linked child with the conflict fails the export.
			write(child, session(t, child, tc.before, tc.after))
			outPath := filepath.Join(dir, "transcript.md")
			err := Run([]string{"export-offline", "--with-children", "--out=" + outPath, rootPath}, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), child) {
				t.Fatalf("export-offline = %v; want the child's terminal refusal", err)
			}
			if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("output written despite refusal: %v", statErr)
			}
		})
	}
}

// A child refused for a terminal conflict keeps its conversation ID, so a
// later file with the same ID, such as a renamed older backup, cannot stand in
// for it: the export still fails (agy-reader#ads5).
func TestExportOfflineWithChildrenConflictNotMaskedByBackup(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	source, err := os.ReadFile(filepath.Join("..", "completeness", "testdata", "acp1516", "command.full.json"))
	if err != nil {
		t.Fatal(err)
	}
	withID := bytes.Replace(source, []byte(`"cascadeId": "fixture-parent"`), []byte(`"cascadeId": "`+child+`"`), 1)
	current := bytes.Replace(withID, []byte(`"command": "fixture text 2",`), []byte(`"command": "echo other",`), 1)
	if bytes.Equal(current, withID) {
		t.Fatal("fixture mutation did not apply")
	}
	dir := t.TempDir()
	rootPath := filepath.Join(dir, root+".db")
	for path, data := range map[string][]byte{
		rootPath:                                 []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + child + `"}]}}]}`),
		filepath.Join(dir, child+".db"):          current,
		filepath.Join(dir, "zz-child-backup.db"): withID,
	} {
		if err := testfixture.Source(t, path, data).Close(); err != nil {
			t.Fatal(err)
		}
	}
	outPath := filepath.Join(dir, "transcript.md")
	err = Run([]string{"export-offline", "--with-children", "--out=" + outPath, rootPath}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "saved terminal command line differs") || !strings.Contains(err.Error(), child) {
		t.Fatalf("export-offline = %v; want the child's terminal refusal", err)
	}
	if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("output written despite refusal: %v", statErr)
	}
}

// A terminal conflict in a child deeper than Markdown expands never reaches
// the output, so it is reported but does not fail the export; one at the
// deepest expanded level still does (review rv-g5tg.4).
func TestExportOfflineWithChildrenConflictBeyondRenderDepth(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "completeness", "testdata", "acp1516", "command.full.json"))
	if err != nil {
		t.Fatal(err)
	}
	id := func(n int) string { return fmt.Sprintf("%08x-0000-4000-8000-000000000000", n+1) }
	for _, tc := range []struct {
		depth   int
		refused bool
	}{{render.MaxSubagentDepth, true}, {render.MaxSubagentDepth + 1, false}} {
		t.Run(fmt.Sprint("depth ", tc.depth), func(t *testing.T) {
			dir := t.TempDir()
			for n := 0; n < tc.depth; n++ {
				data := []byte(`{"cascadeId":"` + id(n) + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[{"conversationId":"` + id(n+1) + `"}]}}]}`)
				if err := testfixture.Source(t, filepath.Join(dir, id(n)+".db"), data).Close(); err != nil {
					t.Fatal(err)
				}
			}
			leaf := bytes.Replace(source, []byte(`"cascadeId": "fixture-parent"`), []byte(`"cascadeId": "`+id(tc.depth)+`"`), 1)
			leaf = bytes.Replace(leaf, []byte(`"exitCode": 0,`), []byte(`"exitCode": 7,`), 1)
			if err := testfixture.Source(t, filepath.Join(dir, id(tc.depth)+".db"), leaf).Close(); err != nil {
				t.Fatal(err)
			}
			var out, warnings bytes.Buffer
			err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, id(0)+".db")}, &out, &warnings)
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "saved terminal exit code differs") {
					t.Fatalf("export-offline = %v; want the child's terminal refusal", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("conflict beyond the render depth failed the export: %v", err)
			}
			if !strings.Contains(warnings.String(), "saved terminal exit code differs") || !strings.Contains(out.String(), id(tc.depth-1)) {
				t.Fatalf("want a warning and the expanded tree, got %s\n%s", warnings.String(), out.String())
			}
		})
	}
}

// offlineChildSession returns the saved command fixture as the session of
// conversation id. A non-empty marker adds a leading user step, so a test can
// tell which copy of a conversation was exported. before and after change one
// piece of the saved text, as the terminal-conflict tests do.
func offlineChildSession(t *testing.T, id, marker, before, after string, leading ...map[string]any) []byte {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "completeness", "testdata", "acp1516", "command.full.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw := bytes.Replace(source, []byte(`"cascadeId": "fixture-parent"`), []byte(`"cascadeId": "`+id+`"`), 1)
	if before != "" {
		if bytes.Count(raw, []byte(before)) != 1 {
			t.Fatalf("fixture text %q must occur once", before)
		}
		raw = bytes.Replace(raw, []byte(before), []byte(after), 1)
	}
	var session map[string]any
	if err := json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	steps := session["steps"].([]any)
	var head []any
	if marker != "" {
		head = append(head, offlineUserStep(marker, "2026-01-01T00:00:00Z"))
	}
	for _, step := range leading {
		head = append(head, step)
	}
	session["steps"] = append(head, steps...)
	out, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// offlineRootSession is a root conversation that invokes the given children.
func offlineRootSession(root string, children ...string) []byte {
	results := make([]string, len(children))
	for i, child := range children {
		results[i] = `{"conversationId":"` + child + `"}`
	}
	return []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","invokeSubagent":{"results":[` + strings.Join(results, ",") + `]}}]}`)
}

func writeOfflineSessions(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, data := range files {
		if err := testfixture.Source(t, filepath.Join(dir, name), data).Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// With --with-children, the copy named <child-id>.db is the one used for a
// child, wherever its name sorts. A backup of the same conversation that a
// terminal record contradicts, or that carries a search the reader now
// supports, is reported and skipped, and does not stop the export
// (agy-reader#shv7, agy-reader#7f2m).
func TestExportOfflineWithChildrenNamedCopyBeatsRefusedBackup(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	search := searchExportTrajectory(t, searchExportShape{})
	var searchSession struct {
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal(search, &searchSession); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		leading []map[string]any
	}{
		{"exit code only", nil},
		{"newer web search first", searchSession.Steps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			backup := offlineChildSession(t, child, "BACKUP_COPY", `"exitCode": 0,`, `"exitCode": 7,`, tc.leading...)
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":         offlineRootSession(root, child),
				child + ".db":        offlineChildSession(t, child, "CURRENT_COPY", "", ""),
				"00-child-backup.db": backup,
			})
			outPath := filepath.Join(dir, "transcript.md")
			var warnings bytes.Buffer
			if err := Run([]string{"export-offline", "--with-children", "--out=" + outPath, filepath.Join(dir, root+".db")}, io.Discard, &warnings); err != nil {
				t.Fatalf("export-offline = %v; want the current child exported", err)
			}
			written, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(written), "CURRENT_COPY") || strings.Contains(string(written), "BACKUP_COPY") {
				t.Fatalf("want the current child and not the backup:\n%s", written)
			}
			if !strings.Contains(warnings.String(), "00-child-backup.db") || !strings.Contains(warnings.String(), "saved terminal exit code differs") {
				t.Fatalf("backup not reported: %s", warnings.String())
			}
		})
	}
}

// File times never decide which copy of a child is used, so restoring or
// copying a backup cannot change the result (agy-reader#shv7).
func TestExportOfflineWithChildrenNewerBackupDoesNotDecide(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	newer := time.Now().Add(time.Hour)
	run := func(t *testing.T, dir string) (string, error) {
		t.Helper()
		outPath := filepath.Join(dir, "transcript.md")
		err := Run([]string{"export-offline", "--with-children", "--out=" + outPath, filepath.Join(dir, root+".db")}, io.Discard, io.Discard)
		written, readErr := os.ReadFile(outPath)
		if err == nil && readErr != nil {
			t.Fatal(readErr)
		}
		return string(written), err
	}
	for _, backup := range []string{"00-child-backup.db", "zz-child-backup.db"} {
		t.Run("valid current "+backup, func(t *testing.T) {
			dir := t.TempDir()
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":  offlineRootSession(root, child),
				child + ".db": offlineChildSession(t, child, "CURRENT_COPY", "", ""),
				backup:        offlineChildSession(t, child, "BACKUP_COPY", "", ""),
			})
			if err := os.Chtimes(filepath.Join(dir, backup), newer, newer); err != nil {
				t.Fatal(err)
			}
			written, err := run(t, dir)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(written, "CURRENT_COPY") || strings.Contains(written, "BACKUP_COPY") {
				t.Fatalf("a newer backup was used:\n%s", written)
			}
		})
		t.Run("refused current "+backup, func(t *testing.T) {
			dir := t.TempDir()
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":  offlineRootSession(root, child),
				child + ".db": offlineChildSession(t, child, "CURRENT_COPY", `"exitCode": 0,`, `"exitCode": 7,`),
				backup:        offlineChildSession(t, child, "BACKUP_COPY", "", ""),
			})
			if err := os.Chtimes(filepath.Join(dir, backup), newer, newer); err != nil {
				t.Fatal(err)
			}
			written, err := run(t, dir)
			if err == nil || !strings.Contains(err.Error(), "saved terminal exit code differs") || !strings.Contains(err.Error(), child+".db") {
				t.Fatalf("export-offline = %v; want the current child's terminal refusal", err)
			}
			if written != "" {
				t.Fatalf("output written despite refusal:\n%s", written)
			}
		})
	}
}

// A child refused as <child-id>.db fails the export even when the same
// conversation's legacy archive is valid: the SQLite copy supersedes it.
func TestExportOfflineWithChildrenRefusedDatabaseNotReplacedByArchive(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{
		root + ".db":  offlineRootSession(root, child),
		child + ".db": offlineChildSession(t, child, "CURRENT_COPY", `"exitCode": 0,`, `"exitCode": 7,`),
	})
	testfixture.LegacySource(t, filepath.Join(dir, child+".pb"), offlineChildSession(t, child, "ARCHIVE_COPY", "", ""))
	err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+".db")}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "saved terminal exit code differs") || !strings.Contains(err.Error(), child+".db") {
		t.Fatalf("export-offline = %v; want the database's terminal refusal", err)
	}
}

// With no copy named <child-id>.db, several copies that share the child's ID
// are ambiguous and fail the export, naming the copies. Valid or refused, the
// order of their names and their file times make no difference.
func TestExportOfflineWithChildrenAmbiguousCopiesFail(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	valid := func(marker string) []byte { return offlineChildSession(t, child, marker, "", "") }
	refused := func(marker string) []byte {
		return offlineChildSession(t, child, marker, `"exitCode": 0,`, `"exitCode": 7,`)
	}
	for _, tc := range []struct {
		name   string
		first  []byte
		second []byte
	}{
		{"two valid copies", valid("FIRST_COPY"), valid("SECOND_COPY")},
		{"refused copy first", refused("FIRST_COPY"), valid("SECOND_COPY")},
		{"valid copy first", valid("FIRST_COPY"), refused("SECOND_COPY")},
		{"two refused copies", refused("FIRST_COPY"), refused("SECOND_COPY")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":          offlineRootSession(root, child),
				"a-child-copy.db":     tc.first,
				"b-child-restored.db": tc.second,
			})
			// The later-named copy is the newer file.
			newer := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(dir, "b-child-restored.db"), newer, newer); err != nil {
				t.Fatal(err)
			}
			outPath := filepath.Join(dir, "transcript.md")
			err := Run([]string{"export-offline", "--with-children", "--out=" + outPath, filepath.Join(dir, root+".db")}, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), child) ||
				!strings.Contains(err.Error(), "a-child-copy.db") || !strings.Contains(err.Error(), "b-child-restored.db") {
				t.Fatalf("export-offline = %v; want an ambiguity error naming both copies", err)
			}
			if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("output written despite ambiguity: %v", statErr)
			}
		})
	}
}

// Copies of one conversation can disagree about their links. A conversation
// that only one of its copies links into the exported tree is still ambiguous.
func TestExportOfflineWithChildrenAmbiguousCopyLinkedOnlyByLaterCopy(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	linked := offlineChildSession(t, child, "LINKED_COPY", "", "")
	var session map[string]any
	if err := json.Unmarshal(linked, &session); err != nil {
		t.Fatal(err)
	}
	session["metadata"] = map[string]any{"parentConversationId": root}
	linked, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	writeOfflineSessions(t, dir, map[string][]byte{
		root + ".db":     offlineRootSession(root),
		"a-unlinked.db":  offlineChildSession(t, child, "UNLINKED_COPY", "", ""),
		"b-linked.db":    linked,
		"c-unrelated.db": offlineChildSession(t, "33333333-3333-4333-8333-333333333333", "UNRELATED", "", ""),
	})
	err = Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+".db")}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "b-linked.db") {
		t.Fatalf("export-offline = %v; want an ambiguity error", err)
	}
}

// Conversations the exported tree never reaches keep the earlier treatment:
// their duplicates, refused or ambiguous, are reported and the export succeeds.
func TestExportOfflineWithChildrenUnreachedDuplicatesOnlyWarn(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	const stranger = "33333333-3333-4333-8333-333333333333"
	valid := func(id, marker string) []byte { return offlineChildSession(t, id, marker, "", "") }
	refused := func(id, marker string) []byte {
		return offlineChildSession(t, id, marker, `"exitCode": 0,`, `"exitCode": 7,`)
	}
	for _, tc := range []struct {
		name  string
		files map[string][]byte
	}{
		{"two valid copies", map[string][]byte{"a-copy.db": valid(stranger, "STRANGER_A"), "b-copy.db": valid(stranger, "STRANGER_B")}},
		{"refused and valid copies", map[string][]byte{"a-copy.db": refused(stranger, "STRANGER_A"), "b-copy.db": valid(stranger, "STRANGER_B")}},
		{"named copy and refused backup", map[string][]byte{stranger + ".db": valid(stranger, "STRANGER_A"), "a-copy.db": refused(stranger, "STRANGER_B")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string][]byte{
				root + ".db":  offlineRootSession(root, child),
				child + ".db": valid(child, "CHILD_COPY"),
			}
			maps.Copy(files, tc.files)
			writeOfflineSessions(t, dir, files)
			var out, warnings bytes.Buffer
			if err := Run([]string{"export-offline", "--with-children", filepath.Join(dir, root+".db")}, &out, &warnings); err != nil {
				t.Fatalf("unreached duplicates stopped the export: %v", err)
			}
			if !strings.Contains(out.String(), "CHILD_COPY") || strings.Contains(out.String(), "STRANGER_") {
				t.Fatalf("want the linked child and nothing from the stranger:\n%s", out.String())
			}
			if !strings.Contains(warnings.String(), "b-copy.db") && !strings.Contains(warnings.String(), "a-copy.db") {
				t.Fatalf("duplicates not reported: %s", warnings.String())
			}
		})
	}
}

func TestExportOfflineWithChildrenExactDatabaseBeatsCaseVariant(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "abcdefab-abcd-4abc-8abc-abcdefabcdef"
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%t", refused), func(t *testing.T) {
			dir := t.TempDir()
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":  offlineRootSession(root, child),
				child + ".db": offlineChildSession(t, child, "CURRENT_CHILD", "", ""),
			})
			upper := strings.ToUpper(child) + ".db"
			if _, err := os.Stat(filepath.Join(dir, upper)); err == nil {
				t.Skip("the file system ignores letter case in names")
			}
			writeOfflineSessions(t, dir, map[string][]byte{
				upper: offlineChildSession(t, child, "BACKUP_CHILD", "", ""),
			})
			if refused {
				if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("not sqlite"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			written, warnings, err := exportOfflineChildren(t, dir, root)
			if refused {
				if err == nil || !strings.Contains(err.Error(), child+".db") || strings.Contains(err.Error(), "ambiguous") || written != "" {
					t.Fatalf("export = %v, wrote %q; want refusal of the exact database", err, written)
				}
			} else if err != nil || !strings.Contains(written, "CURRENT_CHILD") || strings.Contains(written, "BACKUP_CHILD") {
				t.Fatalf("export = %v, wrote %q; want only the exact database", err, written)
			}
			if !strings.Contains(warnings, upper) || !strings.Contains(warnings, "duplicate cascadeId") {
				t.Fatalf("missing duplicate warning for %s: %s", upper, warnings)
			}
		})
	}
}

func TestExportOfflineWithChildrenExactArchiveBeatsCaseVariant(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "abcdefab-abcd-4abc-8abc-abcdefabcdef"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{root + ".db": offlineRootSession(root, child)})
	testfixture.LegacySource(t, filepath.Join(dir, child+".pb"), offlineChildSession(t, child, "CURRENT_CHILD", "", ""))
	upper := filepath.Join(dir, strings.ToUpper(child)+".pb")
	if _, err := os.Stat(upper); err == nil {
		t.Skip("the file system ignores letter case in names")
	}
	testfixture.LegacySource(t, upper, offlineChildSession(t, child, "BACKUP_CHILD", "", ""))
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err != nil || !strings.Contains(written, "CURRENT_CHILD") || strings.Contains(written, "BACKUP_CHILD") || !strings.Contains(warnings, upper) {
		t.Fatalf("export = %v, wrote %q, warnings %q; want only the exact archive and a warning for the other copy", err, written, warnings)
	}
}

func TestExportOfflineWithChildrenMigratedSiblingsDifferentCase(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "abcdefab-abcd-4abc-8abc-abcdefabcdef"
	for _, dbStem := range []string{strings.ToUpper(child), child} {
		t.Run(dbStem, func(t *testing.T) {
			dir := t.TempDir()
			archiveStem := child
			if dbStem == child {
				archiveStem = strings.ToUpper(child)
			}
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db":   offlineRootSession(root, child),
				dbStem + ".db": offlineChildSession(t, child, "CURRENT_CHILD", "", ""),
			})
			testfixture.LegacySource(t, filepath.Join(dir, archiveStem+".pb"), offlineChildSession(t, child, "ARCHIVED_CHILD", "", ""))
			written, warnings, err := exportOfflineChildren(t, dir, root)
			if err != nil || !strings.Contains(written, "CURRENT_CHILD") || strings.Contains(written, "ARCHIVED_CHILD") {
				t.Fatalf("export = %v, wrote %q, warnings %q; want only the database child", err, written, warnings)
			}
		})
	}
}

func TestExportOfflineWithChildrenRefusedDatabaseSupersedesDifferentCaseArchive(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "abcdefab-abcd-4abc-8abc-abcdefabcdef"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{root + ".db": offlineRootSession(root)})
	if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := withAgentPathParent(t, offlineChildSession(t, child, "ARCHIVED_CHILD", "", ""), root)
	testfixture.LegacySource(t, filepath.Join(dir, strings.ToUpper(child)+".pb"), archive)
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err == nil || !strings.Contains(err.Error(), child+".db") || strings.Contains(err.Error(), "ambiguous") || written != "" {
		t.Fatalf("export = %v, wrote %q, warnings %q; want database refusal", err, written, warnings)
	}
}

func TestExportOfflineWithChildrenRefusedSiblingCannotHideAmbiguity(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	const stranger = "33333333-3333-4333-8333-333333333333"
	dir := t.TempDir()
	alsoInvokesChild := map[string]any{
		"type": "CORTEX_STEP_TYPE_INVOKE_SUBAGENT", "status": "CORTEX_STEP_STATUS_DONE",
		"invokeSubagent": map[string]any{"results": []any{map[string]any{"conversationId": child}}},
	}
	writeOfflineSessions(t, dir, map[string][]byte{
		root + ".db":     offlineRootSession(root, child),
		"a-child.db":     offlineChildSession(t, child, "FIRST_COPY", "", ""),
		"b-child.db":     offlineChildSession(t, child, "SECOND_COPY", "", ""),
		stranger + ".db": offlineChildSession(t, stranger, "", `"exitCode": 0,`, `"exitCode": 7,`, alsoInvokesChild),
	})
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "a-child.db") || !strings.Contains(err.Error(), "b-child.db") {
		t.Fatalf("export = %v, wrote %q, warnings %q; want ambiguity naming both child copies", err, written, warnings)
	}
	if _, err := os.Stat(filepath.Join(dir, "transcript.md")); !os.IsNotExist(err) {
		t.Fatalf("expected no published output, stat returned %v", err)
	}
}
