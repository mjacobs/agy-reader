package completeness

import (
	pathpkg "path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// projectStopped165 covers a call that never ran because the user stopped it, or
// another call of the same turn, at a permission prompt. agy 1.6.5 saves the same "No" in one of two
// ways, depending on whether the answer or the end of the turn is saved first:
//
//   - a rejected call: status ERROR, an error naming the target, and the completed
//     request with its answer (rejectedEdit165, rejectedCommand165,
//     rejectedMCP165);
//   - a canceled call: status CANCELED and no sign of the request. Escape at the
//     prompt gives the same, and so do the other calls of that turn, which had
//     not started (canceledUnrun165).
//
// The ordinary response keeps every record and builds the view from the arguments,
// as for a call agy refused itself (refusedFileView165). It reports false for
// anything else, so the older rules still decide.
func projectStopped165(step, generic protoreflect.Message) (proto.Message, bool) {
	tool := genericToolName(step)
	hooks := tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List()
	if !onlyFields(generic, fieldSet("args")) || !argumentsPresented(generic, step) ||
		!calledSource165(step, tool) || !allowedByHooks165(hooks, hooks.Len()) {
		return nil, false
	}
	canceled := canceledUnrun165(step)
	switch tool {
	case "run_command":
		if commandArgs165(step, generic) && (canceled || rejectedCommand165(step)) {
			return unrunCommandView(step, generic), true
		}
	case "read_file", "edit_file", "write_file":
		called, _ := calledArguments(step)
		path, _ := literalString(called["Path"])
		if verbatimURIPath(path) && (canceled || rejectedEdit165(step, tool, path)) {
			return refusedFileView165(step, generic, tool)
		}
	case "search_web":
		if canceled {
			return refusedSearch165(step, generic)
		}
	case "invoke_subagent":
		if canceled && genericArgsAllowed(generic, "Model", "Prompt", "Role", "TypeName", "Workspace") {
			out := proto.Clone(step.Interface())
			tool143Native(out.ProtoReflect(), "INVOKE_SUBAGENT", "invoke_subagent")
			return out, true
		}
	case "manage_task":
		return nil, canceled && genericArgsAllowed(generic, "Action", "Input", "TaskId")
	default:
		return nil, (canceled && shownUnchanged165(generic, tool)) || rejectedMCP165(step, tool)
	}
	return nil, false
}

// canceledUnrun165 reports whether a call was canceled at its prompt, or before it
// started. A call that had not started has no start time or hook results.
func canceledUnrun165(step protoreflect.Message) bool {
	metadata := tool143Get(step, "metadata").Message()
	return statusName(step) == "CORTEX_STEP_STATUS_CANCELED" &&
		onlyFields(step, fieldSet("type", "status", "metadata", "generic")) &&
		metadata.Has(metadata.Descriptor().Fields().ByName("completed_at")) &&
		(promptedHistory164(step, "CORTEX_STEP_STATUS_CANCELED") ||
			(hookFree164(step) && !metadata.Has(metadata.Descriptor().Fields().ByName("started_at")) && historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_CANCELED")))
}

// rejectedEdit165 reports whether the user rejected an edit or a new file when asked.
// The one request and its answer must belong to this step and name its file.
// projectRejectedRead163 covers reads.
func rejectedEdit165(step protoreflect.Message, tool, path string) bool {
	verb, ok := map[string]string{"edit_file": "Editing ", "write_file": "Writing "}[tool]
	if !ok || statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic", "completed_interactions")) ||
		!promptedHistory164(step, "CORTEX_STEP_STATUS_ERROR") ||
		!exactHistoricalError(step, "permission check failed for write_file "+strconv.Quote(path)+
			": user denied permission for write_file("+path+")\n"+rejectedCommandAdvice) {
		return false
	}
	interactions := tool143Get(step, "completed_interactions").List()
	if !completedRequest(interactions, acpEditKind1516(tool, path), false) ||
		!notificationResponseMatchesStep(step, tool143Get(step, "metadata").Message()) {
		return false
	}
	request := tool143Get(tool143Get(interactions.Get(0).Message(), "request").Message(), "permission").Message()
	return onlyFields(request, fieldSet("resource", "action_description", "trigger_source")) &&
		tool143Get(request, "action_description").String() == verb+pathpkg.Base(path)
}

// rejectedCommand165 is rejectedCommand164 for an interactive session. The error
// calls the command "unsandboxed" if it asked to leave the sandbox, or if the
// session has none. The caller has checked the arguments and hooks.
func rejectedCommand165(step protoreflect.Message) bool {
	called, _ := calledArguments(step)
	command, _ := literalString(called["CommandLine"])
	summary, _ := literalString(called["toolSummary"])
	return command != "" && summary != "" &&
		promptedHistory164(step, "CORTEX_STEP_STATUS_ERROR") &&
		(refusedAtPrompt164(step, "unsandboxed", command, summary) ||
			(called["BypassSandbox"] == nil && refusedAtPrompt164(step, "command", command, summary)))
}

// rejectedMCP165 reports whether the user rejected a call of an MCP server's tool,
// named mcp_SERVER_TOOL. The response shows the saved step unchanged. The request
// names SERVER/TOOL, which must rebuild the name.
func rejectedMCP165(step protoreflect.Message, tool string) bool {
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" || !strings.HasPrefix(tool, "mcp_") ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic", "completed_interactions")) ||
		!promptedHistory164(step, "CORTEX_STEP_STATUS_ERROR") || !answeredHere164(step) {
		return false
	}
	interactions := tool143Get(step, "completed_interactions").List()
	request := tool143Get(tool143Get(interactions.Get(0).Message(), "request").Message(), "permission").Message()
	target := tool143Get(tool143Get(request, "resource").Message(), "target").String()
	server, name, ok := strings.Cut(target, "/")
	return ok && server != "" && name != "" && !strings.Contains(name, "/") && tool == "mcp_"+server+"_"+name &&
		completedRequest(interactions, permissionRecordKind{tool: tool, action: "mcp", target: target, trigger: "TYPE_DEFAULT_FALLBACK"}, false) &&
		onlyFields(request, fieldSet("resource", "action_description", "trigger_source")) &&
		tool143Get(request, "action_description").String() == "Run "+name+" from MCP server "+server &&
		exactHistoricalError(step, "permission check failed for mcp "+strconv.Quote(target)+": user denied permission for mcp("+target+")\n"+rejectedCommandAdvice)
}
