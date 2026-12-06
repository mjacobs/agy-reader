package completeness

import (
	"bytes"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// rejectedCommand1525 reports whether a builtin run_command wrapper is a call
// whose permission prompt the user answered "No, cancel" in agy 1.5.25
// (toolPermission request-review, sandboxed terminal). The native capture
// stored status ERROR, no hook result, exactly the arguments BypassSandbox
// "false", CommandLine, WaitMsBeforeAsync "5000" and toolSummary, repeated by
// the retained tool call, the error "permission check failed for command
// <quoted>: user denied permission to run command:" with the command and
// rejectedCommandAdvice, a status history PENDING, RUNNING, WAITING, RUNNING,
// ERROR, and one completed TYPE_DEFAULT_FALLBACK request for the command,
// answered without allow and attributed to this step. The ordinary response
// presents it as an unrun RUN_COMMAND (presentedUnrunCommand) without a
// working directory. The request suggested persisting the command's first
// word. A sandbox bypass, another wait, an argument stored with another JSON
// type, a command starting with whitespace, another suggested pattern, a hook
// result, an allowing answer or any other field stays unsupported.
func rejectedCommand1525(step, generic protoreflect.Message) bool {
	if genericToolName(step) != "run_command" || statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error", "completed_interactions")) ||
		!onlyFields(generic, fieldSet("args")) ||
		!exactGenericArgs(step, generic, "BypassSandbox", "CommandLine", "WaitMsBeforeAsync", "toolSummary") ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return false
	}
	metadata := tool143Get(step, "metadata").Message()
	bypass, _ := genericArg(generic, "BypassSandbox")
	wait, _ := genericArg(generic, "WaitMsBeforeAsync")
	command, _ := genericArg(generic, "CommandLine")
	summary, _ := genericArg(generic, "toolSummary")
	if bypass != "false" || wait != "5000" || command == "" || summary == "" ||
		tool143Get(metadata, "pre_tool_hook_results").List().Len() != 0 ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING",
			"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") {
		return false
	}
	want := "permission check failed for command " + strconv.Quote(command) +
		": user denied permission to run command:\n" + command + "\n" + rejectedCommandAdvice
	kind := permissionRecordKind{tool: "run_command", action: "command", target: command, trigger: "TYPE_DEFAULT_FALLBACK"}
	interactions := tool143Get(step, "completed_interactions").List()
	if !typedPromptArgs1525(step) || !exactHistoricalError(step, want) || !notificationResponseMatchesStep(step, metadata) ||
		!completedRequest(interactions, kind, false) {
		return false
	}
	// completedRequest admits the suggestion fields without checking them; the
	// capture suggested the command's first word.
	spec := tool143Get(tool143Get(interactions.Get(0).Message(), "request").Message(), "permission").Message()
	first, ok := firstWord1525(command)
	return ok && enumName(spec, spec.Descriptor().Fields().ByName("persist_suggestion_type")) == acpSuggestedPersist &&
		tool143Get(spec, "suggested_persist_pattern").String() == first
}

// firstWord1525 returns the text before the command's first whitespace: the
// pattern agy 1.5.25 suggested persisting. A command that starts with
// whitespace of any kind has no such word here; that shape was not observed
// and stays unsupported.
func firstWord1525(command string) (string, bool) {
	if command == "" || strings.IndexFunc(command, unicode.IsSpace) == 0 {
		return "", false
	}
	if end := strings.IndexFunc(command, unicode.IsSpace); end > 0 {
		return command[:end], true
	}
	return command, true
}

// ranInSandbox1525 requires the command's result to report that it ran in the
// sandbox, with no sandbox error, as the approved capture did: the prompt
// answered a sandboxed command, so another outcome is not the observed shape.
func ranInSandbox1525(payload protoreflect.Message) bool {
	sandbox := tool143Get(payload, "sandbox_details").Message()
	return onlyFields(sandbox, fieldSet("ran_in_sandbox")) && tool143Get(sandbox, "ran_in_sandbox").Bool()
}

// succeeded1525 requires the approved command's whole saved result to
// describe one sandboxed run that exited with code 0, as the capture did, so
// no saved summary can contradict another or the presented command:
//
//   - the result holds only the output text, the command payload, the full
//     output link and the render info;
//   - the payload stores no exit code (zero) and nothing beyond the command,
//     a nonempty working directory, the shell and the sandbox outcome;
//   - the text is "Command exited with code 0.", a blank line, "Command
//     output:" and the output;
//   - the full output link is a well-formed file URI ending in /output.txt;
//   - the render info is titled "Ran" with the terminal icon and aggregation
//     key, a title naming the summary (first letter lowercased) and the
//     "Ran in the sandbox" shield badge, and holds one terminal block whose
//     command, working directory, exit code 0 and output repeat the payload
//     and the text.
//
// The shared projection copies the exit code, text and sandbox outcome
// separately and drops the render info, so each must be checked here.
func succeeded1525(generic, payload protoreflect.Message, summary string) bool {
	result := tool143Get(generic, "result").Message()
	text := tool143Get(result, "result").String()
	output, ok := strings.CutPrefix(text, "Command exited with code 0.\n\nCommand output:\n")
	command := tool143Get(payload, "command_line").String()
	cwd := tool143Get(payload, "cwd").String()
	uri := tool143Get(result, "full_output_uri").String()
	if !ok || cwd == "" || !outputLink1525(uri) ||
		!onlyFields(result, fieldSet("result", "payload", "full_output_uri", "step_render_info")) ||
		!onlyFields(payload, fieldSet("sandbox_details", "shell_name", "command_line", "cwd")) {
		return false
	}
	render := tool143Get(result, "step_render_info").Message()
	parts := tool143Get(render, "title_parts").List()
	blocks := tool143Get(render, "content_blocks").List()
	if !onlyFields(render, fieldSet("title_prefix", "icon", "aggregation_key", "title_parts", "content_blocks")) ||
		tool143Get(render, "title_prefix").String() != "Ran" || tool143Get(render, "icon").String() != "terminal" ||
		tool143Get(render, "aggregation_key").String() != "terminal" || parts.Len() != 2 || blocks.Len() != 1 {
		return false
	}
	title, badgePart := parts.Get(0).Message(), parts.Get(1).Message()
	badge := tool143Get(badgePart, "badge").Message()
	if !onlyFields(title, fieldSet("text")) || lowerFirst1525(summary) == "" || tool143Get(title, "text").String() != lowerFirst1525(summary) ||
		!onlyFields(badgePart, fieldSet("badge")) || !onlyFields(badge, fieldSet("icon", "tooltip")) ||
		tool143Get(badge, "icon").String() != "shield" || tool143Get(badge, "tooltip").String() != "Ran in the sandbox" {
		return false
	}
	block := blocks.Get(0).Message()
	terminal := tool143Get(block, "terminal").Message()
	return onlyFields(block, fieldSet("terminal")) &&
		onlyFields(terminal, fieldSet("command", "cwd", "exit_code", "output")) &&
		terminal.Has(terminal.Descriptor().Fields().ByName("exit_code")) && tool143Get(terminal, "exit_code").Int() == 0 &&
		tool143Get(terminal, "command").String() == command && tool143Get(terminal, "cwd").String() == cwd &&
		tool143Get(terminal, "output").String() == output
}

// lowerFirst1525 lowercases the first letter of a tool summary, as agy 1.5.25
// did when it used the summary as a command's title.
// An empty or malformed summary has no title (a literal U+FFFD is valid and
// kept).
func lowerFirst1525(summary string) string {
	r, size := utf8.DecodeRuneInString(summary)
	if size == 0 || (r == utf8.RuneError && size == 1) {
		return ""
	}
	return string(unicode.ToLower(r)) + summary[size:]
}

// outputLink1525 reports whether a saved full-output link is a well-formed
// file URI for an output.txt path, as the capture stored: valid UTF-8 starting
// file:/// and ending /output.txt, with no query or fragment marker and no
// control character either as written or after percent-decoding.
func outputLink1525(link string) bool {
	if !utf8.ValidString(link) || strings.IndexFunc(link, unicode.IsControl) >= 0 ||
		!strings.HasPrefix(link, "file:///") || !strings.HasSuffix(link, "/output.txt") ||
		strings.ContainsAny(link, "?#") {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "file" && u.Host == "" && u.User == nil && u.Opaque == "" &&
		utf8.ValidString(u.Path) && strings.IndexFunc(u.Path, unicode.IsControl) < 0 &&
		strings.HasPrefix(u.Path, "/") && strings.HasSuffix(u.Path, "/output.txt")
}

// typedPromptArgs1525 requires the retained tool call to store each argument
// with the JSON type the agy 1.5.25 capture used: the sandbox flag as the
// boolean false, the wait as the number 5000, and the command line and summary
// as nonempty strings. The wrapper keeps every argument as text, and the
// argument comparison accepts any JSON value whose text matches, so a string
// "false" or "5000", or a null summary (wrapper text "null"), would otherwise
// pass.
func typedPromptArgs1525(step protoreflect.Message) bool {
	called, ok := calledArguments(step)
	if !ok || !bytes.Equal(bytes.TrimSpace(called["BypassSandbox"]), []byte("false")) ||
		!bytes.Equal(bytes.TrimSpace(called["WaitMsBeforeAsync"]), []byte("5000")) {
		return false
	}
	for _, name := range []string{"CommandLine", "toolSummary"} {
		if text, isString := literalString(bytes.TrimSpace(called[name])); !isString || text == "" {
			return false
		}
	}
	return true
}

// conversationApproval1525 reports whether a completed builtin run_command
// carries the records agy 1.5.25 saves when the user answers its permission
// prompt "Yes, and always allow in this conversation for commands that start
// with <pattern>" (toolPermission request-review, sandboxed terminal). The
// native capture stored exactly the arguments BypassSandbox "false",
// CommandLine (the payload's command line), WaitMsBeforeAsync "5000" and a
// nonempty toolSummary, repeated by the retained tool call; no hook result; a
// status history PENDING, RUNNING, WAITING, RUNNING, DONE; one completed
// TYPE_DEFAULT_FALLBACK request for the command naming the payload's shell, an
// action description and a suggested persist pattern that is the command's
// first word, answered with allow and one persisted rule command(<pattern>)
// and attributed to this step; and one allowing grant for that pattern. The
// ordinary response keeps both records on a RUN_COMMAND step that shows the
// 5000 ms wait. The step holds no other field (no task record), and the result
// reports that the command ran in the sandbox and exited with code 0. Any other answer, scope,
// pattern or wait, an argument stored with another JSON type, a command
// starting with whitespace, a sandbox outcome other than ran_in_sandbox, or
// any other field stays unsupported.
func conversationApproval1525(step, generic, payload protoreflect.Message, payloadType string) bool {
	if payloadType != "exa.cortex.core.tools.RunCommand" || genericToolName(step) != "run_command" ||
		statusName(step) != "CORTEX_STEP_STATUS_DONE" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "completed_interactions", "permissions")) ||
		!onlyFields(generic, fieldSet("args", "result")) || !ranInSandbox1525(payload) ||
		!exactGenericArgs(step, generic, "BypassSandbox", "CommandLine", "WaitMsBeforeAsync", "toolSummary") ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return false
	}
	metadata := tool143Get(step, "metadata").Message()
	bypass, _ := genericArg(generic, "BypassSandbox")
	wait, _ := genericArg(generic, "WaitMsBeforeAsync")
	command, _ := genericArg(generic, "CommandLine")
	summary, _ := genericArg(generic, "toolSummary")
	shell := tool143Get(payload, "shell_name").String()
	if bypass != "false" || wait != "5000" || command == "" || summary == "" || shell == "" ||
		command != tool143Get(payload, "command_line").String() || !succeeded1525(generic, payload, summary) ||
		tool143Get(metadata, "pre_tool_hook_results").List().Len() != 0 ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING",
			"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_DONE") ||
		!notificationResponseMatchesStep(step, metadata) || !typedPromptArgs1525(step) {
		return false
	}
	interactions := tool143Get(step, "completed_interactions").List()
	done := interactions.Get(0).Message()
	request := tool143Get(done, "request").Message()
	response := tool143Get(done, "response").Message()
	spec := tool143Get(request, "permission").Message()
	trigger := tool143Get(spec, "trigger_source").Message()
	pattern := tool143Get(spec, "suggested_persist_pattern").String()
	first, hasFirst := firstWord1525(command)
	if !hasFirst || !onlyFields(done, fieldSet("request", "response")) || !onlyFields(request, fieldSet("permission")) ||
		!onlyFields(response, fieldSet("trajectory_id", "step_index", "permission")) ||
		!onlyFields(spec, fieldSet("resource", "persist_suggestion_type", "suggested_persist_pattern", "action_description", "trigger_source", "shell_name")) ||
		!permissionResource(tool143Get(spec, "resource").Message(), permissionRecordKind{action: "command", target: command}) ||
		!onlyFields(trigger, fieldSet("type")) || enumName(trigger, trigger.Descriptor().Fields().ByName("type")) != "TYPE_DEFAULT_FALLBACK" ||
		enumName(spec, spec.Descriptor().Fields().ByName("persist_suggestion_type")) != acpSuggestedPersist ||
		pattern == "" || pattern != first || tool143Get(spec, "action_description").String() == "" ||
		tool143Get(spec, "shell_name").String() != shell {
		return false
	}
	answer := tool143Get(response, "permission").Message()
	persist := tool143Get(answer, "persist_grants").Message()
	rules := tool143Get(persist, "allow").List()
	if !onlyFields(answer, fieldSet("allow", "persist_grants")) || !tool143Get(answer, "allow").Bool() ||
		!onlyFields(persist, fieldSet("allow")) || rules.Len() != 1 || rules.Get(0).String() != "command("+pattern+")" {
		return false
	}
	return approvedGrant(tool143Get(step, "permissions").Message(), permissionRecordKind{action: "command", target: pattern})
}
