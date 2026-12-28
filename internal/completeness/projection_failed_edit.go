package completeness

import (
	"errors"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Failed edit_file calls (e.g. target content not found) leave only render
// information in the result. The daemon retains the error and metadata and
// derives a CODE_ACTION command from Path with isEdit=true.
//
// A failed call with an ordered Edits list instead of Target and Replacement
// (Antigravity desktop, agy-reader#yakm: "no edits were applied; fix these
// and send all the edits again") is presented the same way. Its retained call
// must repeat exactly Path and a well-formed Edits list (multiEditList).
func projectFailedEdit(step, generic, result protoreflect.Message, offline bool) (proto.Message, error) {
	unsupported := errors.New("unsupported failed edit_file projection")
	args := []string{"Path", "Target", "Replacement"}
	_, multi := genericArg(generic, "Edits")
	if multi {
		args = []string{"Path", "Edits"}
	}
	path, ok := failedFileTool(step, generic, result, offline, "edit_file", args...)
	if !ok || (multi && (!exactGenericArgs(step, generic, "Path", "Edits") || !multiEditList(step))) {
		return nil, unsupported
	}
	return editWithoutResult(step, path), nil
}

func editWithoutResult(step protoreflect.Message, path string) proto.Message {
	out := proto.Clone(step.Interface())
	v := tool143Native(out.ProtoReflect(), "CODE_ACTION", "code_action")
	spec := tool143Mutable(v, "action_spec")
	command := tool143Mutable(spec, "command")
	tool143Set(command, "is_edit", protoreflect.ValueOfBool(true))
	target := tool143Mutable(command, "file")
	tool143Set(target, "absolute_uri", protoreflect.ValueOfString("file://"+path))
	return out
}

// A write_file that agy 1.4.11 refused before writing (the captured call named
// an existing file without Overwrite) has the same result shape. The daemon
// presents the requested file creation from Path, without an overwrite flag or
// action result. With Overwrite=true, 1.5.12 also sets create_file.overwrite.
func projectFailedWrite(step, generic, result protoreflect.Message, offline bool) (proto.Message, error) {
	path, ok := failedFileTool(step, generic, result, offline, "write_file", "Path", "Content", "Overwrite")
	if !ok {
		return nil, errors.New("unsupported failed write_file projection")
	}
	overwriteFile := false
	if overwrite, present := genericArg(generic, "Overwrite"); present {
		called, ok := calledArguments(step)
		if !ok || overwrite != "true" || string(called["Overwrite"]) != "true" {
			return nil, errors.New("unsupported failed write_file overwrite")
		}
		overwriteFile = true
	}
	return writeWithoutResult(step, path, overwriteFile), nil
}

func writeWithoutResult(step protoreflect.Message, path string, overwrite bool) proto.Message {
	out := proto.Clone(step.Interface())
	v := tool143Native(out.ProtoReflect(), "CODE_ACTION", "code_action")
	create := tool143Mutable(tool143Mutable(v, "action_spec"), "create_file")
	if overwrite {
		tool143Set(create, "overwrite", protoreflect.ValueOfBool(true))
	}
	target := tool143Mutable(create, "path")
	tool143Set(target, "absolute_uri", protoreflect.ValueOfString("file://"+path))
	return out
}

// failedFileTool qualifies a failed file-tool wrapper whose result keeps only
// render information and whose error repeats one nonempty message. The
// retained tool call must account for every dropped argument.
func failedFileTool(step, generic, result protoreflect.Message, offline bool, tool string, args ...string) (string, bool) {
	if !onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) ||
		genericToolName(step) != tool || statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(result, fieldSet("step_render_info")) ||
		!result.Has(result.Descriptor().Fields().ByName("step_render_info")) ||
		!genericArgsAllowed(generic, args...) || !argumentsPresented(generic, step) {
		return "", false
	}
	failure := tool143Get(step, "error").Message()
	shortError := tool143Get(failure, "short_error").String()
	if !onlyFields(failure, fieldSet("short_error", "full_error")) ||
		shortError == "" || tool143Get(failure, "full_error").String() != shortError {
		return "", false
	}
	return failedURIPath(generic, offline)
}
