package completeness

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// These captured tools stay generic in the default RPC. Qualification bounds
// their arguments and wrapper shapes; both comparisons still cover all saved
// script, output, render information and error content without transformation.
func qualifyWorkflow159(step, generic, result protoreflect.Message) error {
	unsupported := errors.New("unsupported workflow tool projection")
	if !argumentsPresented(generic, step) {
		return unsupported
	}
	text := tool143Get(result, "result").String()
	tool := genericToolName(step)
	if tool == "exit_plan_mode" || tool == "enter_plan_mode" {
		argument, expected := "plan", "Plan mode is off."
		if tool == "enter_plan_mode" {
			argument, expected = "reason", "Plan mode is on."
		}
		plan, _ := genericArg(generic, argument)
		body, ok := timestampedBody159(text)
		// agy 1.5.24 saves the bare result, without the two timestamp lines.
		if !ok && text == expected {
			body, ok = text, true
		}
		if statusName(step) != "CORTEX_STEP_STATUS_DONE" ||
			!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
			!onlyFields(result, fieldSet("result", "full_output_uri")) ||
			!exactGenericArgs(step, generic, argument) || plan == "" || !ok || body != expected ||
			tool143Get(result, "full_output_uri").String() == "" {
			return unsupported
		}
		return nil
	}
	if genericToolName(step) != "run_workflow" ||
		!genericArgsAllowed(generic, "Description", "Script", "ScriptPath", "Args", "Cwd", "WaitMsBeforeAsync") {
		return unsupported
	}
	description, _ := genericArg(generic, "Description")
	script, inline := genericArg(generic, "Script")
	path, file := genericArg(generic, "ScriptPath")
	if description == "" || inline == file || (inline && script == "") || (file && !verbatimURIPath(path)) {
		return unsupported
	}
	if cwd, ok := genericArg(generic, "Cwd"); ok && !verbatimURIPath(cwd) {
		return unsupported
	}
	if wait, ok := genericArg(generic, "WaitMsBeforeAsync"); ok && wait != "10000" {
		return unsupported
	}
	if args, ok := genericArg(generic, "Args"); ok {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(args), &object) != nil || object == nil {
			return unsupported
		}
	}
	switch statusName(step) {
	case "CORTEX_STEP_STATUS_DONE":
		stepFields := fieldSet("type", "status", "metadata", "generic")
		body, ok := timestampedBody159(text)
		if step.Has(step.Descriptor().Fields().ByName("task_details")) {
			// agy 1.5.26 runs the workflow as a background task and opens its
			// result with the run's duration instead of the two timestamps.
			stepFields = fieldSet("type", "status", "metadata", "generic", "task_details")
			body, ok = durationBody1526(text)
			ok = ok && workflowTask1526(step, description)
		}
		if !onlyFields(step, stepFields) ||
			!onlyFields(result, fieldSet("result", "full_output_uri", "step_render_info")) ||
			tool143Get(result, "full_output_uri").String() == "" || !ok ||
			!strings.HasPrefix(body, "Workflow \""+description+"\" completed.\n") {
			return unsupported
		}
	case "CORTEX_STEP_STATUS_ERROR":
		if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
			!plainFailure(step) || !onlyFields(result, fieldSet("step_render_info")) ||
			!result.Has(result.Descriptor().Fields().ByName("step_render_info")) {
			return unsupported
		}
		failure := tool143Get(tool143Get(step, "error").Message(), "short_error").String()
		line, rest, ok := strings.Cut(strings.TrimPrefix(failure, "workflow execution failed (line "), "):")
		n, err := strconv.ParseUint(line, 10, 63)
		if !strings.HasPrefix(failure, "workflow execution failed (line ") || !ok || err != nil || n == 0 ||
			strconv.FormatUint(n, 10) != line || strings.TrimSpace(rest) == "" {
			return unsupported
		}
	default:
		return unsupported
	}
	return nil
}

// durationBody1526 strips the "Duration: 12s" line agy 1.5.26 puts before a
// background workflow's result. The duration must parse and not be negative.
func durationBody1526(text string) (string, bool) {
	line, rest, ok := strings.Cut(text, "\n")
	value, named := strings.CutPrefix(line, "Duration: ")
	if !ok || !named || value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return "", false
	}
	if _, err := time.ParseDuration(value); err != nil {
		return "", false
	}
	return rest, true
}

// workflowTaskConversation1526 matches the conversation UUID that prefixes a
// background task ID.
var workflowTaskConversation1526 = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// workflowTask1526 accepts the background task agy 1.5.26 records for a
// completed workflow: a "<conversation UUID>/task-<n>" ID, that task's log, the
// workflow's description as both description and title, and the background time.
func workflowTask1526(step protoreflect.Message, description string) bool {
	task := tool143Get(step, "task_details").Message()
	id := tool143Get(task, "id").String()
	conversation, index, ok := strings.Cut(id, "/task-")
	n, err := strconv.ParseUint(index, 10, 63)
	return onlyFields(task, fieldSet("id", "log_uri", "description", "title", "moved_to_background_at")) &&
		ok && workflowTaskConversation1526.MatchString(conversation) && err == nil && strconv.FormatUint(n, 10) == index &&
		workflowTaskLog1526(tool143Get(task, "log_uri").String(), conversation, index) &&
		tool143Get(task, "description").String() == description &&
		tool143Get(task, "title").String() == description &&
		task.Has(task.Descriptor().Fields().ByName("moved_to_background_at"))
}

// workflowTaskLog1526 accepts the task log link agy 1.5.26 saved: a file URI
// whose clean absolute path ends in the conversation's
// brain/<conversation>/.system_generated/tasks/task-<n>.log.
func workflowTaskLog1526(link, conversation, index string) bool {
	path, ok := strings.CutPrefix(link, "file://")
	return ok && verbatimURIPath(path) &&
		strings.HasSuffix(path, "/brain/"+conversation+"/.system_generated/tasks/task-"+index+".log")
}

func timestampedBody159(text string) (string, bool) {
	for _, prefix := range []string{"Created At: ", "Completed At: "} {
		line, rest, ok := strings.Cut(text, "\n")
		stamp, named := strings.CutPrefix(line, prefix)
		if !ok || !named {
			return "", false
		}
		if _, err := time.Parse(time.RFC3339, stamp); err != nil {
			return "", false
		}
		text = rest
	}
	return text, true
}
