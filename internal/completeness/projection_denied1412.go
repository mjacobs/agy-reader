package completeness

import (
	"errors"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// preToolHookDenial starts the outer error agy records for a tool call that a
// PreToolUse hook denied; the hook's reason follows it.
const preToolHookDenial = "tool call denied by pre-tool hook: "

// noHookReason starts the reason agy 1.6.5 writes for a hook that gave none, or
// only white space: `no reason provided by hook "NAME"`. The saved hook result
// keeps what the hook gave. Earlier releases left the reason empty.
const noHookReason = "no reason provided by hook "

// deniedByPreToolHook reports whether a step's metadata records a deny by its
// last pre-tool hook, holding only a decision and a reason, after any other
// hooks allowed the call, and the step's short error is preToolHookDenial
// followed by that reason. agy stops at the first denial and stores every
// hook-denied call this way, whatever the tool; how the ordinary response
// presents the step depends on the tool and is qualified per tool.
func deniedByPreToolHook(step protoreflect.Message) bool {
	hooks := tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List()
	if hooks.Len() == 0 || !allowedByHooks165(hooks, hooks.Len()-1) {
		return false
	}
	hook := hooks.Get(hooks.Len() - 1).Message()
	if !onlyFields(hook, fieldSet("decision", "reason")) || tool143Get(hook, "decision").String() != "deny" {
		return false
	}
	reason := tool143Get(hook, "reason").String()
	said, ok := strings.CutPrefix(tool143Get(tool143Get(step, "error").Message(), "short_error").String(), preToolHookDenial)
	if !ok || said == reason {
		return ok
	}
	quoted, unexplained := strings.CutPrefix(said, noHookReason)
	name, err := strconv.Unquote(quoted)
	return unexplained && strings.TrimSpace(reason) == "" && err == nil && name != "" && strconv.Quote(name) == quoted
}

// onlyHookResult returns the step's pre-tool hook result when it records
// exactly one.
func onlyHookResult(step protoreflect.Message) (protoreflect.Message, bool) {
	hooks := tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List()
	if hooks.Len() != 1 {
		return nil, false
	}
	return hooks.Get(0).Message(), true
}

// plainFailure reports whether the step's outer error holds only short and
// full error text, both equal and nonempty, as on every hook-denied read_file
// and failed manage_task captured with agy 1.4.12.
func plainFailure(step protoreflect.Message) bool {
	outer := tool143Get(step, "error").Message()
	short := tool143Get(outer, "short_error").String()
	return onlyFields(outer, fieldSet("short_error", "full_error")) && short != "" &&
		tool143Get(outer, "full_error").String() == short
}

// exactGenericArgs reports whether the call carries exactly the named
// arguments, and the retained tool call repeats them.
func exactGenericArgs(step, generic protoreflect.Message, names ...string) bool {
	args := tool143Get(generic, "args").Map()
	if args.Len() != len(names) || !stringMapKeysAllowed(args, names...) {
		return false
	}
	return argumentsPresented(generic, step)
}

// qualifyFailedManageTask1412 accepts a resultless manage_task wrapper with
// status ERROR, which the ordinary response presents unchanged, so the
// pass-through comparison covers every byte of it. Native agy 1.4.12 captures
// stored it for two causes, alike apart from the hook result and the error:
//
//   - a PreToolUse hook denied the call (agy-reader#gs51): a last hook result
//     whose reason the error repeats (deniedByPreToolHook); observed
//     with Action list;
//   - a kill that arrived after its task had finished: one allow hook result
//     with no reason and the error `cannot kill task "<TaskId>": task is not
//     running (status: DONE)`, the task ID quoted as Go %q.
//
// Both errors hold equal short and full text only. The arguments are limited
// to Action and TaskId (TaskId required for, and only seen with, kill) and must
// be repeated by the retained tool call. Another hook result, error, status in
// the error, action for the late kill, or argument stays unsupported.
func qualifyFailedManageTask1412(step, generic protoreflect.Message) error {
	unsupported := errors.New("unsupported failed manage_task")
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" || !plainFailure(step) {
		return unsupported
	}
	action, _ := genericArg(generic, "Action")
	taskID, hasTask := genericArg(generic, "TaskId")
	if hasTask {
		if !exactGenericArgs(step, generic, "Action", "TaskId") {
			return unsupported
		}
	} else if !exactGenericArgs(step, generic, "Action") {
		return unsupported
	}
	if action == "" {
		return unsupported
	}
	if deniedByPreToolHook(step) {
		if !historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") {
			return unsupported
		}
		return nil
	}
	hook, ok := onlyHookResult(step)
	if !ok || !onlyFields(hook, fieldSet("decision")) || tool143Get(hook, "decision").String() != "allow" {
		return unsupported
	}
	short := tool143Get(tool143Get(step, "error").Message(), "short_error").String()
	if action != "kill" || taskID == "" ||
		short != "cannot kill task "+strconv.Quote(taskID)+": task is not running (status: DONE)" {
		return unsupported
	}
	return nil
}
