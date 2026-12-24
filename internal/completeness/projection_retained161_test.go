package completeness

import (
	"strings"
	"testing"
)

func TestRetained161Cleared(t *testing.T) {
	for _, tool := range []string{"invoke_subagent", "edit_file", "write_file", "search_web", "enter_plan_mode", "exit_plan_mode"} {
		t.Run(tool, func(t *testing.T) {
			step, g := desktopTool236(t, tool, "CLEARED", nil)
			call := step["metadata"].(map[string]any)["toolCall"].(map[string]string)
			delete(call, "argumentsJson")
			delete(g, "args")
			plan := tool == "enter_plan_mode" || tool == "exit_plan_mode"
			if plan {
				delete(step, "generic")
			} else {
				g["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "Cleared"}}
			}
			raw := desktopTrajectory236(t, step)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, raw)
			options145RequireBoth(t, s, raw, replace1216(t, raw, `"id":"fixture"`, `"id":"other"`))
			if plan {
				step["generic"] = g
			} else {
				g["args"] = map[string]string{"Path": "/unexpected"}
			}
			bad := desktopTrajectory236(t, step)
			require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
			bad = replace1216(t, raw, `"name":"`+tool+`"`, `"name":"future_tool"`)
			require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
		})
	}
}

func TestRetained161FailedInvoke(t *testing.T) {
	step, g := desktopTool236(t, "invoke_subagent", "ERROR", map[string]any{"TypeName": "sample", "Model": "sample", "Role": "reader", "Prompt": "Read it"}, "PENDING", "RUNNING", "ERROR")
	const msg = `subagent "sample" not found or not allowed to be invoked`
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	subs := []any{map[string]any{"typeName": "sample", "role": "reader", "initialPrompt": "Read it", "inherit": true}}
	g["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "Failed"}, "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.InvokeSubagent", "subagents": subs}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "INVOKE_SUBAGENT", "invokeSubagent", map[string]any{"subagents": subs})
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, replace1216(t, shown, "Read it", "Other"), Incomplete)
	// Any error is kept, as long as both saved copies agree (failedinvoke164).
	other := strings.ReplaceAll(raw, "not found", "missing")
	require1216(t, snapshot1216(t, other), other, strings.ReplaceAll(shown, "not found", "missing"), Verified)
	for _, change := range [][2]string{
		{`"shortError":"subagent`, `"shortError":"other`}, {`"initialPrompt":"Read it"`, `"initialPrompt":"Other"`}, {`"inherit":true`, `"inherit":false`},
		{`"Role":"reader"`, `"Role":"other"`}, {`"stepRenderInfo":`, `"result":"other","stepRenderInfo":`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}
}

func TestRetained161OffsetWithoutEnd(t *testing.T) {
	const path = "/fixture/text"
	step, g := desktopTool236(t, "read_file", "ERROR", map[string]any{"Path": path, "StartLine": 12, "ByteOffset": 80}, "PENDING", "RUNNING", "ERROR")
	const msg = "invalid ByteOffset: offset 80 is beyond the content length (40 bytes) of lines 12-17"
	step["error"] = map[string]string{"shortError": msg, "fullError": msg}
	g["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "Read failed"}}
	raw := desktopTrajectory236(t, step)
	shown := desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + path, "startLine": 11})
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, replace1216(t, shown, `"startLine":11`, `"startLine":11,"endLine":16`), Incomplete)
	for _, change := range [][2]string{
		{"offset 80", "offset 81"}, {"40 bytes", "80 bytes"}, {"12-17", "13-17"}, {"12-17", "12-11"}, {"12-17", "12-17 extra"},
		{"12-17", "12-4294967297"}, {`"ByteOffset":"80"`, `"ByteOffset":"81"`}, {`ByteOffset\":80`, `ByteOffset\":\"80\"`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}
}

func TestRetained161CancelledTimer(t *testing.T) {
	step, g := desktopTool236(t, "schedule", "DONE", map[string]any{"DurationSeconds": 90, "Prompt": "Wait"}, "PENDING", "RUNNING", "DONE")
	meta := step["metadata"].(map[string]any)
	meta["startedAt"] = "2026-01-01T00:00:00Z"
	meta["completedAt"] = "2026-01-01T00:01:22Z"
	step["taskDetails"] = map[string]string{"id": "fixture/task-1", "movedToBackgroundAt": "2026-01-01T00:00:02Z"}
	result := map[string]any{"result": "Duration: 1m22s\nWait cancelled.", "fullOutputUri": "file:///fixture/output", "stepRenderInfo": map[string]string{"title": "Timed"},
		"payload": map[string]string{"@type": "type.googleapis.com/exa.cortex.core.tools.Schedule", "mode": "timer", "outcome": "cancelled"}}
	g["result"] = result
	raw := desktopTrajectory236(t, step)
	result["metadata"] = map[string]string{"mode": "timer", "outcome": "cancelled"}
	shown := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, raw, Incomplete)
	require1216(t, s, replace1216(t, raw, "Wait cancelled.", "Other"), shown, Incomplete)
	for _, change := range [][2]string{
		{"1m22s", "1m10s"}, {"Wait cancelled.", "Other"}, {`Duration: 1m22s\n`, ""},
		{`"outcome":"cancelled"`, `"outcome":"cancelled_early"`},
		{`"fullOutputUri":"file:///fixture/output",`, ""}, {"CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_PENDING"},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}
}
