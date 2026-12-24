package completeness

import (
	"encoding/json"
	pathpkg "path"
	"regexp"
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
		!mediaSourceMatches(item, path) {
		return false
	}
	fields := item.Descriptor().Fields()
	intrinsic := tool143Get(item, "intrinsic_metadata").Message()
	if !intrinsic.IsValid() || !onlyFields(intrinsic, fieldSet("size_bytes")) ||
		tool143Get(intrinsic, "size_bytes").Int() <= 0 ||
		uint64(tool143Get(intrinsic, "size_bytes").Int()) != tool143Get(payload, "file_num_bytes").Uint() {
		return false
	}
	// The last line of the text repeats the saved window, so the two copies must
	// agree. The saved window must also fit the call: agy cuts a range down to
	// the cells the sheet uses, and fills in the first sheet when the call names
	// only cells. The other options are kept but not compared.
	header, body, ok := strings.Cut(tool143Get(result, "result").String(), "\n")
	window, known := spreadsheetWindow164(item)
	if !ok || !known || body != "Showing binary file of type "+spreadsheetMIME+" ("+window+")" {
		return false
	}
	var options map[string]json.RawMessage
	if _, selected := genericArg(generic, "SpreadsheetOptions"); selected {
		called, ok := calledArguments(step)
		if !ok || json.Unmarshal(called["SpreadsheetOptions"], &options) != nil {
			return false
		}
	}
	sheet, single := options["SheetIndex"]
	cells := tool143Get(item, "visible_cells").String()
	if !item.Has(fields.ByName("sheet_index")) {
		_, ranged := options["VisibleCells"]
		return !single && !ranged && cells == "" &&
			(strings.HasPrefix(header, "Showing sheet 1 \"") || allSheets164.MatchString(header))
	}
	// SheetIndex is one-based in the call and the text, and zero-based in Media.
	number := strconv.FormatInt(tool143Get(item, "sheet_index").Int()+1, 10)
	if raw, ranged := options["VisibleCells"]; ranged {
		asked, ok := literalString(raw)
		if !ok || (asked != cells && !cellsWithin164(cells, asked)) {
			return false
		}
	}
	return (!single || string(sheet) == number) && strings.HasPrefix(header, "Showing sheet "+number+" \"") &&
		(cells == "" || strings.Contains(header, "\" "+cells+" of ") || strings.HasSuffix(header, "\" "+cells+"."))
}

var allSheets164 = regexp.MustCompile(`^Showing all [1-9][0-9]* sheets: 1 "`)

// spreadsheetWindow164 rebuilds the parenthesis of a workbook's type line from
// the saved record: "SheetIndex=1, VisibleCells=A1:B2, MediaResolution=medium, ContentLayers=[data]".
func spreadsheetWindow164(item protoreflect.Message) (string, bool) {
	fields := item.Descriptor().Fields()
	var parts []string
	if index := fields.ByName("sheet_index"); item.Has(index) {
		if item.Get(index).Int() < 0 {
			return "", false
		}
		parts = append(parts, "SheetIndex="+strconv.FormatInt(item.Get(index).Int()+1, 10))
	}
	if cells := tool143Get(item, "visible_cells").String(); cells != "" {
		parts = append(parts, "VisibleCells="+cells)
	}
	resolution, ok := strings.CutPrefix(string(enumName(item, fields.ByName("media_resolution"))), "MEDIA_RESOLUTION_")
	if !ok || resolution == "UNSPECIFIED" {
		return "", false
	}
	layers, fd := tool143Get(item, "spreadsheet_content_layers").List(), fields.ByName("spreadsheet_content_layers")
	var shown []string
	for i := range layers.Len() {
		value := fd.Enum().Values().ByNumber(layers.Get(i).Enum())
		if value == nil {
			return "", false
		}
		name, ok := strings.CutPrefix(string(value.Name()), "SPREADSHEET_CONTENT_LAYER_")
		if !ok || name == "UNSPECIFIED" {
			return "", false
		}
		shown = append(shown, strings.ToLower(name))
	}
	if len(shown) == 0 {
		return "", false
	}
	parts = append(parts, "MediaResolution="+strings.ToLower(resolution), "ContentLayers=["+strings.Join(shown, ",")+"]")
	return strings.Join(parts, ", "), true
}

var cellRange164 = regexp.MustCompile(`^([A-Z]{1,3})([1-9][0-9]{0,6}):([A-Z]{1,3})([1-9][0-9]{0,6})$`)

// cellsWithin164 reports whether the range inner, such as "A1:B2", lies inside
// outer. Any other notation is refused.
func cellsWithin164(inner, outer string) bool {
	bounds := func(text string) (left, top, right, bottom int, ok bool) {
		m := cellRange164.FindStringSubmatch(text)
		if m == nil {
			return 0, 0, 0, 0, false
		}
		column := func(name string) (n int) {
			for _, letter := range name {
				n = n*26 + int(letter-'A') + 1
			}
			return n
		}
		top, _ = strconv.Atoi(m[2])
		bottom, _ = strconv.Atoi(m[4])
		return column(m[1]), top, column(m[3]), bottom, true
	}
	l, t, r, b, ok := bounds(inner)
	left, top, right, bottom, known := bounds(outer)
	return ok && known && left <= l && l <= r && r <= right && top <= t && t <= b && b <= bottom
}
