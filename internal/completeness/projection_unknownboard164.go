package completeness

import (
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const unknownBoardRejection164 = "unknown tool: \"read_board\" — check spelling"

// unknownBoardRead164 reports whether the resultless wrapper is the one board
// read agy 1.6.4 was seen to refuse as a tool it does not have
// (agy-reader#q55q), though later calls in that conversation worked: INVALID
// straight from PENDING, that exact error as both texts, and the single
// argument since, which the retained call repeats as the same number. The
// daemon presents the step unchanged. post_message, swarm_wait and every other
// error, status or argument were not observed and stay unsupported.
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
