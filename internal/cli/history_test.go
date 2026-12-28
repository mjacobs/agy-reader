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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func history(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"history"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

func historySession(id, workspace string, steps ...string) []byte {
	return fmt.Appendf(nil, `{"trajectoryId":%q,"cascadeId":%q,"metadata":{"workspaceUris":[%q]},"steps":[%s]}`,
		id, id, "file://"+workspace, strings.Join(steps, ","))
}

func historyEdit(path string) string {
	return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE",
		"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":%q},"isEdit":true}},
		"actionResult":{"edit":{"absoluteUri":%q}}}}`, "file://"+path, "file://"+path)
}

func TestHistorySample(t *testing.T) {
	root, dir := showStore(t)
	sample, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(dir, shSample+".trajectory.json"), sample)
	const file = "internal/health/handler.go"
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	out, msg, err := history(file)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "trace", out, "/workspace/"+file, "saved copy, not verified",
		"Request (step 1)", "The health check returns 200 even when the database is down. Fix it.",
		"Edit (step 3)", "Report the database state", "Ping the database and return 503",
		"+\tif err := h.db.PingContext", "Command (step 4, exit 0)", "go test ./internal/health",
		"Agent claim (step 5)", "the package tests pass.", "coverage", "commit", "on disk")
	contains(t, "warning", msg, "session file is gone")
	if strings.Count(out, "go test ./internal/health") != 1 {
		t.Errorf("command repeated or missing:\n%s", out)
	}
	out, _, err = history("--root", root, "./"+file, "--format=json")
	var report struct {
		Changes []struct {
			SessionID, Root, Path, Kind, Diff, Open string
			Step                                    int
			Request                                 struct {
				Step int
				Text string
			}
			After []struct {
				Step       int
				Kind, Text string
				ExitCode   *int
			}
		}
		Warnings []string
	}
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Changes) != 1 || len(report.Warnings) == 0 {
		t.Fatalf("JSON: %v\n%s", err, out)
	}
	c := report.Changes[0]
	if c.Path != "/workspace/"+file || c.Kind != "edit" || c.Step != 3 || c.SessionID != shSample || c.Root != root ||
		c.Request.Step != 1 || !strings.Contains(c.Request.Text, "Fix it.") || !strings.Contains(c.Diff, "PingContext") ||
		len(c.After) != 2 || c.After[0].Step != 4 || c.After[0].Kind != "command" || c.After[0].Text != "go test ./internal/health" ||
		c.After[0].ExitCode == nil || *c.After[0].ExitCode != 0 || c.After[1].Kind != "claim" || c.After[1].Step != 5 {
		t.Errorf("unexpected trace:\n%s", out)
	}
	contains(t, "open", c.Open, "agy-reader show --around 3", "--root", root, shSample)
	opened := openShowCommand(t, c.Open)
	contains(t, "opened", opened, "## Step 3: CODE_ACTION", "PingContext")
}

func TestHistoryCountsOnlyRecordedChanges(t *testing.T) {
	root, dir := showStore(t)
	const create = `{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE",
		"codeAction":{"actionSpec":{"createFile":{"path":{"absoluteUri":"file:///project/a.go"}}},
		"actionResult":{"edit":{"absoluteUri":"file:///project/a.go","createFile":true}}}}`
	const read = `{"type":"CORTEX_STEP_TYPE_VIEW_FILE","viewFile":{"absolutePathUri":"file:///project/a.go","content":"read only"}}`
	const rejected = `{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"denied"},
		"codeAction":{"actionSpec":{"createFile":{"path":{"absoluteUri":"file:///project/a.go"},"overwrite":true}}}}`
	edit := historyEdit("/project/a.go")
	overwrite := strings.Replace(create, `"path":`, `"overwrite":true,"path":`, 1)
	overwrite = strings.Replace(overwrite, `,"createFile":true`, "", 1)
	inherited := `{"metadata":{"sourceTrajectoryStepInfo":{"cascadeId":"` + strings.ToUpper(exHealth) + `"}},` + edit[1:]
	parent := historySession(exHealth, "/project", create, read, edit, rejected,
		strings.Replace(edit, "STATUS_DONE", "STATUS_CANCELED", 1),
		strings.Replace(edit, `"actionResult"`, `"request"`, 1),
		strings.Replace(edit, `"codeAction"`, `"error":{},"codeAction"`, 1),
		historyEdit("/project/sub/a.go"), historyEdit("/project/a.go.bak"))
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), parent)
	writeFileT(t, filepath.Join(dir, exChild+".trajectory.json"), historySession(exChild, "/project", inherited, overwrite))
	other, copies := showStore(t)
	writeFileT(t, filepath.Join(copies, exHealth+".trajectory.json"), parent)
	out, _, err := history("--root", root, "a.go", "--root", other, "--format=json")
	var report struct {
		Changes []struct {
			SessionID, Kind string
			Step            int
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Changes) != 3 {
		t.Fatalf("expected exactly three changes: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, c := range report.Changes {
		got[fmt.Sprintf("%s/%d", c.SessionID, c.Step)] = c.Kind
	}
	want := map[string]string{exHealth + "/1": "create", exHealth + "/3": "edit", exChild + "/2": "overwrite"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// agy 1.5.7 records an append as a createFile with overwrite set. Only the tool
// call says it was an append; other releases set append on the createFile.
func TestHistoryTellsAppendsFromOverwrites(t *testing.T) {
	for name, tt := range map[string]struct{ call, spec, want string }{
		"append in the tool call":   {`{\"Append\":true}`, `"overwrite":true,`, "append"},
		"append in the file action": {`{}`, `"append":true,`, "append"},
		"append recorded twice":     {`{\"Append\":true}`, `"append":true,`, "append"},
		"no append":                 {`{\"Append\":false,\"Overwrite\":true}`, `"overwrite":true,`, "overwrite"},
		"unreadable arguments":      {`[`, `"overwrite":true,`, "overwrite"},
		"new file":                  {`{}`, ``, "create"},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			step := `{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE",
				"metadata":{"toolCall":{"name":"write_file","argumentsJson":"` + tt.call + `"}},
				"codeAction":{"actionSpec":{"createFile":{` + tt.spec + `"path":{"absoluteUri":"file:///project/a.go"}}},
				"actionResult":{"edit":{"absoluteUri":"file:///project/a.go"}}}}`
			writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", step))
			out, _, err := history("--root", root, "a.go", "--format=json")
			var report struct{ Changes []struct{ Kind string } }
			if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Changes) != 1 {
				t.Fatalf("expected one change: %v\n%s", err, out)
			}
			if got := report.Changes[0].Kind; got != tt.want {
				t.Errorf("kind %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHistoryScopesThePath(t *testing.T) {
	root, dir := showStore(t)
	const file = "lib/a #1%20.go"
	project := t.TempDir()
	for id, ws := range map[string]string{exHealth: project, exPricing: "/another"} {
		writeFileT(t, filepath.Join(dir, id+".trajectory.json"), historySession(id, ws, historyEdit(ws+"/"+file)))
	}
	out, msg, err := history(file, "--root", root)
	if err == nil || out != "" {
		t.Fatalf("ambiguous path: %v\n%s", err, out)
	}
	contains(t, "choices", msg+err.Error(), "--workspace", project, "/another")
	t.Chdir(project)
	for _, args := range [][]string{{file}, {"--workspace", project, file}, {project + "/" + file}, {"file://" + project + "/" + file}} {
		out, _, err := history(append(args, "--root", root)...)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, "project", out, exHealth, filepath.Join(project, file))
		lacks(t, "project", out, exPricing)
	}
	out, _, err = history(file, "--root", root, "--workspace=/another")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "another", out, exPricing)
	lacks(t, "another", out, exHealth)
}

func TestHistorySeparatesCommandsAndClaimsByRequest(t *testing.T) {
	root, dir := showStore(t)
	request := func(text string) string {
		return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":%q}}`, text)
	}
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		request("Earlier work"), request("This request"),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"before","exitCode":0}}`,
		historyEdit("/project/a.go"),
		`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"toolCalls":[{"name":"run_command","argumentsJson":"{\"CommandLine\":\"check planned\"}"}]}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"proposedCommandLine":"check proposed","exitCode":0}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"denied"},"runCommand":{"commandLine":"check denied","combinedOutput":{}}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"check unknown"}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"check failed","exitCode":2}}`,
		`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"steps":[{"text":{"text":"All passed"}}]}}`,
		request("New request"), `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo later","exitCode":0}}`))
	out, _, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "trace", out, "Request (step 2)", "This request", "Diff unavailable",
		"Proposed (step 5)", "check planned", "Proposed (step 6)", "check proposed",
		"execution unconfirmed", "check denied", "Command (step 8, exit unknown)", "check unknown",
		"Command (step 9, exit 2)", "check failed", "Agent claim (step 10)", "All passed")
	lacks(t, "trace", out, "Earlier work", "before", "New request", "echo later", "exit 0")
}

func TestHistoryEvidenceGaps(t *testing.T) {
	root, dir := showStore(t)
	out, _, err := history("--root", root, "a.go", "--format=json")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "empty", out, `"changes": []`)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), []byte("{"), 1)
	out, msg, err := history("--root", root, "a.go")
	if err == nil || out != "" {
		t.Fatalf("unreadable store: %v\n%s", err, out)
	}
	contains(t, "failure", msg+err.Error(), exHealth, "unreadable")
	saveAt(t, filepath.Join(dir, exPricing+".trajectory.json"), historySession(exPricing, "/project", `{"type":7}`, historyEdit("/project/a.go")), 1)
	saveAt(t, filepath.Join(dir, exPricing+".db"), []byte("broken database"), 2)
	out, msg, err = history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "warnings", msg, exHealth, "unreadable", "could not be decoded", "older", "may miss")
	contains(t, "partial trace", out, exPricing, "saved copy", "Request unavailable", "Diff unavailable", "No commands", "No agent claim")
	out, _, err = history("--root", root, "a.go", "--format=json")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "JSON", out, "older", "unreadable", "could not be decoded")
}

func TestHistoryIsReadOnlyOfflineAndMasked(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	t.Setenv("TMPDIR", t.TempDir())
	root, dir := showStore(t)
	advertiseCLIDaemon(t, root, server.URL)
	secret := "ghp_" + strings.Repeat("aB3d", 9)
	raw := historySession(exHealth, "/project",
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","userInput":{"userResponse":"Use `+secret+`"}}`,
		historyEdit("/project/a.go"))
	db := testfixture.Source(t, filepath.Join(dir, exHealth+".db"), raw)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", historyEdit("/project/stale.go")), 1)
	withDiff := func(path, text string) string {
		return strings.Replace(historyEdit(path), `"edit":{`, `"edit":{"diff":{"unifiedDiff":{"lines":[{"text":"`+text+`","type":"UNIFIED_DIFF_LINE_TYPE_INSERT"}]}},`, 1)
	}
	writeFileT(t, filepath.Join(dir, exChild+".trajectory.json"), historySession(exChild, "/project",
		withDiff("/project/a.go", "password: madeup-value"),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo `+secret+`","exitCode":0}}`,
		`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"response":"used `+secret+`"}}`,
		withDiff("/project/.env", "unmarked-private-value"), historyEdit("/project/"+secret)))
	writeFileT(t, filepath.Join(dir, secret+".trajectory.json"), []byte("{"))
	if err := os.Chtimes(dir, time.Unix(1234, 0), time.Unix(1234, 0)); err != nil {
		t.Fatal(err)
	}
	before := testfixture.SnapshotTree(t, root)
	for _, format := range []string{"text", "json"} {
		for _, path := range []string{"a.go", ".env", "stale.go", secret} {
			out, msg, err := history("--format="+format, "--root", root, path)
			if err != nil {
				t.Fatalf("%v: %s", err, msg)
			}
			lacks(t, path, out+msg, secret[4:16], "madeup-value", "unmarked-private-value")
			contains(t, "masked warning", msg, "[REDACTED]")
			switch path {
			case "a.go":
				contains(t, path, out, "session file", exHealth, exChild, "Use [REDACTED]", "echo [REDACTED]", "used [REDACTED]")
			case ".env":
				contains(t, path, out, exChild)
			default:
				lacks(t, path, out, "agy-reader show --around")
			}
		}
	}
	if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
		t.Errorf("store changed: %v -> %v", before, after)
	}
	if calls.Load() != 0 {
		t.Errorf("%d daemon calls", calls.Load())
	}
	if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) > 0 {
		t.Errorf("private copies left behind: %v, %v", left, err)
	}
}

func TestHistoryArguments(t *testing.T) {
	root, _ := showStore(t)
	for _, args := range [][]string{nil, {" "}, {"a", "b"}, {"a", "--format=xml"}, {"../a", "--workspace=/project"}, {"--workspace=/project", "/other/a"}} {
		if out, _, err := history(append(args, "--root", root)...); err == nil || out != "" {
			t.Errorf("%v: %v, %q", args, err, out)
		}
	}
	if out, msg, err := history("--help"); err != nil || out != "" || !strings.Contains(msg, "agy-reader history") {
		t.Errorf("help: %v, %s%s", err, out, msg)
	}
}

func TestHistoryRequiresConsistentTargets(t *testing.T) {
	root, dir := showStore(t)
	const mapped = `{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE",
		"codeAction":{"actionSpec":{"command":{"isEdit":true,"file":{"workspaceUrisToRelativePaths":{"file:///project":"a.go"}}}},
		"actionResult":{"edit":{}}}}`
	conflict := strings.Replace(historyEdit("/project/a.go"), `"edit":{"absoluteUri":"file:///project/a.go"`, `"edit":{"absoluteUri":"file:///elsewhere/a.go"`, 1)
	bad := strings.Replace(mapped, `"edit":{}`, `"edit":null`, 1)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", mapped, conflict, bad))
	out, msg, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "trace", out, "Edit (step 1)", "/project/a.go")
	lacks(t, "trace", out, "Edit (step 2)", "Edit (step 3)")
	contains(t, "diagnostic", msg, "step 2", "disagree", "step 3", "no recorded edit result")
}

func TestHistoryLostRequestBreaksTheTurn(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"First task"}}`, historyEdit("/project/a.go"),
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":7}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"another task","exitCode":0}}`,
		historyEdit("/project/b.go")))
	for _, file := range []string{"a.go", "b.go"} {
		out, msg, err := history("--root", root, file)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, "warning", msg, "step 3 could not be decoded")
		lacks(t, "trace", out, "another task")
		if file == "b.go" {
			contains(t, "trace", out, "Request unavailable")
			lacks(t, "trace", out, "First task")
		}
	}
}

func TestHistoryUnknownExitsInJSON(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		historyEdit("/project/a.go"),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"proposedCommandLine":"proposed","exitCode":0}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"denied"},"runCommand":{"commandLine":"denied"}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"unknown"}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"failed","exitCode":3}}`))
	out, _, err := history("--root", root, "a.go", "--format=json")
	var report historyReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Changes) != 1 {
		t.Fatalf("JSON: %v\n%s", err, out)
	}
	events := report.Changes[0].After
	if len(events) != 4 || events[0].Kind != "proposal" || events[0].ExitCode != nil ||
		events[1].Kind != "unconfirmed" || events[1].Status != "ERROR" || events[1].ExitCode != nil ||
		events[2].Kind != "command" || events[2].ExitCode != nil ||
		events[3].Kind != "command" || events[3].ExitCode == nil || *events[3].ExitCode != 3 {
		t.Errorf("wrong command evidence: %s", out)
	}
}

func TestHistoryLiteralWorkspace(t *testing.T) {
	for _, ws := range []string{"/project#1", "/project?2", "/project%20three"} {
		t.Run(ws, func(t *testing.T) {
			root, dir := showStore(t)
			const file = "-café #1%.go"
			writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, ws,
				historyEdit(ws+"/"+file), historyEdit("/project/"+file)))
			out, _, err := history("--root", root, "--", file)
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "literal workspace", out, ws+"/"+file, "Edit (step 1)")
			lacks(t, "other project", out, "Edit (step 2)")
		})
	}
}

// A folder can be named like a setting that holds a secret.
func TestHistoryFolderNamedLikeASecret(t *testing.T) {
	for _, ws := range []string{"/home/me/design-token", "/home/me/secret", "/home/me/api-key", "/home/me/cookie"} {
		t.Run(ws, func(t *testing.T) {
			root, dir := showStore(t)
			edit := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE",
				"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":%q,"workspaceUrisToRelativePaths":{%q:"src/a.go"}},"isEdit":true}},
				"actionResult":{"edit":{"absoluteUri":%q}}}}`, "file://"+ws+"/src/a.go", "file://"+ws, "file://"+ws+"/src/a.go")
			writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, ws, edit))
			for _, args := range [][]string{{ws + "/src/a.go"}, {"src/a.go"}, {"--workspace", ws, "src/a.go"}} {
				out, msg, err := history(append([]string{"--root", root}, args...)...)
				if err != nil {
					t.Fatal(err)
				}
				contains(t, "folder", out, ws+"/src/a.go", "Edit (step 1)")
				lacks(t, "warnings", msg, "disagree")
			}
		})
	}
}

func TestHistoryConflictingMappings(t *testing.T) {
	root, dir := showStore(t)
	// A result alone must not override the only target named in the request.
	edit := historyEdit("/project/a.go")
	wrong := strings.Replace(edit, `"absoluteUri":"file:///project/a.go"`, `"workspaceUrisToRelativePaths":{"file:///other":"b.go"}`, 1)
	invalid := strings.Replace(edit, `"edit":{"absoluteUri":"file:///project/a.go"`, `"edit":{"absoluteUri":"b.go"`, 1)
	escape := strings.Replace(wrong, `"b.go"`, `"../a.go"`, 1)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", wrong, invalid, escape))
	out, msg, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "conflicts", msg, "step 1", "step 2", "step 3")
	contains(t, "conflicts", out, "No recorded changes")
}

func TestHistoryMappedSecretsFile(t *testing.T) {
	for _, tc := range []struct{ workspace, file string }{
		{"file:///project", ".env"}, {"/project", ".env"},
		{"file:///project", ".docker/config.json"}, {"file:///project/.kube", "config"},
	} {
		t.Run(tc.workspace+"/"+tc.file, func(t *testing.T) {
			root, dir := showStore(t)
			edit := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE","codeAction":{
				"actionSpec":{"command":{"file":{"workspaceUrisToRelativePaths":{%q:%q}}}},
				"actionResult":{"edit":{"diff":{"unifiedDiff":{"lines":[{"text":"private-fixture"}]}}}}}}`, tc.workspace, tc.file)
			writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", edit))
			out, msg, err := history("--root", root, tc.file)
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "mapped path", out, strings.TrimPrefix(tc.workspace, "file://")+"/"+tc.file, "Diff unavailable")
			opened, warnings, err := show("--root", root, "--around=1", exHealth)
			if err != nil {
				t.Fatal(err)
			}
			lacks(t, "hidden diff", out+msg+opened+warnings, "private-fixture")
		})
	}
}

func TestHistoryMasksStatusAndKeepsDistinctSessions(t *testing.T) {
	root, dir := showStore(t)
	other, copies := showStore(t)
	for i, name := range []string{dir, copies} {
		secret := "ghp_" + strings.Repeat([]string{"aB3d", "eF7h"}[i], 9)
		writeFileT(t, filepath.Join(name, secret+".trajectory.json"), historySession(secret, "/project",
			historyEdit("/project/a.go"), `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_`+secret+`","runCommand":{"commandLine":"check"}}`))
	}
	for _, format := range []string{"text", "json"} {
		out, msg, err := history("--root", root, "--root", other, "a.go", "--format="+format)
		if err != nil {
			t.Fatal(err)
		}
		lacks(t, format, out+msg, "aB3daB3d", "eF7heF7h")
		if strings.Count(out, "agy-reader show --around") != 2 {
			t.Errorf("%s merged distinct sessions with masked ids", format)
		}
	}
}

func TestHistoryUnidentifiedStepBreaksTurn(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"Original request"}}`,
		historyEdit("/project/a.go"), `{"userInput":{"userResponse":"Lost type"}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"another task","exitCode":0}}`,
		historyEdit("/project/a.go")))
	out, msg, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "boundary", msg, "step 3 could not be decoded")
	contains(t, "boundary", out, "Original request", "Request unavailable", "Edit (step 5)")
	lacks(t, "boundary", out, "another task")
}

func TestHistoryConflictingCommandEvidence(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		historyEdit("/project/a.go"),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","error":{"shortError":"denied"},
		 "runCommand":{"commandLine":"blocked","proposedCommandLine":"blocked","exitCode":0}}`,
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","runCommand":{"commandLine":"interrupted","exitCode":-1}}`))
	out, _, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "command status", out, "execution unconfirmed", "ERROR", "blocked", "exit -1", "CANCELED")
	lacks(t, "command status", out, "exit 0)")
}

func TestHistoryCancelledScan(t *testing.T) {
	root, _ := showStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	err := RunHistory(ctx, []string{"--root", root, "a.go"}, &out, io.Discard)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("canceled scan returned %v, %q", err, &out)
	}
}

func TestHistoryMasksNamesBeforeFormatting(t *testing.T) {
	root, dir := showStore(t)
	other, broken := showStore(t)
	name, maskedName := "password: sample-one sample-two", "password: [REDACTED]"
	if filepath.Separator != '/' { // A colon denotes an NTFS alternate data stream.
		name, maskedName = "password=sample-one sample-two", "password=[REDACTED]"
	}
	writeFileT(t, filepath.Join(dir, name+".trajectory.json"), historySession(exHealth, "/project", historyEdit("/project/a.go")))
	writeFileT(t, filepath.Join(broken, name+".trajectory.json"), []byte("{"))
	out, msg, err := history("--root", root, "--root", other, "a.go", "--format=json")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, "diagnostics", out+msg, "sample-one", "sample-two")
	contains(t, "diagnostics", out, "unreadable", "named for conversation", "[REDACTED]")
	opened, warnings, err := show("--root", root, "--around=1", maskedName)
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, "reopened", opened+warnings, "sample-one", "sample-two")
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"--root", name}, {"--root", root, "--format", name}} {
		out, msg, err := history(append(args, "a.go")...)
		if err == nil {
			t.Fatal("expected an argument error")
		}
		lacks(t, "error", out+msg+err.Error(), "sample-one", "sample-two")
	}
}

func TestHistoryMissingActionAndCommandEvidence(t *testing.T) {
	root, dir := showStore(t)
	noStatus := strings.Replace(historyEdit("/project/a.go"), `"status":"CORTEX_STEP_STATUS_DONE",`, "", 1)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		noStatus, historyEdit("/project/a.go"),
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"exitCode":0}}`))
	out, msg, err := history("--root", root, "a.go", "--format=json")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{out, msg} {
		contains(t, "missing evidence", text, "step 1", "status", "step 3", "command line")
	}
	lacks(t, "missing evidence", out, `"step": 1`, "exitCode")
}

func TestHistoryLaterEventsForRepeatedEdits(t *testing.T) {
	root, dir := showStore(t)
	edit := historyEdit("/project/a.go")
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project",
		edit, `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"first","exitCode":1}}`,
		edit, `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"both","exitCode":0}}`,
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"Next turn"}}`, edit))
	out, _, err := history("--root", root, "a.go", "--format=json")
	var report historyReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Changes) != 3 {
		t.Fatalf("JSON: %v\n%s", err, out)
	}
	a, b, c := report.Changes[0].After, report.Changes[1].After, report.Changes[2].After
	if len(a) != 2 || a[0].Step != 2 || a[1].Step != 4 || len(b) != 1 || b[0].Step != 4 || c == nil || len(c) != 0 {
		t.Errorf("wrong events after repeated edits: %s", out)
	}
}

func TestHistoryUnnamedCopyDoesNotHideSessions(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, ".trajectory.json"), historySession(exChild, "/project", historyEdit("/project/a.go")))
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), historySession(exHealth, "/project", historyEdit("/project/a.go")))
	out, msg, err := history("--root", root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "readable change", out, exHealth, "Edit (step 1)")
	lacks(t, "unnamed copy", out, exChild, "-- ''")
	contains(t, "warning", msg, "no conversation id")
}

func TestHistorySubagentPrompt(t *testing.T) {
	const child, parent = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	prompt := "Fix the handler " + strings.Repeat("a", 200) + "\nOnly change the timeout"
	edit := historyEdit("/project/a.go")
	message := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"Now the tests"}}`
	inherited := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","metadata":{"sourceTrajectoryStepInfo":{"cascadeId":%q}},"userInput":{"userResponse":"Plan the release"}}`, parent)
	damaged := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":7,"userInput":{"userResponse":"Now the tests"}}`
	for name, c := range map[string]struct {
		prompt string
		steps  []string
		want   string
	}{
		"prompt only":       {prompt, []string{edit}, "Request (starting prompt)  " + prompt},
		"inherited message": {prompt, []string{inherited, edit}, "Request (starting prompt)  " + prompt},
		"before a message":  {prompt, []string{edit, message}, "Request (starting prompt)  " + prompt},
		"after a message":   {prompt, []string{message, edit}, "Request (step 1)  Now the tests"},
		"no prompt":         {"", []string{edit, message}, "Request unavailable"},
		"damaged message":   {"", []string{edit, damaged}, "Request unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			writeFileT(t, filepath.Join(dir, child+".trajectory.json"), fmt.Appendf(nil,
				`{"cascadeId":%q,"metadata":{"workspaceUris":["file:///project"],"parentConversationId":%q,"subagentSpec":{"initialPrompt":%q}},"steps":[%s]}`,
				child, parent, c.prompt, strings.Join(c.steps, ",")))
			out, _, err := history("--root", root, "/project/a.go")
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "request", out, c.want)
		})
	}
}

// A copy that cannot be opened does not hide the one in another store.
func TestHistoryWarnsOfACopyItCannotOpen(t *testing.T) {
	first, firstDir := showStore(t)
	second, secondDir := showStore(t)
	writeFileT(t, filepath.Join(firstDir, exHealth+".trajectory.json"), historySession(exHealth, "/project", historyEdit("/project/a.go")))
	closedLink(t, secondDir, exHealth, ".db", "Second store", true)
	out, msg, err := history("--root", first, "--root", second, "/project/a.go")
	if err == nil || !strings.Contains(err.Error(), "some conversations could not be listed") {
		t.Errorf("error = %v", err)
	}
	contains(t, "trace", out, "/project/a.go", first)
	contains(t, "warning", msg, "some conversations could not be listed", exHealth+".db")
}
