package completeness

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	desktopError = "CORTEX_STEP_STATUS_ERROR"

	webviewPayload2401  = "type.googleapis.com/exa.browser_pb.WebviewBrowser"
	questionPayload2401 = "type.googleapis.com/exa.cortex.core.tools.AskQuestion"

	// The browser runs only in an Antigravity window showing the conversation.
	webviewNoWindow2401 = "conversation is not open in any Hub window; please open this conversation in a Hub window and try again"
	questionCancel2401  = "user cancelled ask_question"
)

// qualifiedWebview2401 accepts a built-in browser call saved by Antigravity
// desktop: a script that ran, with or without a permission prompt, and a call
// refused because no window showed the conversation. The ordinary response
// keeps the whole wrapper, so verification compares every field of it.
func qualifiedWebview2401(step, generic protoreflect.Message) bool {
	if genericToolName(step) != "webview_browser" || !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return false
	}
	result := tool143Get(generic, "result").Message()
	if statusName(step) == desktopError && exactGenericArgs(step, generic, "intention", "observation", "script") {
		// The user approved the visit, but no window showed the conversation.
		return onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error", "permissions", "completed_interactions")) &&
			exactHistoricalError(step, "webview_browser script request failed: "+webviewNoWindow2401) && renderOnlyDesktopResult(result) &&
			webviewApproval2401(step) &&
			historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopError)
	}
	if statusName(step) == desktopError {
		if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
			!exactHistoricalError(step, webviewNoWindow2401) || !renderOnlyDesktopResult(result) ||
			!historicalTransitions(step, desktopPending, desktopRunning, desktopError) {
			return false
		}
		return exactGenericArgs(step, generic, "action", "intent") || exactGenericArgs(step, generic, "action", "intent", "url")
	}
	if statusName(step) != desktopDone || !exactGenericArgs(step, generic, "intention", "observation", "script") ||
		!onlyFields(result, fieldSet("result", "media", "payload", "step_render_info", "metadata")) ||
		tool143Get(result, "result").String() == "" {
		return false
	}
	payload := tool143Get(result, "payload").Message()
	if tool143Get(payload, "type_url").String() != webviewPayload2401 {
		return false
	}
	decoded, err := decode("exa.browser_pb.WebviewBrowser", tool143Get(payload, "value").Bytes())
	if err != nil || !onlyFields(decoded.ProtoReflect(), fieldSet("url", "visited_urls")) {
		return false
	}
	media := tool143Get(result, "media").List()
	for i := 0; i < media.Len(); i++ {
		item := media.Get(i).Message()
		data := tool143Get(item, "inline_data").Bytes()
		if !onlyFields(item, fieldSet("mime_type", "inline_data", "intrinsic_metadata")) || tool143Get(item, "mime_type").String() != "image/png" ||
			len(data) == 0 || !imageIntrinsicMatches(item, data) {
			return false
		}
	}
	f := step.Descriptor().Fields()
	if !step.Has(f.ByName("completed_interactions")) {
		return !step.Has(f.ByName("permissions")) && historicalTransitions(step, desktopPending, desktopRunning, desktopDone)
	}
	return webviewApproval2401(step) &&
		historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopDone)
}

// webviewApproval2401 accepts an approved visit remembered for the
// conversation, which saves its grant, and a download approved once, which
// saves none. Desktop 2.43.0 also saves the grant of a visit approved once.
func webviewApproval2401(step protoreflect.Message) bool {
	if !notificationResponseMatchesStep(step, tool143Get(step, "metadata").Message()) {
		return false
	}
	done := tool143Get(step, "completed_interactions").List().Get(0).Message()
	request, response := tool143Get(done, "request").Message(), tool143Get(done, "response").Message()
	spec, answer := tool143Get(request, "permission").Message(), tool143Get(response, "permission").Message()
	resource, trigger := tool143Get(spec, "resource").Message(), tool143Get(spec, "trigger_source").Message()
	kind := permissionRecordKind{action: tool143Get(resource, "action").String(), target: tool143Get(resource, "target").String()}
	if !onlyFields(done, fieldSet("request", "response")) || !onlyFields(request, fieldSet("permission")) ||
		!onlyFields(response, fieldSet("trajectory_id", "step_index", "permission")) ||
		kind.target == "" || !permissionResource(resource, kind) || tool143Get(spec, "reason").String() == "" ||
		!onlyFields(trigger, fieldSet("type")) ||
		enumName(trigger, trigger.Descriptor().Fields().ByName("type")) != "TYPE_DEFAULT_FALLBACK" ||
		!tool143Get(answer, "allow").Bool() {
		return false
	}
	permissions := tool143Get(step, "permissions").Message()
	// A prompt that limits the scopes on offer must include the one chosen.
	// Only the one-time download limited them, to that single scope.
	filterField := spec.Descriptor().Fields().ByName("approval_scope_filter")
	if filter := spec.Get(filterField).List(); filter.Len() > 1 || (filter.Len() == 1 &&
		filterField.Enum().Values().ByNumber(filter.Get(0).Enum()).Name() != "PERMISSION_SCOPE_ONCE") {
		return false
	}
	switch enumName(answer, answer.Descriptor().Fields().ByName("scope")) {
	case "PERMISSION_SCOPE_ONCE":
		if kind.action == "execute_url" {
			return onlyFields(answer, fieldSet("allow", "scope")) &&
				onlyFields(spec, fieldSet("resource", "reason", "trigger_source")) &&
				webviewGrant2401(permissions, kind, "PERMISSION_SCOPE_ONCE")
		}
		return kind.action == "download_url" && onlyFields(answer, fieldSet("allow", "scope")) &&
			onlyFields(spec, fieldSet("resource", "reason", "trigger_source", "approval_scope_filter")) &&
			!step.Has(step.Descriptor().Fields().ByName("permissions"))
	case "PERMISSION_SCOPE_CONVERSATION":
		persist := tool143Get(answer, "persist_grants").Message()
		allowed := tool143Get(persist, "allow").List()
		return kind.action == "execute_url" && onlyFields(answer, fieldSet("allow", "scope", "persist_grants")) &&
			onlyFields(spec, fieldSet("resource", "reason", "trigger_source")) &&
			onlyFields(persist, fieldSet("allow")) && allowed.Len() == 1 &&
			allowed.Get(0).String() == kind.action+"("+kind.target+")" &&
			webviewGrant2401(permissions, kind, "PERMISSION_SCOPE_CONVERSATION")
	}
	return false
}

// webviewGrant2401 reports whether a step saved exactly one grant, for the
// approved resource and scope.
func webviewGrant2401(permissions protoreflect.Message, kind permissionRecordKind, scope protoreflect.Name) bool {
	grants := tool143Get(permissions, "permission_grants").List()
	if !onlyFields(permissions, fieldSet("permission_grants")) || grants.Len() != 1 {
		return false
	}
	grant := grants.Get(0).Message()
	return onlyFields(grant, fieldSet("allow", "action", "target", "resource", "scope")) &&
		tool143Get(grant, "allow").Bool() && tool143Get(grant, "action").String() == kind.action &&
		tool143Get(grant, "target").String() == kind.target &&
		permissionResource(tool143Get(grant, "resource").Message(), kind) &&
		enumName(grant, grant.Descriptor().Fields().ByName("scope")) == scope
}

// projectAskQuestion2401 returns the native question step the desktop presents
// for an ask_question call: the payload's questions, which carry the answers
// once given. The wrapper's arguments and result text are dropped, so both must
// agree with the payload. It accepts answered, skipped, cancelled and still
// waiting questions.
func projectAskQuestion2401(step, generic, result, payload protoreflect.Message) (proto.Message, error) {
	unsupported := errors.New("unsupported ask_question projection")
	decoded, err := decode("exa.cortex.core.tools.AskQuestion", tool143Get(payload, "value").Bytes())
	if err != nil {
		return nil, err
	}
	questions := tool143Get(decoded.ProtoReflect(), "questions").List()
	if genericToolName(step) != "ask_question" || !historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!exactGenericArgs(step, generic, "questions") || !askedQuestions2401(step, questions) {
		return nil, unsupported
	}
	ok := false
	switch statusName(step) {
	case desktopWaiting:
		requested := tool143Get(step, "requested_interaction").Message()
		ok = onlyFields(step, fieldSet("type", "status", "metadata", "generic", "requested_interaction")) &&
			onlyFields(result, fieldSet("payload")) && questionRequest2401(requested, questions) && !answered2401(questions) &&
			historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting)
	case desktopDone:
		hooked := hookedQuestion164(step)
		response, matched := questionResponse2401(step, questions)
		ok = matched && onlyFields(step, fieldSet("type", "status", "metadata", "generic", "completed_interactions", "permissions")) &&
			(hooked || !step.Has(step.Descriptor().Fields().ByName("permissions"))) &&
			onlyFields(result, fieldSet("result", "full_output_uri", "payload")) &&
			strings.HasPrefix(tool143Get(result, "full_output_uri").String(), "file:///") &&
			answerText2401(step, tool143Get(result, "result").String(), questions)
		switch {
		case !ok:
		case onlyFields(response, fieldSet()):
			// Nobody can answer in a headless run (agy -p), so the question
			// finishes at once with an empty reply.
			ok = !answered2401(questions) && historicalTransitions(step, desktopPending, desktopRunning, desktopDone)
		case hooked:
			ok = onlyFields(response, fieldSet("responses")) && listsEqual(tool143Get(response, "responses").List(), questions) &&
				historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopWaiting, desktopRunning, desktopDone)
		default:
			ok = onlyFields(response, fieldSet("responses")) && listsEqual(tool143Get(response, "responses").List(), questions) &&
				historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopDone)
		}
	case desktopError:
		response, matched := questionResponse2401(step, questions)
		ok = matched && onlyFields(step, fieldSet("type", "status", "metadata", "generic", "completed_interactions", "error")) &&
			onlyFields(result, fieldSet("payload")) && exactHistoricalError(step, questionCancel2401) &&
			onlyFields(response, fieldSet("cancelled")) && tool143Get(response, "cancelled").Bool() && !answered2401(questions) &&
			historicalTransitions(step, desktopPending, desktopRunning, desktopWaiting, desktopRunning, desktopError)
	}
	if !ok {
		return nil, unsupported
	}
	out := proto.Clone(step.Interface())
	native := tool143Native(out.ProtoReflect(), "ASK_QUESTION", "ask_question")
	tool143Copy(native, decoded.ProtoReflect(), "questions")
	return out, nil
}

// questionResponse2401 returns the reply to the step's one question request,
// after matching the request to the payload and the reply to the step.
func questionResponse2401(step protoreflect.Message, questions protoreflect.List) (protoreflect.Message, bool) {
	interactions := tool143Get(step, "completed_interactions").List()
	last := interactions.Len() - 1
	if last < 0 || (last > 0 && !hookedQuestion164(step)) || !interactionMatchesStep(step, interactions.Get(last).Message()) {
		return nil, false
	}
	done := interactions.Get(last).Message()
	response := tool143Get(done, "response").Message()
	if !onlyFields(done, fieldSet("request", "response")) ||
		!onlyFields(response, fieldSet("trajectory_id", "step_index", "ask_question")) ||
		!questionRequest2401(tool143Get(done, "request").Message(), questions) {
		return nil, false
	}
	return tool143Get(response, "ask_question").Message(), true
}

var questionAnswerFields2401 = []protoreflect.Name{"selected_option_ids", "write_in_response", "skipped"}

// questionRequest2401 reports whether a request asked the payload's questions.
// The request never carries answers.
func questionRequest2401(request protoreflect.Message, questions protoreflect.List) bool {
	spec := tool143Get(request, "ask_question").Message()
	asked := tool143Get(spec, "questions").List()
	if !onlyFields(request, fieldSet("ask_question")) || !onlyFields(spec, fieldSet("questions")) || asked.Len() != questions.Len() {
		return false
	}
	for i := 0; i < asked.Len(); i++ {
		bare := proto.Clone(questions.Get(i).Message().Interface()).ProtoReflect()
		for _, name := range questionAnswerFields2401 {
			bare.Clear(bare.Descriptor().Fields().ByName(name))
		}
		if !proto.Equal(bare.Interface(), asked.Get(i).Message().Interface()) {
			return false
		}
	}
	return true
}

func answered2401(questions protoreflect.List) bool {
	for i := 0; i < questions.Len(); i++ {
		for _, name := range questionAnswerFields2401 {
			if q := questions.Get(i).Message(); q.Has(q.Descriptor().Fields().ByName(name)) {
				return true
			}
		}
	}
	return false
}

// askedQuestions2401 matches the call's questions, in order, to the payload's.
// The desktop numbers the options from 1. The caller has matched the retained
// call to the wrapper's argument text, which cannot show a string in the list's
// place (review rv-sm6c.1).
func askedQuestions2401(step protoreflect.Message, questions protoreflect.List) bool {
	called, _ := calledArguments(step)
	var asked []map[string]json.RawMessage
	if json.Unmarshal(called["questions"], &asked) != nil || len(asked) == 0 || len(asked) != questions.Len() {
		return false
	}
	for i, call := range asked {
		question := questions.Get(i).Message()
		options := tool143Get(question, "options").List()
		var texts []json.RawMessage
		title, ok := literalString(call["question"])
		// The model may leave is_multi_select out of a single-choice question.
		multi, boolean, keys := false, true, 2
		if raw, present := call["is_multi_select"]; present {
			multi, boolean = literalBool(raw)
			keys = 3
		}
		if len(call) != keys || !ok || title != tool143Get(question, "question").String() ||
			!boolean || multi != tool143Get(question, "is_multi_select").Bool() ||
			json.Unmarshal(call["options"], &texts) != nil || len(texts) != options.Len() {
			return false
		}
		for j, raw := range texts {
			option := options.Get(j).Message()
			text, ok := literalString(raw)
			if !ok || tool143Get(option, "id").String() != fmt.Sprint(j+1) || tool143Get(option, "text").String() != text {
				return false
			}
		}
	}
	return true
}

// answerText2401 matches the saved result to the payload's answers: one
// "A1: " line per question holding the chosen options and any written answer,
// or "User Skipped". Timestamps or the time the user took may open the result.
func answerText2401(step protoreflect.Message, text string, questions protoreflect.List) bool {
	if body, timed := timestampedBody159(text); timed {
		text = body
	} else if body, ok := savedDurationBody2401(step, text); ok {
		text = body
	}
	lines := make([]string, questions.Len())
	for i := range lines {
		question := questions.Get(i).Message()
		names := make(map[string]string)
		options := tool143Get(question, "options").List()
		for j := 0; j < options.Len(); j++ {
			option := options.Get(j).Message()
			names[tool143Get(option, "id").String()] = tool143Get(option, "text").String()
		}
		var answers []string
		selected := tool143Get(question, "selected_option_ids").List()
		for j := 0; j < selected.Len(); j++ {
			name, known := names[selected.Get(j).String()]
			if !known {
				return false
			}
			answers = append(answers, name)
		}
		if written := tool143Get(question, "write_in_response").String(); written != "" {
			answers = append(answers, written)
		}
		// A question submitted without a choice is not skipped, and its line
		// ends after the number.
		if tool143Get(question, "skipped").Bool() {
			if len(answers) != 0 {
				return false
			}
			answers = []string{"User Skipped"}
		}
		lines[i] = fmt.Sprintf("A%d: %s", i+1, strings.Join(answers, ", "))
	}
	return text == strings.Join(lines, "\n")
}

// savedDurationBody2401 strips the "Duration: 2m14s" line that opens the result
// of a question or timer. The value must be whole seconds as Go prints them, at
// least one, within a second of the step's saved run.
func savedDurationBody2401(step protoreflect.Message, text string) (string, bool) {
	line, body, _ := strings.Cut(text, "\n")
	value, named := strings.CutPrefix(line, "Duration: ")
	duration, err := time.ParseDuration(value)
	ran, timed := searchRunTime1526(step)
	if !named || err != nil || !timed || duration.String() != value || duration%time.Second != 0 ||
		duration < time.Second || (ran-duration).Abs() > time.Second {
		return "", false
	}
	return body, true
}
