package completeness

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	desktopPending  = "CORTEX_STEP_STATUS_PENDING"
	desktopRunning  = "CORTEX_STEP_STATUS_RUNNING"
	desktopDone     = "CORTEX_STEP_STATUS_DONE"
	desktopWaiting  = "CORTEX_STEP_STATUS_WAITING"
	desktopCanceled = "CORTEX_STEP_STATUS_CANCELED"
)

// Desktop 2.36.0 keeps focus updates, cleared tools and rejected shell calls
// as generic steps. Verification compares every field of these wrappers.
func qualifiedDesktopPassthrough(step, generic protoreflect.Message) bool {
	tool, status := genericToolName(step), statusName(step)
	if !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return false
	}
	result := tool143Get(generic, "result").Message()
	switch {
	case status == "CORTEX_STEP_STATUS_CLEARED" && (tool == "update_focus" || tool == "read_file" || tool == "run_command"):
		return onlyFields(step, fieldSet("type", "status", "metadata", "generic")) &&
			onlyFields(generic, fieldSet("result")) && renderOnlyDesktopResult(result) && historicalTransitions(step)
	case tool == "update_focus" && status == desktopDone:
		focus, _ := genericArg(generic, "focus")
		return focus != "" && onlyFields(step, fieldSet("type", "status", "metadata", "generic")) &&
			onlyFields(result, fieldSet("result", "full_output_uri", "step_render_info")) &&
			exactGenericArgs(step, generic, "focus") &&
			historicalTransitions(step, desktopPending, desktopRunning, desktopDone)
	case tool == "run_command" && status == "CORTEX_STEP_STATUS_INVALID":
		_, _, ok := desktopBypassArguments(step, generic)
		return ok && onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) &&
			onlyFields(generic, fieldSet("args")) && historicalTransitions(step, desktopPending, status) &&
			exactHistoricalError(step, "invalid arguments:\n- additional properties 'BypassSandbox' not allowed")
	}
	return false
}

func renderOnlyDesktopResult(result protoreflect.Message) bool {
	return result.Has(result.Descriptor().Fields().ByName("step_render_info")) &&
		onlyFields(result, fieldSet("step_render_info"))
}

func desktopBypassArguments(step, generic protoreflect.Message) (command string, wait uint64, ok bool) {
	return desktopBypassCommandArgs(step, generic, false)
}

func desktopBypassCommandArgs(step, generic protoreflect.Message, allowFastWait bool) (command string, wait uint64, ok bool) {
	names := []string{"CommandLine", "BypassSandbox", "WaitMsBeforeAsync", "toolSummary"}
	timeout, timed := genericArg(generic, "NotificationTimeoutSeconds")
	if timed {
		if _, ok := positiveCommandDuration(timeout); !ok {
			return "", 0, false
		}
		names = append(names, "NotificationTimeoutSeconds")
	}
	if !exactGenericArgs(step, generic, names...) {
		return "", 0, false
	}
	called, _ := calledArguments(step)
	command, validCommand := literalString(called["CommandLine"])
	_, summary := literalString(called["toolSummary"])
	wait, validWait := positiveCommandDuration(string(called["WaitMsBeforeAsync"]))
	waitAllowed := wait == 5000 || wait == 10000 || (allowFastWait && wait == 1000)
	return command, wait, validCommand && command != "" && summary && validWait &&
		waitAllowed && string(called["BypassSandbox"]) == "true" &&
		(!timed || timeout == string(called["NotificationTimeoutSeconds"]))
}

func desktopResultlessCancellation(step, generic protoreflect.Message) (proto.Message, bool) {
	meta := tool143Get(step, "metadata").Message()
	if statusName(step) != desktopCanceled || !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
		!onlyFields(generic, fieldSet("args")) ||
		!meta.Has(meta.Descriptor().Fields().ByName("completed_at")) {
		return nil, false
	}
	unstarted := historicalTransitions(step, desktopPending, desktopCanceled)
	path, _ := genericArg(generic, "Path")
	switch genericToolName(step) {
	case "edit_file":
		interrupted := historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopCanceled)
		if (unstarted || interrupted) && verbatimURIPath(path) && exactGenericArgs(step, generic, "Path", "Target", "Replacement") {
			return editWithoutResult(step, path), true
		}
	case "write_file":
		if unstarted && verbatimURIPath(path) && exactGenericArgs(step, generic, "Path", "Content", "Overwrite") {
			called, _ := calledArguments(step)
			if string(called["Overwrite"]) == "true" {
				return writeWithoutResult(step, path, true), true
			}
		}
	case "run_command":
		command, _, ok := desktopBypassArguments(step, generic)
		if unstarted && ok {
			return commandWithoutOutput(step, command), true
		}
	}
	return nil, false
}

func desktopBackgroundCancellation(step, generic protoreflect.Message) bool {
	_, _, ok := desktopBypassArguments(step, generic)
	return ok && desktopAutoApprovedCommand(step, desktopCanceled) && notificationBackgroundTask(step)
}

func desktopAutoApprovedCommand(step protoreflect.Message, status protoreflect.Name) bool {
	meta := tool143Get(step, "metadata").Message()
	hook, hooked := onlyHookResult(step)
	return hooked && onlyFields(hook, fieldSet("decision", "reason")) && tool143Get(hook, "decision").String() == "auto_approve" &&
		tool143Get(hook, "reason").String() != "" && historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
		meta.Has(meta.Descriptor().Fields().ByName("completed_at")) && historicalTransitions(step, desktopPending, desktopRunning, status)
}

func desktopCompletedCommandWait(step, generic, payload protoreflect.Message, prompted bool) (uint64, bool) {
	background := step.Has(step.Descriptor().Fields().ByName("task_details"))
	command, wait, ok := desktopBypassCommandArgs(step, generic, !prompted && background)
	if !ok || command != tool143Get(payload, "command_line").String() {
		return 0, false
	}
	_, timed := genericArg(generic, "NotificationTimeoutSeconds")
	if prompted {
		return wait, wait != 1000 && (!timed || (background && notificationBackgroundTask(step)))
	}
	if wait == 1000 && !timed {
		return 0, false
	}
	return wait, timed && desktopAutoApprovedCommand(step, desktopDone) && (!background || notificationBackgroundTask(step))
}

// Desktop permits remembering an approval for a rule. The RPC keeps both
// permission records on the cloned native step. Match the request to the
// payload and the recorded grant to the single rule written by the answer.
func desktopPersistedApproval(step, generic, payload protoreflect.Message, payloadType string) bool {
	persisted, _ := desktopApprovalRecords(step, generic, payload, payloadType)
	return persisted
}

// desktopCommandOnceApproval qualifies a PERMISSION_SCOPE_ONCE command approval
// only when its wait also qualifies, leaving unqualified offline records on the
// general offline export path while strict verification still refuses them.
func desktopCommandOnceApproval(step, generic, payload protoreflect.Message, payloadType string) bool {
	_, once := desktopApprovalRecords(step, generic, payload, payloadType)
	if !once {
		return false
	}
	_, ok := desktopCompletedCommandWait(step, generic, payload, true)
	return ok
}

func desktopApprovalRecords(step, generic, payload protoreflect.Message, payloadType string) (persisted, once bool) {
	tool := genericToolName(step)
	kind := permissionRecordKind{}
	switch payloadType {
	case "exa.cortex.core.tools.RunCommand":
		if tool != "run_command" {
			return false, false
		}
		kind.action = "command"
		kind.target = tool143Get(payload, "command_line").String()
		kind.shell = tool143Get(payload, "shell_name").String()
	case "exa.cortex.core.tools.FileEdit":
		if tool != "edit_file" && tool != "write_file" {
			return false, false
		}
		kind.action = "write_file"
		kind.target = tool143Get(payload, "path").String()
		path, _ := genericArg(generic, "Path")
		if path != kind.target {
			return false, false
		}
	default:
		return false, false
	}
	meta := tool143Get(step, "metadata").Message()
	if statusName(step) != desktopDone || !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopDone) ||
		!argumentsPresented(generic, step) || !notificationResponseMatchesStep(step, meta) || kind.target == "" {
		return false, false
	}
	interactions := tool143Get(step, "completed_interactions").List()
	done := interactions.Get(0).Message()
	request := tool143Get(done, "request").Message()
	response := tool143Get(done, "response").Message()
	spec := tool143Get(request, "permission").Message()
	trigger := tool143Get(spec, "trigger_source").Message()
	if !onlyFields(done, fieldSet("request", "response")) || !onlyFields(request, fieldSet("permission")) ||
		!onlyFields(response, fieldSet("trajectory_id", "step_index", "permission")) ||
		!onlyFields(spec, fieldSet("resource", "action_description", "trigger_source", "persist_suggestion_type", "suggested_persist_pattern", "reason", "shell_name")) ||
		!permissionResource(tool143Get(spec, "resource").Message(), kind) ||
		!onlyFields(trigger, fieldSet("type")) || enumName(trigger, trigger.Descriptor().Fields().ByName("type")) != "TYPE_DEFAULT_FALLBACK" ||
		tool143Get(spec, "action_description").String() == "" || tool143Get(spec, "shell_name").String() != kind.shell {
		return false, false
	}
	if kind.action == "command" {
		hook, ok := onlyHookResult(step)
		if !ok || kind.shell == "" || !onlyFields(hook, fieldSet("decision", "reason")) ||
			tool143Get(hook, "decision").String() != "ask" || tool143Get(hook, "reason").String() == "" ||
			tool143Get(spec, "reason").String() != tool143Get(hook, "reason").String() {
			return false, false
		}
	} else if tool143Get(meta, "pre_tool_hook_results").List().Len() != 0 || tool143Get(spec, "reason").String() != "" {
		return false, false
	}
	pattern := tool143Get(spec, "suggested_persist_pattern").String()
	suggestion := spec.Descriptor().Fields().ByName("persist_suggestion_type")
	if pattern != "" {
		if enumName(spec, suggestion) != acpSuggestedPersist {
			return false, false
		}
	} else if spec.Has(suggestion) || spec.Has(spec.Descriptor().Fields().ByName("suggested_persist_pattern")) {
		return false, false
	}
	answer := tool143Get(response, "permission").Message()
	scope := enumName(answer, answer.Descriptor().Fields().ByName("scope"))
	onceScope := onlyFields(answer, fieldSet("allow", "scope")) && tool143Get(answer, "allow").Bool() &&
		scope == "PERMISSION_SCOPE_ONCE"
	persistedScope := onlyFields(answer, fieldSet("allow", "persist_grants", "scope")) && tool143Get(answer, "allow").Bool() &&
		(scope == "PERMISSION_SCOPE_GLOBAL" || scope == "PERMISSION_SCOPE_CONVERSATION")
	if !onceScope && !persistedScope {
		return false, false
	}
	permissions := tool143Get(step, "permissions").Message()
	grants := tool143Get(permissions, "permission_grants").List()
	if !onlyFields(permissions, fieldSet("permission_grants")) || grants.Len() != 1 {
		return false, false
	}
	grant := grants.Get(0).Message()
	grantTarget := tool143Get(grant, "target").String()
	if grantTarget == "" || !onlyFields(grant, fieldSet("allow", "action", "target", "resource", "scope")) ||
		!tool143Get(grant, "allow").Bool() || tool143Get(grant, "action").String() != kind.action ||
		enumName(grant, grant.Descriptor().Fields().ByName("scope")) != scope {
		return false, false
	}
	if onceScope {
		return false, kind.action == "command" && grantTarget == kind.target &&
			permissionResource(tool143Get(grant, "resource").Message(), kind)
	}
	persist := tool143Get(answer, "persist_grants").Message()
	allowed := tool143Get(persist, "allow").List()
	kind.target = grantTarget
	return onlyFields(persist, fieldSet("allow")) && allowed.Len() == 1 &&
		permissionResource(tool143Get(grant, "resource").Message(), kind) &&
		allowed.Get(0).String() == kind.action+"("+kind.target+")", false
}

var desktopOversizeRead = regexp.MustCompile(`^file size \([1-9][0-9]* bytes / [0-9]+(?:\.[0-9]+)? MB\) exceeds the 100 MB limit$`)
var desktopOffsetRead = regexp.MustCompile(`^([1-9][0-9]*|0) bytes\) of lines ([1-9][0-9]*)-([1-9][0-9]*)$`)

// Failed desktop reads present their requested range without file contents.
// The outer error and tool call stay on the step, including the byte offset.
func desktopFailedRead(step, generic protoreflect.Message) (proto.Message, bool) {
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" || !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) || !plainFailure(step) ||
		!historicalTransitions(step, desktopPending, desktopRunning, "CORTEX_STEP_STATUS_ERROR") {
		return nil, false
	}
	resultField := generic.Descriptor().Fields().ByName("result")
	if generic.Has(resultField) && !onlyFields(generic.Get(resultField).Message(), fieldSet("step_render_info")) {
		return nil, false
	}
	path, _ := genericArg(generic, "Path")
	if !verbatimURIPath(path) || skillFileRead146(path) {
		return nil, false
	}
	called, _ := calledArguments(step)
	a, aOK := positiveCommandDuration(string(called["StartLine"]))
	b, bOK := positiveCommandDuration(string(called["EndLine"]))
	_, hasEnd := genericArg(generic, "EndLine")
	_, hasOffset := genericArg(generic, "ByteOffset")
	if !aOK || a > 1<<32 || (hasEnd && (!bOK || b > 1<<32)) {
		return nil, false
	}
	names := []string{"Path", "StartLine"}
	if hasEnd {
		names = append(names, "EndLine")
	} else if !hasOffset || !renderOnlyDesktopResult(tool143Get(generic, "result").Message()) {
		return nil, false
	}
	if hasOffset {
		names = append(names, "ByteOffset")
	}
	if !exactGenericArgs(step, generic, names...) {
		return nil, false
	}
	failure := tool143Get(tool143Get(step, "error").Message(), "short_error").String()
	if offset, hasOffset := called["ByteOffset"]; hasOffset {
		prefix := fmt.Sprintf("invalid ByteOffset: offset %s is beyond the content length (", offset)
		detail, matches := strings.CutPrefix(failure, prefix)
		parts := desktopOffsetRead.FindStringSubmatch(detail)
		value, valid := positiveCommandDuration(string(offset))
		if !matches || !valid || parts == nil || parts[2] != string(called["StartLine"]) {
			return nil, false
		}
		contentBytes, err := strconv.ParseUint(parts[1], 10, 64)
		last, ok := positiveCommandDuration(parts[3])
		if err != nil || value <= contentBytes || !ok || last < a || last > 1<<32 || (hasEnd && last != b) {
			return nil, false
		}
		// With no EndLine the error names the last available line, but
		// agy presents only the requested start in the file view.
		if !hasEnd {
			return viewWithLines(step, path, false, a-1, 0), true
		}
	} else if a > b {
		if failure != fmt.Sprintf("invalid line range: StartLine %d is greater than EndLine %d", a, b) {
			return nil, false
		}
	} else {
		oversize, matches := strings.CutPrefix(failure, fmt.Sprintf("cannot read %q: ", path))
		protected := fmt.Sprintf("permission check failed for read_file %q: Permission denied for read_file(%s). Matches hardcoded system protection boundary rule.", path, path)
		if (!matches || !desktopOversizeRead.MatchString(oversize)) && failure != protected {
			return nil, false
		}
	}
	return viewWithLines(step, path, false, a-1, b-1), true
}
