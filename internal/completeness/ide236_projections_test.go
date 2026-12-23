package completeness

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
)

// desktopTool236 keeps fixture arguments in the same two representations the
// SQLite record uses. All values are synthetic.
func desktopTool236(t *testing.T, tool, status string, args map[string]any, history ...string) (map[string]any, map[string]any) {
	t.Helper()
	call, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	text := make(map[string]string, len(args))
	for name, value := range args {
		if s, ok := value.(string); ok {
			text[name] = s
		} else {
			value, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			text[name] = string(value)
		}
	}
	transitions := make([]map[string]string, len(history))
	for i, v := range history {
		transitions[i] = map[string]string{"updatedStatus": "CORTEX_STEP_STATUS_" + v}
	}
	generic := map[string]any{"args": text}
	return map[string]any{
		"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_" + status, "generic": generic,
		"metadata": map[string]any{
			"toolSource": "CORTEX_COMPONENT_SOURCE_BUILTIN", "completedAt": "2026-01-01T00:00:01Z",
			"toolCall":         map[string]string{"id": "fixture", "name": tool, "argumentsJson": string(call)},
			"internalMetadata": map[string]any{"statusTransitions": transitions},
		},
	}, generic
}

func desktopTrajectory236(t *testing.T, step map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": []any{step}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func desktopPresentation236(t *testing.T, step map[string]any, stepType, field string, body map[string]any) string {
	t.Helper()
	shown := maps.Clone(step)
	delete(shown, "generic")
	shown["type"], shown[field] = "CORTEX_STEP_TYPE_"+stepType, body
	return desktopTrajectory236(t, shown)
}

func TestDesktop236FailedReadRanges(t *testing.T) {
	const path = "/fixture/document"
	for _, tc := range []struct {
		name, errorText string
		start, end      int
		offset          int
		render          bool
	}{
		{"oversize", `cannot read "/fixture/document": file size (121372313 bytes / 115.7 MB) exceeds the 100 MB limit`, 1, 100, 0, true},
		{"past end", "invalid ByteOffset: offset 20000 is beyond the content length (40 bytes) of lines 1-1", 1, 1, 20000, true},
		{"inverted", "invalid line range: StartLine 90 is greater than EndLine 70", 90, 70, 0, false},
		{"protected", `permission check failed for read_file "/fixture/document": Permission denied for read_file(/fixture/document). Matches hardcoded system protection boundary rule.`, 1, 100, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"Path": path, "StartLine": tc.start, "EndLine": tc.end}
			if tc.offset != 0 {
				args["ByteOffset"] = tc.offset
			}
			step, generic := desktopTool236(t, "read_file", "ERROR", args, "PENDING", "RUNNING", "ERROR")
			step["error"] = map[string]string{"shortError": tc.errorText, "fullError": tc.errorText}
			if tc.render {
				generic["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "Read failed"}}
			} else if tc.name == "inverted" {
				generic["result"] = map[string]any{}
			}
			raw := desktopTrajectory236(t, step)
			presentation := map[string]any{"absolutePathUri": "file://" + path, "startLine": tc.start - 1, "endLine": tc.end - 1}
			shown := desktopPresentation236(t, step, "VIEW_FILE", "viewFile", presentation)
			source := options145Snapshot(t, raw)
			require1216(t, source, raw, shown, Verified)
			presentation["endLine"] = tc.end
			require1216(t, source, raw, desktopPresentation236(t, step, "VIEW_FILE", "viewFile", presentation), Incomplete)
		})
	}
}

func TestDesktop236CommandWaitAndRejection(t *testing.T) {
	const command = "echo fixture"
	args := map[string]any{"BypassSandbox": true, "CommandLine": command, "WaitMsBeforeAsync": 10000, "NotificationTimeoutSeconds": 600, "toolSummary": "Print fixture"}
	step, generic := desktopTool236(t, "run_command", "DONE", args, "PENDING", "RUNNING", "DONE")
	step["metadata"].(map[string]any)["preToolHookResults"] = []map[string]string{{"decision": "auto_approve", "reason": "Fixture rule"}}
	generic["result"] = map[string]any{"result": "fixture output", "payload": map[string]string{
		"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": "/fixture", "shellName": "bash",
	}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{
		"commandLine": command, "proposedCommandLine": command, "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": "10000", "blocking": true, "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"},
	})
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `"waitMsBeforeAsync":"10000"`, `"waitMsBeforeAsync":"5000"`), Incomplete)

	rejected, _ := desktopTool236(t, "run_command", "INVALID", args, "PENDING", "INVALID")
	const failure = "invalid arguments:\n- additional properties 'BypassSandbox' not allowed"
	rejected["error"] = map[string]string{"shortError": failure, "fullError": failure}
	raw = desktopTrajectory236(t, rejected)
	require1216(t, options145Snapshot(t, raw), raw, raw, Verified)
}

func desktopSavedCommandApproval(t *testing.T, wait int, bypass bool) (map[string]any, map[string]any) {
	t.Helper()
	const (
		command = "echo fixture"
		pattern = "echo *"
		reason  = "Fixture approval required"
	)
	args := map[string]any{"CommandLine": command, "WaitMsBeforeAsync": wait, "toolSummary": "Print fixture"}
	if bypass {
		args["BypassSandbox"] = true
	}
	step, generic := desktopTool236(t, "run_command", "DONE", args, "PENDING", "RUNNING", "WAITING", "RUNNING", "DONE")
	meta := step["metadata"].(map[string]any)
	meta["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "fixture", "stepIndex": 4}
	meta["preToolHookResults"] = []map[string]string{{"decision": "ask", "reason": reason}}
	step["permissions"] = map[string]any{"permissionGrants": []map[string]any{{
		"allow": true, "action": "command", "target": pattern, "scope": "PERMISSION_SCOPE_GLOBAL",
		"resource": map[string]string{"action": "command", "target": pattern},
	}}}
	step["completedInteractions"] = []map[string]any{{
		"request": map[string]any{"permission": map[string]any{
			"resource":          map[string]string{"action": "command", "target": command},
			"actionDescription": "Run fixture", "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"},
			"persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED", "suggestedPersistPattern": pattern,
			"shellName": "bash", "reason": reason,
		}},
		"response": map[string]any{"trajectoryId": "fixture", "stepIndex": 4, "permission": map[string]any{
			"allow": true, "scope": "PERMISSION_SCOPE_GLOBAL",
			"persistGrants": map[string][]string{"allow": {"command(" + pattern + ")"}},
		}},
	}}
	generic["result"] = map[string]any{"result": "fixture output", "payload": map[string]string{
		"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": "/fixture", "shellName": "bash",
	}}
	body := map[string]any{
		"commandLine": command, "proposedCommandLine": command, "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": strconv.Itoa(wait), "blocking": true, "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"},
	}
	return step, body
}

func TestDesktop236SavedCommandApprovalRequiresWait(t *testing.T) {
	step, body := desktopSavedCommandApproval(t, 5000, true)
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body)
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	offline, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, source, raw, string(offline), Verified)

	body["waitMsBeforeAsync"] = "10000"
	require1216(t, source, raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body), Incomplete)
	delete(body, "waitMsBeforeAsync")
	require1216(t, source, raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body), Incomplete)
}

func TestDesktop236SavedCommandApprovalRefusesUnqualifiedShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		wait   int
		bypass bool
	}{
		{"unobserved wait", 2000, true},
		{"no bypass", 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, body := desktopSavedCommandApproval(t, tc.wait, tc.bypass)
			raw := desktopTrajectory236(t, step)
			source := options145Snapshot(t, raw)
			require1216(t, source, raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body), Unknown)
			delete(body, "waitMsBeforeAsync")
			require1216(t, source, raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body), Unknown)
			if _, err := source.OfflineJSON(); err == nil {
				t.Fatal("an unqualified remembered approval acquired an offline presentation")
			}
		})
	}
}

func TestDesktop236CanceledBackgroundAndTimedCommands(t *testing.T) {
	const command = "echo fixture"
	args := map[string]any{"BypassSandbox": true, "CommandLine": command, "WaitMsBeforeAsync": 10000, "NotificationTimeoutSeconds": 600, "toolSummary": "Print fixture"}
	step, generic := desktopTool236(t, "run_command", "CANCELED", args, "PENDING", "RUNNING", "CANCELED")
	step["metadata"].(map[string]any)["preToolHookResults"] = []map[string]string{{"decision": "auto_approve", "reason": "Fixture rule"}}
	step["taskDetails"] = map[string]string{"id": "fixture/task-1", "movedToBackgroundAt": "2026-01-01T00:00:00Z"}
	generic["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "Command canceled"}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{
		"commandLine": command, "proposedCommandLine": command, "combinedOutput": map[string]any{},
	})
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `"proposedCommandLine":"echo fixture"`, `"proposedCommandLine":"echo changed"`), Incomplete)

	delete(args, "BypassSandbox")
	step, generic = desktopTool236(t, "run_command", "CANCELED", args, "PENDING", "RUNNING", "CANCELED")
	generic["result"] = map[string]any{"result": "fixture output", "payload": map[string]any{
		"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": "/fixture", "shellName": "bash", "exitCode": -1,
	}}
	raw = desktopTrajectory236(t, step)
	shown = desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{
		"commandLine": command, "proposedCommandLine": command, "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": "10000", "blocking": true, "exitCode": -1, "combinedOutput": map[string]string{"full": "fixture output"},
	})
	source = options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `"exitCode":-1`, `"exitCode":0`), Incomplete)
}

func TestDesktop236SearchDomain(t *testing.T) {
	raw := mutateJSON158(t, search1518Full, func(step map[string]any) {
		step["metadata"].(map[string]any)["toolSource"] = "CORTEX_COMPONENT_SOURCE_BUILTIN"
		setArgument(step, "domain", "example.org", json.RawMessage(`"example.org"`))
		result := step["generic"].(map[string]any)["result"].(map[string]any)
		result["payload"].(map[string]any)["domain"] = "example.org"
		render := result["stepRenderInfo"].(map[string]any)
		render["titleParts"] = []map[string]string{{"text": "example.org"}, {"text": "for"}, {"text": "fixture query"}}
	})
	shown := mutateJSON158(t, search1518Shown, func(step map[string]any) {
		meta := step["metadata"].(map[string]any)
		meta["toolSource"] = "CORTEX_COMPONENT_SOURCE_BUILTIN"
		meta["toolCall"].(map[string]any)["argumentsJson"] = `{"domain":"example.org","query":"fixture query"}`
		step["searchWeb"].(map[string]any)["domain"] = "example.org"
	})
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	changed := mutateJSON158(t, shown, func(step map[string]any) {
		delete(step["searchWeb"].(map[string]any), "domain")
	})
	require1216(t, source, raw, changed, Incomplete)
	unqualified := mutateJSON158(t, raw, func(step map[string]any) {
		setArgument(step, "toolSummary", "Searching", json.RawMessage(`"Searching"`))
	})
	unqualifiedSource := options145Snapshot(t, unqualified)
	require1216(t, unqualifiedSource, unqualified, shown, Unknown)
	if _, err := unqualifiedSource.OfflineJSON(); err == nil {
		t.Fatal("domain-filtered search with unqualified arguments accepted for offline export")
	}
}

func TestDesktop236TimerAndSubagents(t *testing.T) {
	for _, tc := range []struct {
		name, tool, payloadType, body, changedKey string
		args, payload                             map[string]any
		presentedMetadata                         map[string]string
	}{
		{"timer already finished", "schedule", "Schedule",
			"Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:01Z\nWait cancelled (task fixture/task-1 has already finished).",
			"cancelled_by",
			map[string]any{"DurationSeconds": 120, "Prompt": "Fixture timer", "TimerCondition": "fixture/task-1"},
			map[string]any{"mode": "timer", "outcome": "cancelled_early", "cancelledBy": "fixture/task-1"},
			map[string]string{"mode": "timer", "outcome": "cancelled_early", "cancelled_by": "fixture/task-1"}},
		{"kill all three children", "manage_subagents", "ManageSubagents", "Stopped three children", "killed_conversation_ids",
			map[string]any{"Action": "kill_all"},
			map[string]any{"action": "kill_all", "conversationIds": []string{"one", "two", "three"},
				"subagents": []map[string]string{{"conversationId": "one"}, {"conversationId": "two"}, {"conversationId": "three"}}},
			map[string]string{"action": "kill_all", "conversation_ids": "one,two,three", "killed_conversation_ids": `["one","two","three"]`}},
		{"kill all with none running", "manage_subagents", "ManageSubagents", "No active subagents to kill.", "action",
			map[string]any{"Action": "kill_all"}, map[string]any{"action": "kill_all"}, map[string]string{"action": "kill_all"}},
		{"kill all two children", "manage_subagents", "ManageSubagents", "Stopped two children", "killed_conversation_ids",
			map[string]any{"Action": "kill_all"},
			map[string]any{"action": "kill_all", "conversationIds": []string{"one", "two"},
				"subagents": []map[string]string{{"conversationId": "one"}, {"conversationId": "two"}}},
			map[string]string{"action": "kill_all", "conversation_ids": "one,two", "killed_conversation_ids": `["one","two"]`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, generic := desktopTool236(t, tc.tool, "DONE", tc.args, "PENDING", "RUNNING", "DONE")
			tc.payload["@type"] = "type.googleapis.com/exa.cortex.core.tools." + tc.payloadType
			result := map[string]any{"result": tc.body, "payload": tc.payload}
			generic["result"] = result
			raw := desktopTrajectory236(t, step)
			result["metadata"] = tc.presentedMetadata
			source := options145Snapshot(t, raw)
			require1216(t, source, raw, desktopTrajectory236(t, step), Verified)
			delete(tc.presentedMetadata, tc.changedKey)
			require1216(t, source, raw, desktopTrajectory236(t, step), Incomplete)
			if ids, _ := tc.payload["conversationIds"].([]string); len(ids) > 1 {
				// Only the built-in tool was seen stopping several children.
				bad := mutateJSON158(t, raw, func(step map[string]any) { delete(step["metadata"].(map[string]any), "toolSource") })
				require1216(t, options145Snapshot(t, bad), bad, bad, Unknown)
			}
		})
	}
}

func TestDesktop236SkillArgumentHint(t *testing.T) {
	raw, shown := skill150Pair("Showing lines 1-5 of 8\n1: ---\n2: name: sample\n3: description: A sample skill.\n4: argument-hint: \"file path\"\n5: ---")
	shown = replace1216(t, shown, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"sample","description":"A sample skill."},`)
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `"name":"sample"`, `"name":"other"`), Incomplete)
}

func TestDesktop236SubagentDefinitionDefaults(t *testing.T) {
	raw, shown := tools158Pair(t, "define")
	rewrite := func(doc string) string {
		return mutateJSON158(t, doc, func(step map[string]any) {
			meta := step["metadata"].(map[string]any)
			meta["toolSource"] = "CORTEX_COMPONENT_SOURCE_BUILTIN"
			call := meta["toolCall"].(map[string]any)
			call["argumentsJson"] = `{"Description":"Greets users","EnableWriteTools":true,"Name":"helper","SystemPrompt":"Say hello politely"}`
			args := step["generic"].(map[string]any)["args"].(map[string]any)
			delete(args, "EnableMCPTools")
			delete(args, "EnableSubagentTools")
			args["EnableWriteTools"] = "true"
			if definition, ok := args["definition"].(string); ok {
				args["definition"] = strings.Replace(definition, `"enable_write_tools":false`, `"enable_write_tools":true`, 1)
			}
		})
	}
	raw, shown = rewrite(raw), rewrite(shown)
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, shown, Verified)
	require1216(t, source, raw, replace1216(t, shown, `enable_mcp_tools\":false`, `enable_mcp_tools\":true`), Incomplete)
}
