package completeness

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

// agy 1.6.4 lets subagents nest five deep. A deeper call fails before a
// subagent is proposed, so the saved step has no result.
func TestFailedInvoke164(t *testing.T) {
	const msg = "maximum subagent nesting depth (5) exceeded"
	base := map[string]any{"TypeName": "self", "Role": "reader", "Prompt": "Read it"}
	for name, extra := range map[string]map[string]any{
		"plain":     {},
		"workspace": {"Workspace": "inherit", "Model": "sample"},
	} {
		t.Run(name, func(t *testing.T) {
			args := maps.Clone(base)
			maps.Copy(args, extra)
			step, _ := desktopTool236(t, "invoke_subagent", "ERROR", args, "PENDING", "RUNNING", "ERROR")
			step["error"] = map[string]string{"shortError": msg, "fullError": msg}
			raw := desktopTrajectory236(t, step)
			shown := desktopPresentation236(t, step, "INVOKE_SUBAGENT", "invokeSubagent", map[string]any{})
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			options145RequireBoth(t, s, raw, replace1216(t, raw, `"shortError":"maximum`, `"shortError":"minimum`))
			require1216(t, s, raw, replace1216(t, shown, `"shortError":"maximum`, `"shortError":"minimum`), Incomplete)
			require1216(t, s, raw, replace1216(t, shown, `"invokeSubagent":{}`, `"invokeSubagent":{"subagents":[{"role":"reader"}]}`), Incomplete)
			for _, change := range [][2]string{
				{`"Role":"reader"`, `"Role":"other"`},
				{`"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"`, `"updatedStatus":"CORTEX_STEP_STATUS_WAITING"`},
				{`"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN"`, `"toolSource":"CORTEX_COMPONENT_SOURCE_UNSPECIFIED"`},
				{`"generic":{`, `"generic":{"result":{"result":"extra"},`},
			} {
				bad := replace1216(t, raw, change[0], change[1])
				require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
			}
		})
	}
}

func TestHeadlessMarker164(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{"sourceMetadata":{"cliInvocationMode":"CLI_INVOCATION_MODE_PRINT"}},"steps":[]}`
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, strings.Replace(raw, "MODE_PRINT", "MODE_STREAM_JSON", 1))
	options145RequireBoth(t, s, raw, `{"cascadeId":"fixture","metadata":{"sourceMetadata":{}},"steps":[]}`)
	if _, err := decode("exa.cortex_pb.SourceMetadata", options145Varint(11, 2)); err != nil {
		t.Fatalf("stream-json marker: %v", err)
	}
	if _, err := decode("exa.cortex_pb.SourceMetadata", options145Varint(11, 9)); err == nil {
		t.Fatal("accepted an undeclared invocation mode")
	}
	// agy 1.6.4 also declares these, but no saved conversation had them.
	if _, err := decode("exa.codeium_common_pb.ModelFeatures", options145Varint(34, 1)); err == nil {
		t.Fatal("accepted the unobserved media generation flag")
	}
	if _, err := decode("exa.cortex_pb.TrajectoryConversionConfig", bytesField(25)); err == nil {
		t.Fatal("accepted the unobserved key-value block setting")
	}
}

// A model whose read_file has no media options sent one anyway.
func TestRejectedReadOption164(t *testing.T) {
	const msg = "invalid arguments:\n- additional properties 'VideoOptions' not allowed"
	step, _ := desktopTool236(t, "read_file", "INVALID", map[string]any{"Path": "/fixture/a.mp4", "VideoOptions": map[string]any{"StartTime": 6000}}, "PENDING", "INVALID")
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	raw := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, strings.ReplaceAll(raw, "a.mp4", "b.mp4"))
	// The tool never read the option, so the model may have sent any type.
	step, _ = desktopTool236(t, "read_file", "INVALID", map[string]any{"Path": "/fixture/a.mp4", "VideoOptions": "first second"}, "PENDING", "INVALID")
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	text := desktopTrajectory236(t, step)
	requireOfflineMatchesRPC(t, snapshot1216(t, text), text, text)
	// A read that ran and failed keeps the type check.
	step, _ = desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": "/fixture/a.mp4", "VideoOptions": "first second"}, "PENDING", "RUNNING", "ERROR")
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	ran := desktopTrajectory236(t, step)
	view := desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file:///fixture/a.mp4"})
	require1216(t, snapshot1216(t, ran), ran, view, Unknown)
	for _, change := range [][2]string{
		{`"shortError":"invalid arguments:\n- additional properties 'VideoOptions'`, `"shortError":"invalid arguments:\n- additional properties 'AudioOptions'`},
		{`"VideoOptions":"{`, `"AudioOptions":"{`},
		{`"status":"CORTEX_STEP_STATUS_INVALID"`, `"status":"CORTEX_STEP_STATUS_ERROR"`},
		{`"updatedStatus":"CORTEX_STEP_STATUS_PENDING"`, `"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"`},
		{`"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN"`, `"toolSource":"CORTEX_COMPONENT_SOURCE_UNSPECIFIED"`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
	}
}

// agy 1.6.4 refuses a window that starts past the end of a clip, which saves
// render information, or after its own end, which saves no result.
func TestFailedMediaWindow164(t *testing.T) {
	const path = "/fixture/a.wav"
	for name, tc := range map[string]struct {
		msg      string
		rendered bool
	}{
		"past the end": {"model output error: invalid tool call error (invalid_args) resolving the AudioOptions time range: start (3000) is past the end (3000)", true},
		"inverted":     {"AudioOptions.StartTime (3000 ms) must be strictly less than AudioOptions.EndTime (1000 ms)", false},
	} {
		t.Run(name, func(t *testing.T) {
			step, g := desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": path, "AudioOptions": map[string]any{"StartTime": 3000}}, "PENDING", "RUNNING", "ERROR")
			step["error"] = map[string]string{"shortError": tc.msg, "fullError": tc.msg}
			if tc.rendered {
				g["result"] = map[string]any{"stepRenderInfo": map[string]any{"titleParts": []any{map[string]any{"file": map[string]string{"uri": "file://" + path}}}}}
			}
			raw := desktopTrajectory236(t, step)
			shown := desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + path})
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			require1216(t, s, raw, strings.Replace(shown, "file://"+path, "file:///fixture/b.wav", 1), Incomplete)
			bad := replace1216(t, raw, `"shortError":"`, `"shortError":"other `)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
}

func TestFailedWorkbookOptions164(t *testing.T) {
	const path = "/fixture/missing.xlsx"
	for _, tc := range []struct {
		options any
		want    State
	}{{map[string]any{"SheetIndex": 1, "VisibleCells": "A1:B3"}, Verified}, {`{"SheetIndex":1,"VisibleCells":"A1:B3"}`, Unknown}} {
		step, g := desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": path, "SpreadsheetOptions": tc.options}, "PENDING", "RUNNING", "ERROR")
		step["error"] = map[string]string{"shortError": missingFileError, "fullError": missingFileError}
		g["result"] = map[string]any{"stepRenderInfo": map[string]any{"titleParts": []any{map[string]any{"file": map[string]string{"uri": "file://" + path}}}}}
		raw := desktopTrajectory236(t, step)
		require1216(t, snapshot1216(t, raw), raw, desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + path}), tc.want)
	}
}

// A Git hook refused the worktree of a subagent agy had already proposed.
func TestFailedSubagentWorktree164(t *testing.T) {
	const msg = "failed to resolve workspace URIs for subagent: failed to create git worktree for subagent branch: git worktree post-checkout hook failed: no"
	step, g := desktopTool236(t, "invoke_subagent", "ERROR", map[string]any{"TypeName": "self", "Role": "reader", "Prompt": "Read it", "Workspace": "branch"}, "PENDING", "RUNNING", "ERROR")
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	subs := []any{map[string]any{"typeName": "self", "role": "reader", "initialPrompt": "Read it", "branch": "subagent-reader-1", "modelOption": "inherit"}}
	g["result"] = map[string]any{"stepRenderInfo": map[string]string{"titlePrefix": "Started"}, "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.InvokeSubagent", "subagents": subs}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "INVOKE_SUBAGENT", "invokeSubagent", map[string]any{"subagents": subs})
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, replace1216(t, shown, "subagent-reader-1", "subagent-reader-2"), Incomplete)
	for _, change := range [][2]string{
		{`"initialPrompt":"Read it"`, `"initialPrompt":"Other"`},
		{`"branch":"subagent-reader-1",`, ``},
		{`"Workspace":"branch"`, `"Workspace":"inherit"`},
		{`"shortError":"failed`, `"shortError":"other`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}
}

type question164 struct {
	hooked, waited bool
	responses      []any // nil for a headless run
	text           string
}

func (q question164) pair(t *testing.T) (raw, shown string) {
	t.Helper()
	asked := []any{
		map[string]any{"question": "First?", "options": []any{map[string]any{"id": "1", "text": "apples"}, map[string]any{"id": "2", "text": "pears"}}},
		map[string]any{"question": "Extras?", "isMultiSelect": true, "options": []any{map[string]any{"id": "1", "text": "label"}}},
	}
	history := []string{"PENDING", "RUNNING"}
	if q.waited {
		history = append(history, "WAITING", "RUNNING")
		if q.hooked {
			history = append(history, "WAITING", "RUNNING")
		}
	}
	args := map[string]any{"questions": []any{
		map[string]any{"question": "First?", "options": []string{"apples", "pears"}, "is_multi_select": false},
		map[string]any{"question": "Extras?", "options": []string{"label"}, "is_multi_select": true},
	}}
	step, g := desktopTool236(t, "ask_question", "DONE", args, append(history, "DONE")...)
	metadata := step["metadata"].(map[string]any)
	metadata["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "run", "stepIndex": 2}
	reply, payload := map[string]any{}, asked
	if q.responses != nil {
		reply["responses"], payload = q.responses, q.responses
	}
	done := []any{map[string]any{"request": map[string]any{"askQuestion": map[string]any{"questions": asked}},
		"response": map[string]any{"trajectoryId": "run", "stepIndex": 2, "askQuestion": reply}}}
	if q.hooked {
		resource := map[string]string{"action": "custom", "target": "tool:ask_question"}
		metadata["preToolHookResults"] = []any{map[string]string{"decision": "ask", "reason": "check"}}
		step["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "action": "custom", "target": "tool:ask_question",
			"resource": map[string]string{"action": "custom", "target": "hook(tool:ask_question"}}}}
		done = append([]any{map[string]any{
			"request":  map[string]any{"permission": map[string]any{"resource": resource, "reason": "check"}},
			"response": map[string]any{"trajectoryId": "run", "stepIndex": 2, "permission": map[string]any{"allow": true}}}}, done...)
	}
	step["completedInteractions"] = done
	g["result"] = map[string]any{"result": q.text, "fullOutputUri": "file:///fixture/output.txt",
		"payload": map[string]any{"@type": questionPayload2401, "questions": payload}}
	return desktopTrajectory236(t, step), desktopPresentation236(t, step, "ASK_QUESTION", "askQuestion", map[string]any{"questions": payload})
}

func TestQuestion164(t *testing.T) {
	var picked []any
	if err := json.Unmarshal([]byte(`[{"question":"First?","options":[{"id":"1","text":"apples"},{"id":"2","text":"pears"}],"selectedOptionIds":["1"]},
		{"question":"Extras?","isMultiSelect":true,"options":[{"id":"1","text":"label"}]}]`), &picked); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]question164{
		"headless":              {text: "A1: \nA2: "},
		"headless after a hook": {hooked: true, text: "A1: \nA2: "},
		"no extras chosen":      {waited: true, responses: picked, text: "A1: apples\nA2: "},
		"after a hook":          {hooked: true, waited: true, responses: picked, text: "A1: apples\nA2: "},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := q.pair(t)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			changes := [][2]string{{`"result":"A1: `, `"result":"A1: pears`}, {`"fullOutputUri":"file:///`, `"fullOutputUri":"http:///`}}
			if q.hooked {
				require1216(t, s, raw, replace1216(t, shown, `"reason":"check","resource"`, `"reason":"other","resource"`), Incomplete)
				changes = append(changes,
					[2]string{`"preToolHookResults":[{"decision":"ask","reason":"check"}],`, ``},
					[2]string{`"decision":"ask"`, `"decision":"deny"`},
					[2]string{`"decision":"ask","reason":"check"}`, `"decision":"ask","reason":"check"},{"decision":"deny","reason":"no"}`},
					[2]string{`"permission":{"allow":true}`, `"permission":{}`},
					[2]string{`"resource":{"action":"custom","target":"tool:ask_question"}`, `"resource":{"action":"custom","target":"tool:run_command"}`})
			}
			for _, change := range changes {
				bad := replace1216(t, raw, change[0], change[1])
				require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
			}
		})
	}
	// A question the user could answer is not finished by an empty reply.
	raw, shown := question164{waited: true, text: "A1: \nA2: "}.pair(t)
	require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
}

// The user approved the visit, but no window showed the conversation.
func TestWebviewNoWindow164(t *testing.T) {
	const msg = "webview_browser script request failed: " + webviewNoWindow2401
	step, g := desktopTool236(t, "webview_browser", "ERROR", map[string]any{"intention": "Open", "observation": "Start", "script": "return 1"},
		"PENDING", "RUNNING", "WAITING", "RUNNING", "ERROR")
	step["metadata"].(map[string]any)["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "run", "stepIndex": 2}
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	resource := map[string]string{"action": "execute_url", "target": "127.0.0.1:80"}
	step["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "scope": "PERMISSION_SCOPE_ONCE",
		"action": "execute_url", "target": "127.0.0.1:80", "resource": resource}}}
	step["completedInteractions"] = []any{map[string]any{
		"request":  map[string]any{"permission": map[string]any{"resource": resource, "reason": "Open", "triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}}},
		"response": map[string]any{"trajectoryId": "run", "stepIndex": 2, "permission": map[string]any{"allow": true, "scope": "PERMISSION_SCOPE_ONCE"}}}}
	g["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Running browser action"}}
	raw := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, replace1216(t, raw, `"script":"return 1"`, `"script":"return 2"`))
	for _, change := range [][2]string{
		{`"shortError":"webview`, `"shortError":"other`},
		{`"permission":{"allow":true,`, `"permission":{`},
		{`"trajectoryId":"run"}}],`, `"trajectoryId":"other"}}],`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
	}
}

func TestHookAllowedCommand164(t *testing.T) {
	step, g := desktopTool236(t, "run_command", "DONE", map[string]any{"CommandLine": "echo hi", "NotificationTimeoutSeconds": 30, "WaitMsBeforeAsync": 500, "toolSummary": "Say hi"},
		"PENDING", "RUNNING", "DONE")
	metadata := step["metadata"].(map[string]any)
	metadata["completedAt"] = "2026-01-01T00:00:01Z"
	metadata["preToolHookResults"] = []any{map[string]string{"decision": "allow"}}
	step["taskDetails"] = map[string]string{"id": "fixture/task-2", "movedToBackgroundAt": "2026-01-01T00:00:00Z"}
	g["result"] = map[string]any{"result": "hi", "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand",
		"commandLine": "echo hi", "cwd": "/fixture", "shellName": "bash", "exitCode": 0}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{"commandLine": "echo hi", "proposedCommandLine": "echo hi",
		"cwd": "/fixture", "shellName": "bash", "exitCode": 0, "waitMsBeforeAsync": "500", "combinedOutput": map[string]string{"full": "hi"}})
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	for _, hooks := range []string{`[{"decision":"deny"}]`, `[{"decision":"allow"},{"decision":"allow"}]`} {
		bad := replace1216(t, raw, `[{"decision":"allow"}]`, hooks)
		require1216(t, snapshot1216(t, bad), bad, replace1216(t, shown, `[{"decision":"allow"}]`, hooks), Unknown)
	}
}
