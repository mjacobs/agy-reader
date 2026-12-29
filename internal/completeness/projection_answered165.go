package completeness

import (
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// answeredCommand165 covers a command that ran after the user said "Yes" at its
// permission prompt in an interactive agy 1.6.5 session, and that finished or was
// interrupted. It returns the wait the ordinary response shows, which is the one
// the call asked for.
//
// The call has the arguments of commandArgs165. The step keeps the one request, its
// answer and the grant, and moves to the background only with task details. Whether
// the answer was for this command or for the conversation, the records must name
// this command and shell and belong to this step.
func answeredCommand165(step, generic, payload protoreflect.Message, name string) (uint64, bool) {
	metadata := tool143Get(step, "metadata").Message()
	hooks := tool143Get(metadata, "pre_tool_hook_results").List()
	status := statusName(step)
	exit := payload.Descriptor().Fields().ByName("exit_code")
	if name != "exa.cortex.core.tools.RunCommand" || genericToolName(step) != "run_command" ||
		(status != "CORTEX_STEP_STATUS_DONE" && (status != "CORTEX_STEP_STATUS_CANCELED" || payload.Get(exit).Int() != -1)) ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "task_details", "permissions", "completed_interactions")) ||
		!onlyFields(generic, fieldSet("args", "result")) || !commandArgs165(step, generic) || !allowedByHooks165(hooks, hooks.Len()) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") || !promptedHistory164(step, status) || !answeredHere164(step) ||
		!metadata.Has(metadata.Descriptor().Fields().ByName("completed_at")) {
		return 0, false
	}
	called, _ := calledArguments(step)
	command, _ := literalString(called["CommandLine"])
	shell := tool143Get(payload, "shell_name").String()
	daemon := called["IsDaemon"] != nil
	background := step.Has(step.Descriptor().Fields().ByName("task_details"))
	if command == "" || command != tool143Get(payload, "command_line").String() || shell == "" || tool143Get(payload, "cwd").String() == "" ||
		(background && !commandTaskDetails1523(step, daemon)) || (daemon && !background) ||
		(!acpApproval1516(step, generic, acpCommandKind1516(command, shell)) && !rememberedAnswer165(step, command, shell)) {
		return 0, false
	}
	return positiveCommandDuration(string(called["WaitMsBeforeAsync"]))
}

// rememberedAnswer165 reports whether the user answered "Yes, and always allow in
// this conversation for commands that start with PATTERN". The request suggests the
// pattern, the answer stores one rule for it, and the grant names it. The pattern
// is part of the command: its first word, a later program or all of it.
func rememberedAnswer165(step protoreflect.Message, command, shell string) bool {
	done := tool143Get(step, "completed_interactions").List().Get(0).Message()
	request, response := tool143Get(done, "request").Message(), tool143Get(done, "response").Message()
	spec, answer := tool143Get(request, "permission").Message(), tool143Get(response, "permission").Message()
	pattern := tool143Get(spec, "suggested_persist_pattern").String()
	persist := tool143Get(answer, "persist_grants").Message()
	rules := tool143Get(persist, "allow").List()
	return onlyFields(done, fieldSet("request", "response")) && onlyFields(request, fieldSet("permission")) &&
		onlyFields(response, fieldSet("trajectory_id", "step_index", "permission")) &&
		onlyFields(spec, fieldSet("resource", "persist_suggestion_type", "suggested_persist_pattern", "action_description", "trigger_source", "shell_name")) &&
		permissionResource(tool143Get(spec, "resource").Message(), permissionRecordKind{action: "command", target: command}) &&
		onlyFields(tool143Get(spec, "trigger_source").Message(), fieldSet("type")) &&
		enumName(spec, spec.Descriptor().Fields().ByName("persist_suggestion_type")) == acpSuggestedPersist &&
		tool143Get(spec, "action_description").String() != "" && tool143Get(spec, "shell_name").String() == shell &&
		pattern != "" && strings.Contains(command, pattern) &&
		onlyFields(answer, fieldSet("allow", "persist_grants")) && tool143Get(answer, "allow").Bool() &&
		onlyFields(persist, fieldSet("allow")) && rules.Len() == 1 && rules.Get(0).String() == "command("+pattern+")" &&
		approvedGrant(tool143Get(step, "permissions").Message(), permissionRecordKind{action: "command", target: pattern})
}
