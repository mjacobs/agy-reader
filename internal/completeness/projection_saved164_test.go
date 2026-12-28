package completeness

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

// Every name, path and text below is made up. Only the structure follows the
// saved steps that agy 1.6.4 presented.

var prompted164 = []string{"PENDING", "RUNNING", "WAITING", "RUNNING"}

func grant164(step map[string]any, action, target string) map[string]string {
	resource := map[string]string{"action": action, "target": target}
	step["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "action": action, "target": target, "resource": resource}}}
	return resource
}

// approvedCommand164 is a command that T3 Code approved over ACP.
func approvedCommand164(t *testing.T, status string, args map[string]any, history ...string) (map[string]any, map[string]any) {
	t.Helper()
	call := map[string]any{"CommandLine": "echo fixture", "WaitMsBeforeAsync": 10000, "toolSummary": "Print fixture"}
	maps.Copy(call, args)
	step, generic := desktopTool236(t, "run_command", status, call, history...)
	resource := grant164(step, "command", "echo fixture")
	prompt164(step, map[string]any{"resource": resource, "persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED", "suggestedPersistPattern": "echo",
		"actionDescription": "Print fixture", "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}, "shellName": "bash"}, map[string]any{"allow": true})
	return step, generic
}

func commandResult164(exit int) map[string]any {
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": "echo fixture", "cwd": "/fixture", "shellName": "bash"}
	if exit != 0 {
		payload["exitCode"] = exit
	}
	return map[string]any{"result": "fixture output", "fullOutputUri": "file:///fixture/output.txt", "payload": payload}
}

func task164(step map[string]any) {
	step["taskDetails"] = map[string]any{"id": "fixture/task-1", "logUri": "file:///fixture/task.log", "description": "echo fixture",
		"title": "Print fixture", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
}

func shownCommand164(wait string, exit int, blocking bool) map[string]any {
	body := map[string]any{"commandLine": "echo fixture", "proposedCommandLine": "echo fixture", "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": wait, "exitCode": exit, "combinedOutput": map[string]any{"full": "fixture output"}}
	if blocking {
		body["blocking"] = true
	}
	return body
}

func verify164(t *testing.T, step map[string]any, stepType, field string, body map[string]any) (string, string) {
	t.Helper()
	raw, shown := desktopTrajectory236(t, step), desktopPresentation236(t, step, stepType, field, body)
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
	return raw, shown
}

// requireUnchanged164 expects the daemon to show the saved step as it is.
func requireUnchanged164(t *testing.T, step map[string]any) string {
	t.Helper()
	raw := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	return raw
}

func TestApprovedTimedCommand164(t *testing.T) {
	timed := map[string]any{"NotificationTimeoutSeconds": 120}
	done := append(prompted164[:4:4], "DONE")
	step, generic := approvedCommand164(t, "DONE", timed, done...)
	generic["result"] = commandResult164(1)
	raw, shown := verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("10000", 1, true))
	s := snapshot1216(t, raw)
	for _, change := range [][2]string{
		{`"waitMsBeforeAsync":"10000"`, `"waitMsBeforeAsync":"5000"`},
		{`"blocking":true,`, ``},
		{`"exitCode":1`, `"exitCode":0`},
	} {
		require1216(t, s, raw, replace1216(t, shown, change[0], change[1]), Incomplete)
	}
	refuse164(t, raw, shown, [][2]string{
		{`"allow":true,"persistGrants":{}`, `"persistGrants":{}`},
		{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
		{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		{`"NotificationTimeoutSeconds":"120"`, `"NotificationTimeoutSeconds":"121"`},
		{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
		{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
	})

	flagged := map[string]any{"NotificationTimeoutSeconds": 4300, "WaitMsBeforeAsync": 1000, "IsDaemon": false}
	step, generic = approvedCommand164(t, "DONE", flagged, done...)
	generic["result"] = commandResult164(0)
	foreground := desktopTrajectory236(t, step)
	require1216(t, snapshot1216(t, foreground), foreground, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", shownCommand164("1000", 0, true)), Unknown)
	task164(step)
	raw, shown = verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("1000", 0, false))
	bad := strings.ReplaceAll(raw, `\"IsDaemon\":false`, `\"IsDaemon\":true`)
	require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
}

func TestTimedBypassCommand164(t *testing.T) {
	step, generic := desktopTool236(t, "run_command", "DONE", map[string]any{"CommandLine": "echo fixture", "WaitMsBeforeAsync": 1000,
		"NotificationTimeoutSeconds": 300, "BypassSandbox": true, "toolSummary": "Print fixture"}, "PENDING", "RUNNING", "DONE")
	generic["result"] = commandResult164(0)
	verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("1000", 0, true))
	task164(step)
	verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("1000", 0, false))
}

func TestCanceledApprovedCommand164(t *testing.T) {
	canceled := append(prompted164[:4:4], "CANCELED")
	for name, args := range map[string]map[string]any{
		"with timeout":    {"NotificationTimeoutSeconds": 300, "WaitMsBeforeAsync": 5000},
		"without timeout": {"WaitMsBeforeAsync": 5000},
	} {
		t.Run(name, func(t *testing.T) {
			step, generic := approvedCommand164(t, "CANCELED", args, canceled...)
			generic["result"] = commandResult164(-1)
			foreground := desktopTrajectory236(t, step)
			require1216(t, snapshot1216(t, foreground), foreground, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", shownCommand164("5000", -1, true)), Unknown)
			task164(step)
			raw, shown := verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("5000", -1, false))
			require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `"exitCode":-1`, `"exitCode":0`), Incomplete)
			refuse164(t, raw, shown, [][2]string{
				{`"allow":true,"persistGrants":{}`, `"persistGrants":{}`},
				{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
				{`TYPE_DEFAULT_FALLBACK`, `TYPE_EFFECTIVE_GRANT`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
				{`"exitCode":-1`, `"exitCode":1`},
				{`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
			})
		})
	}

	// Nothing but the title was saved: the command shows no output or exit code.
	for name, tc := range map[string]struct {
		args      map[string]any
		completed bool
	}{
		"timed":                {map[string]any{"NotificationTimeoutSeconds": 180}, true},
		"timed, on reload":     {map[string]any{"NotificationTimeoutSeconds": 2100, "WaitMsBeforeAsync": 8000}, false},
		"not timed, on reload": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			history := prompted164
			if tc.completed {
				history = canceled
			}
			step, generic := approvedCommand164(t, "CANCELED", tc.args, history...)
			if !tc.completed {
				delete(step["metadata"].(map[string]any), "completedAt")
			}
			generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Ran"}}
			task164(step)
			raw, shown := verify164(t, step, "RUN_COMMAND", "runCommand", map[string]any{"commandLine": "echo fixture", "proposedCommandLine": "echo fixture", "combinedOutput": map[string]any{}})
			require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `"combinedOutput":{}`, `"combinedOutput":{"full":"ran"}`), Incomplete)
			changes := [][2]string{
				{`"allow":true,"persistGrants":{}`, `"persistGrants":{}`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
				{`"id":"fixture/task-1"`, `"id":""`},
				{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
			}
			if tc.completed {
				changes = append(changes, [2]string{`"completedAt":"2026-01-01T00:00:01Z",`, ``})
			} else {
				changes = append(changes, [2]string{`"toolSource":`, `"completedAt":"2026-01-01T00:00:01Z","toolSource":`})
			}
			refuse164(t, raw, shown, changes)
		})
	}
}

func TestCanceledHookedCommand164(t *testing.T) {
	step, generic := desktopTool236(t, "run_command", "CANCELED", map[string]any{"CommandLine": "echo fixture", "WaitMsBeforeAsync": 10000,
		"NotificationTimeoutSeconds": 120, "toolSummary": "Print fixture"}, "PENDING", "RUNNING", "CANCELED")
	step["metadata"].(map[string]any)["preToolHookResults"] = []any{map[string]string{"decision": "allow"}}
	generic["result"] = commandResult164(-1)
	task164(step)
	raw, shown := verify164(t, step, "RUN_COMMAND", "runCommand", shownCommand164("10000", -1, false))
	refuse164(t, raw, shown, [][2]string{
		{`"decision":"allow"`, `"decision":"deny"`},
		{`"decision":"allow"`, `"decision":"allow","reason":"fixture"`},
		{`[{"decision":"allow"}]`, `[{"decision":"allow"},{"decision":"allow"}]`},
	})
}

func TestApprovedMCP164(t *testing.T) {
	done := append(prompted164[:4:4], "DONE")
	t.Run("wrapper without timestamps", func(t *testing.T) {
		step, generic := desktopTool236(t, "mcp_fixture-server_find", "DONE", map[string]any{"query": "one", "limit": 5, "toolSummary": "Find one"}, done...)
		resource := grant164(step, "mcp", "fixture-server/find")
		prompt164(step, map[string]any{"resource": resource, "actionDescription": "Run find from MCP server fixture-server",
			"triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}}, map[string]any{"allow": true})
		generic["result"] = map[string]any{"result": `{"found":1}`, "fullOutputUri": "file:///fixture/output.txt", "stepRenderInfo": map[string]any{"titlePrefix": "Executed"}}
		raw := requireUnchanged164(t, step)
		require1216(t, snapshot1216(t, raw), raw, replace1216(t, raw, `{\"found\":1}`, `{\"found\":2}`), Incomplete)
		for _, change := range [][2]string{
			{`"result":"{\"found\":1}",`, ``},
			{`"fullOutputUri":"file:///fixture/output.txt",`, ``},
			{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
			{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
			{`"toolSource":`, `"preToolHookResults":[{"decision":"deny","reason":"blocked"}],"toolSource":`},
		} {
			bad := replace1216(t, raw, change[0], change[1])
			require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
		}
	})
	for name, result := range map[string][2]string{
		"text": {"resultString", "found one"},
		"file": {"resultUri", "file:///fixture/brain/one/.system_generated/steps/3/output.txt"},
	} {
		t.Run("payload with "+name, func(t *testing.T) {
			step, generic := desktopTool236(t, "call_mcp_tool", "DONE", map[string]any{"ServerName": "fixture-server", "ToolName": "find", "Arguments": map[string]any{"query": "one"}}, done...)
			step["metadata"].(map[string]any)["toolSource"] = "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION"
			resource := grant164(step, "mcp", "fixture-server/find")
			prompt164(step, map[string]any{"resource": resource, "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}}, map[string]any{"allow": true})
			body := map[string]any{"serverName": "fixture-server", "toolCall": map[string]string{"id": "fixture", "name": "find", "argumentsJson": `{"query":"one"}`}, result[0]: result[1]}
			payload := maps.Clone(body)
			payload["@type"] = "type.googleapis.com/exa.cortex.core.tools.McpTool"
			generic["result"] = map[string]any{"result": "found one", "fullOutputUri": "file:///fixture/brain/one/.system_generated/steps/3/output.txt", "payload": payload}
			step["metadata"].(map[string]any)["sourceTrajectoryStepInfo"].(map[string]any)["cascadeId"] = "one"
			raw, shown := verify164(t, step, "MCP_TOOL", "mcpTool", body)
			require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `"`+result[0]+`":"`+result[1]+`"`, `"`+result[0]+`":"other"`), Incomplete)
			changes := [][2]string{
				{`"allow":true,"persistGrants":{}`, `"persistGrants":{}`},
				{`"stepIndex":3,"trajectoryId":"fixture-run"}}`, `"stepIndex":4,"trajectoryId":"fixture-run"}}`},
				{`"triggerSource":`, `"actionDescription":"other","triggerSource":`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
				{`COMPONENT_SOURCE_CUSTOMIZATION`, `COMPONENT_SOURCE_BUILTIN`},
				{`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
			}
			if name == "file" {
				changes = append(changes,
					[2]string{`"fullOutputUri":"file:///fixture/brain/one`, `"fullOutputUri":"file:///fixture/brain/two`},
					[2]string{`TYPE_DEFAULT_FALLBACK`, `TYPE_EFFECTIVE_GRANT`})
			}
			refuse164(t, raw, shown, changes)
			if name == "file" {
				for _, change := range [][2]string{{"/steps/3/", "/steps/2/"}, {"/brain/one/", "/brain/two/"}} {
					other := strings.ReplaceAll(raw, change[0], change[1])
					require1216(t, snapshot1216(t, other), other, strings.ReplaceAll(shown, change[0], change[1]), Unknown)
				}
			}
		})
	}
}

func TestReadShapes164(t *testing.T) {
	const link, target = "/fixture/skills/sample/SKILL.md", "/fixture/source/sample/SKILL.md"
	step, _ := desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": link}, "PENDING", "RUNNING", "ERROR")
	step["error"] = failure164(`permission check failed for read_file "` + link + `": Permission denied for read_file(` + target + `). Matches hardcoded system protection boundary rule.`)
	raw, shown := verify164(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + link, "isSkillFile": true})
	require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `,"isSkillFile":true`, ``), Incomplete)
	for _, change := range [][2]string{
		{`read_file(` + target, `read_file(other`},
		{`boundary rule.`, `boundary.`},
		{`read_file \"` + link, `read_file \"/fixture/other`},
	} {
		bad := strings.ReplaceAll(raw, change[0], change[1])
		if bad == raw {
			t.Fatal("change did not apply", change)
		}
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}

	// The end line was past the part agy reads at once.
	const past = "invalid ByteOffset: offset 9000 is beyond the content length (4000 bytes) of lines 1-800"
	step, _ = desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": "/fixture/long.md", "StartLine": 1, "EndLine": 2500, "ByteOffset": 9000}, "PENDING", "RUNNING", "ERROR")
	step["error"] = failure164(past)
	raw, shown = verify164(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file:///fixture/long.md", "endLine": 2499})
	bad := strings.ReplaceAll(raw, "lines 1-800", "lines 1-2600")
	require1216(t, snapshot1216(t, bad), bad, shown, Unknown)

	for name, history := range map[string][]string{
		"canceled after the prompt": append(prompted164[:4:4], "CANCELED"),
		"canceled before it ran":    {"PENDING", "CANCELED"},
	} {
		t.Run(name, func(t *testing.T) {
			step, _ := desktopTool236(t, "read_file", "CANCELED", map[string]any{"Path": "/fixture/a.go", "StartLine": 200, "EndLine": 493}, history...)
			raw, shown := verify164(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file:///fixture/a.go", "startLine": 199, "endLine": 492})
			require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `"startLine":199`, `"startLine":200`), Incomplete)
			refuse164(t, raw, shown, [][2]string{
				{`"completedAt":"2026-01-01T00:00:01Z",`, ``},
				{`COMPONENT_SOURCE_BUILTIN`, `COMPONENT_SOURCE_UNSPECIFIED`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},`, ``},
				{`"toolSource":`, `"preToolHookResults":[{"decision":"deny"}],"toolSource":`},
			})
		})
	}

	const dots = "/fixture/brain/one/../two/../../notes.md"
	step, generic := desktopTool236(t, "read_file", "DONE", map[string]any{"Path": dots, "StartLine": 1, "EndLine": 3}, "PENDING", "RUNNING", "DONE")
	generic["result"] = map[string]any{"result": "one\ntwo\nthree", "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile",
		"path": dots, "startLine": 1, "endLine": 3, "fileNumLines": 3, "fileNumBytes": 13, "lineRangeBytes": 13}}
	raw, shown = verify164(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + dots, "endLine": 2, "numLines": 3, "numBytes": 13,
		"lineRangeBytes": 13, "content": "one\ntwo\nthree"})
	require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, dots, "/fixture/notes.md"), Incomplete)
	resource := grant164(step, "read_file", dots)
	prompt164(step, map[string]any{"resource": resource, "actionDescription": "Analyzing notes.md", "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}}, map[string]any{"allow": true})
	approved := desktopTrajectory236(t, step)
	require1216(t, snapshot1216(t, approved), approved, desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + dots,
		"endLine": 2, "numLines": 3, "numBytes": 13, "lineRangeBytes": 13, "content": "one\ntwo\nthree"}), Unknown)
	bad = replace1216(t, raw, `"path":"`+dots, `"path":"/fixture/../notes.md`)
	require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
}

func TestRejectedCall164(t *testing.T) {
	const extra = "invalid arguments:\n- additional properties 'toolSummary' not allowed"
	for name, tc := range map[string]struct {
		tool, text string
		args       map[string]any
	}{
		"read":      {"read_file", extra, map[string]any{"Path": "/fixture/a.md", "StartLine": 1, "EndLine": 100, "toolSummary": "Read"}},
		"tasks":     {"manage_task", extra, map[string]any{"Action": "list", "toolSummary": "List tasks"}},
		"plan mode": {"exit_plan_mode", "unknown tool: \"exit_plan_mode\" — check spelling", map[string]any{"plan": "Do one thing"}},
	} {
		t.Run(name, func(t *testing.T) {
			step, _ := desktopTool236(t, tc.tool, "INVALID", tc.args, "PENDING", "INVALID")
			step["error"] = failure164(tc.text)
			if tc.tool == "exit_plan_mode" {
				delete(step["metadata"].(map[string]any), "toolSource")
			}
			raw := requireUnchanged164(t, step)
			for _, change := range [][2]string{
				{`"shortError":"`, `"shortError":"other `},
				{`"internalMetadata":`, `"preToolHookResults":[{"decision":"allow"}],"internalMetadata":`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},`, ``},
				{`"generic":{`, `"generic":{"result":{"result":"ran"},`},
			} {
				bad := replace1216(t, raw, change[0], change[1])
				require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
			}
			require1216(t, snapshot1216(t, raw), raw, replace1216(t, raw, `"shortError":"`, `"shortError":"other `), Incomplete)
		})
	}
}

func TestTimerDuration164(t *testing.T) {
	const task = "fixture/task-9"
	timer := func(args, payload map[string]any, started, completed, text string) map[string]any {
		step, generic := desktopTool236(t, "schedule", "DONE", args, "PENDING", "RUNNING", "DONE")
		maps.Copy(step["metadata"].(map[string]any), map[string]any{"createdAt": "2026-01-01T00:00:00Z", "startedAt": started, "completedAt": completed})
		task164(step)
		payload["@type"], payload["mode"] = "type.googleapis.com/exa.cortex.core.tools.Schedule", "timer"
		generic["result"] = map[string]any{"result": text, "fullOutputUri": "file:///fixture/output.txt", "payload": payload, "stepRenderInfo": map[string]any{"titlePrefix": "Timed"}}
		return step
	}
	check := func(t *testing.T, step map[string]any, metadata map[string]any, want State) {
		t.Helper()
		raw := desktopTrajectory236(t, step)
		var shown map[string]any
		if err := json.Unmarshal([]byte(raw), &shown); err != nil {
			t.Fatal(err)
		}
		shown["steps"].([]any)[0].(map[string]any)["generic"].(map[string]any)["result"].(map[string]any)["metadata"] = metadata
		b, err := json.Marshal(shown)
		if err != nil {
			t.Fatal(err)
		}
		s := snapshot1216(t, raw)
		if want == Verified {
			requireOfflineMatchesRPC(t, s, raw, string(b))
			return
		}
		require1216(t, s, raw, string(b), want)
	}
	early := "Timer cancelled early: its early-termination condition (" + task + ") was met by a message from " + task + "."
	for line, want := range map[string]State{"900ms": Verified, "880ms": Unknown, "600ms": Unknown, "0s": Unknown} {
		step := timer(map[string]any{"DurationSeconds": 20, "Prompt": "Look again", "TimerCondition": task}, map[string]any{"outcome": "cancelled_early", "cancelledBy": task},
			"2026-01-01T00:00:01Z", "2026-01-01T00:00:01.880Z", "Duration: "+line+"\n"+early)
		check(t, step, map[string]any{"mode": "timer", "outcome": "cancelled_early", "cancelled_by": task}, want)
	}
	// A timer that was canceled without a condition was not seen to use tenths.
	plain := timer(map[string]any{"DurationSeconds": 20, "Prompt": "Look again"}, map[string]any{"outcome": "cancelled"},
		"2026-01-01T00:00:01Z", "2026-01-01T00:00:01.880Z", "Duration: 900ms\nWait cancelled.")
	check(t, plain, map[string]any{"mode": "timer", "outcome": "cancelled"}, Unknown)
	// The timer started 4 seconds after the call, and ran for 25.
	for line, want := range map[string]State{"29s": Verified, "25s": Verified, "27s": Unknown, "33s": Unknown, "28.5s": Unknown} {
		step := timer(map[string]any{"DurationSeconds": 25, "Prompt": "Look again"}, map[string]any{"outcome": "fired"},
			"2026-01-01T00:00:04Z", "2026-01-01T00:00:29Z", "Duration: "+line)
		check(t, step, map[string]any{"mode": "timer", "outcome": "fired"}, want)
	}
	for name, started := range map[string]string{"before the call": "2025-12-31T23:59:50Z", "after it ended": "2026-01-01T00:00:30Z"} {
		t.Run("started "+name, func(t *testing.T) {
			step := timer(map[string]any{"DurationSeconds": 25, "Prompt": "Look again"}, map[string]any{"outcome": "fired"}, started, "2026-01-01T00:00:28Z", "Duration: 28s")
			check(t, step, map[string]any{"mode": "timer", "outcome": "fired"}, Unknown)
		})
	}
}

func TestKillManySubagents164(t *testing.T) {
	ids := []string{"child-1", "child-2", "child-3", "child-4", "child-5"}
	states := make([]any, len(ids))
	for i, id := range ids {
		states[i] = map[string]string{"conversationId": id}
	}
	step, generic := desktopTool236(t, "manage_subagents", "DONE", map[string]any{"Action": "kill_all"}, "PENDING", "RUNNING", "DONE")
	result := map[string]any{"result": "Successfully killed 5 subagent(s).", "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ManageSubagents",
		"action": "kill_all", "conversationIds": ids, "subagents": states}}
	generic["result"] = result
	raw := desktopTrajectory236(t, step)
	names, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	result["metadata"] = map[string]string{"action": "kill_all", "conversation_ids": strings.Join(ids, ","), "killed_conversation_ids": string(names)}
	shown := desktopTrajectory236(t, step)
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
	require1216(t, snapshot1216(t, raw), raw, replace1216(t, shown, `child-4,child-5`, `child-4`), Incomplete)
	bad := replace1216(t, raw, `{"conversationId":"child-5"}`, `{"conversationId":"child-4"}`)
	require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
}

func TestSaved164Profile(t *testing.T) {
	if !strings.HasSuffix(Profile, "-timedprompt164-saved164") {
		t.Fatal("missing saved164 profile change")
	}
}

// A sandboxed timed command that was not asked to bypass the sandbox, did not
// run as a daemon and exited 1 with a sandbox error, in the foreground and after
// it moved to the background (agy-reader#y2zw).
func TestSandboxFailedTimedCommand164(t *testing.T) {
	const failure = "fixture sandbox error"
	for name, background := range map[string]bool{"foreground": false, "background": true} {
		t.Run(name, func(t *testing.T) {
			step, generic := desktopTool236(t, "run_command", "DONE", map[string]any{"CommandLine": "echo fixture", "IsDaemon": false,
				"NotificationTimeoutSeconds": 300, "WaitMsBeforeAsync": 10000, "toolSummary": "Fixture"}, "PENDING", "RUNNING", "DONE")
			result := commandResult164(1)
			result["payload"].(map[string]any)["sandboxDetails"] = map[string]any{"ranInSandbox": true, "sandboxErrors": failure}
			generic["result"] = result
			if background {
				task164(step)
			}
			body := shownCommand164("10000", 1, !background)
			body["ranInSandbox"], body["sandboxErrors"] = true, failure
			raw, shown := verify164(t, step, "RUN_COMMAND", "runCommand", body)
			s := snapshot1216(t, raw)
			for _, change := range [][2]string{
				{`"exitCode":1`, `"exitCode":0`},
				{`"sandboxErrors":"` + failure + `",`, ``},
				{`"ranInSandbox":true`, `"ranInSandbox":false`},
				{`"waitMsBeforeAsync":"10000"`, `"waitMsBeforeAsync":"5000"`},
			} {
				require1216(t, s, raw, replace1216(t, shown, change[0], change[1]), Incomplete)
			}
			refuse164(t, raw, shown, [][2]string{
				{`"NotificationTimeoutSeconds":"300"`, `"NotificationTimeoutSeconds":"301"`},
				{`"IsDaemon":"false"`, `"IsDaemon":"true"`},
				{`"sandboxDetails":{`, `"exitCodeUnknown":true,"sandboxDetails":{`},
			})
		})
	}
}

// A completed read from a byte offset whose path holds ".." segments, which the
// ordinary response keeps in its file URI (agy-reader#y2zw).
func TestByteOffsetParentSegmentRead164(t *testing.T) {
	const dots = "/fixture/brain/one/../two/../../notes.md"
	step, generic := desktopTool236(t, "read_file", "DONE", map[string]any{"Path": dots, "StartLine": 1, "EndLine": 3, "ByteOffset": 4}, "PENDING", "RUNNING", "DONE")
	generic["result"] = map[string]any{"result": "two\nthree", "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile",
		"path": dots, "startLine": 1, "endLine": 3, "fileNumLines": 3, "fileNumBytes": 13, "lineRangeBytes": 13}}
	raw, shown := verify164(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + dots, "endLine": 2, "numLines": 3, "numBytes": 13,
		"lineRangeBytes": 13, "content": "two\nthree"})
	s := snapshot1216(t, raw)
	require1216(t, s, raw, replace1216(t, shown, dots, "/fixture/notes.md"), Incomplete)
	require1216(t, s, raw, replace1216(t, shown, `"endLine":2`, `"endLine":1`), Incomplete)
	refuse164(t, raw, shown, [][2]string{
		{`"ByteOffset":"4"`, `"ByteOffset":"04"`},
		{`"ByteOffset":"4"`, `"ByteOffset":"5"`},
		{`"path":"` + dots, `"path":"/fixture/../notes.md`},
	})
}
