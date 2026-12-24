package completeness

import (
	"encoding/json"
	"fmt"
	"net/url"
	pathpkg "path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// documentMedia163 lists the document types that agy 1.6.3 and Antigravity
// desktop 2.43.0 were seen saving by reference. Workbooks have their own rule
// (spreadsheetRead161).
var documentMedia163 = map[string]bool{
	"application/pdf":                         true,
	"application/vnd.oasis.opendocument.text": true,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": true,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   true,
}

// mediaOption163 returns the read_file argument that selects a window of a media
// type. Every captured picture (8 types), video (3) and sound (5) had the same
// form as the others of its kind, so those are accepted by kind.
func mediaOption163(mime string) (string, bool) {
	kind, name, _ := strings.Cut(mime, "/")
	switch {
	case name == "":
	case kind == "image":
		return "ImageOptions", true
	case kind == "video":
		return "VideoOptions", true
	case kind == "audio":
		return "AudioOptions", true
	case documentMedia163[mime]:
		return "DocumentOptions", true
	}
	return "", false
}

// mediaSourceMatches reports whether a media record names the file at path. agy
// 1.6.3 saves that address percent-escaped, unlike the file view's own address:
// "/a/my shot.png" becomes "file:///a/my%20shot.png". The plain form stays
// accepted, because older records were never seen with such a name. The record
// itself is presented unchanged either way.
func mediaSourceMatches(item protoreflect.Message, path string) bool {
	return fileAddress163(tool143Get(item, "source_uri").String(), path)
}

func fileAddress163(uri, path string) bool {
	return uri == "file://"+path || uri == "file://"+(&url.URL{Path: path}).EscapedPath()
}

// referencedMediaRead163 reports whether a completed read_file saved its media
// as a file reference. Since December 2026 agy copies the picture, document,
// video or sound to its own folder and keeps that path with an explicitly
// empty inline_data. The ordinary response repeats the saved record and text
// unchanged. The file is never opened: it can be gone, and the saved step
// already holds everything the daemon shows.
//
// The last line of the result text repeats the type and window of the record,
// so the two saved copies must agree. The options in the call are kept but not
// compared: agy caps them, fills them in, or ignores them when the model has no
// such window.
func referencedMediaRead163(step, generic, result, payload, item protoreflect.Message, path string) bool {
	fields := item.Descriptor().Fields()
	mime := tool143Get(item, "mime_type").String()
	option, known := mediaOption163(mime)
	if !known || !genericArgsAllowed(generic, "Path", option) || !argumentsPresented(generic, step) ||
		!item.Has(fields.ByName("inline_data")) || len(tool143Get(item, "inline_data").Bytes()) != 0 ||
		!verbatimURIPath(tool143Get(item, "uri").String()) ||
		tool143Get(item, "display_name").String() != pathpkg.Base(path) || !mediaSourceMatches(item, path) {
		return false
	}
	names := []protoreflect.Name{"mime_type", "inline_data", "uri", "display_name", "source_uri", "intrinsic_metadata"}
	intrinsicNames := []protoreflect.Name{"size_bytes"}
	switch option {
	case "ImageOptions":
		names = append(names, "media_resolution")
		intrinsicNames = append(intrinsicNames, "width_px", "height_px")
	case "DocumentOptions":
		names = append(names, "media_resolution", "start_page", "end_page", "document_content_layers")
		intrinsicNames = append(intrinsicNames, "page_count")
	case "VideoOptions":
		names = append(names, "media_resolution", "start_time_ms", "end_time_ms", "duration_seconds", "fps", "content_layers")
		intrinsicNames = append(intrinsicNames, "duration")
	case "AudioOptions":
		names = append(names, "start_time_ms", "end_time_ms", "duration_seconds")
		intrinsicNames = append(intrinsicNames, "duration")
	}
	intrinsic := tool143Get(item, "intrinsic_metadata").Message()
	size := tool143Get(intrinsic, "size_bytes").Int()
	if !onlyFields(item, fieldSet(names...)) || !intrinsic.IsValid() ||
		!onlyFields(intrinsic, fieldSet(intrinsicNames...)) || size <= 0 ||
		tool143Get(payload, "file_num_bytes").Uint() == 0 {
		return false
	}
	window, ok := mediaWindow163(item)
	lines := strings.Split(tool143Get(result, "result").String(), "\n")
	shown, typed := strings.CutPrefix(lines[len(lines)-1], "Showing binary file of type ")
	shown, windowed := strings.CutSuffix(shown, window)
	if !ok || !typed || !windowed || len(lines) > 3 {
		return false
	}
	for _, line := range lines[:len(lines)-1] {
		if !mediaWindowNote163(line) {
			return false
		}
	}
	if option != "ImageOptions" {
		return shown == mime && uint64(size) == tool143Get(payload, "file_num_bytes").Uint()
	}
	// agy scales a large picture down before storing it, so the stored size is
	// not the file's. It may also store it as a JPEG, and the text then keeps
	// the type of the file. No type has a parenthesis, so one left over belongs
	// to a note that the record does not back.
	named, _ := mediaOption163(shown)
	return shown == mime || (mime == "image/jpeg" && named == option && !strings.Contains(shown, "("))
}

// readApproval163 reports whether a read ran without a permission prompt or
// after the user approved it. An approval saves a grant and the completed
// request, and both must name this read. They stay on the projected step.
func readApproval163(step protoreflect.Message, path string) bool {
	f := step.Descriptor().Fields()
	granted, asked := step.Has(f.ByName("permissions")), step.Has(f.ByName("completed_interactions"))
	if !granted && !asked {
		return true
	}
	kind := permissionRecordKind{tool: "read_file", action: "read_file", target: path, trigger: "TYPE_DEFAULT_FALLBACK"}
	return granted && asked && approvedGrant(tool143Get(step, "permissions").Message(), kind) && readRequest163(step, kind, true)
}

// readRequest163 matches the one completed permission request of a read, its
// answer and the wait for it to the step.
func readRequest163(step protoreflect.Message, kind permissionRecordKind, allow bool) bool {
	interactions := tool143Get(step, "completed_interactions").List()
	if !completedRequest(interactions, kind, allow) ||
		!notificationResponseMatchesStep(step, tool143Get(step, "metadata").Message()) {
		return false
	}
	done := interactions.Get(0).Message()
	request := tool143Get(tool143Get(done, "request").Message(), "permission").Message()
	answer := tool143Get(tool143Get(done, "response").Message(), "permission").Message()
	return historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_WAITING",
			"CORTEX_STEP_STATUS_RUNNING", statusName(step)) &&
		onlyFields(request, fieldSet("resource", "action_description", "trigger_source")) &&
		tool143Get(request, "action_description").String() == "Analyzing "+pathpkg.Base(kind.target) &&
		answer.Has(answer.Descriptor().Fields().ByName("persist_grants"))
}

// mediaOptionOnly163 reports whether a read_file call has, besides Path, only
// the options of one media type.
func mediaOptionOnly163(generic protoreflect.Message) bool {
	for _, option := range []string{"AudioOptions", "DocumentOptions", "ImageOptions", "SpreadsheetOptions", "VideoOptions"} {
		if genericArgsAllowed(generic, "Path", option) {
			return true
		}
	}
	return false
}

// projectFailedRead163 returns the file view for a read_file call that failed
// after it started, whatever the error says: a missing file, a folder, a file
// type the model cannot open, or a bad line range. The saved step has no
// result beyond render information. A read the user approved also keeps the
// grant and the completed request.
//
// It reports false for anything else, so the older rules still decide.
func projectFailedRead163(step, generic, result protoreflect.Message) (proto.Message, bool) {
	path, _ := genericArg(generic, "Path")
	if !onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic", "permissions", "completed_interactions")) ||
		!readApproval163(step, path) || !onlyFields(generic, fieldSet("args", "result")) ||
		!onlyFields(result, fieldSet("step_render_info")) || !renderedFile163(result, path) {
		return nil, false
	}
	return failedReadView163(step, generic)
}

// renderedFile163 reports whether the render information of a failed read holds
// nothing but the title naming the file at path. The view drops that
// information, so anything else in it would be lost.
func renderedFile163(result protoreflect.Message, path string) bool {
	render := tool143Get(result, "step_render_info").Message()
	parts := tool143Get(render, "title_parts").List()
	if !onlyFields(render, fieldSet("title_prefix", "icon", "aggregation_key", "title_parts")) {
		return false
	}
	for i := range parts.Len() {
		part := parts.Get(i).Message()
		if !onlyFields(part, fieldSet("file")) || !fileAddress163(tool143Get(tool143Get(part, "file").Message(), "uri").String(), path) {
			return false
		}
	}
	return true
}

// projectRejectedRead163 returns the file view for a read_file call the user
// denied when asked. The saved step has the completed request and the error,
// and neither a grant nor a result.
func projectRejectedRead163(step, generic protoreflect.Message) (proto.Message, bool) {
	path, _ := genericArg(generic, "Path")
	kind := permissionRecordKind{tool: "read_file", action: "read_file", target: path, trigger: "TYPE_DEFAULT_FALLBACK"}
	want := "permission check failed for read_file " + strconv.Quote(path) + ": user denied permission for read_file(" + path + ")\n" + rejectedCommandAdvice
	if !onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic", "completed_interactions")) ||
		!onlyFields(generic, fieldSet("args")) || !exactHistoricalError(step, want) ||
		!readRequest163(step, kind, false) {
		return nil, false
	}
	return failedReadView163(step, generic)
}

// failedReadView163 builds the view of a failed read from its call: the path,
// each line number it gave (from zero), and the skill flag of a SKILL.md path.
// The error and the call itself stay on the step.
func failedReadView163(step, generic protoreflect.Message) (proto.Message, bool) {
	path, ok := genericArg(generic, "Path")
	if !ok || !verbatimURIPath(path) || genericToolName(step) != "read_file" ||
		statusName(step) != "CORTEX_STEP_STATUS_ERROR" || !plainFailure(step) || !argumentsPresented(generic, step) ||
		(!genericArgsAllowed(generic, "Path", "StartLine", "EndLine") && !mediaOptionOnly163(generic)) {
		return nil, false
	}
	lines := map[string]uint64{}
	for _, name := range []string{"StartLine", "EndLine"} {
		text, present := genericArg(generic, name)
		if !present {
			continue
		}
		value, err := strconv.ParseUint(text, 10, 32)
		if err != nil || value < 1 || strconv.FormatUint(value, 10) != text {
			return nil, false
		}
		lines[name] = value
	}
	start, end := lines["StartLine"], lines["EndLine"]
	inverted := fmt.Sprintf("invalid line range: StartLine %d is greater than EndLine %d", start, end)
	if start != 0 && end != 0 && start > end && !exactHistoricalError(step, inverted) {
		return nil, false
	}
	out := proto.Clone(step.Interface())
	view := tool143Native(out.ProtoReflect(), "VIEW_FILE", "view_file")
	tool143Set(view, "absolute_path_uri", protoreflect.ValueOfString("file://"+path))
	if start > 1 {
		tool143Set(view, "start_line", protoreflect.ValueOfUint32(uint32(start-1)))
	}
	if end > 1 {
		tool143Set(view, "end_line", protoreflect.ValueOfUint32(uint32(end-1)))
	}
	if skillFileRead146(path) {
		tool143Set(view, "is_skill_file", protoreflect.ValueOfBool(true))
	}
	return out, true
}

// mediaWindowNote163 matches a line agy puts before the type line when it shows
// part of a document, video or sound, caps the requested part, or ignores it.
func mediaWindowNote163(line string) bool {
	for _, prefix := range []string{"Showing page ", "Showing pages ", "Requested page ", "Requested pages "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	timed := strings.HasPrefix(line, "Showing ") || strings.HasPrefix(line, "Requested ")
	return (timed && strings.Contains(line, " ms")) ||
		(strings.HasPrefix(line, "Note: ") && strings.Contains(line, " not supported on the current model route"))
}

// mediaWindow163 rebuilds the parenthesis of the type line from the saved
// record: "(StartPage=1, EndPage=10, MediaResolution=medium, ContentLayers=[page_image])".
func mediaWindow163(item protoreflect.Message) (string, bool) {
	fields := item.Descriptor().Fields()
	var parts []string
	start, end := fields.ByName("start_page"), fields.ByName("end_page")
	if item.Has(start) != item.Has(end) {
		return "", false
	}
	if item.Has(start) {
		// Pages are saved from zero and shown from one.
		first, last := item.Get(start).Int(), item.Get(end).Int()
		if first < 0 || last <= first {
			return "", false
		}
		parts = append(parts, "StartPage="+strconv.FormatInt(first+1, 10), "EndPage="+strconv.FormatInt(last, 10))
	}
	for _, field := range []struct {
		name  protoreflect.Name
		label string
	}{{"start_time_ms", "StartTime"}, {"end_time_ms", "EndTime"}} {
		if value := tool143Get(item, field.name).Int(); value < 0 {
			return "", false
		} else if value != 0 {
			parts = append(parts, field.label+"="+strconv.FormatInt(value, 10))
		}
	}
	if fps := tool143Get(item, "fps").Float(); fps != 0 {
		parts = append(parts, "FPS="+strconv.FormatFloat(fps, 'g', -1, 64))
	}
	if resolution := fields.ByName("media_resolution"); item.Has(resolution) {
		name, ok := strings.CutPrefix(string(enumName(item, resolution)), "MEDIA_RESOLUTION_")
		if !ok {
			return "", false
		}
		parts = append(parts, "MediaResolution="+strings.ToLower(name))
	}
	for _, field := range []struct {
		name   protoreflect.Name
		prefix string
	}{{"document_content_layers", "DOCUMENT_CONTENT_LAYER_"}, {"content_layers", "VIDEO_CONTENT_LAYER_"}} {
		layers, fd := tool143Get(item, field.name).List(), fields.ByName(field.name)
		if layers.Len() == 0 {
			continue
		}
		var shown []string
		for i := range layers.Len() {
			value := fd.Enum().Values().ByNumber(layers.Get(i).Enum())
			if value == nil {
				return "", false
			}
			name, ok := strings.CutPrefix(string(value.Name()), field.prefix)
			if !ok {
				return "", false
			}
			shown = append(shown, strings.ToLower(name))
		}
		parts = append(parts, "ContentLayers=["+strings.Join(shown, ",")+"]")
	}
	if len(parts) == 0 {
		return "", true
	}
	return " (" + strings.Join(parts, ", ") + ")", true
}

// qualifyFailedSubagentStop163 accepts a manage_subagents call that asked to
// stop conversations of which one is not a running subagent. Nothing is
// stopped, the error names that one, the saved step has no result, and the
// ordinary response repeats it unchanged.
func qualifyFailedSubagentStop163(step, generic protoreflect.Message) bool {
	action, _ := genericArg(generic, "Action")
	raw, _ := genericArg(generic, "ConversationIds")
	named := false
	var ids []json.RawMessage
	if json.Unmarshal([]byte(raw), &ids) != nil {
		return false
	}
	for _, item := range ids {
		id, ok := literalString(item)
		if !ok || id == "" {
			return false
		}
		named = named || exactHistoricalError(step, "conversation "+strconv.Quote(id)+" is not an active subagent of this conversation, so nothing was killed; run the \"list\" action to see the active subagents and their ids")
	}
	return named && action == "kill" && exactGenericArgs(step, generic, "Action", "ConversationIds") &&
		onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) && onlyFields(generic, fieldSet("args")) &&
		statusName(step) == "CORTEX_STEP_STATUS_ERROR" &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN")
}
