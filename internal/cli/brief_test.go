package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func brief(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"brief"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

func briefSample(t *testing.T) []json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct{ Steps []json.RawMessage }
	if err := json.Unmarshal(data, &sample); err != nil {
		t.Fatal(err)
	}
	return sample.Steps
}

func briefStore(t *testing.T, steps []json.RawMessage, extra string) (string, string) {
	t.Helper()
	root, dir := showStore(t)
	data, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	saveAt(t, filepath.Join(dir, shSample+".trajectory.json"), fmt.Appendf(nil, `{"cascadeId":%q,"steps":%s%s}`, shSample, data, extra), 1)
	return root, dir
}

func TestBriefSample(t *testing.T) {
	root, _ := briefStore(t, briefSample(t), "")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	testfixture.AdvertiseCLIDaemon(t, root, server.URL)
	// Stamp after fixture creation so delayed directory metadata is not a write.
	for _, dir := range []string{root, filepath.Join(root, "conversations")} {
		if err := os.Chtimes(dir, time.Unix(1234, 0), time.Unix(1234, 0)); err != nil {
			t.Fatal(err)
		}
	}
	before := testfixture.SnapshotTree(t, root)
	out, msg, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "sample", out, shSample, "saved copy, not verified", "5 steps", "19s", "Request", "The health check returns 200", "Edit", "internal/health/handler.go", "Check", "go test ./internal/health", "exit 0", "Last check with an exit: step 4", "Last reply", "package tests pass.")
	lacks(t, "sample", out, "I'll make it", "db.PingContext", "0.012s", "canceled", "after the last check")
	contains(t, "fallback", msg, "session file is gone")
	for _, step := range []int{1, 3, 4, 5} {
		contains(t, "link", out, showStep(step, shellWord(root), shSample))
	}
	for _, name := range []string{"last", shSample, "2222"} {
		again, _, err := brief(name, "--root", root)
		if err != nil || again != out {
			t.Fatalf("%s: %v\n%s", name, err, again)
		}
	}
	raw, _, err := brief("--format=json", "latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Steps, Edits, Commands, Failures int
		Duration                         string
		Events                           []struct {
			Step       int
			Kind, Show string
			Exit       *int `json:"exit_code"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	if report.Steps != 5 || report.Duration != "19s" || report.Edits != 1 || report.Commands != 1 || report.Failures != 0 || len(report.Events) != 4 {
		t.Fatalf("sample totals: %s", raw)
	}
	for i, kind := range []string{"request", "edit", "check", "reply"} {
		e := report.Events[i]
		if e.Kind != kind || (kind == "check" && (e.Exit == nil || *e.Exit != 0)) {
			t.Fatalf("%s: %s", kind, raw)
		}
		// The command must open the indicated step, even for a custom store.
		parts := strings.Fields(e.Show)
		for i, word := range parts {
			parts[i] = strings.Trim(word, "'")
		}
		if len(parts) < 6 || parts[0] != "agy-reader" || parts[1] != "show" {
			t.Fatalf("bad link: %q", e.Show)
		}
		body, _, err := show(parts[2:]...)
		if err != nil || !strings.Contains(body, fmt.Sprintf("## Step %d:", e.Step)) {
			t.Errorf("link %q: %v\n%s", e.Show, err, body)
		}
	}
	if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
		t.Error("brief changed the store")
	}
	if calls.Load() != 0 {
		t.Errorf("contacted the advertised daemon %d times", calls.Load())
	}
}

func TestBriefRerunAndLaterEdit(t *testing.T) {
	steps := briefSample(t)
	fail := bytes.Replace(steps[3], []byte(`"exitCode": 0`), []byte(`"exitCode": 2`), 1)
	steps = append(steps[:3], fail, steps[3], steps[4], steps[2],
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo go test","exitCode":0}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"go test ./..."}}`))
	root, _ := briefStore(t, steps, "")
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "rerun", out, "exit 2", "exit 0", "Last check with an exit: step 5", "step 7", "after the last check", "exit unknown", "1 failure")
	if strings.Index(out, "exit 2") > strings.Index(out, "exit 0") {
		t.Errorf("reordered rerun: %s", out)
	}
	lacks(t, "rerun", out, "unresolved")
}

func TestBriefInterrupted(t *testing.T) {
	root, _ := briefStore(t, briefSample(t)[:3], `,"executorMetadatas":[{"lastStepIdx":2,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`)
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "interrupted", out, "3 steps", "internal/health/handler.go", "step 3", "was canceled", "No check recorded")
	lacks(t, "interrupted", out, "go test", "package tests pass", "Ctrl+C", "timeout", "user canceled", "exit 0")
	step, _, err := show("--around", "3", "--context=0", shSample, "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "linked evidence", step, "step 3 was canceled")
}

func TestBriefDamagedTurnMetadata(t *testing.T) {
	root, _ := briefStore(t, briefSample(t)[:3], `,"executorMetadatas":[{"lastStepIdx":"bad","terminationReason":"EXECUTOR_TERMINATION_REASON_ERROR"},{"lastStepIdx":2,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`)
	out, msg, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "recorded endings", out, "A turn ended with an error", "step 3 was canceled")
	lacks(t, "broken step number", out, "ending at step 1")
	contains(t, "warning", msg, "executor metadata")
}

func TestBriefUnknownOutcomes(t *testing.T) {
	steps := []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"toolCalls":[{"name":"run_command","id":"a","argumentsJson":"{\"CommandLine\":\"make test\"}"},{"name":"run_command","id":"b","argumentsJson":"{\"CommandLine\":\"make check\"}"}]}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"run_command","id":"b"}},"runCommand":{"commandLine":"make check","combinedOutput":{"full":"passed"}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"proposedCommandLine":"go vet ./..."}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","runCommand":{"commandLine":"go test ./...","exitCode":-1}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"pytest","exitCode":"unknown"}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE","codeAction":{"actionSpec":{"createFile":{"path":{"absoluteUri":"file:///work/empty.txt"}}}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","metadata":{"toolCall":{"name":"run_command","argumentsJson":"{\"CommandLine\":\"npm test\"}"}}}`),
	}
	root, _ := briefStore(t, steps, "")
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "unknown", out, "Proposed", "make test", "go vet ./...", "make check", "pytest", "npm test", "empty.txt", "edit outcome unknown", "0 edits", "0 failures", "No check recorded", "exit unknown")
	if strings.Count(out, "make check") != 1 {
		t.Errorf("proposal counted twice: %s", out)
	}
	lacks(t, "unknown", out, "exit 0", "passed", "unresolved", "Last check with an exit: step")
	raw, _, err := brief("--root", root, "latest", "--format=json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Events []struct{ Outcome string } }
	if err := json.Unmarshal([]byte(raw), &report); err != nil || len(report.Events) != len(steps) {
		t.Fatalf("missing proposals or results: %v\n%s", err, raw)
	}
	for _, event := range report.Events {
		if event.Outcome != "unknown" {
			t.Errorf("inferred outcome: %s", raw)
		}
	}
	lacks(t, "unknown JSON", raw, `"exit_code"`, `"last_check_step"`)
}

func TestBriefMissingChildrenAndFailures(t *testing.T) {
	root, dir := briefStore(t, []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"` + exChild + `"},{"conversationId":"` + exPricing + `"}]}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT"}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"file unavailable"}}`),
	}, "")
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), exportSession(exChild, "fixture", "child content", `,"parentConversationId":"`+shSample+`"`), 3)
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "children", out, "Subagent", exChild, exPricing, "missing", "unknown", "1 failure", "VIEW_FILE", "file unavailable")
	lacks(t, "children", out, "child content", "unresolved", "succeeded")
}

func TestBriefMasksBeforeShortening(t *testing.T) {
	secret := "ghp_" + strings.Repeat("Ab3dEf6h", 5)
	steps := []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"` + strings.Repeat("x ", 74) + secret + `"}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo ` + secret + `","exitCode":1}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"printenv","combinedOutput":{"full":"hidden-output"}},"status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"hidden-error"}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_"}},{"text":{"text":"` + secret[4:] + `"}}]}}]}}`),
	}
	root, dir := briefStore(t, steps, "")
	if err := os.Rename(filepath.Join(dir, shSample+".trajectory.json"), filepath.Join(dir, secret+".trajectory.json")); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		out, msg, err := brief("--root", root, "latest", "--format", format)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, format, out, "[REDACTED]")
		lacks(t, format, out+msg, secret[4:12], "hidden-output", "hidden-error")
	}
	_, msg, err := brief("--root", root, secret+"missing")
	if err == nil {
		t.Fatal("expected missing session error")
	}
	lacks(t, "error", msg+err.Error(), secret[4:12])
}

func TestBriefSourceAndEmpty(t *testing.T) {
	root, dir := briefStore(t, []json.RawMessage{}, "")
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "empty", out, "0 steps", "No check recorded")
	lacks(t, "empty", out, "was canceled", "0s", "Last reply", "exit 0")
	db := filepath.Join(dir, shSample+".db")
	saveAt(t, db, []byte("damaged"), 2)
	for _, format := range []string{"text", "json"} {
		out, msg, err := brief("latest", "--root", root, "--format", format)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, format, out, "older copy", "may miss the latest steps")
		contains(t, "warning", msg, "may miss the latest steps")
		lacks(t, format, out, "canceled", "ended early", "success", "unresolved")
	}
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), exportSession(exHealth, "demo", "Original message", ""), 2)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "demo", "Copy message", ""), 3)
	out, _, err = brief("--root", root, "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "original", out, "session file", "Original message")
	lacks(t, "original", out, "Copy message")
	before := testfixture.SnapshotTree(t, root)
	if _, _, err := brief("--root", root, exHealth, "--format=json"); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, testfixture.SnapshotTree(t, root)) {
		t.Error("offline read changed store")
	}
}

func TestBriefArgumentsAndUnreadable(t *testing.T) {
	root, dir := showStore(t)
	_, help, err := brief("--help")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "help", help, "agy-reader brief", "latest", "root", "format")
	saveAt(t, filepath.Join(dir, shSample+".trajectory.json"), []byte("{"), 1)
	for _, args := range [][]string{nil, {" "}, {"latest", "another"}, {"--format=yaml", "latest"}, {"latest"}, {shSample}, {"abcd"}} {
		out, _, err := brief(append(args, "--root", root)...)
		if err == nil || out != "" {
			t.Errorf("%v got %v\n%s", args, err, out)
		}
	}
	other, _ := briefStore(t, briefSample(t), "")
	out, _, err := brief("--root", root, "--root", other, shSample)
	if err == nil || out != "" || !strings.Contains(err.Error(), "2 saved conversations match") {
		t.Errorf("ambiguity: %v\n%s", err, out)
	}
}

func TestBriefLongSession(t *testing.T) {
	steps := briefSample(t)
	for i := range 100 {
		steps = append(steps, fmt.Appendf(nil, `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo %d","exitCode":0}}`, i))
	}
	root, _ := briefStore(t, steps, "")
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "short", out, "105 steps", "101 commands", "go test ./internal/health", "echo 99", "omitted")
	if len(out) > 4500 {
		t.Errorf("long report: %d bytes", len(out))
	}
}

func TestBriefEvidenceBoundaries(t *testing.T) {
	root, dir := briefStore(t, []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","metadata":{"createdAt":"2026-01-02T00:00:00Z"},"runCommand":{"commandLine":"go test ./... | tee log","exitCode":0}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_ERROR","codeAction":{"actionResult":{"edit":{}}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","runCommand":{"commandLine":"pytest","exitCode":0}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"go vet ./...","exitCode":null}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","metadata":{"createdAt":"2026-01-02T00:00:00.500Z"},"plannerResponse":{"response":"Tests passed."}}`),
	}, `,"executorMetadatas":[{"lastStepIdx":4,"terminationReason":"EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"}]`)
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte("bad"), 4)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	out, msg, err := brief("latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "unreadable", msg, "skipping", exChild)
	contains(t, "no evidence", out, "No check recorded", "500ms", "0 edits", "1 failure", "Last reply", "Tests passed.")
	lacks(t, "no evidence", out, "was canceled", "NO_TOOL_CALL")
	if strings.Count(out, "exit unknown") != 2 {
		t.Errorf("made up a check: %s", out)
	}
}

func TestBriefMissingChildResult(t *testing.T) {
	root, _ := briefStore(t, []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"subagents":[{},{}],"results":[{"conversationId":"` + exChild + `"}]}}`),
	}, "")
	out, _, err := brief("--root", root, shSample)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "partial results", out, exChild, "missing", "child session unknown")
}

func TestBriefQuotesStore(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store's $draft")
	testfixture.MarkCLIRoot(t, root)
	id := "test-session"
	saveAt(t, filepath.Join(root, "conversations", id+".trajectory.json"), exportSession(id, "demo", "One request", ""), 2)
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "quoted root", out, `--root '`+strings.ReplaceAll(root, "'", `'\''`)+`'`)
}

func TestBriefProposalsWithoutExecution(t *testing.T) {
	// Canceled permission prompts and hook denials also retain commandLine.
	root, _ := briefStore(t, []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","runCommand":{"commandLine":"make test","proposedCommandLine":"make test","combinedOutput":{}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"denied"},"runCommand":{"commandLine":"go test","proposedCommandLine":"go test","combinedOutput":{}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_INVALID","metadata":{"toolCall":{"name":"run_command","argumentsJson":"{\"CommandLine\":\"pytest\"}"}}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_WAITING","runCommand":{"commandLine":"go vet","exitCode":0}}`),
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","metadata":{"toolCall":{"name":"run_command","argumentsJson":"{\"CommandLine\":\"npm test\"}"}}}`),
		// A canceled command with actual output has evidence that it ran.
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","runCommand":{"commandLine":"make check","proposedCommandLine":"make check","combinedOutput":{"full":"started"}}}`),
	}, "")
	out, _, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "unrun", out, "1 command · 1 failure", "denied", "make check (exit unknown)", "No check recorded")
	if strings.Count(out, "Proposed command") != 5 || strings.Count(out, "outcome unknown") != 5 {
		t.Errorf("counted unexecuted commands: %s", out)
	}
}

func TestBriefOnlyChecksMoveTheBoundary(t *testing.T) {
	sample := briefSample(t)
	steps := []json.RawMessage{sample[3], sample[2]}
	for _, command := range []string{"pytest --version", "python -m pytest --help", "go test -c", "ruff format .", "make test --dry-run", "go test -list .", "TOOL=/bin/pytest echo example"} {
		steps = append(steps, fmt.Appendf(nil, `{"runCommand":{"commandLine":%q,"exitCode":0}}`, command))
	}
	root, _ := briefStore(t, steps, "")
	out, _, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "check boundary", out, "Last check with an exit: step 1", "1 edit since that check", "8 commands")
}

func TestBriefPendingCommand(t *testing.T) {
	root, _ := briefStore(t, []json.RawMessage{
		json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_PENDING","runCommand":{"commandLine":"go test ./...","proposedCommandLine":"go test ./..."}}`),
	}, "")
	out, _, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "pending command", out, "0 commands", "Proposed command", "outcome unknown")
}

func TestBriefMasksNormalizedTextBeforeCut(t *testing.T) {
	secret := "ghp_\u200b" + strings.Repeat("Ab3dEf6h", 5)
	root, dir := briefStore(t, []json.RawMessage{
		fmt.Appendf(nil, `{"userInput":{"userResponse":%q}}`, strings.Repeat("go ", 44)+secret),
		fmt.Appendf(nil, `{"plannerResponse":{"response":%q}}`, "再開 "+secret),
		fmt.Appendf(nil, `{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":%q}}`, secret),
	}, "")
	for _, format := range []string{"text", "json"} {
		out, msg, err := brief("--root", root, "latest", "--format", format)
		if err != nil {
			t.Fatal(err)
		}
		lacks(t, format, out+msg, "Ab3dEf6h")
		contains(t, format, out, "再開 [REDACTED]")
	}
	// The ambiguous-id table cuts its titles to 80 characters.
	for _, id := range []string{"similar-a", "similar-b"} {
		saveAt(t, filepath.Join(dir, id+".trajectory.json"), exportSession(id, "demo", strings.Repeat("go ", 18)+secret, ""), 1)
	}
	_, msg, err := brief("similar", "--root", root)
	if err == nil || strings.Contains(msg, "Ab3dEf6h") {
		t.Errorf("ambiguous titles: %v\n%s", err, msg)
	}
}

func TestBriefMaskedCallIDsStayDistinct(t *testing.T) {
	a, b := "ghp_"+strings.Repeat("Ab3dEf6h", 5), "ghp_"+strings.Repeat("Zy9rWu4d", 5)
	root, _ := briefStore(t, []json.RawMessage{
		fmt.Appendf(nil, `{"plannerResponse":{"toolCalls":[{"name":"run_command","id":%q,"argumentsJson":"{\"CommandLine\":\"make test\"}"},{"name":"run_command","id":%q,"argumentsJson":"{\"CommandLine\":\"make check\"}"}]}}`, a, b),
		fmt.Appendf(nil, `{"metadata":{"toolCall":{"id":%q,"name":"run_command"}},"runCommand":{"commandLine":"make test","exitCode":0}}`, a),
	}, "")
	out, _, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "matching", out, "make check (outcome unknown)", "make test (exit 0)")
	lacks(t, "matching", out, "make test (outcome unknown)", a, b)
}

func TestBriefChildPrompt(t *testing.T) {
	root, _ := briefStore(t, []json.RawMessage{}, `,"metadata":{"subagentSpec":{"initialPrompt":"Review the sample"}}`)
	out, _, err := brief("--root", root, shSample)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "child request", out, "Request: Review the sample")
	lacks(t, "child request", out, "show --around")
}

func TestBriefCanceledRead(t *testing.T) {
	root, _ := briefStore(t, briefSample(t), "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, id := range []string{shSample, "latest"} {
		var out, msg bytes.Buffer
		err := RunBrief(ctx, []string{"--root", root, id}, &out, &msg)
		if !errors.Is(err, context.Canceled) || out.Len() != 0 {
			t.Errorf("%s: %v\n%s", id, err, &out)
		}
	}
}

func TestBriefKeepsLatestUnnumberedCancellation(t *testing.T) {
	var records []string
	for i := range 5 {
		records = append(records, fmt.Sprintf(`{"lastStepIdx":%d,"terminationReason":"EXECUTOR_TERMINATION_REASON_ERROR"}`, i))
	}
	records = append(records, `{"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}`)
	root, _ := briefStore(t, briefSample(t), `,"executorMetadatas":[`+strings.Join(records, ",")+`]`)
	out, _, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest ending", out, "A turn was canceled", "1 earlier item")
	lacks(t, "oldest ending", out, "ending at step 1")
}

func TestBriefMaskedChildIsNotMissing(t *testing.T) {
	secret := "ghp_" + strings.Repeat("Ab3dEf6h", 5)
	root, dir := briefStore(t, []json.RawMessage{
		fmt.Appendf(nil, `{"invokeSubagent":{"conversationId":%q}}`, secret),
	}, "")
	saveAt(t, filepath.Join(dir, secret+".trajectory.json"), exportSession(secret, "demo", "Private child", ""), 1)
	out, msg, err := brief("--root", root, shSample)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "masked child", out, "Subagent", "unknown")
	lacks(t, "masked child", out+msg, "missing", "Private child", secret[4:12])
}

func TestBriefControlCharactersInNames(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store\n'資料")
	id := "sample\x1b[31m\nCheck"
	if runtime.GOOS == "windows" {
		// Win32 forbids these file names, so test the rendered text in memory.
		show := showStep(1, shellWord(root), id)
		out := briefText(mcp.Brief{SessionID: id, Events: []mcp.BriefEvent{{Step: 1, Kind: "request", Show: show}}})
		lacks(t, "terminal controls", out, "\x1b", "\nCheck", "store\n")
		contains(t, "open", out, show)
		checkShowArgs(t, show, root, id)
		return
	}
	testfixture.MarkCLIRoot(t, root)
	data, err := json.Marshal(map[string]any{"cascadeId": id, "steps": briefSample(t)[:1]})
	if err != nil {
		t.Fatal(err)
	}
	saveAt(t, filepath.Join(root, "conversations", id+".trajectory.json"), data, 1)
	out, msg, err := brief("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, "terminal controls", out+msg, "\x1b", "\nCheck", "store\n")
	contains(t, "escaped link", out, `\0033[31m\0012Check`, `store\0012'\''資料`)
}

func TestBriefTwoSavedCopies(t *testing.T) {
	root, dir := briefStore(t, briefSample(t)[:3], "")
	newer := filepath.Join(dir, shSample+".trajectory.unverified.json")
	data, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	saveAt(t, newer, data, 2)
	out, _, err := brief("--root", root, "latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "newer copy", out, "5 steps", "1 edit · 1 command", "Last check with an exit: step 4")
	saveAt(t, newer, []byte(`{"steps":{}`), 3)
	out, msg, err := brief("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "older copy", out, "3 steps", "older copy", "No check recorded")
	contains(t, "fallback", msg, "newest saved copy could not be read")
}
