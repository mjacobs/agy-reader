package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

// Shapes Antigravity desktop saved that left sidecars behind their databases
// (agy-reader#yakm). Each fixture is synthetic and mirrors one observed step
// and the daemon's presentation of it.

func TestDesktopFailedMultiEdit(t *testing.T) {
	const path = "/fixture/code.go"
	const failure = "no edits were applied; fix these and send all the edits again:\n- edit 1: target content not found in the file; the Target must exactly match existing file text, including whitespace"
	build := func(edits any, extra map[string]any) (string, string) {
		args := map[string]any{"Path": path, "Edits": edits}
		for k, v := range extra {
			args[k] = v
		}
		step, generic := desktopTool236(t, "edit_file", "ERROR", args, "PENDING", "RUNNING", "ERROR")
		step["error"] = map[string]string{"shortError": failure, "fullError": failure}
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Editing", "icon": "edit"}}
		shown := desktopPresentation236(t, step, "CODE_ACTION", "codeAction", map[string]any{
			"actionSpec": map[string]any{"command": map[string]any{"isEdit": true, "file": map[string]string{"absoluteUri": "file://" + path}}},
		})
		return desktopTrajectory236(t, step), shown
	}
	edits := []map[string]string{{"Target": "old", "Replacement": "new"}, {"Target": "a", "Replacement": "b"}}
	raw, shown := build(edits, nil)
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `"isEdit":true`, `"isEdit":false`), Incomplete)

	for name, bad := range map[string][2]any{
		"empty list":  {[]map[string]string{}, nil},
		"extra key":   {[]map[string]string{{"Target": "old", "Replacement": "new", "Other": "x"}}, nil},
		"missing key": {[]map[string]string{{"Target": "old"}}, nil},
		"extra arg":   {edits, map[string]any{"Target": "old"}},
		"not a list":  {"old", nil},
	} {
		extra, _ := bad[1].(map[string]any)
		raw, _ := build(bad[0], extra)
		if _, err := options145Snapshot(t, raw).OfflineJSON(); err == nil {
			t.Errorf("%s: accepted an unqualified failed multi-edit", name)
		}
	}
}

func TestDesktopMissingFileReadLines(t *testing.T) {
	const path = "/fixture/missing.md"
	build := func(args map[string]any, presented map[string]any) (string, string) {
		args["Path"] = path
		step, generic := desktopTool236(t, "read_file", "ERROR", args, "PENDING", "RUNNING", "ERROR")
		step["error"] = map[string]string{"shortError": missingFileError, "fullError": missingFileError}
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Analyzing", "icon": "description"}}
		presented["absolutePathUri"] = "file://" + path
		return desktopTrajectory236(t, step), desktopPresentation236(t, step, "VIEW_FILE", "viewFile", presented)
	}
	// StartLine 1 alone: presented without a line range.
	raw, shown := build(map[string]any{"StartLine": 1}, map[string]any{})
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	_, ranged := build(map[string]any{"StartLine": 1}, map[string]any{"startLine": 1})
	require1216(t, source, raw, ranged, Incomplete)
	// Another lone start line stays unsupported.
	raw, shown = build(map[string]any{"StartLine": 2}, map[string]any{"startLine": 1})
	require1216(t, options145Snapshot(t, raw), raw, shown, Unknown)

	// A range past line one: zero-based start and end.
	raw, shown = build(map[string]any{"StartLine": 200, "EndLine": 420}, map[string]any{"startLine": 199, "endLine": 419})
	source = options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	_, wrong := build(map[string]any{"StartLine": 200, "EndLine": 420}, map[string]any{"startLine": 200, "endLine": 420})
	require1216(t, source, raw, wrong, Incomplete)
	// An end line of one still has no qualified presentation.
	raw, shown = build(map[string]any{"StartLine": 1, "EndLine": 1}, map[string]any{})
	require1216(t, options145Snapshot(t, raw), raw, shown, Unknown)
}

func TestDesktopSkippedChecklistItem(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"update_steps","argumentsJson":"{\"steps\":[{\"status\":\"done\",\"title\":\"Read file\"},{\"status\":\"skipped\",\"title\":\"Write file\"}]}"}},"generic":{"args":{"steps":"[{\"status\":\"done\",\"title\":\"Read file\"},{\"status\":\"skipped\",\"title\":\"Write file\"}]"},"result":{"result":"Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:01Z\nOK","fullOutputUri":"file:///fixture/output.txt","stepRenderInfo":{"hidden":true,"title":"2 steps","markdown":"- [x] Read file\n- [-] Write file\n"}}}}]}`
	require1216(t, snapshot1216(t, raw), raw, raw, Verified)
	changed := replace1216(t, raw, "skipped", "abandoned")
	require1216(t, snapshot1216(t, changed), changed, changed, Unknown)
}

func TestDesktopLiteralSkillWithoutBlankLine(t *testing.T) {
	const prefix = "Created At: 2026-01-01T00:00:01Z\nCompleted At: 2026-01-01T00:00:02Z\n"
	content := "Showing lines 1-7 of 9\n1: ---\n2: name: sample\n3: description: |\n4:   First line.\n5:   Second line.\n6: ---\n7: body"
	raw, old := skill150Pair(prefix + content)
	shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"sample","description":"First line.\nSecond line."},`)
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	require1216(t, s, raw, strings.Replace(shown, `First line.\nSecond line.`, "First line. Second line.", 1), Incomplete)
	// Desktop 2.39 saved the same read without timestamps. The response with
	// metadata and the earlier one without it both verify.
	raw, old = skill150Pair(content)
	shown = replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"sample","description":"First line.\nSecond line."},`)
	s = snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	require1216(t, s, raw, old, Verified)
	require1216(t, s, raw, strings.Replace(shown, `First line.\nSecond line.`, "First line. Second line.", 1), Incomplete)
	for _, bad := range []string{
		strings.Replace(content, "Showing lines 1-", "Partial read (lines 1-", 1),
		prefix + strings.Replace(content, "5:   Second", "5:    Second", 1),
		prefix + strings.Replace(content, "5:   Second line.", "5:   Second line. ", 1),
		prefix + strings.Replace(content, "Showing lines 1-", "Partial read (lines 1-", 1),
	} {
		if _, ok := skillFrontmatter150(bad); ok {
			t.Errorf("accepted unobserved literal form:\n%s", bad)
		}
	}
}

func TestDesktopCommandWithMissingDirectory(t *testing.T) {
	const command = "echo fixture"
	const cwd = "/fixture/gone"
	output := "Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:05Z\nCommand failed to run: " + cwd + ": no such directory.\n\nNo output from the command."
	build := func(payload map[string]any, text string) string {
		args := map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 5000, "toolSummary": "Print fixture"}
		step, generic := desktopTool236(t, "run_command", "DONE", args, "PENDING", "RUNNING", "DONE")
		p := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": cwd, "shellName": "bash"}
		for k, v := range payload {
			p[k] = v
		}
		generic["result"] = map[string]any{"result": text, "payload": p}
		return desktopTrajectory236(t, step)
	}
	raw := build(map[string]any{"exitCodeUnknown": true}, output)
	step, _ := desktopTool236(t, "run_command", "DONE", map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 5000, "toolSummary": "Print fixture"}, "PENDING", "RUNNING", "DONE")
	presented := map[string]any{
		"commandLine": command, "proposedCommandLine": command, "cwd": cwd, "shellName": "bash",
		"waitMsBeforeAsync": "5000", "blocking": true, "combinedOutput": map[string]string{"full": output},
	}
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", presented)
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	presented["exitCode"] = 0
	require1216(t, source, raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", presented), Incomplete)

	nullCommand := replace1216(t, replace1216(t, raw, `\"CommandLine\":\"echo fixture\"`, `\"CommandLine\":null`), `"CommandLine":"echo fixture"`, `"CommandLine":"null"`)
	require1216(t, options145Snapshot(t, nullCommand), nullCommand, shown, Unknown)
	for name, bad := range map[string]string{
		"exit code too":            build(map[string]any{"exitCodeUnknown": true, "exitCode": 1}, output),
		"other failure":            build(map[string]any{"exitCodeUnknown": true}, strings.Replace(output, "no such directory", "permission denied", 1)),
		"other directory":          build(map[string]any{"exitCodeUnknown": true}, strings.Replace(output, cwd+":", "/fixture/other:", 1)),
		"failure then diagnostics": build(map[string]any{"exitCodeUnknown": true}, strings.Replace(output, "no such directory.\n\nNo output from the command.", "permission denied.\n\nDiagnostic detail:\nCommand failed to run: "+cwd+": no such directory.\n", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			require1216(t, options145Snapshot(t, bad), bad, shown, Unknown)
		})
	}
}

// firstStep1216 returns the only step of a fixture trajectory.
func firstStep1216(t *testing.T, raw string) map[string]any {
	t.Helper()
	var traj struct {
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal([]byte(raw), &traj); err != nil || len(traj.Steps) != 1 {
		t.Fatalf("fixture must hold one step: %v", err)
	}
	return traj.Steps[0]
}

// Review rv-4sz1.2: a conversation whose ordinary response shows metadata for
// a plain skill read but not for a literal read without a blank line verified
// before agy-reader#yakm and still does. Showing it for both verifies too.
func TestDesktopLiteralSkillMixedPresentation(t *testing.T) {
	plainRaw, plainOld := skill150Pair("Showing lines 1-4 of 8\n1: ---\n2: name: sample\n3: description: A sample skill.\n4: ---")
	plainShown := replace1216(t, plainOld, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"sample","description":"A sample skill."},`)
	literal := "Created At: 2026-01-01T00:00:01Z\nCompleted At: 2026-01-01T00:00:02Z\nShowing lines 1-7 of 9\n1: ---\n2: name: other\n3: description: |\n4:   First line.\n5:   Second line.\n6: ---\n7: body"
	literalRaw, literalOld := skill150Pair(literal)
	literalShown := replace1216(t, literalOld, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"other","description":"First line.\nSecond line."},`)
	withID := func(step map[string]any, id string) map[string]any {
		step["metadata"].(map[string]any)["toolCall"].(map[string]any)["id"] = id
		return step
	}
	steps := func(a, b string) string {
		return trajectorySteps1523(t, withID(firstStep1216(t, a), "call-plain"), withID(firstStep1216(t, b), "call-literal"))
	}
	raw := steps(plainRaw, literalRaw)
	s := snapshot1216(t, raw)
	require1216(t, s, raw, steps(plainShown, literalOld), Verified)
	require1216(t, s, raw, steps(plainShown, literalShown), Verified)
	require1216(t, s, raw, steps(plainOld, literalOld), Verified)
	require1216(t, s, raw, steps(plainShown, replace1216(t, literalShown, `"name":"other"`, `"name":"changed"`)), Incomplete)

	// A daemon that derived only the timestamped read's metadata still verifies
	// beside an untimestamped literal read (review rv-c7ya.1).
	untimedRaw, untimedOld := skill150Pair(literal[strings.Index(literal, "Showing"):])
	raw = steps(untimedRaw, literalRaw)
	s = snapshot1216(t, raw)
	require1216(t, s, raw, steps(untimedOld, literalShown), Verified)
	require1216(t, s, raw, steps(untimedOld, literalOld), Verified)
}

// Review rv-4sz1.1: the command that never started verifies beside a command
// whose ordinary response omits its wait.
func TestDesktopMissingDirectoryCommandBesideHiddenWait(t *testing.T) {
	const cmd = "echo fixture"
	const cwd = "/fixture/gone"
	output := "Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:05Z\nCommand failed to run: " + cwd + ": no such directory.\n\nNo output from the command."
	args := map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 5000, "toolSummary": "Print fixture"}
	gone, generic := desktopTool236(t, "run_command", "DONE", args, "PENDING", "RUNNING", "DONE")
	generic["result"] = map[string]any{"result": output, "payload": map[string]any{
		"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": cwd, "shellName": "bash", "exitCodeUnknown": true,
	}}
	gone = withCallID1523(gone, "call-gone")
	goneShown := runCommandShownStep(gone, map[string]any{
		"commandLine": cmd, "proposedCommandLine": cmd, "cwd": cwd, "shellName": "bash",
		"waitMsBeforeAsync": "5000", "blocking": true, "combinedOutput": map[string]string{"full": output},
	})
	plain := withCallID1523(runCommandSourceStep(t, "DONE",
		map[string]any{"CommandLine": cmd, "BypassSandbox": true, "IsDaemon": false, "WaitMsBeforeAsync": 5000, "toolSummary": "Fixture"},
		[]string{"PENDING", "RUNNING", "DONE"}, nil, nil,
		map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash"}), "call-plain")
	plainShown := runCommandShownStep(plain, map[string]any{
		"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
		"blocking": true, "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"},
	})
	for _, order := range []bool{true, false} {
		sources, shown := []map[string]any{gone, plain}, []map[string]any{goneShown, plainShown}
		if !order {
			sources, shown = []map[string]any{plain, gone}, []map[string]any{plainShown, goneShown}
		}
		raw := trajectorySteps1523(t, sources...)
		require1216(t, snapshot1216(t, raw), raw, trajectorySteps1523(t, shown...), Verified)
	}
}
