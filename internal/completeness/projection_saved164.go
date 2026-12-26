package completeness

import (
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// saved164 covers steps that earlier agy releases saved and agy 1.6.4 presents:
// most from T3 Code, which answers permission prompts over ACP, and some from
// the CLI. Each rule keeps to the combinations that were seen.

const (
	extraSummaryRejection164  = "invalid arguments:\n- additional properties 'toolSummary' not allowed"
	unknownExitPlanMode164    = "unknown tool: \"exit_plan_mode\" — check spelling"
	protectedReadRejection164 = "). Matches hardcoded system protection boundary rule."
)

// answeredHere164 reports whether the step made one request, which the
// default fallback triggered, and was answered for this same step.
func answeredHere164(step protoreflect.Message) bool {
	if !notificationResponseMatchesStep(step, tool143Get(step, "metadata").Message()) {
		return false
	}
	done := tool143Get(step, "completed_interactions").List().Get(0).Message()
	request := tool143Get(tool143Get(done, "request").Message(), "permission").Message()
	trigger := tool143Get(request, "trigger_source").Message()
	return enumName(trigger, trigger.Descriptor().Fields().ByName("type")) == "TYPE_DEFAULT_FALLBACK"
}

// promptedHistory164 is the history of a call that waited for its prompt, ran
// again once it was answered, and ended in last.
func promptedHistory164(step protoreflect.Message, last ...protoreflect.Name) bool {
	return historicalTransitions(step, append([]protoreflect.Name{"CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING",
		"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING"}, last...)...)
}

// approvedFallbackMCP164 qualifies the records of a completed call_mcp_tool that
// T3 Code approved. Unlike an ACP mcp_ wrapper, its request has no description.
func approvedFallbackMCP164(step protoreflect.Message, target string) bool {
	kind := permissionRecordKind{tool: "call_mcp_tool", action: "mcp", target: target, trigger: "TYPE_DEFAULT_FALLBACK"}
	if !approvedGrant(tool143Get(step, "permissions").Message(), kind) || !completedRequest(tool143Get(step, "completed_interactions").List(), kind, true) {
		return false
	}
	done := tool143Get(step, "completed_interactions").List().Get(0).Message()
	request := tool143Get(tool143Get(done, "request").Message(), "permission").Message()
	return onlyFields(request, fieldSet("resource", "trigger_source")) && answeredHere164(step) && hookFree164(step) &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION") && promptedHistory164(step, "CORTEX_STEP_STATUS_DONE")
}

// approvedCanceledCommand164 qualifies the records of a command that was
// approved over ACP, moved to the background and was then canceled with output.
func approvedCanceledCommand164(step, generic, payload protoreflect.Message) bool {
	f := step.Descriptor().Fields()
	_, bypass := genericArg(generic, "BypassSandbox")
	_, daemon := genericArg(generic, "IsDaemon")
	return !bypass && !daemon && step.Has(f.ByName("task_details")) &&
		acpModernPermissions1516(step, generic, payload, "exa.cortex.core.tools.RunCommand") &&
		answeredHere164(step) && promptedHistory164(step, "CORTEX_STEP_STATUS_CANCELED")
}

// protectedRead164 qualifies a read_file of a path alone that agy refused
// because the file it leads to is protected. The error names that file, which
// differs from the path when the path is a link.
func protectedRead164(step, generic protoreflect.Message) (proto.Message, bool) {
	path, _ := genericArg(generic, "Path")
	if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) || !onlyFields(generic, fieldSet("args")) ||
		!exactGenericArgs(step, generic, "Path") || !hookFree164(step) || !plainFailure(step) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") {
		return nil, false
	}
	short := tool143Get(tool143Get(step, "error").Message(), "short_error").String()
	rest, named := strings.CutPrefix(short, "permission check failed for read_file "+strconv.Quote(path)+": Permission denied for read_file(")
	resolved, protected := strings.CutSuffix(rest, protectedReadRejection164)
	if !named || !protected || !verbatimURIPath(resolved) {
		return nil, false
	}
	return failedReadView163(step, generic)
}

// canceledLineRead164 qualifies a read_file of a line range that was canceled
// before it returned anything, either after its prompt or before it started.
func canceledLineRead164(step, generic protoreflect.Message) (proto.Message, bool) {
	metadata := tool143Get(step, "metadata").Message()
	path, _ := genericArg(generic, "Path")
	start, end, ok := zeroBasedLineArgs(generic)
	if !ok || statusName(step) != "CORTEX_STEP_STATUS_CANCELED" || !onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
		!onlyFields(generic, fieldSet("args")) || !exactGenericArgs(step, generic, "Path", "StartLine", "EndLine") ||
		!verbatimURIPath(path) || skillFileRead146(path) || !hookFree164(step) ||
		!metadata.Has(metadata.Descriptor().Fields().ByName("completed_at")) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		(!promptedHistory164(step, "CORTEX_STEP_STATUS_CANCELED") &&
			!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_CANCELED")) {
		return nil, false
	}
	return viewWithLines(step, path, false, start, end), true
}

// rejectedCall164 reports whether agy refused the call before running it, for
// one of two reasons: read_file or manage_task was given a toolSummary, or
// exit_plan_mode was not offered. The daemon presents the step unchanged.
func rejectedCall164(step, generic protoreflect.Message) bool {
	if statusName(step) != "CORTEX_STEP_STATUS_INVALID" || !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
		!onlyFields(generic, fieldSet("args")) || !hookFree164(step) ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") {
		return false
	}
	called, _ := calledArguments(step)
	switch genericToolName(step) {
	case "read_file":
		_, _, ok := zeroBasedLineArgs(generic)
		return ok && exactGenericArgs(step, generic, "Path", "StartLine", "EndLine", "toolSummary") && extraSummary164(step)
	case "manage_task":
		action, _ := genericArg(generic, "Action")
		return action == "list" && exactGenericArgs(step, generic, "Action", "toolSummary") && extraSummary164(step)
	case "exit_plan_mode":
		// A tool agy does not have has no source.
		metadata := tool143Get(step, "metadata").Message()
		_, isText := literalString(called["plan"])
		return isText && exactGenericArgs(step, generic, "plan") && exactHistoricalError(step, unknownExitPlanMode164) &&
			!metadata.Has(metadata.Descriptor().Fields().ByName("tool_source"))
	}
	return false
}

func extraSummary164(step protoreflect.Message) bool {
	called, _ := calledArguments(step)
	_, isText := literalString(called["toolSummary"])
	return isText && exactHistoricalError(step, extraSummaryRejection164) && historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN")
}

// timerDurationBody164 is savedDurationBody2401 with two more ways a timer
// was seen to write how long it took: tenths of a second when its condition
// stopped it within one, and, once it fired, whole seconds counted from the call, not from
// when the timer started.
func timerDurationBody164(step protoreflect.Message, text, outcome string) (string, bool) {
	if body, ok := savedDurationBody2401(step, text); ok {
		return body, true
	}
	line, body, _ := strings.Cut(text, "\n")
	value, named := strings.CutPrefix(line, "Duration: ")
	duration, err := time.ParseDuration(value)
	if !named || err != nil || duration <= 0 || duration.String() != value {
		return "", false
	}
	if duration < time.Second {
		ran, timed := searchRunTime1526(step)
		return body, timed && outcome == "cancelled_early" && duration%(100*time.Millisecond) == 0 && (ran-duration).Abs() <= 100*time.Millisecond
	}
	waited, timed := timeBetween164(step, "created_at", "completed_at")
	_, queued := timeBetween164(step, "created_at", "started_at")
	_, ran := searchRunTime1526(step)
	return body, timed && queued && ran && outcome == "fired" && duration%time.Second == 0 && (waited-duration).Abs() <= time.Second
}

// ownOutput164 reports whether uri is the file agy wrote this step's output to.
func ownOutput164(step protoreflect.Message, uri string) bool {
	source := tool143Get(tool143Get(step, "metadata").Message(), "source_trajectory_step_info").Message()
	path, ok := strings.CutPrefix(uri, "file://")
	conversation := tool143Get(source, "cascade_id").String()
	return ok && conversation != "" && verbatimURIPath(path) &&
		strings.HasSuffix(path, "/brain/"+conversation+"/.system_generated/steps/"+strconv.FormatUint(tool143Get(source, "step_index").Uint(), 10)+"/output.txt")
}

// timeBetween164 returns the time between two moments in the step's metadata.
func timeBetween164(step protoreflect.Message, from, to protoreflect.Name) (time.Duration, bool) {
	metadata := tool143Get(step, "metadata").Message()
	fields := metadata.Descriptor().Fields()
	if !metadata.Has(fields.ByName(from)) || !metadata.Has(fields.ByName(to)) {
		return 0, false
	}
	at := func(name protoreflect.Name) time.Time {
		m := tool143Get(metadata, name).Message()
		return time.Unix(tool143Get(m, "seconds").Int(), tool143Get(m, "nanos").Int())
	}
	passed := at(to).Sub(at(from))
	return passed, passed >= 0
}

// requestedParentSegments164 reports whether path is the one the call asked for
// and would be a verbatimURIPath but for its ".." segments. The daemon leaves
// them in the file URI of a completed read. The read seen needed no approval.
func requestedParentSegments164(step, generic protoreflect.Message, path string) bool {
	if requested, _ := genericArg(generic, "Path"); requested != path || !argumentsPresented(generic, step) ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) {
		return false
	}
	segments := strings.Split(path, "/")
	kept := segments[:0:0]
	for _, segment := range segments {
		if segment != ".." {
			kept = append(kept, segment)
		}
	}
	return len(kept) < len(segments) && verbatimURIPath(strings.Join(kept, "/"))
}
