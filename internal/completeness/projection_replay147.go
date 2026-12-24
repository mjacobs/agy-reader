package completeness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	pathpkg "path"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The same frozen source produced no modern-command waits on 1.4.6 and
// source-derived waits on 1.4.7. Compare two entire source-built projections;
// never remove incoming fields or choose behavior independently per step.
func compareProjections147(source, historical proto.Message, raw []byte) Result {
	stripped, err := stripOfflineReaderMetadata(raw)
	if err != nil {
		return Result{Unknown, err.Error()}
	}
	incoming, err := rpcMessagePrechecked(stripped, nil)
	if err != nil {
		return Result{Unknown, err.Error()}
	}
	return compareProjections147Incoming(source, historical, incoming, raw, nil)
}

func compareProjections147Parsed(source, historical proto.Message, compact []byte, parsed map[string]any) Result {
	incoming, err := rpcMessagePrechecked(compact, parsed)
	if err != nil {
		return Result{Unknown, err.Error()}
	}
	return compareProjections147Incoming(source, historical, incoming, compact, parsed)
}

func compareProjections147Incoming(source, historical, incoming proto.Message, raw []byte, parsed map[string]any) Result {
	r := compareProjectedIncoming(historical, incoming)
	if r.State == Incomplete {
		r = compareSkillMetadataIncoming(historical, incoming)
	}
	if r.State == Unknown {
		return r
	}
	var (
		hasWait, sourceWaits bool
		err                  error
	)
	if parsed != nil {
		hasWait, sourceWaits, err = hasCommandWait147Parsed(source, historical, parsed)
	} else {
		hasWait, sourceWaits, err = hasCommandWait147(source, historical, raw)
	}
	if err != nil {
		return Result{Unknown, "invalid command presentation JSON"}
	}
	// A matching historical projection stands when every wait the response
	// presents is one that projection already carries from a separately
	// qualified source rule (a nonzero wait on that step). Such a wait is
	// not the 1.4.7 trajectory rule, so filling waits on every other
	// command would add waits the daemon never presents (agy-reader#z8q0).
	// A presented wait on a step the projection leaves without one, an
	// explicit zero included, still selects the whole-trajectory rule.
	if !hasWait || (r.State == Verified && sourceWaits) {
		return r
	}
	current, err := commandWaits147(source, historical)
	if err != nil {
		return Result{Incomplete, PresentationDiffers}
	}
	r = compareProjectedIncoming(current, incoming)
	if r.State == Incomplete {
		r = compareSkillMetadataIncoming(current, incoming)
	}
	return r
}

// Compare whole-trajectory projections, including those derived by earlier
// readers. A response cannot select different generations for individual reads.
func compareSkillMetadataIncoming(projected, incoming proto.Message) Result {
	for rules := skillNewest; ; {
		candidate, newest := skillMetadata(projected, rules)
		r := compareProjectedIncoming(candidate, incoming)
		if r.State != Incomplete || newest == skillOriginal {
			return r
		}
		rules = newest - 1
	}
}

func hasCommandWait147Parsed(source, historical proto.Message, top map[string]any) (present, sourceWaits bool, err error) {
	var incoming []any
	if rawSteps, ok := top["steps"]; ok && rawSteps != nil {
		var isSlice bool
		incoming, isSlice = rawSteps.([]any)
		if !isSlice {
			return false, false, errors.New("invalid steps JSON")
		}
	}
	steps := tool143Get(source.ProtoReflect(), "steps").List()
	projected := tool143Get(historical.ProtoReflect(), "steps").List()
	sourceWaits = true
	for i := 0; i < len(incoming); i++ {
		if incoming[i] == nil {
			continue
		}
		stepObj, ok := incoming[i].(map[string]any)
		if !ok {
			return false, false, errors.New("invalid step JSON")
		}
		if i >= steps.Len() {
			continue
		}
		step := steps.Get(i).Message()
		generic := tool143Get(step, "generic").Message()
		payload := tool143Get(tool143Get(generic, "result").Message(), "payload").Message()
		if tool143Get(payload, "type_url").String() != "type.googleapis.com/exa.cortex.core.tools.RunCommand" {
			continue
		}
		for _, name := range []string{"runCommand", "run_command"} {
			command, ok := stepObj[name].(map[string]any)
			if !ok {
				continue
			}
			for _, field := range []string{"waitMsBeforeAsync", "wait_ms_before_async"} {
				if _, ok := command[field]; ok {
					present = true
					if !historicalCommandWait147(projected, i) {
						sourceWaits = false
					}
				}
			}
		}
	}
	return present, present && sourceWaits, nil
}

// Scalar protobuf equality treats an explicit zero as absent. Presence in the
// JSON selects the current whole-trajectory rule, so a corrupted zero cannot
// masquerade as the historical omission of a nonzero stored wait.
// sourceWaits reports whether every presented wait falls on a step whose
// historical projection already sets a nonzero wait; it is false when no
// wait is presented.
func hasCommandWait147(source, historical proto.Message, raw []byte) (present, sourceWaits bool, err error) {
	// Match protobuf JSON keys exactly. A Go struct would also accept "Steps",
	// letting an unrelated ignored field change this presence check.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return false, false, err
	}
	var incoming []map[string]json.RawMessage
	if data, ok := top["steps"]; ok {
		if err := json.Unmarshal(data, &incoming); err != nil {
			return false, false, err
		}
	}
	steps := tool143Get(source.ProtoReflect(), "steps").List()
	projected := tool143Get(historical.ProtoReflect(), "steps").List()
	sourceWaits = true
	for i := 0; i < steps.Len() && i < len(incoming); i++ {
		step := steps.Get(i).Message()
		generic := tool143Get(step, "generic").Message()
		payload := tool143Get(tool143Get(generic, "result").Message(), "payload").Message()
		if tool143Get(payload, "type_url").String() != "type.googleapis.com/exa.cortex.core.tools.RunCommand" {
			continue
		}
		for _, name := range []string{"runCommand", "run_command"} {
			var command map[string]json.RawMessage
			if json.Unmarshal(incoming[i][name], &command) != nil {
				continue
			}
			for _, field := range []string{"waitMsBeforeAsync", "wait_ms_before_async"} {
				if _, ok := command[field]; ok {
					present = true
					if !historicalCommandWait147(projected, i) {
						sourceWaits = false
					}
				}
			}
		}
	}
	return present, present && sourceWaits, nil
}

// historicalCommandWait147 reports whether step i of a projection is a
// RUN_COMMAND step with a nonzero wait.
func historicalCommandWait147(steps protoreflect.List, i int) bool {
	if i >= steps.Len() {
		return false
	}
	step := steps.Get(i).Message()
	field := step.Descriptor().Fields().ByName("run_command")
	return field != nil && step.Has(field) &&
		tool143Get(step.Get(field).Message(), "wait_ms_before_async").Uint() != 0
}

func commandWaits147(source, historical proto.Message) (proto.Message, error) {
	out := proto.Clone(historical)
	src := tool143Get(source.ProtoReflect(), "steps").List()
	dst := tool143Get(out.ProtoReflect(), "steps").List()
	for i := 0; i < src.Len(); i++ {
		step := src.Get(i).Message()
		if !step.Has(step.Descriptor().Fields().ByName("generic")) {
			continue
		}
		generic := tool143Get(step, "generic").Message()
		result := tool143Get(generic, "result").Message()
		payload := tool143Get(result, "payload").Message()
		if tool143Get(payload, "type_url").String() != "type.googleapis.com/exa.cortex.core.tools.RunCommand" {
			continue
		}
		wait, present := genericArg(generic, "WaitMsBeforeAsync")
		if !present {
			continue
		}
		value, err := strconv.ParseUint(wait, 10, 64)
		if err != nil || strconv.FormatUint(value, 10) != wait {
			return nil, errors.New("unsupported command wait argument")
		}
		command := tool143Mutable(dst.Get(i).Message(), "run_command")
		tool143Set(command, "wait_ms_before_async", protoreflect.ValueOfUint64(value))
	}
	return out, nil
}

// Frozen captures contain single inline JPEG, PNG, WebP and PDF reads. agy
// 1.5.31 and Antigravity desktop 2.40.1 also keep BMP and MP4 reads unchanged.
// Newer releases save a file reference instead (referencedMediaRead163).
// All bytes and MIME metadata are copied from the persisted result;
// no filesystem lookup or payload omission can satisfy this rule.
// The result text names the type of the stored media, except for the one pair
// mediaReadNamed qualifies.
func projectMediaRead(step, generic, result, payload protoreflect.Message) (proto.Message, error) {
	unsupported := errors.New("unsupported media read projection")
	if !onlyFields(step, fieldSet("type", "status", "metadata", "generic", "permissions", "completed_interactions")) ||
		statusName(step) != "CORTEX_STEP_STATUS_DONE" || genericToolName(step) != "read_file" ||
		!onlyFields(result, fieldSet("result", "media", "payload", "step_render_info")) ||
		!onlyFields(payload, fieldSet("path", "file_num_bytes")) {
		return nil, unsupported
	}
	path := tool143Get(payload, "path").String()
	arg, present := genericArg(generic, "Path")
	if !verbatimURIPath(path) || !present || arg != path || skillFileRead146(path) || !readApproval163(step, path) {
		return nil, unsupported
	}
	media := tool143Get(result, "media").List()
	if media.Len() != 1 {
		return nil, unsupported
	}
	item := media.Get(0).Message()
	if tool143Get(item, "mime_type").String() == spreadsheetMIME {
		if !spreadsheetRead161(step, generic, result, payload, item, path) {
			return nil, unsupported
		}
	} else if (!genericArgsAllowed(generic, "Path") || !inlineMediaRead(step, generic, result, payload, item, path)) &&
		!referencedMediaRead163(step, generic, result, payload, item, path) {
		return nil, unsupported
	}
	out := proto.Clone(step.Interface())
	v := tool143Native(out.ProtoReflect(), "VIEW_FILE", "view_file")
	tool143Set(v, "absolute_path_uri", protoreflect.ValueOfString("file://"+path))
	tool143Set(v, "num_bytes", tool143Get(payload, "file_num_bytes"))
	tool143Set(v, "content", tool143Get(result, "result"))
	tool143Set(v, "media_data", media.Get(0))
	return out, nil
}

func inlineMediaRead(step, generic, result, payload, item protoreflect.Message, path string) bool {
	inlineData := tool143Get(item, "inline_data").Bytes()
	if len(inlineData) == 0 {
		return false
	}
	intrinsicField := item.Descriptor().Fields().ByName("intrinsic_metadata")
	mime := tool143Get(item, "mime_type").String()
	switch mime {
	case "application/pdf", "image/bmp", "video/mp4":
		if !onlyFields(item, fieldSet("mime_type", "inline_data", "intrinsic_metadata")) ||
			item.Has(intrinsicField) || !argumentsPresented(generic, step) ||
			tool143Get(payload, "file_num_bytes").Uint() != uint64(len(inlineData)) {
			return false
		}
	case "image/jpeg", "image/png", "image/webp":
		if !onlyFields(item, fieldSet("mime_type", "inline_data", "intrinsic_metadata", "display_name", "source_uri")) {
			return false
		}
		if f := item.Descriptor().Fields().ByName("source_uri"); item.Has(f) && !mediaSourceMatches(item, path) {
			return false
		}
		if f := item.Descriptor().Fields().ByName("display_name"); item.Has(f) && item.Get(f).String() != pathpkg.Base(path) {
			return false
		}
		if !imageIntrinsicMatches(item, inlineData) {
			return false
		}
	default:
		return false
	}
	return mediaReadNamed(tool143Get(result, "result").String(), mime)
}

// imageIntrinsicMatches checks the size, dimensions and hash saved with an
// inline picture. Older releases save none of them.
func imageIntrinsicMatches(item protoreflect.Message, data []byte) bool {
	field := item.Descriptor().Fields().ByName("intrinsic_metadata")
	if !item.Has(field) {
		return true
	}
	intrinsic := item.Get(field).Message()
	if !onlyFields(intrinsic, fieldSet("size_bytes", "width_px", "height_px", "sha256")) ||
		tool143Get(intrinsic, "size_bytes").Int() != int64(len(data)) ||
		tool143Get(intrinsic, "width_px").Int() <= 0 || tool143Get(intrinsic, "height_px").Int() <= 0 {
		return false
	}
	if f := intrinsic.Descriptor().Fields().ByName("sha256"); intrinsic.Has(f) {
		sum := sha256.Sum256(data)
		return intrinsic.Get(f).String() == hex.EncodeToString(sum[:])
	}
	return true
}

// mediaReadNamed matches the result text against the stored media type.
// agy 1.4.10 caps images at 2000 pixels per side and sends a large PNG as a
// JPEG. The captured read of a 3200x2400 PNG kept the file's own type in the
// text ("image/png"), reported the file's full size, and stored a 2000x1500
// JPEG. No other conversion was observed, so no other pair is qualified.
// agy 1.5.5 prepends two valid timestamp lines to tool results.
func mediaReadNamed(text, mime string) bool {
	if strings.HasPrefix(text, "Created At: ") {
		lines := strings.SplitN(text, "\n", 3)
		if len(lines) != 3 {
			return false
		}
		for i, prefix := range []string{"Created At: ", "Completed At: "} {
			value, ok := strings.CutPrefix(lines[i], prefix)
			if !ok {
				return false
			}
			if _, err := time.Parse(time.RFC3339, value); err != nil {
				return false
			}
		}
		text = lines[2]
	}
	const prefix = "Showing binary file of type "
	return text == prefix+mime || (mime == "image/jpeg" && text == prefix+"image/png")
}
