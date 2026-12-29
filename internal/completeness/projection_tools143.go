package completeness

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// These mappings were qualified against stable source/full/default RPC captures
// from agy 1.4.3. Unlike embedded native Steps, these payloads retain the outer
// metadata and task details. Full wrapper equality is still checked first.
// Restrict this to observed fields and outcomes; a newly populated field needs
// its own evidence, even when the descriptor already defines it.
func projectTool143(step, generic, result, anyPayload protoreflect.Message, offline bool) (proto.Message, error) {
	unsupported := errors.New("unsupported 1.4.3 tool projection")
	name := strings.TrimPrefix(tool143Get(anyPayload, "type_url").String(), "type.googleapis.com/")
	payload, err := decode(protoreflect.FullName(name), tool143Get(anyPayload, "value").Bytes())
	if err != nil {
		return nil, err
	}
	p := payload.ProtoReflect()
	// IDE 2.25.0 preserves both permission fields on completed modern reads.
	// Captured 1.5.7 command/edit approvals also retain both records, qualified
	// separately by their granting resource and completed interaction.
	// Unlike the embedded-native-Step mapping, no duplicate record is dropped:
	// the outer fields remain on the cloned step, compared in full below.
	f := step.Descriptor().Fields()
	hasPermissions, hasInteractions := step.Has(f.ByName("permissions")), step.Has(f.ByName("completed_interactions"))
	if name == "exa.cortex.core.tools.ReadFile" && result.Has(result.Descriptor().Fields().ByName("media")) {
		return projectMediaRead(step, generic, result, p)
	}
	approved := hasPermissions && hasInteractions && (name == "exa.cortex.core.tools.ReadFile" || modernPermissions157(step, generic, p, name))
	// Offline reconstruction retains the recorded permission exchange verbatim.
	offlineApproval := offline && hasPermissions && hasInteractions && argumentsPresented(generic, step) &&
		(name == "exa.cortex.core.tools.RunCommand" || name == "exa.cortex.core.tools.FileEdit")
	failedInvoke := name == "exa.cortex.core.tools.InvokeSubagent" && statusName(step) == "CORTEX_STEP_STATUS_ERROR" &&
		step.Has(f.ByName("error")) && (offline || unavailableSubagent161(step, generic, result, p) || failedSubagentStart164(step, generic, result, p))
	// T3 Code ACP approvals (agy 1.5.16) also admit toolSummary on commands.
	acpApproval := hasPermissions && hasInteractions && acpModernPermissions1516(step, generic, p, name)
	desktopApproval := hasPermissions && hasInteractions && desktopPersistedApproval(step, generic, p, name)
	desktopOnceApproval := hasPermissions && hasInteractions && desktopCommandOnceApproval(step, generic, p, name)
	conversationApproval := hasPermissions && hasInteractions && conversationApproval1525(step, generic, p, name)
	var answeredWait uint64
	var answered bool
	if hasPermissions && hasInteractions {
		answeredWait, answered = answeredCommand165(step, generic, p, name)
	}
	if (step.Has(f.ByName("error")) && !failedInvoke) ||
		((hasPermissions || hasInteractions) && !offlineApproval && !approved && !acpApproval && !desktopApproval && !desktopOnceApproval && !conversationApproval && !answered) ||
		!onlyFields(result, fieldSet("result", "payload", "full_output_uri", "step_render_info")) {
		return nil, unsupported
	}
	out := proto.Clone(step.Interface())
	m := out.ProtoReflect()
	tool := genericToolName(step)
	status := statusName(step)
	var canceledWait uint64
	var canceledPayloadCommand bool
	if name == "exa.cortex.core.tools.RunCommand" && status == "CORTEX_STEP_STATUS_CANCELED" {
		canceledWait, canceledPayloadCommand = canceledCommandPayloadWait(step, generic, p, offline)
		if !canceledPayloadCommand && answered {
			canceledWait, canceledPayloadCommand = answeredWait, true
		}
	}
	activeSchedule := name == "exa.cortex.core.tools.Schedule" &&
		(status == "CORTEX_STEP_STATUS_CANCELED" || status == "CORTEX_STEP_STATUS_RUNNING")
	if status != "CORTEX_STEP_STATUS_DONE" && !failedInvoke && !canceledPayloadCommand && !activeSchedule {
		return nil, unsupported
	}
	switch name {
	case "exa.cortex.core.tools.RunCommand":
		var allowed bool
		var notificationWait uint64
		if canceledPayloadCommand {
			allowed = true
			notificationWait = canceledWait
		} else if answered && !hookFree164(step) {
			// Interactive sessions save a hook result on every command. The
			// response shows its wait.
			notificationWait, allowed = answeredWait, true
		} else if acpApproval {
			allowed = acpCommandArgs1516(step, generic, offline)
			// A timed ACP command retains the wait and the completed
			// approval exchange in its ordinary response, as in strict mode.
			if !allowed {
				notificationWait, allowed = notificationCommandWait(step, generic, true)
			}
			if !allowed && answered {
				notificationWait, allowed = answeredWait, true
			}
		} else if conversationApproval {
			// The ordinary response shows the saved 5000 ms wait.
			notificationWait, allowed = 5000, true
		} else if answered {
			notificationWait, allowed = answeredWait, true
		} else if desktopApproval || desktopOnceApproval {
			// The remembered desktop approval was observed with a saved
			// wait. Its unqualified variants have no historical projection.
			notificationWait, allowed = desktopCompletedCommandWait(step, generic, p, true)
		} else {
			allowed = genericArgsAllowed(generic, "CommandLine", "WaitMsBeforeAsync", "BypassSandbox", "IsDaemon")
			if !allowed {
				command, _ := genericArg(generic, "CommandLine")
				if command == tool143Get(p, "command_line").String() {
					notificationWait, allowed = notificationCommandWait(step, generic, approved)
				}
			}
			if !allowed {
				notificationWait, allowed = desktopCompletedCommandWait(step, generic, p, false)
			}
			if offline && !allowed {
				allowed = genericArgsAllowed(generic, "CommandLine", "WaitMsBeforeAsync", "BypassSandbox", "NotificationTimeoutSeconds") && argumentsPresented(generic, step)
			}
		}
		// Antigravity desktop saved commands that could not start because
		// their working directory was gone ("Command failed to run: <cwd>: no
		// such directory.") with exit_code_unknown set and no exit code. The
		// daemon presents them without an exit code (agy-reader#yakm).
		exitUnknown := tool143Get(p, "exit_code_unknown").Bool()
		if exitUnknown && !missingDirectoryCommand(step, generic, result, p, canceledPayloadCommand) {
			return nil, unsupported
		}
		if tool != "run_command" || !allowed ||
			!onlyFields(p, fieldSet("exit_code", "exit_code_unknown", "sandbox_details", "shell_name", "command_line", "cwd")) ||
			(!canceledPayloadCommand && !answered && !qualifiedCommandDaemonFlag(generic, step)) {
			return nil, unsupported
		}
		sandbox := tool143Get(p, "sandbox_details").Message()
		if !onlyFields(sandbox, fieldSet("ran_in_sandbox", "sandbox_errors")) {
			return nil, unsupported
		}
		if bypass, ok := genericArg(generic, "BypassSandbox"); ok && bypass == "true" &&
			(tool143Get(sandbox, "ran_in_sandbox").Bool() || tool143Get(sandbox, "sandbox_errors").String() != "") {
			return nil, unsupported
		}
		if notificationWait == 0 && !canceledPayloadCommand {
			if called, ok := calledArguments(step); ok {
				if wait, present := genericArg(generic, "WaitMsBeforeAsync"); present && doneDaemonWait1523(step, generic, called, wait) {
					command, _ := genericArg(generic, "CommandLine")
					if command != tool143Get(p, "command_line").String() ||
						tool143Get(p, "shell_name").String() == "" || tool143Get(p, "cwd").String() == "" {
						return nil, unsupported
					}
					notificationWait = 5000
				}
			}
		}
		if exitUnknown && notificationWait == 0 {
			// The ordinary response shows the saved 5000 ms wait
			// (missingDirectoryCommand requires it). Carrying it here keeps
			// the trajectory-wide wait rule from applying to other commands.
			notificationWait = 5000
		}
		v := tool143Native(m, "RUN_COMMAND", "run_command")
		if notificationWait > 0 {
			tool143Set(v, "wait_ms_before_async", protoreflect.ValueOfUint64(notificationWait))
		}
		tool143Copy(v, p, "command_line", "cwd", "shell_name")
		tool143Set(v, "proposed_command_line", tool143Get(p, "command_line"))
		// The native exit_code is optional; the payload's zero is a real exit 0.
		if !exitUnknown {
			tool143Set(v, "exit_code", tool143Get(p, "exit_code"))
		}
		tool143Set(v, "blocking", protoreflect.ValueOfBool(!step.Has(step.Descriptor().Fields().ByName("task_details"))))
		tool143Copy(v, sandbox, "ran_in_sandbox", "sandbox_errors")
		tool143Set(tool143Mutable(v, "combined_output"), "full", tool143Get(result, "result"))
	case "exa.cortex.core.tools.ReadFile":
		if tool != "read_file" || !genericArgsAllowed(generic, "Path", "StartLine", "EndLine", "ByteOffset") ||
			!onlyFields(p, fieldSet("file_num_lines", "file_num_bytes", "path", "start_line", "end_line", "line_range_bytes")) {
			return nil, unsupported
		}
		// agy retains a byte offset only in the tool call. The payload still
		// supplies the displayed line range, byte counts and content.
		if offset, present := genericArg(generic, "ByteOffset"); present {
			value, err := strconv.ParseUint(offset, 10, 63)
			if err != nil || strconv.FormatUint(value, 10) != offset || !argumentsPresented(generic, step) {
				return nil, unsupported
			}
		}
		path := tool143Get(p, "path").String()
		start, end := tool143Get(p, "start_line").Int(), tool143Get(p, "end_line").Int()
		// Empty reads in the 1.5.4 capture have zero counts and no line range.
		empty := start == 0 && end == 0 && tool143Get(p, "file_num_lines").Uint() == 0 &&
			tool143Get(p, "file_num_bytes").Uint() == 0 && tool143Get(p, "line_range_bytes").Uint() == 0 &&
			emptyRead156(tool143Get(result, "result").String())
		uri := "file://" + path
		if offline && !strings.HasPrefix(path, "/") {
			var ok bool
			_, uri, ok = offlineDriveFile(step, generic, path)
			if !ok {
				return nil, unsupported
			}
		} else if !verbatimURIPath(path) && !requestedParentSegments164(step, generic, path) {
			return nil, unsupported
		}
		if !empty && (start < 1 || end < start) {
			return nil, unsupported
		}
		v := tool143Native(m, "VIEW_FILE", "view_file")
		tool143Set(v, "absolute_path_uri", protoreflect.ValueOfString(uri))
		if !empty {
			tool143Set(v, "start_line", protoreflect.ValueOfUint32(uint32(start-1)))
			tool143Set(v, "end_line", protoreflect.ValueOfUint32(uint32(end-1)))
		}
		tool143Set(v, "num_lines", tool143Get(p, "file_num_lines"))
		tool143Set(v, "num_bytes", tool143Get(p, "file_num_bytes"))
		tool143Copy(v, p, "line_range_bytes")
		tool143Set(v, "content", tool143Get(result, "result"))
		if skillFileRead146(path) {
			tool143Set(v, "is_skill_file", protoreflect.ValueOfBool(true))
		}
	case "exa.cortex.core.tools.FileEdit":
		if !onlyFields(p, fieldSet("kind", "path", "diff", "diff_stats", "is_artifact_file", "artifact_metadata")) {
			return nil, unsupported
		}
		kindField := p.Descriptor().Fields().ByName("kind")
		kind := kindField.Enum().Values().ByNumber(tool143Get(p, "kind").Enum())
		path := tool143Get(p, "path").String()
		fileURI := "file://" + path
		if offline && !strings.HasPrefix(path, "/") {
			var ok bool
			path, fileURI, ok = offlineDriveFile(step, generic, path)
			if !ok {
				return nil, unsupported
			}
		} else if !verbatimURIPath(path) {
			return nil, unsupported
		}
		if kind == nil {
			return nil, unsupported
		}
		create := kind.Name() == "CREATE"
		overwrite := kind.Name() == "OVERWRITE"
		if overwrite {
			if !overwrite1411(generic, step, p, tool, path) {
				return nil, unsupported
			}
		} else if (create && (tool != "write_file" || !genericArgsAllowed(generic, "Path", "Content", "Overwrite", "ArtifactMetadata", "Append") || !createAppendPresented(generic, step, path))) ||
			(!create && (kind.Name() != "EDIT" || tool != "edit_file" || !editArgsSupported(step, generic, path))) {
			return nil, unsupported
		}
		if !artifactMetadata225(generic, step, p, create, overwrite) {
			return nil, unsupported
		}
		v := tool143Native(m, "CODE_ACTION", "code_action")
		tool143Copy(v, p, "is_artifact_file")
		tool143CopyPresent(v, p, "artifact_metadata")
		spec := tool143Mutable(v, "action_spec")
		var target protoreflect.Message
		if create || overwrite {
			createFile := tool143Mutable(spec, "create_file")
			target = tool143Mutable(createFile, "path")
			if overwrite {
				tool143Set(createFile, "overwrite", protoreflect.ValueOfBool(true))
			}
		} else {
			command := tool143Mutable(spec, "command")
			tool143Set(command, "is_edit", protoreflect.ValueOfBool(true))
			target = tool143Mutable(command, "file")
		}
		uri := protoreflect.ValueOfString(fileURI)
		tool143Set(target, "absolute_uri", uri)
		edit := tool143Mutable(tool143Mutable(v, "action_result"), "edit")
		tool143Set(edit, "absolute_uri", uri)
		tool143Set(edit, "create_file", protoreflect.ValueOfBool(create))
		// Preserve message presence, including empty-file diffs and stats.
		tool143CopyPresent(edit, p, "diff")
		tool143CopyPresent(v, p, "diff_stats")
	case "exa.cortex.core.tools.InvokeSubagent":
		if tool != "invoke_subagent" || !genericArgsAllowed(generic, "Model", "Prompt", "Role", "TypeName", "Workspace") ||
			!onlyFields(p, fieldSet("subagents", "results")) {
			return nil, unsupported
		}
		// Captures qualify Workspace="inherit", "share" and "branch". It is a selector, not
		// a path: preserve the returned workspace URIs without deriving them.
		// The retained tool call must repeat every dropped wrapper argument.
		if workspace, present := genericArg(generic, "Workspace"); present &&
			((workspace != "inherit" && workspace != "share" && workspace != "branch") || !argumentsPresented(generic, step)) {
			return nil, unsupported
		}
		v := tool143Native(m, "INVOKE_SUBAGENT", "invoke_subagent")
		tool143Copy(v, p, "subagents", "results")
	case "exa.cortex.core.tools.ManageTask":
		if tool != "manage_task" || !genericArgsAllowed(generic, "Action", "TaskId", "Input") ||
			!onlyFields(p, fieldSet("action", "task_ids", "input")) {
			return nil, unsupported
		}
		action := tool143Get(p, "action").String()
		ids := tool143Get(p, "task_ids").List()
		if _, hasInput := genericArg(generic, "Input"); action != "send_input" && (hasInput || tool143Get(p, "input").String() != "") {
			return nil, unsupported
		}
		// Empty lists add only the action. Multi-task lists retain their order.
		if ids.Len() != 1 && action == "list" {
			arg, present := genericArg(generic, "Action")
			if !present || arg != action || !genericArgsAllowed(generic, "Action") || !argumentsPresented(generic, step) || step.Has(f.ByName("task_details")) {
				return nil, unsupported
			}
			metadata := tool143Mutable(tool143Mutable(m, "generic"), "result").Mutable(result.Descriptor().Fields().ByName("metadata")).Map()
			metadata.Set(protoreflect.ValueOfString("action").MapKey(), protoreflect.ValueOfString(action))
			if ids.Len() > 0 {
				names := make([]string, ids.Len())
				for i := range names {
					names[i] = ids.Get(i).String()
					if names[i] == "" || strings.Contains(names[i], ",") {
						return nil, unsupported
					}
				}
				metadata.Set(protoreflect.ValueOfString("task_id").MapKey(), ids.Get(0))
				metadata.Set(protoreflect.ValueOfString("task_ids").MapKey(), protoreflect.ValueOfString(strings.Join(names, ",")))
			}
			break
		}
		if action == "send_input" {
			input, hasInput := genericArg(generic, "Input")
			task, hasTask := genericArg(generic, "TaskId")
			argAction, _ := genericArg(generic, "Action")
			if !hasInput || input == "" || !hasTask || task == "" || argAction != action || ids.Len() != 1 ||
				ids.Get(0).String() != task || tool143Get(p, "input").String() != input || !argumentsPresented(generic, step) {
				return nil, unsupported
			}
		}
		if (action != "status" && action != "list" && action != "kill" && action != "send_input") || ids.Len() != 1 {
			return nil, unsupported
		}
		metadata := tool143Mutable(tool143Mutable(m, "generic"), "result").Mutable(result.Descriptor().Fields().ByName("metadata")).Map()
		metadata.Set(protoreflect.ValueOfString("action").MapKey(), protoreflect.ValueOfString(action))
		if action == "send_input" {
			metadata.Set(protoreflect.ValueOfString("input").MapKey(), tool143Get(p, "input"))
		}
		metadata.Set(protoreflect.ValueOfString("task_id").MapKey(), ids.Get(0))
		metadata.Set(protoreflect.ValueOfString("task_ids").MapKey(), ids.Get(0))
	case "exa.cortex.core.tools.Schedule":
		if tool143Get(p, "mode").String() == "cron" {
			if !qualifiedCron156(step, generic, p) {
				return nil, unsupported
			}
			metadata := tool143Mutable(tool143Mutable(m, "generic"), "result").Mutable(result.Descriptor().Fields().ByName("metadata")).Map()
			for _, name := range []protoreflect.Name{"mode", "outcome"} {
				metadata.Set(protoreflect.ValueOfString(string(name)).MapKey(), tool143Get(p, name))
			}
			if iterations := tool143Get(p, "iterations").Int(); iterations != 0 {
				metadata.Set(protoreflect.ValueOfString("iterations").MapKey(), protoreflect.ValueOfString(strconv.FormatInt(iterations, 10)))
			}
			return out, nil
		}
		if tool != "schedule" || tool143Get(p, "mode").String() != "timer" {
			return nil, unsupported
		}
		outcome := tool143Get(p, "outcome").String()
		if status == "CORTEX_STEP_STATUS_CANCELED" {
			if !genericArgsAllowed(generic, "DurationSeconds", "Prompt", "TimerCondition") ||
				!onlyFields(p, fieldSet("mode", "outcome")) || outcome != "cancelled" {
				return nil, unsupported
			}
		} else if !qualifiedTimer1510(step, generic, result, p) {
			return nil, unsupported
		}
		metadata := tool143Mutable(tool143Mutable(m, "generic"), "result").Mutable(result.Descriptor().Fields().ByName("metadata")).Map()
		metadata.Set(protoreflect.ValueOfString("mode").MapKey(), tool143Get(p, "mode"))
		if cancelledBy := tool143Get(p, "cancelled_by").String(); cancelledBy != "" {
			metadata.Set(protoreflect.ValueOfString("cancelled_by").MapKey(), protoreflect.ValueOfString(cancelledBy))
		}
		if outcome != "" {
			metadata.Set(protoreflect.ValueOfString("outcome").MapKey(), tool143Get(p, "outcome"))
		}
	}
	return out, nil
}

// The countdown stays in the retained payload. The ordinary RPC adds only
// mode while the timer runs, and adds outcome when it completes.
func qualifiedTimer1510(step, generic, result, payload protoreflect.Message) bool {
	argNames := []string{"DurationSeconds", "Prompt"}
	_, hasCond := genericArg(generic, "TimerCondition")
	if hasCond {
		argNames = append(argNames, "TimerCondition")
	}
	if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "task_details")) ||
		!exactGenericArgs(step, generic, argNames...) {
		return false
	}
	if !hasCond {
		dur, _ := genericArg(generic, "DurationSeconds")
		prompt, _ := genericArg(generic, "Prompt")
		called, _ := calledArguments(step)
		outcome := tool143Get(payload, "outcome").String()
		if outcome == "cancelled" {
			if _, ok := literalString(called["Prompt"]); !ok ||
				!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
				!historicalTransitions(step, desktopPending, desktopRunning, desktopDone) ||
				!result.Has(result.Descriptor().Fields().ByName("step_render_info")) || tool143Get(result, "full_output_uri").String() == "" {
				return false
			}
		}
		if _, ok := positiveCommandDuration(dur); !ok || string(called["DurationSeconds"]) != dur || prompt == "" ||
			statusName(step) != "CORTEX_STEP_STATUS_DONE" || (outcome != "fired" && outcome != "cancelled") {
			return false
		}
	}
	// Timers saved since December 2026 open their result with the time they
	// ran. A fired timer's result holds nothing else.
	text := tool143Get(result, "result").String()
	body, measured := timerDurationBody164(step, text, tool143Get(payload, "outcome").String())
	if measured {
		text = body
	}
	early := statusName(step) == "CORTEX_STEP_STATUS_DONE" && tool143Get(payload, "outcome").String() == "cancelled_early"
	if early && !step.Has(step.Descriptor().Fields().ByName("task_details")) {
		// agy 1.5.31 saves the same sentence without timestamp lines, and
		// text has any duration line removed.
		body, ok := timestampedBody159(text)
		if !ok {
			body, ok = text, true
		}
		condition, _ := genericArg(generic, "TimerCondition")
		sender := tool143Get(payload, "cancelled_by").String()
		if ok && sender != "" && sender == condition && body == "Wait cancelled (task "+sender+" has already finished)." {
			return historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
				onlyFields(payload, fieldSet("mode", "outcome", "cancelled_by"))
		}
		return ok && body == "Wait cancelled (agent already has undelivered messages)." && condition == "any" &&
			onlyFields(payload, fieldSet("mode", "outcome"))
	}
	task := tool143Get(step, "task_details").Message()
	if !onlyFields(task, fieldSet("id", "log_uri", "description", "title", "moved_to_background_at")) ||
		tool143Get(task, "id").String() == "" || !task.Has(task.Descriptor().Fields().ByName("moved_to_background_at")) {
		return false
	}
	if early {
		sender := tool143Get(payload, "cancelled_by").String()
		condition, _ := genericArg(generic, "TimerCondition")
		want := "Timer cancelled early: its early-termination condition (" + condition + ") was met by a message from " + sender + "."
		return sender != "" && condition != "" && onlyFields(payload, fieldSet("mode", "outcome", "cancelled_by")) &&
			text == want
	}
	switch statusName(step) {
	case "CORTEX_STEP_STATUS_DONE":
		if !onlyFields(payload, fieldSet("mode", "outcome")) {
			return false
		}
		switch tool143Get(payload, "outcome").String() {
		case "cancelled":
			// The unconditional cancelled timer retained a measured duration.
			return text == "Wait cancelled." && (hasCond || measured)
		case "fired":
			if measured {
				return text == "" && onlyFields(result, fieldSet("result", "full_output_uri", "payload", "step_render_info"))
			}
			return onlyFields(result, fieldSet("payload", "step_render_info"))
		default:
			return false
		}
	case "CORTEX_STEP_STATUS_RUNNING":
		if !onlyFields(payload, fieldSet("mode", "fire_time")) || !onlyFields(result, fieldSet("payload", "step_render_info")) ||
			!payload.Has(payload.Descriptor().Fields().ByName("fire_time")) {
			return false
		}
		fireTime := tool143Get(payload, "fire_time").Message()
		stamp := timestamppb.Timestamp{
			Seconds: tool143Get(fireTime, "seconds").Int(),
			Nanos:   int32(tool143Get(fireTime, "nanos").Int()),
		}
		return stamp.IsValid()
	default:
		return false
	}
}

// qualifiedCommandDaemonFlag retains the historical explicit false and the
// completed IsDaemon=true command captured with a 1000 ms wait and no task.
// The displayed command omits is_daemon; the retained call keeps the flag.
func qualifiedCommandDaemonFlag(generic, step protoreflect.Message) bool {
	arg, ok := genericArg(generic, "IsDaemon")
	if !ok {
		return true
	}
	called, ok := calledArguments(step)
	if ok && arg == "false" && string(called["IsDaemon"]) == "false" {
		return true
	}
	wait, _ := genericArg(generic, "WaitMsBeforeAsync")
	if !ok || arg != "true" || string(called["IsDaemon"]) != "true" || statusName(step) != "CORTEX_STEP_STATUS_DONE" || !argumentsPresented(generic, step) {
		return false
	}
	if !step.Has(step.Descriptor().Fields().ByName("task_details")) && wait == "1000" {
		return true
	}
	return doneDaemonWait1523(step, generic, called, wait)
}

func doneDaemonWait1523(step, generic protoreflect.Message, called map[string]json.RawMessage, wait string) bool {
	if wait != "5000" || string(called["WaitMsBeforeAsync"]) != "5000" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "task_details")) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_DONE") {
		return false
	}
	meta := tool143Get(step, "metadata").Message()
	bypass, hasBypass := genericArg(generic, "BypassSandbox")
	daemon, hasDaemon := genericArg(generic, "IsDaemon")
	command, validCommand := literalString(called["CommandLine"])
	summary, validSummary := literalString(called["toolSummary"])
	if tool143Get(meta, "pre_tool_hook_results").List().Len() != 0 ||
		!meta.Has(meta.Descriptor().Fields().ByName("completed_at")) ||
		!hasBypass || bypass != "true" || string(called["BypassSandbox"]) != "true" ||
		!hasDaemon || daemon != "true" || string(called["IsDaemon"]) != "true" ||
		!validCommand || command == "" || !validSummary || summary == "" ||
		!exactGenericArgs(step, generic, "CommandLine", "BypassSandbox", "IsDaemon", "WaitMsBeforeAsync", "toolSummary") {
		return false
	}
	if !step.Has(step.Descriptor().Fields().ByName("task_details")) {
		return true
	}
	return commandTaskDetails1523(step, true)
}

func commandTaskDetails1523(step protoreflect.Message, hasDaemon bool) bool {
	task := tool143Get(step, "task_details").Message()
	daemonField := task.Descriptor().Fields().ByName("is_daemon")
	return onlyFields(task, fieldSet("id", "log_uri", "progress", "description", "title", "moved_to_background_at", "is_daemon")) &&
		tool143Get(task, "id").String() != "" &&
		task.Has(task.Descriptor().Fields().ByName("moved_to_background_at")) &&
		task.Has(daemonField) == hasDaemon && (!hasDaemon || task.Get(daemonField).Bool())
}

// overwrite1411 qualifies the write_file over an existing file captured from
// agy 1.4.11, whose payload kind is OVERWRITE. The daemon presents it as a file
// creation with overwrite set, and its edit result does not mark the file as
// created. Every observed call set Overwrite and repeated all arguments; none
// was an artifact or brain scratch file. The 1.5.4 capture also qualifies
// artifact overwrites; artifactMetadata225 checks their retained metadata.
func overwrite1411(generic, step, payload protoreflect.Message, tool, path string) bool {
	arg, _ := genericArg(generic, "Path")
	if appendValue, ok := genericArg(generic, "Append"); ok {
		return tool == "write_file" && arg == path && appendValue == "true" &&
			(exactGenericArgs(step, generic, "Path", "Content", "Append") ||
				// Antigravity desktop appends to an artifact with its metadata.
				exactGenericArgs(step, generic, "Path", "Content", "Append", "ArtifactMetadata"))
	}
	value, _ := genericArg(generic, "Overwrite")
	return tool == "write_file" && arg == path && value == "true" &&
		genericArgsAllowed(generic, "Path", "Content", "Overwrite", "ArtifactMetadata") && argumentsPresented(generic, step)
}

func editArgsSupported(step, generic protoreflect.Message, path string) bool {
	if _, multi := genericArg(generic, "Edits"); !multi {
		return genericArgsAllowed(generic, "Path", "Target", "Replacement", "ArtifactMetadata")
	}
	// In 1.5.22 the ordinary call retains the ordered edit list, while the
	// FileEdit payload supplies the combined diff and statistics.
	argPath, _ := genericArg(generic, "Path")
	return argPath == path && exactGenericArgs(step, generic, "Path", "Edits") && multiEditList(step)
}

// multiEditList reports whether the retained call's Edits argument is a
// nonempty list of objects holding exactly a string Target and Replacement.
func multiEditList(step protoreflect.Message) bool {
	called, _ := calledArguments(step)
	var edits []map[string]json.RawMessage
	if json.Unmarshal(called["Edits"], &edits) != nil || len(edits) == 0 {
		return false
	}
	for _, edit := range edits {
		_, target := literalString(edit["Target"])
		_, replacement := literalString(edit["Replacement"])
		if len(edit) != 2 || !target || !replacement {
			return false
		}
	}
	return true
}

// artifactMetadata225 qualifies the artifact creation observed in IDE 2.25.0.
// The 1.5.4 capture adds overwrite metadata with RequestFeedback=true. Retained
// 1.5.6 captures add metadata on edits and artifact overwrites without metadata.
// Populated metadata must repeat the argument, including in the retained call.
// RequestFeedback=true is otherwise accepted only on an overwrite; the one
// creation agy 1.5.26 saved with it is qualified by createFeedback1526.
func artifactMetadata225(generic, step, payload protoreflect.Message, create, overwrite bool) bool {
	arg, hasArg := genericArg(generic, "ArtifactMetadata")
	hasMetadata := payload.Has(payload.Descriptor().Fields().ByName("artifact_metadata"))
	if !hasArg && !hasMetadata {
		if !create || !tool143Get(payload, "is_artifact_file").Bool() {
			return true
		}
		// agy 1.4.8 also marks scratch files in the brain directory as artifacts
		// without artifact metadata. Keep the flag and require the retained
		// call to account for all wrapper arguments.
		path, hasPath := genericArg(generic, "Path")
		overwrite, hasOverwrite := genericArg(generic, "Overwrite")
		if hasOverwrite && overwrite != "true" {
			called, ok := calledArguments(step)
			if overwrite != "false" || !ok || string(called["Overwrite"]) != "false" || !exactGenericArgs(step, generic, "Path", "Content", "Overwrite") {
				return false
			}
		}
		return hasPath && path == tool143Get(payload, "path").String() && argumentsPresented(generic, step)
	}
	if !hasArg || !hasMetadata || !tool143Get(payload, "is_artifact_file").Bool() || !argumentsPresented(generic, step) {
		return false
	}
	meta, ok := decodeArtifactMetadata(arg)
	p := tool143Get(payload, "artifact_metadata").Message()
	return ok && (!meta.RequestFeedback || overwrite || (create && createFeedback1526(generic, step, payload, meta))) &&
		onlyFields(p, fieldSet("summary", "updated_at", "user_facing", "request_feedback")) &&
		tool143Get(p, "request_feedback").Bool() == meta.RequestFeedback &&
		tool143Get(p, "summary").String() == meta.Summary &&
		tool143Get(p, "user_facing").Bool() == meta.UserFacing
}

// createFeedback1526 qualifies the artifact creation that agy 1.5.26 saved with
// RequestFeedback=true (agy-reader#1xmt). The observed call wrote a plan into
// the conversation's brain directory, presented as a created file; the path is
// not checked, so any path that repeats the payload's qualifies. The call carries
// exactly ArtifactMetadata, Content, Overwrite=true and Path, and the path
// repeats the payload's. The metadata asks for feedback, is user facing and
// has a summary. The caller has already required the call and the payload to
// agree on each metadata field. Other arguments (an Append, say), an empty
// summary, a creation that is not user facing, and Overwrite absent or false
// were not observed and stay unsupported.
func createFeedback1526(generic, step, payload protoreflect.Message, meta artifactMetadataArg) bool {
	path, _ := genericArg(generic, "Path")
	overwrite, _ := genericArg(generic, "Overwrite")
	return meta.RequestFeedback && meta.UserFacing && meta.Summary != "" &&
		overwrite == "true" && path != "" && path == tool143Get(payload, "path").String() &&
		genericToolName(step) == "write_file" &&
		exactGenericArgs(step, generic, "ArtifactMetadata", "Content", "Overwrite", "Path")
}

func tool143Get(m protoreflect.Message, name protoreflect.Name) protoreflect.Value {
	return m.Get(m.Descriptor().Fields().ByName(name))
}

func tool143Set(m protoreflect.Message, name protoreflect.Name, value protoreflect.Value) {
	m.Set(m.Descriptor().Fields().ByName(name), value)
}

func tool143Mutable(m protoreflect.Message, name protoreflect.Name) protoreflect.Message {
	return m.Mutable(m.Descriptor().Fields().ByName(name)).Message()
}

func tool143Copy(dst, src protoreflect.Message, names ...protoreflect.Name) {
	for _, name := range names {
		field := dst.Descriptor().Fields().ByName(name)
		if field.IsList() {
			from, to := tool143Get(src, name).List(), dst.Mutable(field).List()
			for i := 0; i < from.Len(); i++ {
				to.Append(from.Get(i))
			}
		} else {
			tool143Set(dst, name, tool143Get(src, name))
		}
	}
}

func tool143CopyPresent(dst, src protoreflect.Message, names ...protoreflect.Name) {
	for _, name := range names {
		if src.Has(src.Descriptor().Fields().ByName(name)) {
			tool143Set(dst, name, tool143Get(src, name))
		}
	}
}

func tool143Native(m protoreflect.Message, kind protoreflect.Name, field protoreflect.Name) protoreflect.Message {
	t := m.Descriptor().Fields().ByName("type")
	m.Set(t, protoreflect.ValueOfEnum(t.Enum().Values().ByName("CORTEX_STEP_TYPE_"+kind).Number()))
	m.Clear(m.Descriptor().Fields().ByName("generic"))
	return tool143Mutable(m, field)
}

// canceledCommandPayloadWait qualifies a CANCELED builtin run_command that
// saved a RunCommand payload (exit_code -1, command_line, cwd, shell_name;
// the timed foreground form may omit cwd and shell_name).
// Unlike DONE commands, a canceled daemon command retains task_details with
// is_daemon=true and WaitMsBeforeAsync from the call, and foreground/background
// non-daemon calls may carry BypassSandbox and/or NotificationTimeoutSeconds.
// NotificationTimeoutSeconds calls accept an empty toolSummary string (matching
// readNotificationCommandArgs), while non-notification forms require non-empty.
func canceledCommandPayloadWait(step, generic, payload protoreflect.Message, offline bool) (uint64, bool) {
	if genericToolName(step) != "run_command" || statusName(step) != "CORTEX_STEP_STATUS_CANCELED" ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") {
		return 0, false
	}
	background := step.Has(step.Descriptor().Fields().ByName("task_details"))
	if onlyFields(step, fieldSet("type", "status", "metadata", "generic", "task_details")) {
		if !historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_CANCELED") {
			return 0, false
		}
	} else if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "task_details", "permissions", "completed_interactions")) ||
		!hookFree164(step) || !approvedCanceledCommand164(step, generic, payload) {
		return 0, false
	}
	meta := tool143Get(step, "metadata").Message()
	// Interactive agy 1.6.5 sessions save an allowing hook result on every command.
	hooks := tool143Get(meta, "pre_tool_hook_results").List()
	if !allowedByHooks165(hooks, hooks.Len()) ||
		!meta.Has(meta.Descriptor().Fields().ByName("completed_at")) {
		return 0, false
	}
	// A saved Windows background cancellation had exit 1. Preserve that value,
	// still requiring the canceled history, original command and terminal agreement.
	exit := tool143Get(payload, "exit_code").Int()
	_, drive := drivePath(tool143Get(payload, "cwd").String())
	windowsCancel := offline && drive && exit == 1 && background && exactGenericArgs(step, generic, "CommandLine", "WaitMsBeforeAsync", "toolSummary")
	if !onlyFields(payload, fieldSet("exit_code", "sandbox_details", "shell_name", "command_line", "cwd")) || !payload.Has(payload.Descriptor().Fields().ByName("exit_code")) || (exit != -1 && !windowsCancel) {
		return 0, false
	}
	names := []string{"CommandLine", "WaitMsBeforeAsync", "toolSummary"}
	bypass, hasBypass := genericArg(generic, "BypassSandbox")
	daemon, hasDaemon := genericArg(generic, "IsDaemon")
	timeout, timed := genericArg(generic, "NotificationTimeoutSeconds")
	// Before agy 1.5.23 qualified the other canceled forms, the timed,
	// sandboxed, non-daemon foreground cancellation qualified without a working
	// directory or shell: the projection copies them only when present
	// (agy-reader#fp3n). Every other canceled form still requires both.
	timedForeground := timed && !hasBypass && !hasDaemon && !step.Has(step.Descriptor().Fields().ByName("task_details"))
	if !timedForeground && (tool143Get(payload, "shell_name").String() == "" || tool143Get(payload, "cwd").String() == "") {
		return 0, false
	}
	if hasBypass {
		names = append(names, "BypassSandbox")
	}
	if hasDaemon {
		names = append(names, "IsDaemon")
	}
	if timed {
		names = append(names, "NotificationTimeoutSeconds")
	}
	if !exactGenericArgs(step, generic, names...) {
		return 0, false
	}
	called, _ := calledArguments(step)
	command, validCommand := literalString(called["CommandLine"])
	summary, validSummary := literalString(called["toolSummary"])
	waitStr, _ := genericArg(generic, "WaitMsBeforeAsync")
	wait, validWait := positiveCommandDuration(waitStr)
	if !validCommand || command == "" || command != tool143Get(payload, "command_line").String() ||
		!validSummary || (!timed && summary == "") || !validWait || waitStr != string(called["WaitMsBeforeAsync"]) {
		return 0, false
	}
	if hasBypass && (bypass != "true" || string(called["BypassSandbox"]) != "true") {
		return 0, false
	}
	if hasDaemon && (daemon != "true" || string(called["IsDaemon"]) != "true") {
		return 0, false
	}
	if timed {
		if _, ok := positiveCommandDuration(timeout); !ok || timeout != string(called["NotificationTimeoutSeconds"]) {
			return 0, false
		}
	}
	if step.Has(step.Descriptor().Fields().ByName("task_details")) {
		if !commandTaskDetails1523(step, hasDaemon) {
			return 0, false
		}
	} else if hasDaemon {
		return 0, false
	}
	return wait, true
}

// missingDirectoryCommand qualifies a completed builtin run_command that could
// not start because its working directory was gone, as Antigravity desktop
// saved it (agy-reader#yakm): exit_code_unknown with no exit code, exactly
// CommandLine, WaitMsBeforeAsync 5000 and toolSummary, no hook result, a
// PENDING -> RUNNING -> DONE history, and a result that is the two timestamp
// lines followed by exactly the observed failure text for the payload's cwd.
func missingDirectoryCommand(step, generic, result, payload protoreflect.Message, canceled bool) bool {
	if canceled || payload.Has(payload.Descriptor().Fields().ByName("exit_code")) {
		return false
	}
	called, ok := calledArguments(step)
	wait, _ := genericArg(generic, "WaitMsBeforeAsync")
	meta := tool143Get(step, "metadata").Message()
	if !ok || wait != "5000" || string(called["WaitMsBeforeAsync"]) != "5000" ||
		!exactGenericArgs(step, generic, "CommandLine", "WaitMsBeforeAsync", "toolSummary") ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
		tool143Get(meta, "pre_tool_hook_results").List().Len() != 0 ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_DONE") {
		return false
	}
	command, isString := literalString(called["CommandLine"])
	if !isString || command == "" || command != tool143Get(payload, "command_line").String() {
		return false
	}
	cwd := tool143Get(payload, "cwd").String()
	body, ok := timestampedBody159(tool143Get(result, "result").String())
	return ok && cwd != "" && body == "Command failed to run: "+cwd+": no such directory.\n\nNo output from the command."
}
