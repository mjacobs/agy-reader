package completeness

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// These saved wrapper shapes also occur in frozen in-flight and ACP sessions.
// Reconstruction may preserve a pending status or a permission exchange without
// certifying it as a verified daemon response. The sync verifier uses projectStep.
func projectOfflineTool(step protoreflect.Message, refusal error) (proto.Message, error) {
	f := step.Descriptor().Fields()
	if enumName(step, f.ByName("type")) != "CORTEX_STEP_TYPE_GENERIC" || !step.Has(f.ByName("generic")) || !onlyFields(step, permissionOuterFields) {
		return nil, refusal
	}
	generic := tool143Get(step, "generic").Message()
	if !onlyFields(generic, fieldSet("args", "result")) {
		return nil, refusal
	}
	result := tool143Get(generic, "result").Message()
	payload := tool143Get(result, "payload").Message()
	tool, status := genericToolName(step), statusName(step)
	switch tool143Get(payload, "type_url").String() {
	case "type.googleapis.com/exa.cortex.core.tools.RunCommand", "type.googleapis.com/exa.cortex.core.tools.FileEdit", "type.googleapis.com/exa.cortex.core.tools.InvokeSubagent":
		return projectTool143(step, generic, result, payload, true)
	case "":
	default:
		return nil, refusal
	}

	// The daemon displays these tools as generic steps. All arguments, results,
	// metadata and pending state are retained without interpreting them.
	if strings.HasPrefix(tool, "mcp_") && (status == "CORTEX_STEP_STATUS_DONE" || status == "CORTEX_STEP_STATUS_ERROR") && step.Has(f.ByName("permissions")) && step.Has(f.ByName("completed_interactions")) {
		return nil, nil
	}
	if tool == "schedule" && status == "CORTEX_STEP_STATUS_RUNNING" && genericArgsAllowed(generic, "CronExpression", "IsDaemon", "Prompt") {
		return nil, nil
	}
	if !argumentsPresented(generic, step) {
		return nil, refusal
	}
	if tool == "run_command" && status == "CORTEX_STEP_STATUS_INVALID" && exactHistoricalError(step, notificationRejection) {
		return nil, nil
	}
	if !onlyFields(result, fieldSet("step_render_info")) {
		return nil, refusal
	}
	switch tool {
	case "run_command":
		command, ok := genericArg(generic, "CommandLine")
		if ok && offlineUnfinishedCommand(step, generic, status) {
			return commandWithoutOutput(step, command), nil
		}
	case "read_file", "edit_file", "write_file":
		path, ok := genericArg(generic, "Path")
		// Failed file operations report the attempted URI with Unix separators.
		if status == "CORTEX_STEP_STATUS_ERROR" {
			editApproval := tool == "edit_file" && step.Has(f.ByName("permissions")) && step.Has(f.ByName("completed_interactions"))
			if !strings.Contains(path, `\`) && !editApproval {
				return nil, refusal
			}
			failure := tool143Get(step, "error").Message()
			short := tool143Get(failure, "short_error").String()
			if !onlyFields(step, permissionOuterFields) || !onlyFields(failure, fieldSet("short_error", "full_error")) || short == "" || tool143Get(failure, "full_error").String() != short || !result.Has(result.Descriptor().Fields().ByName("step_render_info")) {
				return nil, refusal
			}
			path = strings.ReplaceAll(path, `\`, "/")
		}
		if !ok || !verbatimURIPath(path) {
			return nil, refusal
		}
		if tool == "read_file" && status == "CORTEX_STEP_STATUS_ERROR" && genericArgsAllowed(generic, "Path") {
			out := proto.Clone(step.Interface())
			view := tool143Native(out.ProtoReflect(), "VIEW_FILE", "view_file")
			tool143Set(view, "absolute_path_uri", protoreflect.ValueOfString("file://"+path))
			return out, nil
		}
		if tool == "edit_file" && status == "CORTEX_STEP_STATUS_ERROR" && genericArgsAllowed(generic, "Path", "Target", "Replacement") {
			return editWithoutResult(step, path), nil
		}
		if tool == "write_file" && status == "CORTEX_STEP_STATUS_PENDING" && !generic.Has(generic.Descriptor().Fields().ByName("result")) {
			return nil, nil
		}
	}
	return nil, refusal
}

func offlineUnfinishedCommand(step, generic protoreflect.Message, status protoreflect.Name) bool {
	const pending = "CORTEX_STEP_STATUS_PENDING"
	const running = "CORTEX_STEP_STATUS_RUNNING"
	const canceled = "CORTEX_STEP_STATUS_CANCELED"
	f := step.Descriptor().Fields()
	meta := tool143Get(step, "metadata").Message()
	if tool143Get(meta, "pre_tool_hook_results").List().Len() != 0 || !onlyFields(step, permissionOuterFields) || step.Has(f.ByName("error")) {
		return false
	}
	if historicalTransitions(step, pending, running) && !step.Has(f.ByName("task_details")) && !meta.Has(meta.Descriptor().Fields().ByName("completed_at")) {
		return (status == running && bypassCommand1512(step, generic, "5000")) || (status == canceled && hookFreeUnrun157(step, generic) && !generic.Has(generic.Descriptor().Fields().ByName("result")))
	}
	if status != canceled || !step.Has(f.ByName("task_details")) || !meta.Has(meta.Descriptor().Fields().ByName("completed_at")) {
		return false
	}
	wait, _ := genericArg(generic, "WaitMsBeforeAsync")
	if wait != "10000" {
		return false
	}
	_, notification := genericArg(generic, "NotificationTimeoutSeconds")
	return (notification && exactGenericArgs(step, generic, "CommandLine", "NotificationTimeoutSeconds", "WaitMsBeforeAsync", "toolSummary") && historicalTransitions(step, pending, running, canceled)) ||
		(step.Has(f.ByName("permissions")) && step.Has(f.ByName("completed_interactions")) && exactGenericArgs(step, generic, "CommandLine", "WaitMsBeforeAsync", "toolSummary") && historicalTransitions(step, pending, running, "CORTEX_STEP_STATUS_WAITING", running, canceled))
}

// ErrOfflineTerminalConflict marks an offline export refused because a saved
// terminal record contradicts the command the export would show. Callers can
// match it with errors.Is; the wrapped message names the conflicting field.
var ErrOfflineTerminalConflict = errors.New("saved terminal record contradicts the reconstructed command")

var (
	errOfflineTerminalExit    = fmt.Errorf("saved terminal exit code differs from the reconstructed command: %w", ErrOfflineTerminalConflict)
	errOfflineTerminalCommand = fmt.Errorf("saved terminal command line differs from the reconstructed command: %w", ErrOfflineTerminalConflict)
	errOfflineTerminalCwd     = fmt.Errorf("saved terminal working directory differs from the reconstructed command: %w", ErrOfflineTerminalConflict)
)

// offlineTerminalAgrees reports whether an offline RUN_COMMAND reconstruction
// agrees with every saved terminal record it discards, and returns the
// refusal when one does not. The reconstruction replaces the generic wrapper,
// dropping its render info, so a terminal record saying a command failed, or
// that a different command ran or ran elsewhere, would otherwise vanish
// behind the payload (an absent payload exit code reads as 0, a success;
// agy-reader#tjfh). Terminal records are found at any depth of the render
// info, including inside nested step blocks (agy-reader#rpsk). Each one with
// an exit code requires the RUN_COMMAND to present the same exit code. A
// command line or working directory that both the terminal record and the
// RUN_COMMAND name must be identical (agy-reader#tf3m); one that only the
// terminal record names is not contradicted, as captured daemon presentations
// of canceled background commands omit the working directory their terminal
// records keep. The terminal output is not compared. A step kept
// unchanged (nil projection), a projection that is not a RUN_COMMAND, or one
// that keeps the saved render info unchanged loses no terminal record and is
// not checked (agy-reader#yg99).
func offlineTerminalAgrees(source protoreflect.Message, projected proto.Message) error {
	f := source.Descriptor().Fields()
	out := projected.ProtoReflect()
	commandField := out.Descriptor().Fields().ByName("run_command")
	if !source.Has(f.ByName("generic")) || commandField == nil || !out.Has(commandField) {
		return nil
	}
	result := tool143Get(tool143Get(source, "generic").Message(), "result").Message()
	renderField := result.Descriptor().Fields().ByName("step_render_info")
	if !result.Has(renderField) {
		return nil
	}
	render := result.Get(renderField).Message()
	if out.Has(out.Descriptor().Fields().ByName("generic")) {
		kept := tool143Get(tool143Get(out, "generic").Message(), "result").Message()
		if kept.Has(renderField) && proto.Equal(kept.Get(renderField).Message().Interface(), render.Interface()) {
			return nil
		}
	}
	command := out.Get(commandField).Message()
	presentedField := command.Descriptor().Fields().ByName("exit_code")
	commandLine := tool143Get(command, "command_line").String()
	cwd := tool143Get(command, "cwd").String()
	terminalType := tool143Get(render, "content_blocks").List().NewElement().Message().Descriptor().Fields().ByName("terminal").Message().FullName()
	var refusal error
	var walk func(m protoreflect.Message)
	walk = func(m protoreflect.Message) {
		if m.Descriptor().FullName() == terminalType {
			exitField := m.Descriptor().Fields().ByName("exit_code")
			switch {
			case m.Has(exitField) && (!command.Has(presentedField) || command.Get(presentedField).Int() != m.Get(exitField).Int()):
				refusal = errOfflineTerminalExit
			case contradicts(tool143Get(m, "command").String(), commandLine):
				refusal = errOfflineTerminalCommand
			case contradicts(tool143Get(m, "cwd").String(), cwd):
				refusal = errOfflineTerminalCwd
			}
		}
		m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			switch {
			case fd.IsList() && fd.Message() != nil:
				for i := 0; i < v.List().Len() && refusal == nil; i++ {
					walk(v.List().Get(i).Message())
				}
			case fd.IsMap() && fd.MapValue().Message() != nil:
				v.Map().Range(func(_ protoreflect.MapKey, e protoreflect.Value) bool {
					walk(e.Message())
					return refusal == nil
				})
			case !fd.IsList() && !fd.IsMap() && fd.Message() != nil:
				walk(v.Message())
			}
			return refusal == nil
		})
	}
	walk(render)
	return refusal
}

// contradicts reports whether a saved terminal record value and the presented
// value are both set and differ.
func contradicts(saved, presented string) bool {
	return saved != "" && presented != "" && saved != presented
}
