package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSubagentDescription161(t *testing.T) {
	raw := config160Raw(`{"plannerConfig":{"toolConfig":{"invokeSubagent":{"modelOptions":{"description":"Choose a model"}}}}}`)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	options145RequireBoth(t, s, raw, replace1216(t, raw, `"description":"Choose a model"`, `"description":"Other"`))
	options145RequireBoth(t, s, raw, replace1216(t, raw, `"description":"Choose a model"`, ""))
}

func spreadsheetPair161(t *testing.T, selected bool) (string, string) {
	t.Helper()
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const path = "/fixture/sample.xlsx"
	args := map[string]string{"Path": path}
	called := map[string]any{"Path": path}
	media := map[string]any{
		"mimeType": spreadsheetMIME, "inlineData": "", "uri": "/stored/book.xlsx",
		"displayName": "sample.xlsx", "sourceUri": "file://" + path,
		"mediaResolution": "MEDIA_RESOLUTION_MEDIUM", "spreadsheetContentLayers": []string{"SPREADSHEET_CONTENT_LAYER_DATA"},
		"intrinsicMetadata": map[string]string{"sizeBytes": "100"},
	}
	header, selection := `Showing sheet 1 "Sample" (A1:B4).`, ""
	if selected {
		opts := map[string]any{"SheetIndex": 1, "VisibleCells": "A1:B3"}
		args["SpreadsheetOptions"] = marshal(opts)
		called["SpreadsheetOptions"] = opts
		media["sheetIndex"] = 0
		media["visibleCells"] = "A1:B3"
		header = `Showing sheet 1 "Sample" A1:B3 of A1:B4.`
		selection = "SheetIndex=1, VisibleCells=A1:B3, "
	}
	text := header + "\nShowing binary file of type " + spreadsheetMIME + " (" + selection + "MediaResolution=medium, ContentLayers=[data])"
	step := map[string]any{"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_DONE",
		"metadata": map[string]any{"toolCall": map[string]string{"name": "read_file", "argumentsJson": marshal(called)}},
		"generic": map[string]any{"args": args, "result": map[string]any{"result": text, "media": []any{media},
			"payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": path, "fileNumBytes": 100}}}}
	trajectory := map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": []any{step}}
	raw := marshal(trajectory)
	delete(step, "generic")
	step["type"] = "CORTEX_STEP_TYPE_VIEW_FILE"
	step["viewFile"] = map[string]any{"absolutePathUri": "file://" + path, "content": text, "mediaData": media, "numBytes": 100}
	return raw, marshal(trajectory)
}

func TestSpreadsheetRead161(t *testing.T) {
	plain, whole := spreadsheetPair161(t, false)
	requireOfflineMatchesRPC(t, snapshot1216(t, plain), plain, whole)
	raw, shown := spreadsheetPair161(t, true)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	for name, pair := range map[string][2]string{
		"missing explicit zero": {`"sheetIndex":0,`, ""},
		"changed range":         {`"visibleCells":"A1:B3"`, `"visibleCells":"A1:B4"`},
		"changed layer":         {"SPREADSHEET_CONTENT_LAYER_DATA", "SPREADSHEET_CONTENT_LAYER_FORMULAS"},
		"dropped reference":     {`"uri":"/stored/book.xlsx",`, ""},
		"changed size":          {`"sizeBytes":"100"`, `"sizeBytes":"99"`},
		"unexpected data":       {`"inlineData":""`, `"inlineData":"AQ=="`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := replace1216(t, raw, pair[0], pair[1])
			other := replace1216(t, shown, pair[0], pair[1])
			require1216(t, s, bad, shown, Incomplete)
			require1216(t, s, raw, other, Incomplete)
			require1216(t, snapshot1216(t, bad), bad, other, Unknown)
		})
	}
}

// agy fills in and trims the window of a workbook, and lists every sheet when
// the call selects none.
func TestSpreadsheetWindow164(t *testing.T) {
	plain, whole := spreadsheetPair161(t, false)
	raw, shown := spreadsheetPair161(t, true)
	const cells = `,\"VisibleCells\":\"A1:B3\"`
	sheetRaw, sheetShown := strings.ReplaceAll(raw, cells, ""), strings.ReplaceAll(shown, cells, "")
	for name, tc := range map[string]struct {
		raw, shown string
		change     [][2]string
	}{
		"all sheets":      {plain, whole, [][2]string{{`Showing sheet 1 \"Sample\" (A1:B4).`, `Showing all 2 sheets: 1 \"Sample\" (A1:B4), 2 \"two\" (A1:C2).`}}},
		"high resolution": {plain, whole, [][2]string{{"MEDIA_RESOLUTION_MEDIUM", "MEDIA_RESOLUTION_HIGH"}, {"MediaResolution=medium", "MediaResolution=high"}}},
		"formulas":        {plain, whole, [][2]string{{`["SPREADSHEET_CONTENT_LAYER_DATA"]`, `["SPREADSHEET_CONTENT_LAYER_DATA","SPREADSHEET_CONTENT_LAYER_FORMULAS"]`}, {"[data]", "[data,formulas]"}}},
		"trimmed range":   {raw, shown, [][2]string{{`"visibleCells":"A1:B3"`, `"visibleCells":"A1:B2"`}, {"VisibleCells=A1:B3", "VisibleCells=A1:B2"}, {"A1:B3 of A1:B4.", "A1:B2."}}},
		"whole sheet":     {sheetRaw, sheetShown, [][2]string{{`,"visibleCells":"A1:B3"`, ``}, {"VisibleCells=A1:B3, ", ""}, {"A1:B3 of A1:B4.", "(A1:B4)."}}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := tc.raw, tc.shown
			for _, c := range tc.change {
				raw, shown = replace1216(t, raw, c[0], c[1]), replace1216(t, shown, c[0], c[1])
			}
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			bad := replace1216(t, raw, "ContentLayers=[", "ContentLayers=[other,")
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
	bad := replace1216(t, raw, `"sheetIndex":0`, `"sheetIndex":1`)
	require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	// The saved range may be smaller than the call's, but not outside it.
	for _, cells := range []string{"A4:B4", "A1:C3", "B2:A1", "A:B"} {
		bad := raw
		for _, c := range [][2]string{{`"visibleCells":"A1:B3"`, `"visibleCells":"` + cells + `"`}, {"VisibleCells=A1:B3", "VisibleCells=" + cells}, {"A1:B3 of", cells + " of"}} {
			bad = replace1216(t, bad, c[0], c[1])
		}
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	}
}
