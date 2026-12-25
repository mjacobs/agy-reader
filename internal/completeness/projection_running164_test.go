package completeness

import "testing"

// Synthetic values follow two agy 1.6.4 commands, one allowed by a PreToolUse
// hook, each captured before and after it moved to the background. Full and
// default RPC returned the same generic step every time.
func TestRunningTimedCommand164(t *testing.T) {
	const task = `"taskDetails":{"description":"sleep 40","id":"fixture/task-2","logUri":"file:///fixture/task-2.log","movedToBackgroundAt":"2026-01-01T00:00:10Z","title":"Sleep"},`
	const hook = `"preToolHookResults":[{"decision":"allow"}],`
	args := func(extra string) map[string]any {
		m := map[string]any{"CommandLine": "sleep 40", "NotificationTimeoutSeconds": 60, "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep"}
		if extra != "" {
			m[extra] = extra == "BypassSandbox"
		}
		return m
	}
	build := func(extra string, hooked, moved bool) string {
		step, g := desktopTool236(t, "run_command", "RUNNING", args(extra), "PENDING", "RUNNING")
		delete(step["metadata"].(map[string]any), "completedAt")
		g["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Running", "icon": "terminal",
			"contentBlocks": []any{map[string]any{"terminal": map[string]string{"command": "sleep 40", "cwd": "/fixture"}}}}}
		raw := desktopTrajectory236(t, step)
		if hooked {
			raw = replace1216(t, raw, `"toolCall":{`, hook+`"toolCall":{`)
		}
		if moved {
			raw = replace1216(t, raw, `"type":"CORTEX_STEP_TYPE_GENERIC"`, task+`"type":"CORTEX_STEP_TYPE_GENERIC"`)
		}
		return raw
	}
	for name, tc := range map[string]struct{ hooked, moved bool }{
		"early": {}, "background": {moved: true}, "early after a hook": {hooked: true}, "background after a hook": {hooked: true, moved: true},
	} {
		t.Run(name, func(t *testing.T) {
			raw := build("", tc.hooked, tc.moved)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, raw)
			require1216(t, s, raw, replace1216(t, raw, `"command":"sleep 40"`, `"command":"sleep 41"`), Incomplete)
			if !tc.moved {
				// The RPC may answer just after the move, when the source is older.
				require1216(t, s, raw, build("", tc.hooked, true), Incomplete)
			}
			changes := [][2]string{
				{`"toolCall":{`, `"completedAt":"2026-01-01T00:00:01Z","toolCall":{`},
				{`"stepRenderInfo":{`, `"result":"partial","stepRenderInfo":{`},
				{`{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},`, ``},
				{`"NotificationTimeoutSeconds":"60"`, `"NotificationTimeoutSeconds":"61"`},
				{`CORTEX_COMPONENT_SOURCE_BUILTIN`, `CORTEX_COMPONENT_SOURCE_CUSTOMIZATION`},
				{`"type":"CORTEX_STEP_TYPE_GENERIC"`, `"permissions":{"permissionGrants":[{"allow":true}]},"type":"CORTEX_STEP_TYPE_GENERIC"`},
				{`"status":"CORTEX_STEP_STATUS_RUNNING"`, `"status":"CORTEX_STEP_STATUS_PENDING"`},
			}
			if tc.hooked {
				changes = append(changes,
					[2]string{`"decision":"allow"`, `"decision":"deny"`},
					[2]string{`"decision":"allow"`, `"decision":"allow","reason":"fixture"`},
					[2]string{`[{"decision":"allow"}]`, `[{"decision":"allow"},{"decision":"allow"}]`})
			}
			if !tc.moved || tc.hooked {
				changes = append(changes, [2]string{`"status":"CORTEX_STEP_STATUS_RUNNING"`, `"status":"CORTEX_STEP_STATUS_CANCELED"`})
			}
			for _, change := range changes {
				bad := replace1216(t, raw, change[0], change[1])
				require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
			}
			for _, extra := range []string{"IsDaemon", "BypassSandbox"} {
				if extra == "BypassSandbox" && tc.moved && !tc.hooked {
					continue // accepted since agy 1.5.31
				}
				bad := build(extra, tc.hooked, tc.moved)
				require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
			}
		})
	}
}
