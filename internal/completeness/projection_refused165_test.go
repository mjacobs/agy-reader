package completeness

import (
	"maps"
	"strings"
	"testing"
)

// agy 1.6.5 conversations recorded with synthetic hooks and paths gave every
// form below, with a Claude and a Gemini model. The steps are rebuilt here with
// invented names; each view is the one the 1.6.5 server returned.

const unnamedReason165 = `no reason provided by hook "jsonhook__gate_PreToolUse_0_0"`

type refused165 struct {
	name, tool, viewType, field string
	args, view                  map[string]any
}

func command165(uri string) map[string]any {
	return map[string]any{"actionSpec": map[string]any{"command": map[string]any{"isEdit": true, "file": map[string]any{"absoluteUri": uri}}}}
}

func create165(uri string, more map[string]any) map[string]any {
	spec := map[string]any{"path": map[string]any{"absoluteUri": uri}}
	maps.Copy(spec, more)
	return map[string]any{"actionSpec": map[string]any{"createFile": spec}}
}

func run165(command string) map[string]any {
	return map[string]any{"commandLine": command, "proposedCommandLine": command, "blocking": true, "combinedOutput": map[string]any{}}
}

func view165(name string, args, view map[string]any) refused165 {
	return refused165{name, "read_file", "VIEW_FILE", "viewFile", args, view}
}

func file165(name, tool string, args, view map[string]any) refused165 {
	return refused165{name, tool, "CODE_ACTION", "codeAction", args, view}
}

// fileCalls165 lists the file calls whose view depends on the path as written.
// They are the same for a hook's denial and for a path that is not absolute.
func fileCalls165(path, uri string) []refused165 {
	edits := []any{map[string]any{"Target": "a", "Replacement": "b"}, map[string]any{"Target": "c", "Replacement": "d"}}
	return []refused165{
		view165("read", map[string]any{"Path": path}, map[string]any{"absolutePathUri": uri}),
		view165("lines", map[string]any{"Path": path, "StartLine": 2, "EndLine": 5}, map[string]any{"absolutePathUri": uri, "startLine": 1, "endLine": 4}),
		view165("lines out of order", map[string]any{"Path": path, "StartLine": 9, "EndLine": 4}, map[string]any{"absolutePathUri": uri, "startLine": 8, "endLine": 3}),
		view165("first line", map[string]any{"Path": path, "StartLine": 1}, map[string]any{"absolutePathUri": uri}),
		view165("start only", map[string]any{"Path": path, "StartLine": 3}, map[string]any{"absolutePathUri": uri, "startLine": 2}),
		view165("end only", map[string]any{"Path": path, "EndLine": 5}, map[string]any{"absolutePathUri": uri, "endLine": 4}),
		view165("pages", map[string]any{"Path": path, "DocumentOptions": map[string]any{"StartPage": 1, "EndPage": 2}}, map[string]any{"absolutePathUri": uri}),
		file165("edit", "edit_file", map[string]any{"Path": path, "Target": "a", "Replacement": "b"}, command165(uri)),
		file165("edits", "edit_file", map[string]any{"Path": path, "Edits": edits}, command165(uri)),
		file165("write", "write_file", map[string]any{"Path": path, "Content": "hello"}, create165(uri, nil)),
		view165("byte offset", map[string]any{"Path": path, "ByteOffset": 5}, map[string]any{"absolutePathUri": uri}),
		file165("no overwrite", "write_file", map[string]any{"Path": path, "Content": "hello", "Overwrite": false}, create165(uri, nil)),
		file165("append", "write_file", map[string]any{"Path": path, "Content": "hello", "Append": true}, create165(uri, nil)),
		file165("overwrite", "write_file", map[string]any{"Path": path, "Content": "hello", "Overwrite": true}, create165(uri, map[string]any{"overwrite": true})),
	}
}

func deniedCalls165() []refused165 {
	command := map[string]any{"CommandLine": "echo hi", "WaitMsBeforeAsync": 500, "toolSummary": "Greet"}
	with := func(name string, value any) map[string]any {
		args := maps.Clone(command)
		args[name] = value
		return args
	}
	search := func(name string, args, view map[string]any) refused165 {
		view["searchType"] = "SEARCH_WEB_TYPE_WEB"
		return refused165{name, "search_web", "SEARCH_WEB", "searchWeb", args, view}
	}
	unchanged := func(tool string, args map[string]any) refused165 {
		return refused165{name: tool, tool: tool, args: args}
	}
	return append(fileCalls165("/fixture/a b.txt", "file:///fixture/a b.txt"),
		view165("no path", map[string]any{"Path": ""}, map[string]any{}),
		view165("skill", map[string]any{"Path": "/fixture/SKILL.md"}, map[string]any{"absolutePathUri": "file:///fixture/SKILL.md", "isSkillFile": true}),
		view165("not clean", map[string]any{"Path": "/fixture//x/../y.txt"}, map[string]any{"absolutePathUri": "file:///fixture//x/../y.txt"}),
		view165("relative", map[string]any{"Path": "notes.txt"}, map[string]any{"absolutePathUri": "file:///notes.txt"}),
		view165("address", map[string]any{"Path": "file:///fixture/a%20b.txt"}, map[string]any{"absolutePathUri": "file:///fixture/a%20b.txt"}),
		view165("address with a host", map[string]any{"Path": "file://localhost/fixture/x.txt"}, map[string]any{"absolutePathUri": "file://localhost/fixture/x.txt"}),
		file165("edit by address", "edit_file", map[string]any{"Path": "file:///fixture/x.txt", "Target": "a", "Replacement": "b"}, command165("file:///fixture/x.txt")),
		refused165{"command", "run_command", "RUN_COMMAND", "runCommand", command, run165("echo hi")},
		refused165{"timed command", "run_command", "RUN_COMMAND", "runCommand", with("NotificationTimeoutSeconds", 30), run165("echo hi")},
		refused165{"unsandboxed command", "run_command", "RUN_COMMAND", "runCommand", with("BypassSandbox", true), run165("echo hi")},
		refused165{"daemon", "run_command", "RUN_COMMAND", "runCommand", with("IsDaemon", true), run165("echo hi")},
		refused165{"timed unsandboxed command", "run_command", "RUN_COMMAND", "runCommand", map[string]any{
			"CommandLine": "echo hi", "WaitMsBeforeAsync": 500, "toolSummary": "Greet", "BypassSandbox": true, "NotificationTimeoutSeconds": 30,
		}, run165("echo hi")},
		search("search", map[string]any{"query": "lighthouse"}, map[string]any{"query": "lighthouse"}),
		search("search a site", map[string]any{"query": "lighthouse", "domain": "example.com"}, map[string]any{"query": "lighthouse", "domain": "example.com"}),
		refused165{"subagent", "invoke_subagent", "INVOKE_SUBAGENT", "invokeSubagent", map[string]any{"Prompt": "Read it", "Role": "Reader", "TypeName": "self"}, map[string]any{}},
		unchanged("ask_question", map[string]any{"questions": []any{map[string]any{"question": "Which?", "options": []any{"a", "b"}}}}),
		unchanged("call_mcp_tool", map[string]any{"ServerName": "fixture", "ToolName": "find", "Arguments": map[string]any{"number": 3}}),
		unchanged("define_subagent", map[string]any{"Name": "helper", "Description": "Helps", "SystemPrompt": "Help."}),
		unchanged("manage_subagents", map[string]any{"Action": "kill_all"}),
		unchanged("manage_task", map[string]any{"Action": "status", "TaskId": "none/task-1"}),
		unchanged("run_workflow", map[string]any{"Description": "Fixture", "Script": "print(1)"}),
		unchanged("schedule", map[string]any{"DurationSeconds": 60, "Prompt": "Later"}),
		unchanged("send_message", map[string]any{"Recipient": "helper", "Message": "Hello"}),
		unchanged("swarm", map[string]any{"action": "status"}),
		unchanged("update_steps", map[string]any{"steps": []any{map[string]any{"title": "One", "status": "pending"}}}),
	)
}

func source165(step map[string]any, tool string) {
	if tool == "call_mcp_tool" || strings.HasPrefix(tool, "mcp_") {
		step["metadata"].(map[string]any)["toolSource"] = "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION"
	}
}

// build165 returns the saved trajectory of a call that failed with text after the
// given hook results, and what the server showed for it.
func build165(t *testing.T, c refused165, text string, hooks ...map[string]any) (raw, shown string) {
	t.Helper()
	step, _ := desktopTool236(t, c.tool, "ERROR", c.args, "PENDING", "RUNNING", "ERROR")
	source165(step, c.tool)
	if len(hooks) > 0 {
		step["metadata"].(map[string]any)["preToolHookResults"] = hooks
	}
	setError(step, text)
	raw = desktopTrajectory236(t, step)
	if c.field == "" {
		return raw, raw
	}
	return raw, desktopPresentation236(t, step, c.viewType, c.field, c.view)
}

func TestHookDenied165(t *testing.T) {
	allow := map[string]any{"decision": "allow"}
	for _, hooks := range []struct {
		name, text string
		results    []map[string]any
	}{
		{"no reason", unnamedReason165, []map[string]any{{"decision": "deny"}}},
		{"blank reason", unnamedReason165, []map[string]any{{"decision": "deny", "reason": "   "}}},
		{"second hook", unnamedReason165, []map[string]any{allow, {"decision": "deny"}}},
		{"second hook with a reason", "It \"says\" no\nsecond line ", []map[string]any{allow, {"decision": "deny", "reason": "It \"says\" no\nsecond line "}}},
	} {
		for _, c := range deniedCalls165() {
			t.Run(hooks.name+"/"+c.name, func(t *testing.T) {
				raw, shown := build165(t, c, preToolHookDenial+hooks.text, hooks.results...)
				requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
			})
		}
	}
}

func notAbsolute165(path string) string {
	return readPathError + path + " must be an absolute path: path is not absolute"
}

func TestPathNotAbsolute165(t *testing.T) {
	for _, tc := range []struct {
		path, uri string
		skill     bool
	}{
		{"notes.txt", "file:///notes.txt", false},
		{"media/my shot.png", "file:///media/my shot.png", false},
		{"./notes.txt", "file:///./notes.txt", false},
		{"../other/notes.txt", "file:///../other/notes.txt", false},
		{"~/notes.txt", "file:///~/notes.txt", false},
		{"media//small.png", "file:///media//small.png", false},
		{"media/", "file:///media/", false},
		{`C:\temp\x.txt`, "file:///C:/temp/x.txt", false},
		{"https://example.com/a%20b?q=1&r=2#top", "file:///https://example.com/a%20b?q=1&r=2#top", false},
		{"https://www.youtube.com/watch?v=aaaaaaaaaaa", "file:///https://www.youtube.com/watch?v=aaaaaaaaaaa", false},
		{".agents/skills/sample/SKILL.md", "file:///.agents/skills/sample/SKILL.md", true},
	} {
		for _, c := range fileCalls165(tc.path, tc.uri) {
			if tc.skill && c.tool == "read_file" {
				c.view["isSkillFile"] = true
			}
			t.Run(tc.path+"/"+c.name, func(t *testing.T) {
				for _, hooks := range [][]map[string]any{nil, {{"decision": "allow"}}} {
					raw, shown := build165(t, c, notAbsolute165(tc.path), hooks...)
					requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
				}
			})
		}
	}
	raw, shown := build165(t, view165("", map[string]any{"Path": ""}, map[string]any{}), "Path is required")
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
}

// A record that contradicts itself, or a form that was not seen, stays refused.
func TestRefused165Bounds(t *testing.T) {
	read := view165("", map[string]any{"Path": "/fixture/x.txt"}, map[string]any{"absolutePathUri": "file:///fixture/x.txt"})
	deny := map[string]any{"decision": "deny"}
	refuse := func(name string, c refused165, text string, change func(step map[string]any), hooks ...map[string]any) {
		t.Run(name, func(t *testing.T) {
			raw, shown := build165(t, c, text, hooks...)
			if change != nil {
				raw = (denied1412Case{}).editStep(t, raw, change)
			}
			s := snapshot1216(t, raw)
			require1216(t, s, raw, shown, Unknown)
			if _, err := s.OfflineJSON(); err == nil {
				t.Fatal("exported an unsupported call")
			}
		})
	}
	denial := preToolHookDenial + unnamedReason165
	refuse("hook gave a reason", read, denial, nil, map[string]any{"decision": "deny", "reason": "because"})
	refuse("hook without a name", read, preToolHookDenial+`no reason provided by hook ""`, nil, deny)
	refuse("hook name not quoted", read, preToolHookDenial+"no reason provided by hook gate", nil, deny)
	refuse("text after the hook name", read, denial+" extra", nil, deny)
	refuse("no hook result", read, denial, nil)
	refuse("last hook allowed", read, denial, nil, deny, map[string]any{"decision": "allow"})
	refuse("two denials", read, denial, nil, deny, deny)
	refuse("first hook asked", read, denial, nil, map[string]any{"decision": "ask"}, deny)
	refuse("allowed with a reason", read, denial, nil, map[string]any{"decision": "allow", "reason": "fine"}, deny)
	refuse("history", read, denial, func(s map[string]any) {
		obj(s, "metadata", "internalMetadata")["statusTransitions"] = []any{map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_ERROR"}}
	}, deny)
	refuse("custom tool", read, denial, func(s map[string]any) { obj(s, "metadata")["toolSource"] = "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION" }, deny)
	refuse("retained path", read, denial, func(s map[string]any) { obj(s, "generic", "args")["Path"] = "/fixture/y.txt" }, deny)
	refuse("full error", read, denial, func(s map[string]any) { obj(s, "error")["fullError"] = "other" }, deny)
	for name, args := range map[string]map[string]any{
		"line zero":        {"Path": "/fixture/x.txt", "StartLine": 0},
		"unknown argument": {"Path": "/fixture/x.txt", "Future": "x"},
		"control in path":  {"Path": "/fixture/x\n.txt"},
	} {
		refuse(name, view165("", args, read.view), denial, nil, deny)
	}
	refuse("write without content", file165("", "write_file", map[string]any{"Path": "/fixture/x.txt"}, create165("file:///fixture/x.txt", nil)), denial, nil, deny)
	refuse("write with text for a flag", file165("", "write_file", map[string]any{"Path": "/fixture/x.txt", "Content": "a", "Overwrite": "false"}, create165("file:///fixture/x.txt", nil)), denial, nil, deny)
	for _, address := range []string{"file://server/x", "file:///a?q", "file:///a#f", "file:///a%zz", `file:///a\b`, "file:///a/../b", "file://", "file://localhost%2Ffixture/x"} {
		refuse("address "+address, view165("", map[string]any{"Path": address}, map[string]any{"absolutePathUri": address}), denial, nil, deny)
	}
	mcp := refused165{tool: "call_mcp_tool", args: map[string]any{"ServerName": "fixture", "ToolName": "find"}}
	refuse("MCP tool that claims to be built in", mcp, denial, func(s map[string]any) { obj(s, "metadata")["toolSource"] = "CORTEX_COMPONENT_SOURCE_BUILTIN" }, deny)
	command := func(name string, value any) refused165 {
		args := map[string]any{"CommandLine": "echo hi", "WaitMsBeforeAsync": 500, "toolSummary": "Greet", name: value}
		return refused165{"", "run_command", "RUN_COMMAND", "runCommand", args, run165("echo hi")}
	}
	for _, c := range deniedCalls165() {
		if c.field == "" {
			refuse(c.tool+" with an unknown argument", c, denial, func(s map[string]any) { setArgument(s, "Future", "x", []byte(`"x"`)) }, deny)
			if c.tool == "schedule" {
				continue // An older rule accepts it, and the comparison covers all of it.
			}
			refuse(c.tool+" that never started", c, denial, func(s map[string]any) {
				obj(s, "metadata", "internalMetadata")["statusTransitions"] = []any{map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_ERROR"}}
			}, deny)
		}
	}
	refuse("daemon false", command("IsDaemon", false), denial, nil, deny)
	refuse("no timeout", command("NotificationTimeoutSeconds", 0), denial, nil, deny)
	refuse("edit without a path", file165("", "edit_file", map[string]any{"Path": "", "Target": "a", "Replacement": "b"}, command165("")), denial, nil, deny)
	refuse("unknown tool", refused165{tool: "future_tool", args: map[string]any{"a": "b"}}, denial, nil, deny)

	relative := view165("", map[string]any{"Path": "notes.txt"}, map[string]any{"absolutePathUri": "file:///notes.txt"})
	refuse("error names another path", relative, notAbsolute165("other.txt"), nil)
	refuse("absolute path called relative", read, notAbsolute165("/fixture/x.txt"), nil)
	refuse("address called relative", view165("", map[string]any{"Path": "file:///x.txt"}, map[string]any{"absolutePathUri": "file:///x.txt"}), notAbsolute165("file:///x.txt"), nil)
	refuse("relative after a denial", relative, notAbsolute165("notes.txt"), nil, deny)
	refuse("path required but given", relative, "Path is required", nil)
}

// A changed view of a supported call does not verify.
func TestRefused165Mismatch(t *testing.T) {
	for _, c := range deniedCalls165() {
		raw, shown := build165(t, c, preToolHookDenial+unnamedReason165, map[string]any{"decision": "deny"})
		s := snapshot1216(t, raw)
		require1216(t, s, raw, replace1216(t, shown, "jsonhook__gate", "jsonhook__other"), Incomplete)
		require1216(t, s, raw, replace1216(t, shown, `"decision":"deny"`, `"decision":"allow"`), Incomplete)
		if c.field == "viewFile" && c.args["Path"] != "" {
			uri := c.view["absolutePathUri"].(string)
			require1216(t, s, raw, replace1216(t, shown, `"absolutePathUri":"`+uri, `"absolutePathUri":"`+uri+"x"), Incomplete)
		}
	}
}

func TestRefused165Profile(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-refused165-planreturn166-swarm166")
	if !ok || !strings.HasSuffix(previous, "-saved164") {
		t.Fatal("missing refused165 profile change")
	}
	raw, shown := build165(t, deniedCalls165()[0], preToolHookDenial+unnamedReason165, map[string]any{"decision": "deny"})
	s := snapshot1216(t, raw)
	a, result := s.VerifyResponses([]byte(raw), []byte(shown))
	if result.State != Verified || a == nil {
		t.Fatalf("verification failed: %+v", result)
	}
	a.Profile = previous
	if result := s.CheckAttestation([]byte(shown), a); result.State != Unknown {
		t.Fatalf("accepted an earlier profile: %+v", result)
	}
}

const (
	addressPath165  = "/fixture/my shot.png"
	addressClean165 = "file:///fixture/my%20shot.png"
)

// readByAddress165 is a completed read of a picture or a text file.
func readByAddress165(t *testing.T, address, path string, picture bool) (raw, shown string) {
	t.Helper()
	step, generic := desktopTool236(t, "read_file", "DONE", map[string]any{"Path": address}, "PENDING", "RUNNING", "DONE")
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": address, "fileNumBytes": 340}
	view := map[string]any{"absolutePathUri": address, "numBytes": 340}
	result := map[string]any{"payload": payload}
	if picture {
		media := map[string]any{
			"mimeType": "image/png", "inlineData": "", "uri": "/fixture/store/media_1.png", "displayName": "my shot.png",
			"mediaResolution": "MEDIA_RESOLUTION_HIGH", "sourceUri": addressClean165,
			"intrinsicMetadata": map[string]any{"sizeBytes": "340", "widthPx": 120, "heightPx": 60},
		}
		result["media"], view["mediaData"] = []any{media}, media
		result["result"] = "Showing binary file of type image/png (MediaResolution=high)"
	} else {
		maps.Copy(payload, map[string]any{"fileNumLines": 2, "startLine": 2, "endLine": 2, "lineRangeBytes": 11})
		maps.Copy(view, map[string]any{"numLines": 2, "startLine": 1, "endLine": 1, "lineRangeBytes": 11})
		result["result"] = "Showing lines 2-2 of 2\nfixture two"
	}
	view["content"] = result["result"]
	generic["result"] = result
	raw = desktopTrajectory236(t, step)
	return raw, desktopPresentation236(t, step, "VIEW_FILE", "viewFile", view)
}

func TestFileAddress165(t *testing.T) {
	for _, address := range []string{addressClean165, "file:///fixture/my shot.png", "file://localhost/fixture/my%20shot.png"} {
		for _, picture := range []bool{true, false} {
			raw, shown := readByAddress165(t, address, addressPath165, picture)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			require1216(t, s, raw, replace1216(t, shown, `"absolutePathUri":"`+address, `"absolutePathUri":"file:///fixture/other.png`), Incomplete)
		}
	}
	raw, shown := readByAddress165(t, addressClean165, addressPath165, true)
	for name, bad := range map[string]string{
		"result names another file": replace1216(t, raw, `"path":"file:///fixture/my%20shot.png"`, `"path":"file:///fixture/other.png"`),
		"result names a plain path": replace1216(t, raw, `"path":"file:///fixture/my%20shot.png"`, `"path":"/fixture/my shot.png"`),
		"picture from another file": replace1216(t, raw, `"sourceUri":"file:///fixture/my%20shot.png"`, `"sourceUri":"file:///fixture/other.png"`),
		"other host":                replace1216(t, raw, "file:///fixture/my%20shot.png", "file://server/fixture/my%20shot.png"),
		"query":                     replace1216(t, raw, "file:///fixture/my%20shot.png", "file:///fixture/my%20shot.png?x"),
		"bad escape":                replace1216(t, raw, "file:///fixture/my%20shot.png", "file:///fixture/my%2shot.png"),
	} {
		t.Run(name, func(t *testing.T) {
			s := snapshot1216(t, bad)
			require1216(t, s, bad, shown, Unknown)
			if _, err := s.OfflineJSON(); err == nil {
				t.Fatal("exported an unsupported read")
			}
		})
	}
}

// Failed calls and edits by address show the address, which equals the plain form.
func TestFailedFileAddress165(t *testing.T) {
	const address = "file:///fixture/x.txt"
	for _, c := range []refused165{
		view165("read", map[string]any{"Path": address}, map[string]any{"absolutePathUri": address}),
		file165("edit", "edit_file", map[string]any{"Path": address, "Target": "a", "Replacement": "b"}, command165(address)),
		file165("write", "write_file", map[string]any{"Path": address, "Content": "hello"}, create165(address, nil)),
	} {
		t.Run(c.name, func(t *testing.T) {
			build := func(uri string) (raw, shown string) {
				step, generic := desktopTool236(t, c.tool, "ERROR", c.args, "PENDING", "RUNNING", "ERROR")
				generic["result"] = map[string]any{"stepRenderInfo": map[string]any{
					"titlePrefix": "Working", "icon": "edit", "aggregationKey": "files",
					"titleParts": []any{map[string]any{"file": map[string]any{"uri": uri}}},
				}}
				setError(step, "fixture failure")
				raw = desktopTrajectory236(t, step)
				return raw, desktopPresentation236(t, step, c.viewType, c.field, c.view)
			}
			raw, shown := build(address)
			requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
		})
	}
	step, _ := desktopTool236(t, "edit_file", "ERROR", map[string]any{"Path": "file:///fixture/a%20b.txt", "Target": "a", "Replacement": "b"}, "PENDING", "RUNNING", "ERROR")
	step["generic"].(map[string]any)["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Editing"}}
	setError(step, "fixture failure")
	raw := desktopTrajectory236(t, step)
	require1216(t, snapshot1216(t, raw), raw, raw, Unknown)
}

// A call rejected for its arguments is shown unchanged, whatever its path.
func TestInvalidCallByAddress165(t *testing.T) {
	for _, address := range []string{"file:///fixture/x.png", addressClean165, "file://server/x.png"} {
		for _, tc := range []struct {
			tool, text string
			args       map[string]any
		}{
			{"read_file", "invalid arguments:\n- additional properties 'VideoOptions' not allowed", map[string]any{"Path": address, "VideoOptions": map[string]any{"FPS": 1}}},
			{"write_file", "invalid arguments:\n- at '/Overwrite': got string, want boolean", map[string]any{"Path": address, "Content": "a", "Overwrite": "true"}},
		} {
			step, _ := desktopTool236(t, tc.tool, "INVALID", tc.args, "PENDING", "INVALID")
			setError(step, tc.text)
			raw := desktopTrajectory236(t, step)
			requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, raw)
		}
	}
}
