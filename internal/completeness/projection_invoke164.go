package completeness

import (
	"errors"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// projectFailedInvoke164 returns the step the ordinary response presents for an
// invoke_subagent call that failed before agy proposed a subagent. The saved
// step has only the arguments and an error. The response shows an empty
// INVOKE_SUBAGENT step with that error and the complete tool call.
func projectFailedInvoke164(step, generic protoreflect.Message) (proto.Message, error) {
	e := tool143Get(step, "error").Message()
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) ||
		!onlyFields(generic, fieldSet("args")) ||
		!genericArgsAllowed(generic, "Model", "Prompt", "Role", "TypeName", "Workspace") || !argumentsPresented(generic, step) ||
		tool143Get(e, "short_error").String() == "" ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return nil, errors.New("unsupported failed invoke_subagent call")
	}
	out := proto.Clone(step.Interface())
	tool143Native(out.ProtoReflect(), "INVOKE_SUBAGENT", "invoke_subagent")
	return out, nil
}

// qualifyRejectedOption164 accepts a read_file call that carried a media option
// the model's tool does not have. Argument validation rejects the call before it
// runs, and the ordinary response repeats the saved step. The error must name
// the one option the call used.
func qualifyRejectedOption164(step, generic protoreflect.Message) bool {
	for _, option := range []string{"AudioOptions", "DocumentOptions", "ImageOptions", "SpreadsheetOptions", "VideoOptions"} {
		if exactGenericArgs(step, generic, "Path", option) {
			return rejectedEdit162(step, generic, "CORTEX_STEP_STATUS_INVALID", "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") &&
				exactHistoricalError(step, "invalid arguments:\n- additional properties '"+option+"' not allowed")
		}
	}
	return false
}

// failedMediaWindow164 reports whether a read ran and failed on the media
// option it carried, such as a start time after its end time, before it had any
// result to save.
func failedMediaWindow164(step, generic protoreflect.Message) bool {
	return statusName(step) == "CORTEX_STEP_STATUS_ERROR" && mediaOptionOnly163(generic) &&
		tool143Get(generic, "args").Map().Len() == 2 && !errorStartsWith(step, preToolHookDenial) &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR")
}

// failedSubagentStart164 accepts an invoke_subagent call that failed after agy
// had proposed its one subagent, such as when a Git hook refused the subagent's
// worktree. The saved proposal must repeat the call, and the ordinary response
// shows it with the error.
func failedSubagentStart164(step, generic, result, payload protoreflect.Message) bool {
	subs := tool143Get(payload, "subagents").List()
	if !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") || !plainFailure(step) ||
		!historicalTransitions(step, desktopPending, desktopRunning, desktopError) ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
		!onlyFields(result, fieldSet("payload", "step_render_info")) ||
		!onlyFields(payload, fieldSet("subagents")) || subs.Len() != 1 || !argumentsPresented(generic, step) {
		return false
	}
	spec := subs.Get(0).Message()
	for arg, field := range map[string]protoreflect.Name{"TypeName": "type_name", "Role": "role", "Prompt": "initial_prompt"} {
		if value, _ := genericArg(generic, arg); value == "" || tool143Get(spec, field).String() != value {
			return false
		}
	}
	workspace, _ := genericArg(generic, "Workspace")
	branch := tool143Get(spec, "branch").String()
	return onlyFields(spec, fieldSet("type_name", "role", "initial_prompt", "inherit", "branch", "model", "model_option")) &&
		(branch != "") == (workspace == "branch") && tool143Get(spec, "inherit").Bool() == (branch == "")
}

// hookedQuestion164 reports whether a question was asked after a PreToolUse hook
// had sent it to the user for permission, no hook denied it, and the user (or a headless run)
// allowed it. agy 1.6.4 then asks the question on the same step, which saves
// both requests in order and one grant. Every record stays on the shown step.
func hookedQuestion164(step protoreflect.Message) bool {
	const target = "tool:ask_question"
	hooks := tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List()
	interactions := tool143Get(step, "completed_interactions").List()
	permissions := tool143Get(step, "permissions").Message()
	grants := tool143Get(permissions, "permission_grants").List()
	asks := 0
	for i := range hooks.Len() {
		switch tool143Get(hooks.Get(i).Message(), "decision").String() {
		case "ask":
			asks++
		case "deny":
			return false
		}
	}
	if asks == 0 || interactions.Len() != 2 || grants.Len() != 1 || !onlyFields(permissions, fieldSet("permission_grants")) {
		return false
	}
	done, grant := interactions.Get(0).Message(), grants.Get(0).Message()
	request, response := tool143Get(done, "request").Message(), tool143Get(done, "response").Message()
	asked, answer := tool143Get(request, "permission").Message(), tool143Get(response, "permission").Message()
	return interactionMatchesStep(step, done) && onlyFields(done, fieldSet("request", "response")) &&
		onlyFields(request, fieldSet("permission")) && onlyFields(response, fieldSet("trajectory_id", "step_index", "permission")) &&
		permissionResource(tool143Get(asked, "resource").Message(), permissionRecordKind{action: "custom", target: target}) &&
		onlyFields(answer, fieldSet("allow", "scope")) && tool143Get(answer, "allow").Bool() &&
		onlyFields(grant, fieldSet("allow", "action", "target", "resource", "scope")) && tool143Get(grant, "allow").Bool() &&
		tool143Get(grant, "action").String() == "custom" && tool143Get(grant, "target").String() == target &&
		tool143Get(grant, "scope").Enum() == tool143Get(answer, "scope").Enum()
}
