package completeness

import (
	"encoding/json"
	pathpkg "path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const spreadsheetMIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// agy 1.6.1 keeps the workbook URI even for a windowed read. The daemon
// presents that reference and the window, not a new file containing the slice.
// Never open the URI to reconstruct a response.
func spreadsheetRead161(step, generic, result, payload, item protoreflect.Message, path string) bool {
	if !genericArgsAllowed(generic, "Path", "SpreadsheetOptions") || !argumentsPresented(generic, step) ||
		!onlyFields(item, fieldSet("mime_type", "inline_data", "uri", "display_name", "media_resolution", "sheet_index", "visible_cells", "spreadsheet_content_layers", "intrinsic_metadata", "source_uri")) ||
		!item.Has(item.Descriptor().Fields().ByName("inline_data")) || len(tool143Get(item, "inline_data").Bytes()) != 0 ||
		!verbatimURIPath(tool143Get(item, "uri").String()) ||
		tool143Get(item, "display_name").String() != pathpkg.Base(path) ||
		tool143Get(item, "source_uri").String() != "file://"+path {
		return false
	}
	fields := item.Descriptor().Fields()
	intrinsic := tool143Get(item, "intrinsic_metadata").Message()
	if !intrinsic.IsValid() || !onlyFields(intrinsic, fieldSet("size_bytes")) ||
		tool143Get(intrinsic, "size_bytes").Int() <= 0 ||
		uint64(tool143Get(intrinsic, "size_bytes").Int()) != tool143Get(payload, "file_num_bytes").Uint() ||
		enumName(item, fields.ByName("media_resolution")) != "MEDIA_RESOLUTION_MEDIUM" {
		return false
	}
	layers := tool143Get(item, "spreadsheet_content_layers").List()
	data := fields.ByName("spreadsheet_content_layers").Enum().Values().ByName("SPREADSHEET_CONTENT_LAYER_DATA")
	if layers.Len() != 1 || layers.Get(0).Enum() != data.Number() {
		return false
	}
	// SheetIndex is one-based in the retained tool call and zero-based in
	// Media. Explicit zero must survive separately from a default read.
	_, selected := genericArg(generic, "SpreadsheetOptions")
	cells := tool143Get(item, "visible_cells").String()
	if selected != item.Has(fields.ByName("sheet_index")) || selected != (cells != "") {
		return false
	}
	sheet := "1"
	selection := ""
	if selected {
		index := tool143Get(item, "sheet_index").Int()
		called, ok := calledArguments(step)
		var args map[string]json.RawMessage
		if index < 0 || !ok || json.Unmarshal(called["SpreadsheetOptions"], &args) != nil || len(args) != 2 ||
			string(args["SheetIndex"]) != strconv.FormatInt(index+1, 10) {
			return false
		}
		if value, ok := literalString(args["VisibleCells"]); !ok || value != cells {
			return false
		}
		sheet = strconv.FormatInt(index+1, 10)
		selection = "SheetIndex=" + sheet + ", VisibleCells=" + cells + ", "
	}
	header, body, ok := strings.Cut(tool143Get(result, "result").String(), "\n")
	return ok && strings.HasPrefix(header, "Showing sheet "+sheet+" \"") &&
		(!selected || strings.Contains(header, "\" "+cells+" of ")) &&
		body == "Showing binary file of type "+spreadsheetMIME+" ("+selection+"MediaResolution=medium, ContentLayers=[data])"
}
