package completeness

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// readPathError starts the error for a file tool whose Path is not absolute.
const readPathError = "declaring permissions: failed to parse path: "

// projectRefused165 covers a built-in tool call that agy stopped before the tool
// ran, for one of two reasons: a PreToolUse hook denied it, or a file tool got a
// path that is not absolute or, for a read, empty. The saved step has only the arguments and the error.
//
// The ordinary response builds a view from the arguments for some tools and
// repeats the saved step for the others. It never looks at the file system, so a
// path is shown as the model wrote it (shownPath165). Every tool, argument and
// path form below was seen in agy 1.6.5 conversations with two model families.
//
// It reports false for anything else, so the older rules still decide. A nil
// message with true means that the step is shown unchanged.
func projectRefused165(step, generic protoreflect.Message) (proto.Message, bool) {
	tool := genericToolName(step)
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) ||
		!onlyFields(generic, fieldSet("args")) || !plainFailure(step) || !argumentsPresented(generic, step) ||
		!calledSource165(step, tool) ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") {
		return nil, false
	}
	denied := deniedByPreToolHook(step)
	switch tool {
	case "read_file", "edit_file", "write_file":
		if denied || pathRefused165(step) {
			return refusedFileView165(step, generic, tool)
		}
	case "run_command":
		if denied && commandArgs165(step, generic) {
			return unrunCommandView(step, generic), true
		}
	case "search_web":
		if denied {
			return refusedSearch165(step, generic)
		}
	case "swarm":
		return nil, denied && exactGenericArgs(step, generic, "action")
	}
	return nil, denied && shownUnchanged165(generic, tool)
}

// unchangedArguments165 lists the tools whose calls the ordinary response repeats
// as they were saved when they never ran, with the arguments each one has.
var unchangedArguments165 = map[string][]string{
	"ask_question":     {"questions"},
	"call_mcp_tool":    {"Arguments", "ServerName", "ToolName"},
	"define_subagent":  {"Description", "EnableMCPTools", "EnableSubagentTools", "EnableWriteTools", "Name", "SystemPrompt"},
	"manage_subagents": {"Action", "ConversationIds"},
	"run_workflow":     {"Args", "Cwd", "Description", "Script", "ScriptPath", "WaitMsBeforeAsync"},
	"schedule":         {"CronExpression", "DurationSeconds", "IsDaemon", "Prompt", "TimerCondition"},
	"send_message":     {"Message", "Recipient"},
	"update_steps":     {"steps"},
}

func shownUnchanged165(generic protoreflect.Message, tool string) bool {
	names, ok := unchangedArguments165[tool]
	return ok && genericArgsAllowed(generic, names...)
}

// calledSource165 reports whether a step names the source its tool has: an MCP
// server's tools come from the user's customizations, and the others are built in.
func calledSource165(step protoreflect.Message, tool string) bool {
	if tool == "call_mcp_tool" || strings.HasPrefix(tool, "mcp_") {
		return historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION")
	}
	return historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN")
}

// pathRefused165 reports whether a file tool stopped because its Path is not
// absolute, or a read because its Path is empty. Hooks run first, so each one that
// ran must have allowed the call.
func pathRefused165(step protoreflect.Message) bool {
	called, _ := calledArguments(step)
	path, ok := literalString(called["Path"])
	hooks := tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List()
	if !ok || !allowedByHooks165(hooks, hooks.Len()) {
		return false
	}
	if path == "" {
		return genericToolName(step) == "read_file" && exactHistoricalError(step, "Path is required")
	}
	return !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, fileScheme165) &&
		exactHistoricalError(step, readPathError+path+" must be an absolute path: path is not absolute")
}

// allowedByHooks165 reports whether each of the first n hook results holds an
// allow decision and nothing else.
func allowedByHooks165(hooks protoreflect.List, n int) bool {
	for i := range n {
		hook := hooks.Get(i).Message()
		if !onlyFields(hook, fieldSet("decision")) || tool143Get(hook, "decision").String() != "allow" {
			return false
		}
	}
	return true
}

// shownPath165 returns the path that follows "file://" in the view of a call that
// never ran. A path that is not absolute gets a leading slash, whatever it is:
// "notes.txt" becomes "/notes.txt" and "https://example.com/a?b" becomes
// "/https://example.com/a?b". Backslashes become slashes. Nothing is escaped,
// cleaned or resolved. A file address already has the scheme, so its rest is
// returned if it names a file (addressedPath165).
func shownPath165(path string) (string, bool) {
	if !utf8.ValidString(path) || strings.ContainsFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", false
	}
	if address, ok := strings.CutPrefix(path, fileScheme165); ok {
		_, ok := addressedPath165(path)
		return address, ok
	}
	path = strings.ReplaceAll(path, `\`, "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path, true
}

func refusedFileView165(step, generic protoreflect.Message, tool string) (proto.Message, bool) {
	called, _ := calledArguments(step)
	path, isText := literalString(called["Path"])
	shown, ok := shownPath165(path)
	if !isText || !ok {
		return nil, false
	}
	if path == "" && tool != "read_file" {
		return nil, false
	}
	switch tool {
	case "read_file":
		if !genericArgsAllowed(generic, "Path", "StartLine", "EndLine", "ByteOffset") && !mediaOptionOnly163(generic) {
			return nil, false
		}
		if offset := string(called["ByteOffset"]); offset != "" && offset != "0" {
			if _, ok := positiveCommandDuration(offset); !ok {
				return nil, false
			}
		}
		start, startOK := shownLine165(called["StartLine"])
		end, endOK := shownLine165(called["EndLine"])
		if !startOK || !endOK {
			return nil, false
		}
		native := viewWithLines(step, shown, skillFileRead146(path), start, end)
		if path == "" {
			view := tool143Mutable(native.ProtoReflect(), "view_file")
			view.Clear(view.Descriptor().Fields().ByName("absolute_path_uri"))
		}
		return native, true
	case "edit_file":
		_, target := literalString(called["Target"])
		_, replacement := literalString(called["Replacement"])
		if (target && replacement && exactGenericArgs(step, generic, "Path", "Target", "Replacement")) ||
			(exactGenericArgs(step, generic, "Path", "Edits") && multiEditList(step)) {
			return editWithoutResult(step, shown), true
		}
	case "write_file":
		// The view shows Overwrite true, and neither false nor Append.
		overwrite := string(called["Overwrite"]) == "true"
		if _, content := literalString(called["Content"]); content &&
			(exactGenericArgs(step, generic, "Path", "Content") || exactGenericArgs(step, generic, "Path", "Content", "Overwrite") ||
				(string(called["Append"]) == "true" && exactGenericArgs(step, generic, "Path", "Content", "Append"))) {
			return writeWithoutResult(step, shown, overwrite), true
		}
	}
	return nil, false
}

// shownLine165 converts a line number counted from one to the view's, counted
// from zero. The numbers of a call that never ran can be out of order, and one
// can be missing.
func shownLine165(raw json.RawMessage) (uint64, bool) {
	if raw == nil {
		return 0, true
	}
	line, err := strconv.ParseUint(string(raw), 10, 32)
	return line - 1, err == nil && line >= 1 && strconv.FormatUint(line, 10) == string(raw)
}

// commandArgs165 reports whether a command has the arguments agy 1.6.5 saves:
// the command, its wait and summary, and any of three options. The view of a
// command that never ran shows only the command, and the kept tool call repeats
// the rest.
func commandArgs165(step, generic protoreflect.Message) bool {
	called, _ := calledArguments(step)
	_, command := literalString(called["CommandLine"])
	_, summary := literalString(called["toolSummary"])
	_, wait := positiveCommandDuration(string(called["WaitMsBeforeAsync"]))
	names := []string{"CommandLine", "WaitMsBeforeAsync", "toolSummary"}
	if timeout := called["NotificationTimeoutSeconds"]; timeout != nil {
		if _, ok := positiveCommandDuration(string(timeout)); !ok {
			return false
		}
		names = append(names, "NotificationTimeoutSeconds")
	}
	for _, option := range []string{"BypassSandbox", "IsDaemon"} {
		if string(called[option]) == "true" {
			names = append(names, option)
		}
	}
	return command && summary && wait && exactGenericArgs(step, generic, names...)
}

func refusedSearch165(step, generic protoreflect.Message) (proto.Message, bool) {
	called, _ := calledArguments(step)
	query, ok := literalString(called["query"])
	domain, hasDomain := literalString(called["domain"])
	if !ok || query == "" || (hasDomain && domain == "") ||
		(!exactGenericArgs(step, generic, "query") && (!hasDomain || !exactGenericArgs(step, generic, "query", "domain"))) {
		return nil, false
	}
	out := proto.Clone(step.Interface())
	native := tool143Native(out.ProtoReflect(), "SEARCH_WEB", "search_web")
	tool143Set(native, "query", protoreflect.ValueOfString(query))
	if hasDomain {
		tool143Set(native, "domain", protoreflect.ValueOfString(domain))
	}
	setSearchWebType(native)
	return out, true
}
