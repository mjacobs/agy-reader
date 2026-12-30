package completeness

import (
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const unknownBoardRejection164 = "unknown tool: \"read_board\" — check spelling"
const unknownPostMessageRejection166 = "unknown tool: \"post_message\" — check spelling"

// unknownBoardRead164 reports whether the resultless wrapper is the one board
// read agy 1.6.4 was seen to refuse as a tool it does not have
// (agy-reader#q55q), though later calls in that conversation worked: INVALID
// straight from PENDING, that exact error as both texts, and the single
// argument since, which the retained call repeats as the same number. The
// daemon presents the step unchanged. swarm_wait and every other error, status
// or argument were not observed and stay unsupported (see
// unknownPostMessage166 for post_message).
func unknownBoardRead164(step, generic protoreflect.Message) bool {
	if genericToolName(step) != "read_board" || statusName(step) != "CORTEX_STEP_STATUS_INVALID" ||
		!onlyFields(generic, fieldSet("args")) || !exactHistoricalError(step, unknownBoardRejection164) ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") ||
		!exactGenericArgs(step, generic, "since") {
		return false
	}
	since, _ := genericArg(generic, "since")
	// Equal text in the call makes it a JSON number, not a string, and JSON
	// allows no leading zero or plus sign.
	_, err := strconv.ParseUint(since, 10, 63)
	called, _ := calledArguments(step)
	return err == nil && string(called["since"]) == since
}

// unknownPostMessage166 reports whether the resultless wrapper is the
// post_message call agy 1.6.6 refused as a tool it does not have before board
// tools loaded on the next turn: INVALID straight from PENDING, that exact
// error as both texts, and the single nonempty string argument text, which the
// retained call repeats without duplicate JSON keys. The daemon presents the
// step unchanged.
func unknownPostMessage166(step, generic protoreflect.Message) bool {
	if genericToolName(step) != "post_message" || statusName(step) != "CORTEX_STEP_STATUS_INVALID" ||
		!onlyFields(generic, fieldSet("args")) || !exactHistoricalError(step, unknownPostMessageRejection166) ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_INVALID") ||
		!exactGenericArgs(step, generic, "text") {
		return false
	}
	call := tool143Get(tool143Get(step, "metadata").Message(), "tool_call").Message()
	if !objectKeysUnique([]byte(tool143Get(call, "arguments_json").String())) {
		return false
	}
	text, _ := genericArg(generic, "text")
	if text == "" {
		return false
	}
	called, _ := calledArguments(step)
	s, ok := literalString(called["text"])
	return ok && s == text
}
