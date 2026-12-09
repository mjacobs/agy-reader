package completeness

import (
	"errors"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// pathRejection is the error Antigravity desktop records, as both short and
// full text, for an edit_file call whose arguments lack the required Path.
const pathRejection = "invalid arguments:\n- missing property 'Path'"

// qualifyInvalidEditPath accepts an edit_file call that Antigravity desktop
// rejected for its missing Path argument before running the tool or any hook
// (agy-reader#5rmg). The model sent an ordered Edits list and no Path. The one
// saved example stores a resultless generic wrapper with status INVALID, the
// history PENDING, INVALID, the built-in tool source, no hook result, exactly
// pathRejection as the outer error, and Edits as the only argument, repeated
// by the retained tool call. The daemon presents the wrapper unchanged, so the
// pass-through comparison covers every byte of it, as for the rejected
// run_command (qualifyInvalidCwd1412, qualifyInvalidMissingSummary).
//
// The list must be what a failed multi-edit call holds (multiEditList): each
// entry a string Target and Replacement and nothing else. A different
// rejected property, another argument (a call that has Path or toolSummary was
// not rejected for lacking Path), status, history, tool source, hook result,
// permission or interaction record, result or wrapper field stays unsupported.
func qualifyInvalidEditPath(step, generic protoreflect.Message) error {
	unsupported := errors.New("unsupported invalid edit_file")
	if genericToolName(step) != "edit_file" || statusName(step) != "CORTEX_STEP_STATUS_INVALID" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) ||
		!onlyFields(generic, fieldSet("args")) ||
		!exactHistoricalError(step, pathRejection) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") ||
		tool143Get(tool143Get(step, "metadata").Message(), "pre_tool_hook_results").List().Len() != 0 ||
		!exactGenericArgs(step, generic, "Edits") || !multiEditList(step) {
		return unsupported
	}
	return nil
}
