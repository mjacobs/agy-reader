package completeness

import (
	"encoding/json"
	pathpkg "path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// storedMedia163 lists the media types agy 1.6.3 and Antigravity desktop
// 2.43.0 were seen saving by reference, with the read_file option that applies
// to each. Workbooks have their own rule (spreadsheetRead161).
var storedMedia163 = map[string]string{
	"image/bmp":       "ImageOptions",
	"image/gif":       "ImageOptions",
	"image/jpeg":      "ImageOptions",
	"image/png":       "ImageOptions",
	"image/tiff":      "ImageOptions",
	"image/webp":      "ImageOptions",
	"application/pdf": "DocumentOptions",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "DocumentOptions",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": "DocumentOptions",
	"video/mp4":       "VideoOptions",
	"video/quicktime": "VideoOptions",
	"video/webm":      "VideoOptions",
	"audio/flac":      "AudioOptions",
	"audio/m4a":       "AudioOptions",
	"audio/mpeg":      "AudioOptions",
	"audio/ogg":       "AudioOptions",
	"audio/wav":       "AudioOptions",
}

// referencedMediaRead163 reports whether a completed read_file saved its media
// as a file reference. Since December 2026 agy copies the picture, document,
// video or sound to its own folder and keeps that path with an explicitly
// empty inline_data. The ordinary response repeats the saved record and text
// unchanged. The file is never opened: it can be gone, and the saved step
// already holds everything the daemon shows.
//
// The last line of the result text repeats the type and window of the record,
// so the two saved copies must agree.
func referencedMediaRead163(step, generic, result, payload, item protoreflect.Message, path string) bool {
	fields := item.Descriptor().Fields()
	mime := tool143Get(item, "mime_type").String()
	option, known := storedMedia163[mime]
	if !known || !genericArgsAllowed(generic, "Path", option) || !argumentsPresented(generic, step) ||
		!item.Has(fields.ByName("inline_data")) || len(tool143Get(item, "inline_data").Bytes()) != 0 ||
		!verbatimURIPath(tool143Get(item, "uri").String()) ||
		tool143Get(item, "display_name").String() != pathpkg.Base(path) ||
		tool143Get(item, "source_uri").String() != "file://"+path {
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
		!onlyFields(intrinsic, fieldSet(intrinsicNames...)) || size <= 0 {
		return false
	}
	lines := strings.Split(tool143Get(result, "result").String(), "\n")
	if len(lines) > 2 || (len(lines) == 2 && !mediaWindowNote163(lines[0])) {
		return false
	}
	window, ok := mediaWindow163(item)
	if !ok {
		return false
	}
	const prefix = "Showing binary file of type "
	last := lines[len(lines)-1]
	if last == prefix+mime+window && uint64(size) == tool143Get(payload, "file_num_bytes").Uint() {
		return true
	}
	// agy scales a large picture down and stores it as a JPEG. The text keeps
	// the type of the file, and file_num_bytes its full size.
	return mime == "image/jpeg" && (last == prefix+"image/png"+window ||
		last == prefix+"image/webp"+window || last == prefix+"image/jpeg"+window)
}

// mediaOptionOnly163 reports whether a read_file call has, besides Path, only
// the options of one media type.
func mediaOptionOnly163(generic protoreflect.Message) bool {
	for _, option := range []string{"AudioOptions", "DocumentOptions", "ImageOptions", "VideoOptions"} {
		if genericArgsAllowed(generic, "Path", option) {
			return true
		}
	}
	return false
}

// mediaWindowNote163 matches the line agy puts before the type line when it
// shows part of a document, video or sound, or ignores the requested part.
func mediaWindowNote163(line string) bool {
	return strings.HasPrefix(line, "Showing page ") || strings.HasPrefix(line, "Showing pages ") ||
		(strings.HasPrefix(line, "Showing ") && strings.Contains(line, " ms")) ||
		line == "Note: slice and content-layer options are not supported on the current model route; showing the full file without slicing."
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
// stop a conversation which is not a running subagent. Nothing is stopped, the
// saved step has no result, and the ordinary response repeats it unchanged.
func qualifyFailedSubagentStop163(step, generic protoreflect.Message) bool {
	action, _ := genericArg(generic, "Action")
	raw, _ := genericArg(generic, "ConversationIds")
	id, ok := soleString163(raw)
	metadata := tool143Get(step, "metadata").Message()
	return ok && action == "kill" && exactGenericArgs(step, generic, "Action", "ConversationIds") &&
		onlyFields(step, fieldSet("type", "status", "metadata", "error", "generic")) && onlyFields(generic, fieldSet("args")) &&
		statusName(step) == "CORTEX_STEP_STATUS_ERROR" &&
		historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") &&
		historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") &&
		tool143Get(metadata, "pre_tool_hook_results").List().Len() == 0 &&
		exactHistoricalError(step, "conversation "+strconv.Quote(id)+" is not an active subagent of this conversation, so nothing was killed; run the \"list\" action to see the active subagents and their ids")
}

// soleString163 returns the only element of a JSON array of strings.
func soleString163(raw string) (string, bool) {
	var list []json.RawMessage
	if json.Unmarshal([]byte(raw), &list) != nil || len(list) != 1 {
		return "", false
	}
	text, ok := literalString(list[0])
	return text, ok && text != ""
}
