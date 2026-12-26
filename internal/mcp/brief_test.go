package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

func TestGetSessionEarlyEndingOnFinalPage(t *testing.T) {
	root := fixtureRoot(t)
	sample, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ID        string            `json:"cascadeId"`
		Steps     []json.RawMessage `json:"steps"`
		Executors json.RawMessage   `json:"executorMetadatas"`
	}
	if err := json.Unmarshal(sample, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Steps = doc.Steps[:3]
	doc.Executors = json.RawMessage(`[{"lastStepIdx":2,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "conversations"), doc.ID+sidecarSuffix, string(raw), day(4))
	c := connect(t, root)
	for _, tc := range []struct {
		first, limit int
		last         bool
	}{{1, 2, false}, {3, 2, true}, {1, 5, true}} {
		text, failed := c.call("get_session", map[string]any{"session_id": doc.ID, "start_step": tc.first, "max_steps": tc.limit})
		if failed || strings.Contains(text, "step 3 was canceled") != tc.last || strings.Contains(text, "Next page: start_step=3") == tc.last {
			t.Errorf("page starting at %d: %s", tc.first, text)
		}
		for _, guess := range []string{"Ctrl+C", "timeout", "user canceled", "go test"} {
			if strings.Contains(text, guess) {
				t.Errorf("unexpected %q: %s", guess, text)
			}
		}
	}
}

func TestGetSessionEarlyEndingWithoutSteps(t *testing.T) {
	root := fixtureRoot(t)
	dir := filepath.Join(root, "conversations")
	write(t, dir, idOld+sidecarSuffix, `{"steps":[],"executorMetadatas":[{"terminationReason":"EXECUTOR_TERMINATION_REASON_ERROR"},{"terminationReason":"EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"},{"terminationReason":"EXECUTOR_TERMINATION_REASON_FUTURE"}]}`, day(1))
	write(t, dir, idOld+".db", "damaged", day(3))
	text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idOld})
	if failed || !strings.Contains(text, "may miss") || !strings.Contains(text, "A turn ended with an error") || strings.Contains(text, "NO_TOOL_CALL") || strings.Contains(text, "FUTURE") {
		t.Errorf("missing or invented ending: %s", text)
	}
}

func TestGetSessionStaleIsNotAnInterruption(t *testing.T) {
	root := fixtureRoot(t)
	write(t, filepath.Join(root, "conversations"), idOld+".db", "damaged", day(3))
	text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idOld})
	if failed || !strings.Contains(text, "may miss") || !strings.Contains(text, "End of recorded steps.") || strings.Contains(text, "was canceled") {
		t.Errorf("stale recording: %s", text)
	}
}

func TestGetSessionIncompleteTurnMetadata(t *testing.T) {
	for _, tc := range []struct {
		data     string
		canceled bool
	}{
		{`"executorMetadatas":[{"terminationReason":123},{"lastStepIdx":0,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`, true},
		{`"agyReader":{"offline":{"omittedExecutorRecords":2}}`, false},
		{`"agyReader":{"completeness":{"omittedExecutorMetadata":1}}`, false},
	} {
		root, dir := emptyRoot(t)
		write(t, dir, idOld+sidecarSuffix, `{"cascadeId":"`+idOld+`","steps":[`+message(1, "Sample")+`],`+tc.data+`}`, day(1))
		text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idOld})
		if failed || strings.Contains(text, "step 1 was canceled") != tc.canceled || !strings.Contains(text, "executor metadata") || !strings.HasSuffix(text, "End of recorded steps.\n") {
			t.Errorf("incomplete metadata %s: %s", tc.data, text)
		}
	}
}

func TestGetSessionCanceledRead(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idOld+sidecarSuffix, session(idOld, "/w", "m", stamp(1), "", message(1, "Sample")), day(1))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	text, err := NewStore([]string{root}).GetSession(ctx, sessionInput{SessionID: idOld})
	if !errors.Is(err, context.Canceled) || text != "" {
		t.Errorf("canceled read returned %v, %s", err, text)
	}
}

func TestGetSessionOlderCopyWithoutOriginal(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idOld+sidecarSuffix, session(idOld, "/w", "m", stamp(1), "", message(1, "Sample")), day(1))
	write(t, dir, idOld+".trajectory.unverified.json", `{"steps":null}`, day(2))
	text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idOld})
	if failed || !strings.Contains(text, "newest saved copy") || strings.Contains(text, "older than the session file") || !strings.Contains(text, "End of recorded steps.") {
		t.Errorf("wrong reason for incomplete transcript: %s", text)
	}
}

func TestGetSessionBlockedOriginal(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idOld+sidecarSuffix, session(idOld, "/w", "m", stamp(1), "", message(1, "Sample")), day(1))
	if err := os.Symlink(idOld+".db", filepath.Join(dir, idOld+".db")); err != nil {
		t.Fatal(err)
	}
	text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idOld})
	if failed || !strings.Contains(text, "may miss") || !strings.Contains(text, "End of recorded steps.") {
		t.Errorf("blocked session file: %s", text)
	}
}

func TestBriefRecognizesDirectChecks(t *testing.T) {
	for command, want := range map[string]bool{
		"go test ./...":                            true,
		"go test ./... 2>&1":                       true,
		"go test ./... >out.txt 2>&1":              true,
		"go test ./... &> out.txt":                 true,
		"go test ./... 2> /dev/null":               true,
		"go test -run 'TestA|TestB' ./...":         true,
		"go test -run 'TestA$' ./...":              true,
		`go test -run "TestA$" ./...`:              true,
		`pytest -k "a or (b and c)"`:               true,
		"go test ./internal/health \\\n  -count=1": true,
		`"go" test ./...`:                          true,

		"go test ./... | tee out.txt":      false,
		"go test ./... 2>&1 | tail -5":     false,
		"go test ./...; echo done":         false,
		"go test ./... && git status":      false,
		"go test ./... || true":            false,
		"go test ./... &":                  false,
		"go test $(go list ./...)":         false,
		`go test -run "$(cat name)" ./...`: false,
		"go test `go list ./...`":          false,
		"(go test ./...)":                  false,
		"go test ./...\ntrue":              false,
		"go test <<EOF":                    false,
		"go test -run 'TestA ./...":        false,
		"go test ./... >":                  false,
		"echo 'go test' ./...":             false,
		"echo >go test ./...":              false,
		"go test --help 2>&1":              false,
		"pytest -V":                        false,
		"eslint -v":                        false,
		"jest -v":                          false,
		"pytest -v":                        true,
		"go test -v ./...":                 true,
		"pytest --co -q":                   false,
		"pytest --collect-only":            false,
		"go test --list . ./...":           false,
		"go test -list=. ./...":            false,
		"go test --c ./internal/mcp":       false,
		"cargo test -- --list":             false,
		"npx jest":                         false,
		"jest --listTests":                 false,
		"vitest list":                      false,
		"vitest run":                       true,
		"pytest -k list":                   true,
		"go test -run TestList ./...":      true,
		"":                                 false,
	} {
		if got := isCheck(command); got != want {
			t.Errorf("isCheck(%q) = %v, want %v", command, got, want)
		}
	}
}

// The fixtures are scrubbed recordings of commands that were stopped or refused.
func TestBriefStoppedAndRefusedCommands(t *testing.T) {
	for file, want := range map[string]string{
		"../completeness/testdata/bgcancel150/background/default.json":    "command",
		"../completeness/testdata/bgcancel150/blocking/default.json":      "command",
		"../completeness/testdata/acp1516/canceled-command.default.json":  "command",
		"../completeness/testdata/canceledretry1412/default.json":         "proposal",
		"../../testdata/validation/cases/cli-cmd-rejected/default.json":   "proposal",
		"../../testdata/validation/cases/cli-hookdenied-cmd/default.json": "proposal",
	} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Steps      []daemon.Step `json:"steps"`
			Trajectory struct {
				Steps []daemon.Step `json:"steps"`
			} `json:"trajectory"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		found := 0
		for i, step := range append(doc.Steps, doc.Trajectory.Steps...) {
			status := strings.TrimPrefix(step.Status, "CORTEX_STEP_STATUS_")
			if step.RunCommand == nil || step.RunCommand.ExitCode != nil || status != "CANCELED" && status != "ERROR" {
				continue
			}
			found++
			if e := briefCommand(i+1, step, status); e.Kind != want || e.Outcome != "unknown" {
				t.Errorf("%s step %d: got %s (%s), want %s", file, i+1, e.Kind, e.Outcome, want)
			}
		}
		if found == 0 {
			t.Errorf("%s: no stopped command", file)
		}
	}
}

func TestBriefStoppedCommandWithSecretsFile(t *testing.T) {
	root := fixtureRoot(t)
	const id = "77777777-7777-4777-8777-777777777777"
	write(t, filepath.Join(root, "conversations"), id+sidecarSuffix, `{"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED",
		"metadata":{"internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_CANCELED"}]}},
		"runCommand":{"commandLine":"source .env && ./migrate.sh","proposedCommandLine":"source .env && ./migrate.sh","combinedOutput":{}}}]}`, time.Now())
	s := NewStore([]string{root})
	found, _ := s.Find(id)
	if len(found) != 1 {
		t.Fatalf("found %d", len(found))
	}
	b, err := s.Brief(context.Background(), found[0])
	if err != nil || b.Commands != 1 || len(b.Events) != 1 || b.Events[0].Kind != "command" || b.Events[0].Outcome != "unknown" {
		t.Errorf("got %+v, %v", b, err)
	}
}

func TestBriefCommandEvidence(t *testing.T) {
	stopped := func(grants string) string {
		return `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","permissions":{"permissionGrants":[` + grants + `]},
			"metadata":{"internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},
			{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_CANCELED"}]}},
			"runCommand":{"commandLine":"./migrate.sh","proposedCommandLine":"./migrate.sh","combinedOutput":{}}}`
	}
	plan := `{"plannerResponse":{"toolCalls":[{"id":"c9","name":"run_command","argumentsJson":"{\"CommandLine\":\"go test ./a\"}"}]}}`
	ran := `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"go test ./a","exitCode":0}}`
	for name, c := range map[string]struct{ steps, want string }{
		"approved":           {stopped(`{"allow":true}`), "command"},
		"refused":            {stopped(`{"allow":false}`), "proposal"},
		"no answer":          {stopped(""), "proposal"},
		"ran without a link": {plan + "," + ran, "check"},
		"asked again":        {plan + "," + ran + "," + plan, "check proposal"},
		"asked twice":        {plan + "," + plan + "," + ran, "proposal check"},
	} {
		root := fixtureRoot(t)
		const id = "88888888-8888-4888-8888-888888888888"
		write(t, filepath.Join(root, "conversations"), id+sidecarSuffix, `{"steps":[`+c.steps+`]}`, time.Now())
		s := NewStore([]string{root})
		found, _ := s.Find(id)
		b, err := s.Brief(context.Background(), found[0])
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, e := range b.Events {
			kinds = append(kinds, e.Kind)
		}
		if got := strings.Join(kinds, " "); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
