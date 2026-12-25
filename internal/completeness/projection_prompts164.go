package completeness

import (
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The rules in this file cover calls saved by headless agy 1.6.4 runs, whose
// permission prompts nobody could answer, and by the swarms they started. Each
// was checked against the full and the ordinary response of the 1.6.4 server.

// promptedCommand164 reads a builtin run_command that stopped at its permission
// prompt and never ran. It holds exactly CommandLine, WaitMsBeforeAsync and
// toolSummary, stored as text, a number and text, no result and no hook answer.
// The wait was observed as 5000 and 10000. The status history waits for the
// answer once and ends with the step's own status.
func promptedCommand164(step, generic protoreflect.Message) (command, summary string, ok bool) {
	if genericToolName(step) != "run_command" || !onlyFields(generic, fieldSet("args")) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") || !hookFree164(step) ||
		!exactGenericArgs(step, generic, "CommandLine", "WaitMsBeforeAsync", "toolSummary") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING",
			"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING", statusName(step)) {
		return "", "", false
	}
	called, _ := calledArguments(step)
	command, commandOK := literalString(called["CommandLine"])
	summary, summaryOK := literalString(called["toolSummary"])
	wait := string(called["WaitMsBeforeAsync"])
	return command, summary, commandOK && command != "" && summaryOK && summary != "" && (wait == "5000" || wait == "10000")
}

func hookFree164(step protoreflect.Message) bool {
	return tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List().Len() == 0
}

// rejectedCommand164 reports whether a command was refused at its prompt. It
// differs from rejectedCommand157 in the trigger, the default fallback instead
// of an effective grant. The request names the command and a shell, describes
// itself with the call's summary, and suggests remembering part of the command.
// The ordinary response keeps the request, its answer and the error, and shows
// the unrun command (presentedUnrunCommand).
func rejectedCommand164(step, generic protoreflect.Message) bool {
	command, summary, ok := promptedCommand164(step, generic)
	if !ok || statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error", "completed_interactions")) ||
		!exactHistoricalError(step, "permission check failed for unsandboxed "+strconv.Quote(command)+
			": user denied permission to run command:\n"+command+"\n"+rejectedCommandAdvice) {
		return false
	}
	interactions := tool143Get(step, "completed_interactions").List()
	if !completedRequest(interactions, acpCommandKind1516(command, ""), false) ||
		!interactionMatchesStep(step, interactions.Get(0).Message()) {
		return false
	}
	spec := tool143Get(tool143Get(interactions.Get(0).Message(), "request").Message(), "permission").Message()
	pattern := tool143Get(spec, "suggested_persist_pattern").String()
	return enumName(spec, spec.Descriptor().Fields().ByName("persist_suggestion_type")) == acpSuggestedPersist &&
		pattern != "" && strings.Contains(command, pattern) &&
		tool143Get(spec, "action_description").String() == summary && tool143Get(spec, "shell_name").String() != ""
}

// editsNotApplied starts the error of an edit_file call with an ordered Edits
// list when any edit in it cannot be applied. One line per problem follows.
const editsNotApplied = "no edits were applied; fix these and send all the edits again:\n- edit "

// approvedFailedEdits164 is the ordered Edits form of acpFailedEdit1516, which
// checks everything both forms share: the default write grant approved the call,
// and then none of its edits applied. Agy answered its own prompt for this step.
func approvedFailedEdits164(step, generic protoreflect.Message) bool {
	return exactGenericArgs(step, generic, "Path", "Edits") && multiEditList(step) &&
		errorStartsWith(step, editsNotApplied) && hookFree164(step) &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
		notificationResponseMatchesStep(step, tool143Get(step, "metadata").Message()) &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING",
			"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR")
}

// canceledRead164 covers a read_file that was canceled while it ran, when the
// agent stopped. Its result holds only render information naming the same file.
// The ordinary response shows the requested path and nothing else. The call
// names a path, and may ask for a picture in high resolution. That option has no
// place in the shown step, but the kept tool call repeats it.
func canceledRead164(step, generic, result protoreflect.Message) (proto.Message, bool) {
	metadata := tool143Get(step, "metadata").Message()
	if genericToolName(step) != "read_file" || statusName(step) != "CORTEX_STEP_STATUS_CANCELED" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) || !onlyFields(result, fieldSet("step_render_info")) ||
		!metadata.Has(metadata.Descriptor().Fields().ByName("completed_at")) || !hookFree164(step) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_CANCELED") {
		return nil, false
	}
	if options, ok := genericArg(generic, "ImageOptions"); ok {
		if !exactGenericArgs(step, generic, "Path", "ImageOptions") || !jsonArgumentEqual([]byte(`{"MediaResolution":"high"}`), options) {
			return nil, false
		}
	} else if !exactGenericArgs(step, generic, "Path") {
		return nil, false
	}
	called, _ := calledArguments(step)
	path, ok := literalString(called["Path"])
	if !ok || !verbatimURIPath(path) || skillFileRead146(path) {
		return nil, false
	}
	parts := tool143Get(tool143Get(result, "step_render_info").Message(), "title_parts").List()
	if parts.Len() != 1 || tool143Get(tool143Get(parts.Get(0).Message(), "file").Message(), "uri").String() != "file://"+path {
		return nil, false
	}
	out := proto.Clone(step.Interface())
	view := tool143Native(out.ProtoReflect(), "VIEW_FILE", "view_file")
	tool143Set(view, "absolute_path_uri", protoreflect.ValueOfString("file://"+path))
	return out, true
}

// invalidOverwrite164 reports whether a write_file call was rejected before it
// ran because the model sent Overwrite as text. The saved call keeps that text,
// so this is the one shape whose Overwrite may be a string (retainedCallTyped).
// The ordinary response keeps the whole wrapper.
func invalidOverwrite164(step protoreflect.Message) bool {
	generic := tool143Get(step, "generic").Message()
	called, _ := calledArguments(step)
	overwrite, isText := literalString(called["Overwrite"])
	path, hasPath := literalString(called["Path"])
	_, hasContent := literalString(called["Content"])
	return genericToolName(step) == "write_file" && statusName(step) == "CORTEX_STEP_STATUS_INVALID" &&
		onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) && onlyFields(generic, fieldSet("args")) &&
		isText && (overwrite == "true" || overwrite == "false") && hasPath && path != "" && hasContent &&
		exactGenericArgs(step, generic, "Path", "Content", "Overwrite") &&
		exactHistoricalError(step, "invalid arguments:\n- at '/Overwrite': got string, want boolean") &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") && hookFree164(step) &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID")
}

// unknownMention164 reports whether text is the error for a swarm brief that
// mentions a name no member has. The mention it quotes must be in the brief.
func unknownMention164(text, brief string) bool {
	rest, ok := strings.CutPrefix(text, "invalid argument: placeholder mention: `")
	mention, after, closed := strings.Cut(rest, "`")
	return ok && closed && len(mention) > 1 && mention[0] == '@' && strings.Contains(brief, mention) &&
		after == " addresses nobody; name a swarm member or `@all` (wrap placeholders in backticks to quote them)"
}
