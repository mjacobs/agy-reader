package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const cmpOther = "33333333-3333-3333-3333-333333333333"

func compare(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"compare"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

func saveSteps(t *testing.T, dir, id string, steps []json.RawMessage, extra string) {
	t.Helper()
	data, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	saveAt(t, filepath.Join(dir, id+".trajectory.json"), fmt.Appendf(nil, `{"cascadeId":%q,"steps":%s%s}`, id, data, extra), 1)
}

// row returns the cells of one table row, A then B.
func row(t *testing.T, text, name string) (string, string) {
	t.Helper()
	for line := range strings.SplitSeq(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "| "+name+" | "); ok {
			a, b, _ := strings.Cut(strings.TrimSuffix(rest, " |"), " | ")
			return a, b
		}
	}
	t.Fatalf("no row %q:\n%s", name, text)
	return "", ""
}

func spend(response string) string {
	return fmt.Sprintf(`,"generatorMetadata":[{"stepIndices":[1],"chatModel":{"modelDisplayName":"model-x","usage":{"responseId":%q,"inputTokens":"120","cacheReadTokens":"30","outputTokens":"7"}}}]`, response)
}

// The second run reads a file before its test, which then fails, and still
// claims success.
func TestCompareSamples(t *testing.T) {
	root, dir := showStore(t)
	first := briefSample(t)
	read := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:12Z"},"viewFile":{"absolutePathUri":"file:///workspace/internal/health/handler.go"}}`)
	second := slices.Insert(slices.Clone(first), 3, read)
	second[4] = json.RawMessage(strings.Replace(string(second[4]), `"exitCode": 0`, `"exitCode": 1`, 1))
	if string(second[4]) == string(first[3]) {
		t.Fatal("the exit status was not changed")
	}
	saveSteps(t, dir, shSample, first, spend("r1"))
	saveSteps(t, dir, cmpOther, second, "")
	before := testfixture.SnapshotTree(t, root)
	out, msg, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "stderr", msg, "can miss secrets")
	for name, want := range map[string][2]string{
		"Request":                            {"(step 1)", "(step 1)"},
		"Model":                              {"model-x", "unknown"},
		"Elapsed time, first to last record": {"19s", "19s"},
		"Tokens, with linked subagents":      {"120 uncached input, 30 cached input, 7 output, in 1 call(s)", "unknown (no usage record)"},
		"Files changed":                      {"`internal/health/handler.go`: step 3", "`internal/health/handler.go`: step 3"},
		"Checks":                             {"`go test ./internal/health` in `[workspace]`: exit 0 (step 4)", "`go test ./internal/health` in `[workspace]`: exit 1 (step 5)"},
		"Interruptions":                      {"none recorded", "none recorded"},
		"Subagents":                          {"none recorded", "none recorded"},
	} {
		a, b := row(t, out, name)
		contains(t, "A "+name, a, want[0])
		contains(t, "B "+name, b, want[1])
	}
	contains(t, "claims", out, "Session `"+shSample+"`, step 5:\n\n> The health check now returns 503",
		"Session `"+cmpOther+"`, step 6:\n\n> The health check now returns 503")
	lacks(t, "comparison", out, "/workspace", "file:", "PingContext", "0.012s", "better than", root)
	if again, _, err := compare(shSample, cmpOther, "--root", root); err != nil || again != out {
		t.Errorf("the output changed: %v\n%s", err, again)
	}
	if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
		t.Errorf("compare changed the store:\nbefore %v\nafter  %v", before, after)
	}
}

func TestCompareMissingData(t *testing.T) {
	root, dir := showStore(t)
	canceled := `,"executorMetadatas":[{"lastStepIdx":2,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`
	saveSteps(t, dir, shSample, briefSample(t)[:3], canceled)
	saveSteps(t, dir, cmpOther, briefSample(t), spend("r1"))
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, b := row(t, out, "Interruptions")
	contains(t, "A", a, "The turn ending at step 3 was canceled")
	contains(t, "B", b, "none recorded")
	a, _ = row(t, out, "Checks")
	contains(t, "A", a, "none recorded")
	a, _ = row(t, out, "Tokens, with linked subagents")
	contains(t, "A", a, "unknown (no usage record)")

	// A session file newer than its saved copy, and no usage record at all.
	saveSteps(t, dir, cmpOther, briefSample(t)[:2], "")
	saveAt(t, filepath.Join(dir, cmpOther+".db"), []byte("not a database"), 2)
	saveSteps(t, dir, shSample, []json.RawMessage{json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{}}`)}, "")
	out, _, err = compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Request", "Model", "Elapsed time, first to last record", "Tokens, with linked subagents"} {
		a, _ = row(t, out, name)
		contains(t, "A "+name, a, "unknown")
	}
	_, b = row(t, out, "Source")
	contains(t, "B", b, "older copy, may miss the latest steps")
	_, b = row(t, out, "Tokens, with linked subagents")
	contains(t, "B", b, "unknown (no usage record)", "older than the session file")
	contains(t, "claim", out, "no reply recorded")
	lacks(t, "comparison", out, " 0 uncached", "in 0 call")
}

// A call saved in two sessions counts once, and the other side says so.
func TestCompareSharedUsageAndMasking(t *testing.T) {
	root, dir := showStore(t)
	secret := "gh" + "p_" + "Ab3dEf6hJk9mNp2qRs5tUv8wXy1zAb3dEf6h"
	asked := json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"a | b\nuse %s in /home/alex/private/notes"}}`, secret))
	ran := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"runCommand":{"commandLine":"go test -run 'A|B' ./...","cwd":"/home/alex/elsewhere","exitCode":0}}`)
	saveSteps(t, dir, shSample, []json.RawMessage{asked, ran}, spend("same"))
	saveSteps(t, dir, cmpOther, []json.RawMessage{asked, ran}, spend("same"))
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, "comparison", out, secret[4:20], "alex", "private/notes")
	contains(t, "comparison", out, `a \| b use [REDACTED]`, `'A\|B'`)
	a, b := row(t, out, "Tokens, with linked subagents")
	// The scan reads sidecars in name order, so the first name keeps the call.
	contains(t, "A", a, "in 1 call(s)")
	contains(t, "B", b, "unknown (no call is counted here)", "counted in another session")

	for _, args := range [][]string{{}, {shSample}, {shSample, shSample}, {shSample, "none"}, {shSample, cmpOther, "latest"}} {
		if _, _, err := compare(append(args, "--root", root)...); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

// A subagent's tokens count with the session that started it, and one without a
// saved copy is named as missing.
func TestCompareSubagents(t *testing.T) {
	root, dir := showStore(t)
	launch := json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"invokeSubagent":{"results":[{"conversationId":%q}]}}`, exChild))
	saveSteps(t, dir, shSample, []json.RawMessage{launch, launch}, spend("parent"))
	saveSteps(t, dir, cmpOther, []json.RawMessage{json.RawMessage(strings.Replace(string(launch), exChild, "dddd4444-4444-4444-8444-444444444444", 1)), launch}, spend("other"))
	saveSteps(t, dir, exChild, briefSample(t), spend("child")+fmt.Sprintf(`,"agyReader":{"parentCascadeId":%q}`, shSample))
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, b := row(t, out, "Tokens, with linked subagents")
	contains(t, "A", a, "240 uncached input, 60 cached input, 14 output, in 2 call(s)")
	contains(t, "B", b, "in 1 call(s)", "subagent session(s) not linked")
	a, b = row(t, out, "Subagents")
	contains(t, "A", a, exChild, "(step 1)")
	contains(t, "B", b, "(missing) (step 1)")
}

// A command without a recorded exit reads as unknown, and each claim stands
// under its own letter.
func TestCompareUnknownExitAndClaimOrder(t *testing.T) {
	root, dir := showStore(t)
	saveSteps(t, dir, shSample, []json.RawMessage{ran("go test ./...", ""), said("first claim")}, "")
	saveSteps(t, dir, cmpOther, []json.RawMessage{ran("go test ./...", `,"exitCode":0`), said("second claim")}, "")
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := row(t, out, "Checks")
	contains(t, "A", a, "exit unknown (step 1)")
	contains(t, "claims", out,
		"### A\n\nSession `"+shSample+"`, step 2:\n\n> first claim\n",
		"### B\n\nSession `"+cmpOther+"`, step 2:\n\n> second claim\n")
}

func ran(command, exit string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"runCommand":{"commandLine":%q%s}}`, command, exit))
}

func said(text string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:02Z"},"plannerResponse":{"response":%q}}`, text))
}

// A test run inside a longer command is not recognized as a check, but the run
// must not look untested.
func TestCompareOtherCommands(t *testing.T) {
	root, dir := showStore(t)
	saveSteps(t, dir, shSample, []json.RawMessage{ran("cd api && go test ./...", `,"exitCode":1`), ran("go test ./... | tail -5", `,"exitCode":0`), ran("grep -r x . | grep y", `,"exitCode":0`)}, "")
	saveSteps(t, dir, cmpOther, []json.RawMessage{ran("go vet ./...", `,"exitCode":0`), ran("make build", `,"exitCode":2`)}, "")
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, b := row(t, out, "Checks")
	contains(t, "A", a, "none recognized; 3 other command(s) recorded<br>failed: `cd api && go test ./...`: exit 1 (step 1)")
	lacks(t, "A", a, "tail", "none recorded")
	contains(t, "B", b, "`go vet ./...`: exit 0 (step 1)<br>1 other command(s) recorded<br>failed: `make build`: exit 2 (step 2)")
}

// The reason beside unknown tokens is the one that applies.
func TestCompareWhyTokensAreUnknown(t *testing.T) {
	const third = "44444444-4444-4444-8444-444444444444"
	for name, tc := range map[string]struct {
		save func(dir string)
		want []string
	}{
		"counted on the other side": {func(dir string) { saveSteps(t, dir, cmpOther, briefSample(t), spend("same")) },
			[]string{"unknown (no call is counted here)", "counted in another session"}},
		"call without a time": {func(dir string) {
			saveSteps(t, dir, cmpOther, []json.RawMessage{json.RawMessage(`{"type":"CORTEX_STEP_TYPE_USER_INPUT"}`), json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE"}`)}, spend("u"))
		}, []string{"unknown (no call is counted here)", "without a time"}},
		"unreadable to the usage reader": {func(dir string) {
			saveSteps(t, dir, cmpOther, briefSample(t), `,"generatorMetadata":[{"chatModel":{"usage":{"inputTokens":"1"}}}]`)
		}, []string{"unknown (the usage reader cannot read the saved copy)"}},
		"another id inside": {func(dir string) {
			saveSteps(t, dir, third, briefSample(t), spend("t"))
			if err := os.Rename(filepath.Join(dir, third+".trajectory.json"), filepath.Join(dir, cmpOther+".trajectory.json")); err != nil {
				t.Fatal(err)
			}
		}, []string{"unknown (the usage reader finds no saved copy under this session id)"}},
		"only a newer copy": {func(dir string) {
			saveSteps(t, dir, cmpOther, briefSample(t)[:2], spend("n"))
			data, err := json.Marshal(briefSample(t))
			if err != nil {
				t.Fatal(err)
			}
			saveAt(t, filepath.Join(dir, cmpOther+".trajectory.unverified.json"), fmt.Appendf(nil, `{"cascadeId":%q,"steps":%s}`, cmpOther, data), 2)
		}, []string{"1 call(s)", "a newer copy may hold later steps; its calls are not counted"}},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			saveSteps(t, dir, shSample, briefSample(t), spend("same"))
			tc.save(dir)
			out, _, err := compare("--root", root, shSample, cmpOther)
			if err != nil {
				t.Fatal(err)
			}
			_, b := row(t, out, "Tokens, with linked subagents")
			contains(t, "B", b, tc.want...)
			lacks(t, "B", b, "no usage record")
		})
	}
}

// A session file alone holds usage that only saved copies give to the count.
func TestCompareTokensOfASessionFile(t *testing.T) {
	root, dir := showStore(t)
	saveSteps(t, dir, shSample, briefSample(t), "")
	writeOfflineTestDB(t, filepath.Join(dir, cmpOther+".db"), map[string]any{"cascadeId": cmpOther, "steps": []any{offlineUserStep("hello", "2026-01-01T00:00:00Z")}})
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	_, b := row(t, out, "Tokens, with linked subagents")
	contains(t, "B", b, "unknown (only a session file: tokens are read from saved copies)")
}

// Two selected sessions where one started the other, and one named like the
// usage report's word for every task.
func TestCompareSubagentPairAndTheNameAll(t *testing.T) {
	root, dir := showStore(t)
	saveSteps(t, dir, shSample, briefSample(t), spend("parent"))
	saveSteps(t, dir, cmpOther, briefSample(t), spend("child")+fmt.Sprintf(`,"agyReader":{"parentCascadeId":%q}`, shSample))
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, b := row(t, out, "Tokens, with linked subagents")
	contains(t, "A", a, "includes the other column's session")
	lacks(t, "B", b, "includes")

	root, dir = showStore(t)
	saveSteps(t, dir, "all", briefSample(t)[:1], "")
	saveSteps(t, dir, cmpOther, briefSample(t)[:1], "")
	if out, _, err = compare("--root", root, "all", cmpOther); err != nil {
		t.Fatal(err)
	}
	a, _ = row(t, out, "Tokens, with linked subagents")
	contains(t, "A", a, "unknown (the usage reader takes this id to mean every session)")
}

// Different files outside the workspace stay apart, and the Warnings row does
// not say again what the Source row says.
func TestCompareOutsideFilesAndWording(t *testing.T) {
	root, dir := showStore(t)
	edit := func(path string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_CODE_ACTION","status":"CORTEX_STEP_STATUS_DONE","metadata":{},"codeAction":{"actionSpec":{"command":{"isEdit":true,"file":{"absoluteUri":"file://%s"}}},"actionResult":{"edit":{}}}}`, path))
	}
	child := json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{},"invokeSubagent":{"results":[{"conversationId":%q}]}}`, exChild))
	saveSteps(t, dir, shSample, []json.RawMessage{edit("/home/alex/one.go"), edit("/home/alex/two.go"), edit("/home/alex/one.go"), child}, "")
	saveSteps(t, dir, cmpOther, briefSample(t), "")
	saveSteps(t, dir, exChild, briefSample(t), "")
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := row(t, out, "Files changed")
	contains(t, "A", a, "file 1 outside the recorded workspace: step 1, step 3<br>file 2 outside the recorded workspace: step 2")
	a, _ = row(t, out, "Subagents")
	contains(t, "A", a, exChild+" (saved copy) (step 4)")
	a, b := row(t, out, "Warnings")
	if a != "none" || b != "none" {
		t.Errorf("warnings repeat the source: %q, %q", a, b)
	}
	lacks(t, "comparison", out, "sidecar", "alex")
}

// A fork holds the original's steps, which must not read as the fork's own work.
func TestCompareForkMarksCopiedSteps(t *testing.T) {
	root, dir := showStore(t)
	first := briefSample(t)
	forked := make([]json.RawMessage, len(first))
	for i, step := range first {
		forked[i] = json.RawMessage(strings.Replace(string(step), `"metadata": {`, `"metadata": {"sourceTrajectoryStepInfo":{"cascadeId":"`+shSample+`"},`, 1))
	}
	saveSteps(t, dir, shSample, first, "")
	saveSteps(t, dir, cmpOther, append(forked, said("nothing new")), "")
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	for name, step := range map[string]string{"Request": "1", "Files changed": "3", "Checks": "4"} {
		a, b := row(t, out, name)
		lacks(t, "A "+name, a, "copied")
		contains(t, "B "+name, b, "step "+step+", copied from another session")
	}
	lacks(t, "claims", out, "step 6, copied")
	contains(t, "above the table", out, "\nB continues a copy of another session: its time, model, counts and tokens can include that session's work.\n\n| | A | B |\n")
	lacks(t, "comparison", out, "A continues")
}

// A search without a match is no failure, listed or not. A command that ended
// in an error without an exit code does not read like one that worked.
func TestCompareCommandWording(t *testing.T) {
	root, dir := showStore(t)
	var searches []json.RawMessage
	for range 12 {
		searches = append(searches, ran("grep -r needle .", `,"exitCode":1`))
	}
	broke := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","metadata":{},"error":{"shortError":"the shell stopped"},"runCommand":{"commandLine":"cd api && go test ./..."}}`)
	saveSteps(t, dir, shSample, searches, "")
	saveSteps(t, dir, cmpOther, []json.RawMessage{broke}, "")
	out, _, err := compare("--root", root, shSample, cmpOther)
	if err != nil {
		t.Fatal(err)
	}
	a, b := row(t, out, "Checks")
	lacks(t, "A", a, "not listed", "failed")
	contains(t, "B", b, "1 other command(s) recorded<br>failed: RUN_COMMAND: the shell stopped (step 1)")
	lacks(t, "comparison", out, "continues a copy")
}
