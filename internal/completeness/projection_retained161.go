package completeness

import (
	"fmt"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// agy 1.6.1 returns these cleared calls verbatim. Plan-mode steps have
// no generic field at all. The other four tools keep only render details.
func clearedCall161(step protoreflect.Message) bool {
	if statusName(step) != "CORTEX_STEP_STATUS_CLEARED" ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") || !historicalTransitions(step) {
		return false
	}
	call := tool143Get(tool143Get(step, "metadata").Message(), "tool_call").Message()
	if !onlyFields(call, fieldSet("id", "name")) || tool143Get(call, "id").String() == "" {
		return false
	}
	switch genericToolName(step) {
	case "enter_plan_mode", "exit_plan_mode":
		return onlyFields(step, fieldSet("type", "status", "metadata"))
	case "invoke_subagent", "edit_file", "write_file", "search_web":
		generic := tool143Get(step, "generic").Message()
		return onlyFields(step, fieldSet("type", "status", "metadata", "generic")) && onlyFields(generic, fieldSet("result")) &&
			renderOnlyDesktopResult(tool143Get(generic, "result").Message())
	}
	return false
}

// The failed call kept one proposed subagent, no child results, and an
// error naming the unavailable type. The ordinary response keeps the
// error and the complete tool call, including the requested model.
func unavailableSubagent161(step, generic, result, payload protoreflect.Message) bool {
	if !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, desktopPending, desktopRunning, "CORTEX_STEP_STATUS_ERROR") ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
		!onlyFields(result, fieldSet("payload", "step_render_info")) || !result.Has(result.Descriptor().Fields().ByName("step_render_info")) ||
		!onlyFields(payload, fieldSet("subagents")) || !exactGenericArgs(step, generic, "Model", "Prompt", "Role", "TypeName") {
		return false
	}
	subs := tool143Get(payload, "subagents").List()
	if subs.Len() != 1 {
		return false
	}
	spec := subs.Get(0).Message()
	if !onlyFields(spec, fieldSet("type_name", "role", "initial_prompt", "inherit")) || !tool143Get(spec, "inherit").Bool() {
		return false
	}
	called, _ := calledArguments(step)
	model, modelOK := literalString(called["Model"])
	name, nameOK := literalString(called["TypeName"])
	role, roleOK := literalString(called["Role"])
	prompt, promptOK := literalString(called["Prompt"])
	return modelOK && model != "" && nameOK && name != "" && roleOK && role != "" && promptOK && prompt != "" &&
		tool143Get(spec, "type_name").String() == name && tool143Get(spec, "role").String() == role &&
		tool143Get(spec, "initial_prompt").String() == prompt &&
		exactHistoricalError(step, fmt.Sprintf("subagent %q not found or not allowed to be invoked", name))
}
