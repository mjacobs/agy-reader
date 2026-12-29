package completeness

import (
	"maps"
	"path"
	"strconv"
	"strings"
	"testing"
)

// Interactive agy 1.6.5 sessions recorded every form below, with a Claude and a
// Gemini model: "No" at the prompt of an edit, a new file, an overwrite, a read and
// a command, Escape at a prompt, and the other calls of a turn that ended this way.

func stoppedCalls165() (files, commands, others []refused165) {
	for _, c := range fileCalls165("/fixture/a b.txt", "file:///fixture/a b.txt") {
		if c.name != "lines out of order" {
			files = append(files, c)
		}
	}
	for _, c := range deniedCalls165() {
		switch c.tool {
		case "run_command":
			commands = append(commands, c)
		case "read_file", "edit_file", "write_file", "swarm":
		default:
			others = append(others, c)
		}
	}
	return files, commands, others
}

// stopped165 returns the saved trajectory of a stopped call and its shown form.
func stopped165(t *testing.T, c refused165, change func(step map[string]any), status string, history ...string) (raw, shown string) {
	t.Helper()
	step, _ := desktopTool236(t, c.tool, status, c.args, history...)
	source165(step, c.tool)
	metadata := step["metadata"].(map[string]any)
	if len(history) > 2 {
		metadata["startedAt"] = "2026-01-01T00:00:00Z"
	}
	metadata["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 4}
	if change != nil {
		change(step)
	}
	raw = desktopTrajectory236(t, step)
	if c.field == "" {
		return raw, raw
	}
	return raw, desktopPresentation236(t, step, c.viewType, c.field, c.view)
}

var promptHistory165 = []string{"PENDING", "RUNNING", "WAITING", "RUNNING"}

// answered165 adds the rejected request and the error it caused.
func answered165(c refused165, kind string) func(step map[string]any) {
	return func(step map[string]any) {
		request := map[string]any{}
		var text string
		if c.tool == "run_command" {
			command := c.args["CommandLine"].(string)
			text = "permission check failed for " + kind + " " + strconv.Quote(command) + ": user denied permission to run command:\n" + command + "\n"
			request = map[string]any{
				"resource": map[string]any{"action": "command", "target": command}, "persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED",
				"suggestedPersistPattern": "echo", "actionDescription": c.args["toolSummary"], "triggerSource": map[string]any{"type": "TYPE_DEFAULT_FALLBACK"}, "shellName": "bash",
			}
		} else {
			file := c.args["Path"].(string)
			text = "permission check failed for write_file " + strconv.Quote(file) + ": user denied permission for write_file(" + file + ")\n"
			verb := map[string]string{"edit_file": "Editing ", "write_file": "Writing "}[c.tool]
			maps.Copy(request, map[string]any{
				"resource": map[string]any{"action": "write_file", "target": file}, "actionDescription": verb + path.Base(file),
				"triggerSource": map[string]any{"type": "TYPE_DEFAULT_GRANT", "detail": "write_file(/)"},
			})
		}
		setError(step, text+rejectedCommandAdvice)
		step["completedInteractions"] = []any{map[string]any{
			"request":  map[string]any{"permission": request},
			"response": map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 4, "permission": map[string]any{"persistGrants": map[string]any{}}},
		}}
	}
}

func allowedHook165(step map[string]any) {
	step["metadata"].(map[string]any)["preToolHookResults"] = []any{map[string]any{"decision": "allow"}}
}

func TestCanceledUnrun165(t *testing.T) {
	files, commands, others := stoppedCalls165()
	for _, c := range append(append(files, commands...), others...) {
		t.Run(c.name, func(t *testing.T) {
			for _, change := range []func(map[string]any){nil, allowedHook165} {
				raw, shown := stopped165(t, c, change, "CANCELED", append(promptHistory165, "CANCELED")...)
				requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
			}
			raw, shown := stopped165(t, c, nil, "CANCELED", "PENDING", "CANCELED")
			requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
		})
	}
}

func TestRejectedAtPrompt165(t *testing.T) {
	files, commands, _ := stoppedCalls165()
	for _, c := range append(files, commands...) {
		if c.tool == "read_file" {
			continue // projectRejectedRead163
		}
		t.Run(c.name, func(t *testing.T) {
			kinds := []string{"unsandboxed"}
			if c.args["BypassSandbox"] == nil {
				kinds = append(kinds, "command")
			}
			for _, kind := range kinds {
				for _, hook := range []func(map[string]any){func(map[string]any) {}, allowedHook165} {
					raw, shown := stopped165(t, c, func(s map[string]any) { answered165(c, kind)(s); hook(s) }, "ERROR", append(promptHistory165, "ERROR")...)
					s := snapshot1216(t, raw)
					requireOfflineMatchesRPC(t, s, raw, shown)
					require1216(t, s, raw, replace1216(t, shown, `"persistGrants":{}`, `"allow":true,"persistGrants":{}`), Incomplete)
				}
			}
		})
	}
}

func TestStopped165Bounds(t *testing.T) {
	files, commands, _ := stoppedCalls165()
	named := func(calls []refused165, name string) refused165 {
		for _, c := range calls {
			if c.name == name {
				return c
			}
		}
		t.Fatalf("no fixture %q", name)
		return refused165{}
	}
	edit, write, command := named(files, "edit"), named(files, "write"), named(commands, "command")
	refuse := func(name string, c refused165, status string, change func(map[string]any), history ...string) {
		t.Run(name, func(t *testing.T) {
			raw, shown := stopped165(t, c, change, status, history...)
			s := snapshot1216(t, raw)
			require1216(t, s, raw, shown, Unknown)
			if _, err := s.OfflineJSON(); err == nil {
				t.Fatal("exported an unsupported call")
			}
		})
	}
	canceled, rejected := append([]string(nil), append(promptHistory165, "CANCELED")...), append([]string(nil), append(promptHistory165, "ERROR")...)
	refuse("canceled while running", write, "CANCELED", nil, "PENDING", "RUNNING", "CANCELED")
	refuse("no completion time", write, "CANCELED", func(s map[string]any) { delete(s["metadata"].(map[string]any), "completedAt") }, canceled...)
	refuse("hook before the start", write, "CANCELED", allowedHook165, "PENDING", "CANCELED")
	refuse("start time before the start", write, "CANCELED", func(s map[string]any) { s["metadata"].(map[string]any)["startedAt"] = "2026-01-01T00:00:00Z" }, "PENDING", "CANCELED")
	task := refused165{tool: "manage_task", args: map[string]any{"Action": "list", "Future": "x"}}
	refuse("unknown argument", task, "CANCELED", nil, "PENDING", "CANCELED")
	refuse("unknown tool", refused165{tool: "future_tool", args: map[string]any{"a": "b"}}, "CANCELED", nil, canceled...)
	refuse("hook denied", write, "CANCELED", func(s map[string]any) {
		s["metadata"].(map[string]any)["preToolHookResults"] = []any{map[string]any{"decision": "deny"}}
	}, canceled...)
	refuse("canceled with an error", write, "CANCELED", func(s map[string]any) { setError(s, "other") }, canceled...)
	relative := file165("", "write_file", map[string]any{"Path": "x.txt", "Content": "a"}, create165("file:///x.txt", nil))
	refuse("relative path", relative, "CANCELED", nil, canceled...)

	request := func(s map[string]any) map[string]any {
		return obj(s["completedInteractions"].([]any)[0].(map[string]any), "request", "permission")
	}
	response := func(s map[string]any) map[string]any {
		return obj(s["completedInteractions"].([]any)[0].(map[string]any), "response")
	}
	for name, change := range map[string]func(map[string]any){
		"user allowed it":          func(s map[string]any) { obj(response(s), "permission")["allow"] = true },
		"answer for another step":  func(s map[string]any) { response(s)["stepIndex"] = 5 },
		"answer for another run":   func(s map[string]any) { response(s)["trajectoryId"] = "other" },
		"request for another file": func(s map[string]any) { obj(request(s), "resource")["target"] = "/fixture/other" },
		"other description":        func(s map[string]any) { request(s)["actionDescription"] = "Other" },
		"no request":               func(s map[string]any) { delete(s, "completedInteractions") },
		"error names another": func(s map[string]any) {
			setError(s, "permission check failed for write_file \"/x\": user denied permission for write_file(/x)\n"+rejectedCommandAdvice)
		},
		"grant": func(s map[string]any) {
			s["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true}}}
		},
	} {
		for _, c := range []refused165{edit, write, command} {
			refuse(c.name+": "+name, c, "ERROR", func(s map[string]any) { answered165(c, "command")(s); change(s) }, rejected...)
		}
	}
	refuse("history of a rejection", edit, "ERROR", answered165(edit, ""), "PENDING", "RUNNING", "ERROR")
	bypass := named(commands, "unsandboxed command")
	refuse("sandboxed error for an unsandboxed command", bypass, "ERROR", answered165(bypass, "command"), rejected...)
	refuse("retained arguments", edit, "ERROR", func(s map[string]any) {
		answered165(edit, "")(s)
		obj(s, "generic")["args"].(map[string]string)["Target"] = "other"
	}, rejected...)
}

func TestRejectedMCP165(t *testing.T) {
	const target = "docs_server/find_page"
	c := refused165{name: "mcp", tool: "mcp_docs_server_find_page", args: map[string]any{"query": "tokens", "toolSummary": "Find tokens"}}
	build := func(target, description string) string {
		raw, _ := stopped165(t, c, func(s map[string]any) {
			allowedHook165(s)
			setError(s, "permission check failed for mcp "+strconv.Quote(target)+": user denied permission for mcp("+target+")\n"+rejectedCommandAdvice)
			s["completedInteractions"] = []any{map[string]any{
				"request": map[string]any{"permission": map[string]any{
					"resource": map[string]any{"action": "mcp", "target": target}, "actionDescription": description, "triggerSource": map[string]any{"type": "TYPE_DEFAULT_FALLBACK"},
				}},
				"response": map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 4, "permission": map[string]any{"persistGrants": map[string]any{}}},
			}}
		}, "ERROR", append(promptHistory165, "ERROR")...)
		return raw
	}
	const description = "Run find_page from MCP server docs_server"
	raw := build(target, description)
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, raw)
	for name, bad := range map[string]string{
		"another tool":        build("docs_server/other", "Run other from MCP server docs_server"),
		"no server":           build("find_page", description),
		"another description": build(target, "Run something"),
		"allowed":             replace1216(t, raw, `"persistGrants":{}`, `"allow":true,"persistGrants":{}`),
		"another step":        replace1216(t, raw, `"sourceTrajectoryStepInfo":{"stepIndex":4`, `"sourceTrajectoryStepInfo":{"stepIndex":5`),
		"built in":            replace1216(t, raw, "SOURCE_CUSTOMIZATION", "SOURCE_BUILTIN"),
		"hook denied":         replace1216(t, raw, `{"decision":"allow"}`, `{"decision":"deny"}`),
		"error":               replace1216(t, raw, "user denied permission for mcp", "user denied mcp"),
	} {
		t.Run(name, func(t *testing.T) { require1216(t, snapshot1216(t, bad), bad, bad, Unknown) })
	}
}

// answeredFixture165 is a command that ran after the user said "Yes".
func answeredFixture165(t *testing.T, args map[string]any, pattern, status string, background bool) (raw, shown string) {
	t.Helper()
	command := args["CommandLine"].(string)
	c := refused165{"", "run_command", "RUN_COMMAND", "runCommand", args, map[string]any{
		"commandLine": command, "proposedCommandLine": command, "cwd": "/fixture", "shellName": "bash", "waitMsBeforeAsync": args["WaitMsBeforeAsync"],
		"exitCode": 0, "combinedOutput": map[string]any{"full": "Command exited with code 0."},
	}}
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": "/fixture", "shellName": "bash"}
	if status == "CANCELED" {
		payload["exitCode"], c.view["exitCode"] = -1, -1
	}
	if args["BypassSandbox"] == nil {
		payload["sandboxDetails"], c.view["ranInSandbox"] = map[string]any{"ranInSandbox": true}, true
	}
	if !background {
		c.view["blocking"] = true
	}
	target, persist := command, map[string]any{}
	if pattern != "" {
		target, persist = pattern, map[string]any{"allow": []any{"command(" + pattern + ")"}}
	}
	return stopped165(t, c, func(s map[string]any) {
		allowedHook165(s)
		s["generic"].(map[string]any)["result"] = map[string]any{"result": "Command exited with code 0.", "payload": payload}
		if background {
			task := map[string]any{"id": "fixture/task-4", "logUri": "file:///fixture/task-4.log", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
			if args["IsDaemon"] != nil {
				task["isDaemon"] = true
			}
			s["taskDetails"] = task
		}
		suggested, _, _ := strings.Cut(command, " ")
		if pattern != "" {
			suggested = pattern
		}
		s["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "action": "command", "target": target, "resource": map[string]any{"action": "command", "target": target}}}}
		s["completedInteractions"] = []any{map[string]any{
			"request": map[string]any{"permission": map[string]any{
				"resource": map[string]any{"action": "command", "target": command}, "persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED", "suggestedPersistPattern": suggested,
				"actionDescription": args["toolSummary"], "triggerSource": map[string]any{"type": "TYPE_DEFAULT_FALLBACK"}, "shellName": "bash",
			}},
			"response": map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 4, "permission": map[string]any{"allow": true, "persistGrants": persist}},
		}}
	}, status, append(promptHistory165, status)...)
}

func TestAnsweredCommand165(t *testing.T) {
	base := map[string]any{"CommandLine": "sleep 9", "WaitMsBeforeAsync": 500, "toolSummary": "Wait"}
	for name, options := range map[string]map[string]any{
		"plain": {}, "timed": {"NotificationTimeoutSeconds": 30}, "unsandboxed": {"BypassSandbox": true},
		"both": {"NotificationTimeoutSeconds": 30, "BypassSandbox": true}, "daemon": {"IsDaemon": true},
	} {
		args := maps.Clone(base)
		maps.Copy(args, options)
		for _, pattern := range []string{"", "sleep", "sleep 9"} {
			for _, status := range []string{"DONE", "CANCELED"} {
				for _, background := range []bool{true, false} {
					if name == "daemon" && !background {
						continue
					}
					t.Run(name+"/"+pattern+"/"+status+"/"+strconv.FormatBool(background), func(t *testing.T) {
						raw, shown := answeredFixture165(t, args, pattern, status, background)
						s := snapshot1216(t, raw)
						requireOfflineMatchesRPC(t, s, raw, shown)
						require1216(t, s, raw, replace1216(t, shown, `"waitMsBeforeAsync":500`, `"waitMsBeforeAsync":501`), Incomplete)
						require1216(t, s, raw, replace1216(t, shown, `,"waitMsBeforeAsync":500`, ``), Incomplete)
					})
				}
			}
		}
	}
	raw, shown := answeredFixture165(t, base, "sleep", "DONE", false)
	for name, change := range map[string][2]string{
		"rule for another command": {`"command(sleep)"`, `"command(rm)"`},
		"two rules":                {`"command(sleep)"`, `"command(sleep)","command(rm)"`},
		"pattern not in command":   {`"suggestedPersistPattern":"sleep"`, `"suggestedPersistPattern":"wait"`},
		"grant for another":        {`"target":"sleep"`, `"target":"rm"`},
		"request for another":      {`"target":"sleep 9"`, `"target":"sleep 8"`},
		"another step":             {`"sourceTrajectoryStepInfo":{"stepIndex":4`, `"sourceTrajectoryStepInfo":{"stepIndex":5`},
		"another shell":            {`"shellName":"bash","suggested`, `"shellName":"zsh","suggested`},
		"hook denied":              {`{"decision":"allow"}`, `{"decision":"deny"}`},
		"no wait for the prompt":   {`{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},`, ``},
		"payload for another":      {`"commandLine":"sleep 9"`, `"commandLine":"sleep 8"`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := replace1216(t, raw, change[0], change[1])
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
}
