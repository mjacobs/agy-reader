package completeness

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// missingReplacement is the error agy 1.6.2 records, as both short and full
// text, for an edit_file call that names a Target but no Replacement.
const missingReplacement = "Replacement is required; use an empty string to delete the Target"

// projectMissingReplacement162 accepts an edit_file call agy 1.6.2 refused
// because the model left out the replacement text. Earlier releases ran it and
// deleted the target. The call stops before the edit starts, so the saved step
// has arguments and an error but no result. The ordinary response presents the
// requested file action, as for any other failed edit.
func projectMissingReplacement162(step, generic protoreflect.Message) (proto.Message, error) {
	// The saved text copy of a JSON null is "null", so read both arguments from
	// the call itself. exactGenericArgs checks that the copies agree.
	called, _ := calledArguments(step)
	path, pathOK := literalString(called["Path"])
	target, targetOK := literalString(called["Target"])
	if !pathOK || !targetOK || !rejectedEdit162(step, generic, "CORTEX_STEP_STATUS_ERROR", "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") ||
		!exactHistoricalError(step, missingReplacement) || !verbatimURIPath(path) || target == "" ||
		!exactGenericArgs(step, generic, "Path", "Target") {
		return nil, errors.New("unsupported edit_file without a replacement")
	}
	return editWithoutResult(step, path), nil
}

// qualifyMissingReplacement162 accepts the ordered Edits form of the same
// mistake. Argument validation rejects that call before it runs, and the
// ordinary response presents the saved wrapper unchanged. The error must name
// every edit that lacks a Replacement, by its index, and no other.
func qualifyMissingReplacement162(step, generic protoreflect.Message) error {
	unsupported := errors.New("unsupported edit_file without a replacement")
	called, _ := calledArguments(step)
	path, pathOK := literalString(called["Path"])
	if !pathOK || !rejectedEdit162(step, generic, "CORTEX_STEP_STATUS_INVALID", "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") ||
		!verbatimURIPath(path) || !exactGenericArgs(step, generic, "Path", "Edits") {
		return unsupported
	}
	var edits []map[string]json.RawMessage
	if json.Unmarshal(called["Edits"], &edits) != nil {
		return unsupported
	}
	var want strings.Builder
	want.WriteString("invalid arguments:")
	missing := 0
	for i, edit := range edits {
		if _, ok := literalString(edit["Target"]); !ok {
			return unsupported
		}
		if _, present := edit["Replacement"]; !present && len(edit) == 1 {
			missing++
			want.WriteString("\n- at '/Edits/" + strconv.Itoa(i) + "': missing property 'Replacement'")
			continue
		}
		if _, ok := literalString(edit["Replacement"]); !ok || len(edit) != 2 {
			return unsupported
		}
	}
	// Only one missing replacement was observed; how agy joins or orders
	// several is unknown.
	if missing != 1 || !exactHistoricalError(step, want.String()) {
		return unsupported
	}
	return nil
}

func rejectedEdit162(step, generic protoreflect.Message, status protoreflect.Name, history ...protoreflect.Name) bool {
	metadata := tool143Get(step, "metadata").Message()
	return statusName(step) == status && historicalTransitions(step, history...) &&
		onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) && onlyFields(generic, fieldSet("args")) &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
		tool143Get(metadata, "pre_tool_hook_results").List().Len() == 0
}
