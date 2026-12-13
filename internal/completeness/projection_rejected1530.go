package completeness

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const planEditDenial = "Plan mode is on, and edit_file changes the workspace. Plan mode is read-only: finish the plan and call exit_plan_mode with it; the execution model makes the changes."

// projectRejected1530 handles only resultless errors. The ordinary response
// retains the rejected finish and exit_plan_mode calls verbatim. For a denied
// edit it replaces the wrapper with the requested file action, retaining the
// original call, hook decisions and error.
func projectRejected1530(step, generic protoreflect.Message, tool string) (proto.Message, error) {
	unsupported := errors.New("unsupported rejected tool call")
	metadata := tool143Get(step, "metadata").Message()
	if !onlyFields(generic, fieldSet("args")) || !plainFailure(step) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") || enumName(metadata, metadata.Descriptor().Fields().ByName("source")) != "CORTEX_STEP_SOURCE_MODEL" {
		return nil, unsupported
	}
	hooks := tool143Get(metadata, "pre_tool_hook_results").List()
	if tool == "finish" {
		if statusName(step) != "CORTEX_STEP_STATUS_INVALID" || hooks.Len() != 0 ||
			!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") || !missingFindingEndLine(step, generic) {
			return nil, unsupported
		}
		return nil, nil
	}
	if statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") {
		return nil, unsupported
	}
	switch tool {
	case "exit_plan_mode":
		called, _ := calledArguments(step)
		plan, ok := literalString(called["plan"])
		if !ok || plan == "" || !exactGenericArgs(step, generic, "plan") || !deniedByPreToolHook(step) ||
			exactHistoricalError(step, preToolHookDenial) {
			return nil, unsupported
		}
		return nil, nil
	case "edit_file":
		path, _ := genericArg(generic, "Path")
		if hooks.Len() != 2 || !exactHistoricalError(step, preToolHookDenial+planEditDenial) ||
			!verbatimURIPath(path) || !exactGenericArgs(step, generic, "Path", "Edits") || !multiEditList(step) {
			return nil, unsupported
		}
		first, last := hooks.Get(0).Message(), hooks.Get(1).Message()
		if !onlyFields(first, fieldSet("decision")) || tool143Get(first, "decision").String() != "allow" ||
			!onlyFields(last, fieldSet("decision", "reason")) || tool143Get(last, "decision").String() != "deny" ||
			tool143Get(last, "reason").String() != planEditDenial {
			return nil, unsupported
		}
		return editWithoutResult(step, path), nil
	}
	return nil, unsupported
}

// A review can finish successfully after the model retries. Check the
// rejected call independently, including the indexes named by its error.
func missingFindingEndLine(step, generic protoreflect.Message) bool {
	if !exactGenericArgs(step, generic, "examined_files", "findings", "fix_checks", "limitations", "skipped_files", "summary") {
		return false
	}
	called, ok := calledArguments(step)
	if !ok {
		return false
	}
	if _, ok := literalString(called["summary"]); !ok {
		return false
	}
	for _, key := range []string{"examined_files", "fix_checks", "limitations", "skipped_files"} {
		if raw := called[key]; len(raw) == 0 || raw[0] != '[' {
			return false
		}
	}
	var findings []map[string]json.RawMessage
	if json.Unmarshal(called["findings"], &findings) != nil || len(findings) < 1 || len(findings) > 2 {
		return false
	}
	var want strings.Builder
	want.WriteString("invalid arguments:")
	for i, f := range findings {
		if len(f) == 0 || f["end_line"] != nil {
			return false
		}
		want.WriteString("\n- at '/findings/" + strconv.Itoa(i) + "': missing property 'end_line'")
	}
	return exactHistoricalError(step, want.String())
}
