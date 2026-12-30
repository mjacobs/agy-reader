package completeness

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// qualifySwarm155 covers the completed payload-free calls captured from the
// 1.5.5 coordinator/worker and extended 1.5.6 captures. The daemon retains
// these steps unchanged. Other actions and wrapper fields fail closed;
// captured failed and canceled swarm calls have separate rules.
func qualifySwarm155(step, generic, result protoreflect.Message) error {
	unsupported := errors.New("unsupported swarm tool projection")
	if statusName(step) != "CORTEX_STEP_STATUS_DONE" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
		!onlyFields(result, fieldSet("result", "full_output_uri", "step_render_info")) ||
		!argumentsPresented(generic, step) {
		return unsupported
	}
	args := generic.Get(generic.Descriptor().Fields().ByName("args")).Map()
	exact := func(names ...string) bool { return args.Len() == len(names) && stringMapKeysAllowed(args, names...) }
	value := func(name string) string { v, _ := genericArg(generic, name); return v }
	number := func(name string, positive bool) bool {
		v := value(name)
		n, err := strconv.ParseUint(v, 10, 63)
		return err == nil && strconv.FormatUint(n, 10) == v && (!positive || n > 0)
	}
	ok := false
	switch genericToolName(step) {
	case "swarm":
		ok = swarmArgs156(generic)
	case "read_board":
		ok = exact() || (exact("status") && value("status") == "true") || (exact("since") && number("since", false)) || (exact("limit") && number("limit", true)) ||
			(exact("since", "limit") && number("since", false) && number("limit", true)) ||
			(exact("limit", "status") && number("limit", true) && value("status") == "true")
		if exact("seqs") || (exact("limit", "seqs") && number("limit", true)) {
			var seqs []uint64
			ok = json.Unmarshal([]byte(value("seqs")), &seqs) == nil && len(seqs) > 0
			seen := map[uint64]bool{}
			for _, seq := range seqs {
				if seq == 0 || seen[seq] {
					ok = false
				}
				seen[seq] = true
			}
		}
	case "post_message":
		ok = exact("text") && value("text") != ""
	case "swarm_wait":
		called, hasCall := calledArguments(step)
		mentions := value("mentions_only")
		validMentions := (mentions == "true" || mentions == "false") && hasCall && string(called["mentions_only"]) == mentions
		ok = exact() ||
			(exact("mentions_only") && validMentions) ||
			(exact("since") && number("since", false)) ||
			(exact("since", "mentions_only") && number("since", false) && (mentions == "true" || mentions == "false"))
	}
	if !ok {
		return unsupported
	}
	return nil
}

// qualifyFailedBoardPost checks the resultless ERROR wrapper from a member
// killed before its post reached the board. The daemon retains it unchanged.
func qualifyFailedBoardPost(step, generic protoreflect.Message) error {
	const prefix = "failed to post to the board: member was killed: "
	unsupported := errors.New("unsupported failed board post")
	if !errorStartsWith(step, prefix) {
		return unsupported
	}
	outer := tool143Get(step, "error").Message()
	short := tool143Get(outer, "short_error").String()
	quoted := strings.TrimPrefix(short, prefix)
	member, err := strconv.Unquote(quoted)
	if err != nil || member == "" || strconv.Quote(member) != quoted || tool143Get(outer, "full_error").String() != short {
		return unsupported
	}
	call := tool143Get(tool143Get(step, "metadata").Message(), "tool_call").Message()
	if !objectKeysUnique([]byte(tool143Get(call, "arguments_json").String())) {
		return unsupported
	}
	called, ok := calledArguments(step)
	text, isString := literalString(called["text"])
	stored, present := genericArg(generic, "text")
	if !ok || len(called) != 1 || !isString || text == "" || !present || stored != text || !genericArgsAllowed(generic, "text") {
		return unsupported
	}
	return nil
}
