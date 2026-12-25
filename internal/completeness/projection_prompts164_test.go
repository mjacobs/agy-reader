package completeness

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Every name, path and text below is made up. Only the structure follows the
// calls that headless agy 1.6.4 runs saved.

// refuse164 applies each change to the saved step and expects no verdict on it,
// whatever the server shows.
func refuse164(t *testing.T, raw, shown string, changes [][2]string) {
	t.Helper()
	for _, change := range changes {
		t.Run(change[0]+" to "+change[1], func(t *testing.T) {
			bad := replace1216(t, raw, change[0], change[1])
			s := snapshot1216(t, bad)
			require1216(t, s, bad, shown, Unknown)
			require1216(t, s, bad, bad, Unknown)
		})
	}
}

func failure164(text string) map[string]string {
	return map[string]string{"shortError": text, "fullError": text}
}

// prompt164 adds the one request a step made, answered for that same step.
func prompt164(step, request, answer map[string]any) {
	step["metadata"].(map[string]any)["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "fixture-run", "stepIndex": 3}
	answer["persistGrants"] = map[string]any{}
	step["completedInteractions"] = []any{map[string]any{
		"request":  map[string]any{"permission": request},
		"response": map[string]any{"trajectoryId": "fixture-run", "stepIndex": 3, "permission": answer},
	}}
}

func title164(prefix, icon, key, path string) map[string]any {
	return map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": prefix, "icon": icon, "aggregationKey": key,
		"titleParts": []any{map[string]any{"file": map[string]any{"uri": "file://" + path}}}}}
}

func rejectedStep164(t *testing.T, command, pattern string, wait int) map[string]any {
	t.Helper()
	step, _ := desktopTool236(t, "run_command", "ERROR", map[string]any{"CommandLine": command, "WaitMsBeforeAsync": wait, "toolSummary": "List fixtures"},
		"PENDING", "RUNNING", "WAITING", "RUNNING", "ERROR")
	step["error"] = failure164("permission check failed for unsandboxed " + strconv.Quote(command) +
		": user denied permission to run command:\n" + command + "\n" + rejectedCommandAdvice)
	prompt164(step, map[string]any{
		"resource":              map[string]string{"action": "command", "target": command},
		"persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED", "suggestedPersistPattern": pattern,
		"actionDescription": "List fixtures", "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}, "shellName": "bash",
	}, map[string]any{})
	return step
}

func unrun164(command string) map[string]any {
	return map[string]any{"commandLine": command, "proposedCommandLine": command, "blocking": true, "combinedOutput": map[string]any{}}
}

// Nobody could answer the prompt, so agy refused the command itself.
func TestRejectedCommand164(t *testing.T) {
	for name, tc := range map[string]struct {
		command, pattern string
		wait             int
	}{
		"later program": {"ls /fixture && which sample", "which", 5000},
		"whole command": {"echo \"one\"\necho two", "echo \"one\"\necho two", 10000},
	} {
		t.Run(name, func(t *testing.T) {
			step := rejectedStep164(t, tc.command, tc.pattern, tc.wait)
			raw := desktopTrajectory236(t, step)
			shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164(tc.command))
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			require1216(t, s, raw, replace1216(t, shown, `"blocking":true,`, ``), Incomplete)
			require1216(t, s, raw, replace1216(t, shown, `"shellName":"bash"`, `"shellName":"zsh"`), Incomplete)
			require1216(t, s, raw, replace1216(t, shown, `"combinedOutput":{}`, `"combinedOutput":{"full":"ran"}`), Incomplete)
		})
	}
	step := rejectedStep164(t, "which sample", "which", 5000)
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164("which sample"))
	refuse164(t, raw, shown, [][2]string{
		{`"persistGrants":{}`, `"allow":true,"persistGrants":{}`},
		{`"persistGrants":{}`, `"persistGrants":{"allow":["command(which)"]}`},
		{`"target":"which sample"`, `"target":"which other"`},
		{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
		{`"suggestedPersistPattern":"which"`, `"suggestedPersistPattern":"other"`},
		{`TYPE_SUGGESTED`, `TYPE_BLOCKED`},
		{`"actionDescription":"List fixtures"`, `"actionDescription":"Something else"`},
		{`"shellName":"bash",`, ``},
		{`TYPE_DEFAULT_FALLBACK`, `TYPE_DEFAULT_GRANT`},
		{`failed for unsandboxed`, `failed for sandboxed`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
		{`"args":{`, `"args":{"BypassSandbox":"true",`},
		{`"generic":{`, `"generic":{"result":{"result":"ran"},`},
	})
	for name, args := range map[string]map[string]any{
		"unobserved wait": {"CommandLine": "which sample", "WaitMsBeforeAsync": 7000, "toolSummary": "List fixtures"},
		"wait as text":    {"CommandLine": "which sample", "WaitMsBeforeAsync": "5000", "toolSummary": "List fixtures"},
	} {
		t.Run(name, func(t *testing.T) {
			other, generic := desktopTool236(t, "run_command", "ERROR", args)
			step := rejectedStep164(t, "which sample", "which", 5000)
			step["generic"] = generic
			step["metadata"].(map[string]any)["toolCall"] = other["metadata"].(map[string]any)["toolCall"]
			raw := desktopTrajectory236(t, step)
			require1216(t, snapshot1216(t, raw), raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164("which sample")), Unknown)
		})
	}
}

// timedRejectedStep164 is rejectedStep164 for a call that also asked for a
// notification timeout.
func timedRejectedStep164(t *testing.T, command, pattern string, args map[string]any) map[string]any {
	t.Helper()
	call := map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 10000, "NotificationTimeoutSeconds": 30, "toolSummary": "List fixtures"}
	for name, value := range args {
		call[name] = value
	}
	other, generic := desktopTool236(t, "run_command", "ERROR", call)
	step := rejectedStep164(t, command, pattern, 10000)
	step["generic"] = generic
	step["metadata"].(map[string]any)["toolCall"] = other["metadata"].(map[string]any)["toolCall"]
	return step
}

// The refused command may also have asked for a notification timeout. The
// ordinary response shows neither the timeout nor the wait.
func TestTimedRejectedCommand164(t *testing.T) {
	const command = "ls -la && echo \"=== NOTES ===\" && agy changelog"
	step := timedRejectedStep164(t, command, "ls", nil)
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164(command))
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	for _, change := range [][2]string{
		{`"blocking":true,`, ``},
		{`"blocking":true,`, `"blocking":true,"waitMsBeforeAsync":"10000",`},
		{`"shellName":"bash"`, `"shellName":"zsh"`},
		{`"combinedOutput":{}`, `"combinedOutput":{"full":"ran"}`},
	} {
		require1216(t, s, raw, replace1216(t, shown, change[0], change[1]), Incomplete)
	}
	refuse164(t, raw, shown, [][2]string{
		{`"persistGrants":{}`, `"allow":true,"persistGrants":{}`},
		{`"persistGrants":{}`, `"persistGrants":{"allow":["command(ls)"]}`},
		{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
		{`"suggestedPersistPattern":"ls"`, `"suggestedPersistPattern":"other"`},
		{`"actionDescription":"List fixtures"`, `"actionDescription":"Something else"`},
		{`"shellName":"bash",`, ``},
		{`TYPE_DEFAULT_FALLBACK`, `TYPE_EFFECTIVE_GRANT`},
		{`failed for unsandboxed`, `failed for sandboxed`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
		{`"NotificationTimeoutSeconds":"30"`, `"NotificationTimeoutSeconds":"31"`},
		{`"generic":{`, `"generic":{"result":{"result":"ran"},`},
	})
	for name, args := range map[string]map[string]any{
		"zero timeout":    {"NotificationTimeoutSeconds": 0},
		"timeout as text": {"NotificationTimeoutSeconds": "30"},
		"sandbox bypass":  {"BypassSandbox": true},
		"daemon false":    {"IsDaemon": false},
		"empty summary":   {"toolSummary": ""},
	} {
		t.Run(name, func(t *testing.T) {
			step := timedRejectedStep164(t, command, "ls", args)
			raw := desktopTrajectory236(t, step)
			require1216(t, snapshot1216(t, raw), raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164(command)), Unknown)
		})
	}
}

// The run stopped while the prompt was open.
func TestCanceledPrompt164(t *testing.T) {
	step, _ := desktopTool236(t, "run_command", "CANCELED", map[string]any{"CommandLine": "which sample", "WaitMsBeforeAsync": 10000, "toolSummary": "List fixtures"},
		"PENDING", "RUNNING", "WAITING", "RUNNING", "CANCELED")
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", unrun164("which sample"))
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, replace1216(t, shown, `"blocking":true,`, `"blocking":true,"waitMsBeforeAsync":"10000",`), Incomplete)
	refuse164(t, raw, shown, [][2]string{
		{`10000`, `7000`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
	})
}

func failedEdits164(t *testing.T, path string, edits any, text string) (map[string]any, map[string]any) {
	t.Helper()
	step, generic := desktopTool236(t, "edit_file", "ERROR", map[string]any{"Path": path, "Edits": edits}, "PENDING", "RUNNING", "WAITING", "RUNNING", "ERROR")
	generic["result"] = title164("Editing", "edit", "edits", path)
	step["error"] = failure164(text)
	resource := map[string]string{"action": "write_file", "target": path}
	step["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "action": "write_file", "target": path, "resource": resource}}}
	prompt164(step, map[string]any{"resource": resource, "actionDescription": "Editing sample.txt",
		"triggerSource": map[string]string{"type": "TYPE_DEFAULT_GRANT", "detail": "write_file(/)"}}, map[string]any{"allow": true})
	return step, generic
}

// The default grant allowed the edit, and then no Target matched the file.
func TestApprovedFailedEdits164(t *testing.T) {
	const path = "/fixture/sample.txt"
	edits := []any{map[string]any{"Target": "one", "Replacement": "two"}, map[string]any{"Target": "three", "Replacement": ""}}
	action := map[string]any{"actionSpec": map[string]any{"command": map[string]any{"isEdit": true, "file": map[string]any{"absoluteUri": "file://" + path}}}}
	const notFound = "no edits were applied; fix these and send all the edits again:\n- edit 2: target content not found in the file"
	step, _ := failedEdits164(t, path, edits, notFound)
	raw, shown := desktopTrajectory236(t, step), desktopPresentation236(t, step, "CODE_ACTION", "codeAction", action)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	options145RequireBoth(t, s, raw, replace1216(t, raw, `edit 2: target`, `edit 1: target`))
	step, _ = failedEdits164(t, path, edits, notFound+"\n- edit 1's Target is inside edit 2's Target (line 4); make edit 1's Target unique")
	overlap := desktopTrajectory236(t, step)
	requireOfflineMatchesRPC(t, snapshot1216(t, overlap), overlap, desktopPresentation236(t, step, "CODE_ACTION", "codeAction", action))
	require1216(t, s, raw, replace1216(t, shown, `"isEdit":true`, `"isEdit":false`), Incomplete)
	require1216(t, s, raw, replace1216(t, shown, `edit 2: target`, `edit 1: target`), Incomplete)
	require1216(t, s, raw, replace1216(t, shown, `"detail":"write_file(/)"`, `"detail":"write_file(/other)"`), Incomplete)
	refuse164(t, raw, shown, [][2]string{
		{`"allow":true,"persistGrants":{}`, `"persistGrants":{}`},
		{`"detail":"write_file(/)"`, `"detail":"write_file(/other)"`},
		{`"resource":{"action":"write_file","target":"/fixture/sample.txt"}`, `"resource":{"action":"write_file","target":"/fixture/other.txt"}`},
		{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
		{`no edits were applied; fix`, `some edits were applied; fix`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
		{`"args":{`, `"args":{"Target":"one",`},
		{`"result":{`, `"result":{"result":"edited",`},
		{`"stepRenderInfo":{`, `"stepRenderInfo":{"contentBlocks":[{"markdown":"note"}],`},
		{`- edit 2: target content not found in the file`, `- edit `},
		{`- edit 2: target`, `- edit 3: target`},
		{`- edit 2: target`, `- edit 0: target`},
		{`not found in the file`, `not found in the file\nand more`},
	})
	for name, bad := range map[string]any{
		"empty list":     []any{},
		"no replacement": []any{map[string]any{"Target": "one"}},
		"extra field":    []any{map[string]any{"Target": "one", "Replacement": "two", "Line": 3}},
		"number":         []any{map[string]any{"Target": "one", "Replacement": 2}},
	} {
		t.Run(name, func(t *testing.T) {
			step, _ := failedEdits164(t, path, bad, notFound)
			raw := desktopTrajectory236(t, step)
			require1216(t, snapshot1216(t, raw), raw, desktopPresentation236(t, step, "CODE_ACTION", "codeAction", action), Unknown)
		})
	}
}

// The agent stopped while it was opening a file.
func TestCanceledRead164(t *testing.T) {
	const path = "/fixture/sample.jpg"
	view := map[string]any{"absolutePathUri": "file://" + path}
	build := func(t *testing.T, args map[string]any) (string, string) {
		step, generic := desktopTool236(t, "read_file", "CANCELED", args, "PENDING", "RUNNING", "CANCELED")
		generic["result"] = title164("Analyzing", "description", "files", path)
		return desktopTrajectory236(t, step), desktopPresentation236(t, step, "VIEW_FILE", "viewFile", view)
	}
	for name, args := range map[string]map[string]any{
		"path":            {"Path": path},
		"high resolution": {"Path": path, "ImageOptions": map[string]any{"MediaResolution": "high"}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := build(t, args)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			options145RequireBoth(t, s, raw, replace1216(t, raw, `"titlePrefix":"Analyzing"`, `"titlePrefix":"Analyzed"`))
			require1216(t, s, raw, replace1216(t, shown, `"absolutePathUri":"file:///fixture/sample.jpg"`, `"absolutePathUri":"file:///fixture/other.jpg"`), Incomplete)
			require1216(t, s, raw, replace1216(t, shown, `"viewFile":{`, `"viewFile":{"content":"seen",`), Incomplete)
			refuse164(t, raw, shown, [][2]string{
				{`"uri":"file:///fixture/sample.jpg"`, `"uri":"file:///fixture/other.jpg"`},
				{`"result":{`, `"result":{"result":"seen",`},
				{`"stepRenderInfo":{`, `"stepRenderInfo":{"contentBlocks":[{"markdown":"note"}],`},
				{`"completedAt":"2026-01-01T00:00:01Z",`, ``},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
				{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
				{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
				{`"args":{`, `"args":{"EndLine":"4",`},
			})
		})
	}
	for name, args := range map[string]map[string]any{
		"other resolution": {"Path": path, "ImageOptions": map[string]any{"MediaResolution": "low"}},
		"other option":     {"Path": path, "ImageOptions": map[string]any{"MediaResolution": "high", "Page": 1}},
		"line range":       {"Path": path, "StartLine": 1, "EndLine": 4},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := build(t, args)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
	}
}

// The model sent the flag as text, and agy rejected the call before it ran.
func TestInvalidOverwrite164(t *testing.T) {
	const msg = "invalid arguments:\n- at '/Overwrite': got string, want boolean"
	build := func(t *testing.T, status string, overwrite any, history ...string) string {
		step, _ := desktopTool236(t, "write_file", status, map[string]any{"Path": "/fixture/a.txt", "Content": "text", "Overwrite": overwrite}, history...)
		step["error"] = failure164(msg)
		return desktopTrajectory236(t, step)
	}
	raw := build(t, "INVALID", "true", "PENDING", "INVALID")
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, strings.ReplaceAll(raw, "a.txt", "b.txt"))
	refuse164(t, raw, raw, [][2]string{
		{`got string`, `got number`},
		{`"updatedStatus":"CORTEX_STEP_STATUS_PENDING"`, `"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"`},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
		{`"generic":{`, `"generic":{"result":{"result":"written"},`},
	})
	for name, bad := range map[string]string{
		"a boolean was not rejected for its type": build(t, "INVALID", true, "PENDING", "INVALID"),
		"another text":           build(t, "INVALID", "yes", "PENDING", "INVALID"),
		"a call that ran failed": build(t, "ERROR", "true", "PENDING", "RUNNING", "ERROR"),
	} {
		t.Run(name, func(t *testing.T) { require1216(t, snapshot1216(t, bad), bad, bad, Unknown) })
	}
}

func TestUnknownMention164(t *testing.T) {
	const text = "invalid argument: placeholder mention: `@mention` addresses nobody; name a swarm member or `@all` (wrap placeholders in backticks to quote them)"
	args := map[string]any{"action": "add", "brief": "Write part one. Do not @mention the others.", "model": "sample", "name": "writer", "workspace": "inherit"}
	step, _ := desktopTool236(t, "swarm", "ERROR", args, "PENDING", "RUNNING", "ERROR")
	step["error"] = failure164(text)
	raw := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, strings.ReplaceAll(raw, "part one", "part two"))
	refuse164(t, raw, raw, [][2]string{
		{"`@mention`", "`@other`"},
		{"`@mention`", "`mention`"},
		{"`@mention`", "`@`"},
		{`addresses nobody`, `addresses everybody`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
		{`invalid argument: placeholder`, `invalid argument: other`},
	})
}

func TestBoardReadLimitAndNumbers164(t *testing.T) {
	raw := swarm155Pair("read_board", map[string]any{"limit": 10, "seqs": []int{1, 2, 3}})
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, raw)
	for _, args := range []map[string]any{
		{"limit": 0, "seqs": []int{1}},
		{"limit": 10, "seqs": []int{}},
		{"limit": 10, "seqs": []int{2, 2}},
		{"limit": 10, "seqs": []int{0}},
		{"limit": 10, "seqs": []int{1}, "since": 1},
	} {
		bad := swarm155Pair("read_board", args)
		require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
	}
}

// IsDaemon false on a finished command that a user approved was not seen.
func TestApprovedForegroundNotification164(t *testing.T) {
	raw, shown := runtime157Pair(t, "strict-command")
	raw, shown = timedPermissionPair1517(t, raw, shown)
	shown = replace1216(t, shown, `"waitMsBeforeAsync": "5000"`, `"waitMsBeforeAsync":"1000"`)
	require1216(t, snapshot1216(t, raw), raw, shown, Verified)
	flag := func(s string) string {
		return strings.ReplaceAll(s, `\"NotificationTimeoutSeconds\"`, `\"IsDaemon\":false,\"NotificationTimeoutSeconds\"`)
	}
	raw, shown = flag(raw), flag(shown)
	raw = replace1216(t, raw, `"NotificationTimeoutSeconds":`, `"IsDaemon":"false","NotificationTimeoutSeconds":`)
	require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
}

// agy 1.6.4 shows the name and description of a skill that turns off its slash
// command. The flag itself stays in the text only.
func TestSkillSlashFlag164(t *testing.T) {
	const content = "Showing lines 1-8 of 8\n---\nname: sample\ndescription: >-\n  First line.\n  Second line.\ndisable-slash-command: true\n---\n"
	raw, old := skill150Pair(content)
	meta, _ := json.Marshal(map[string]string{"name": "sample", "description": "First line. Second line."})
	shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":`+string(meta)+`,`)
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	require1216(t, s, raw, old, Verified)
	require1216(t, s, raw, replace1216(t, shown, `"description":"First`, `"description":"Other`), Incomplete)
	for _, change := range [][2]string{
		{"command: true", "command: false"},
		{"disable-slash-command: true", "unknown: true"},
		{"description: >-", "description: |"},
		{"disable-slash-command: true\n", "disable-slash-command: true\ndisable-slash-command: true\n"},
	} {
		raw, old := skill150Pair(replace1216(t, content, change[0], change[1]))
		shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":`+string(meta)+`,`)
		require1216(t, snapshot1216(t, raw), raw, shown, Incomplete)
	}
	// agy 1.6.4 shows it for a numbered read too, which only the later
	// skillfrontmatter164 rule accepts.
	numbered := "Showing lines 1-7 of 7\n1: ---\n2: name: sample\n3: description: >-\n4:   First line.\n5:   Second line.\n6: disable-slash-command: true\n7: ---"
	if _, used, ok := skillFrontmatter(numbered, skillNewest); !ok || used != skillFrontmatter164 {
		t.Fatal("numbered read with the flag", ok, used)
	}
	if _, _, ok := skillFrontmatter(numbered, skillSlashFlag164); ok {
		t.Fatal("the unnumbered rule accepted the flag in a numbered read")
	}
	if _, used, ok := skillFrontmatter(content, skillUnnumbered161); ok {
		t.Fatal("an earlier rule accepted the flag", used)
	}
}
