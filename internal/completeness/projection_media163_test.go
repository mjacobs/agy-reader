package completeness

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

const (
	docx163    = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	pages163   = "Showing pages 1–10 (default window). Set StartPage/EndPage to view other pages.\n"
	clip163    = "Showing 0–60000 ms (default window). Set StartTime/EndTime to view other ranges.\n"
	noSlice163 = "Note: slice and content-layer options are not supported on the current model route; showing the full file without slicing.\n"
)

type media163Case struct {
	file, mime, note, named string
	option                  string
	options                 map[string]any
	media, intrinsic        map[string]any
	fileBytes               int
}

func (c media163Case) pair(t *testing.T) (raw, shown string) {
	t.Helper()
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	path := "/fixture/" + c.file
	args, called := map[string]string{"Path": path}, map[string]any{"Path": path}
	if c.option != "" {
		args[c.option], called[c.option] = marshal(c.options), c.options
	}
	intrinsic := map[string]any{"sizeBytes": "100"}
	maps.Copy(intrinsic, c.intrinsic)
	media := map[string]any{"mimeType": c.mime, "inlineData": "", "uri": "/stored/media_1", "displayName": c.file,
		"sourceUri": "file://" + path, "intrinsicMetadata": intrinsic}
	maps.Copy(media, c.media)
	size := c.fileBytes
	if size == 0 {
		size = 100
	}
	text := c.note + "Showing binary file of type " + c.named
	step := map[string]any{"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_DONE",
		"metadata": map[string]any{"toolCall": map[string]string{"name": "read_file", "argumentsJson": marshal(called)}},
		"generic": map[string]any{"args": args, "result": map[string]any{"result": text, "media": []any{media},
			"payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": path, "fileNumBytes": size}}}}
	trajectory := map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": []any{step}}
	raw = marshal(trajectory)
	delete(step, "generic")
	step["type"] = "CORTEX_STEP_TYPE_VIEW_FILE"
	step["viewFile"] = map[string]any{"absolutePathUri": "file://" + path, "content": text, "mediaData": media, "numBytes": size}
	return raw, marshal(trajectory)
}

func picture163() media163Case {
	return media163Case{file: "a.png", mime: "image/png", named: "image/png (MediaResolution=high)",
		media: map[string]any{"mediaResolution": "MEDIA_RESOLUTION_HIGH"}, intrinsic: map[string]any{"widthPx": 64, "heightPx": 48}}
}

func document163() media163Case {
	return media163Case{file: "a.pdf", mime: "application/pdf", note: "Showing pages 2–3.\n",
		named:  "application/pdf (StartPage=2, EndPage=3, MediaResolution=medium, ContentLayers=[page_image,page_text])",
		option: "DocumentOptions", options: map[string]any{"StartPage": 2, "EndPage": 3},
		media: map[string]any{"startPage": 1, "endPage": 3, "mediaResolution": "MEDIA_RESOLUTION_MEDIUM",
			"documentContentLayers": []string{"DOCUMENT_CONTENT_LAYER_PAGE_IMAGE", "DOCUMENT_CONTENT_LAYER_PAGE_TEXT"}},
		intrinsic: map[string]any{"pageCount": 3}}
}

func video163() media163Case {
	return media163Case{file: "a.mp4", mime: "video/mp4", note: "Showing 1000–3000 ms.\n",
		named:  "video/mp4 (StartTime=1000, EndTime=3000, FPS=2, MediaResolution=high, ContentLayers=[frames])",
		option: "VideoOptions", options: map[string]any{"StartTime": 1000, "EndTime": 3000, "FPS": 2},
		media: map[string]any{"startTimeMs": "1000", "endTimeMs": "3000", "fps": 2, "durationSeconds": 4,
			"mediaResolution": "MEDIA_RESOLUTION_HIGH", "contentLayers": []string{"VIDEO_CONTENT_LAYER_FRAMES"}},
		intrinsic: map[string]any{"duration": "4s"}}
}

func TestReferencedMedia163(t *testing.T) {
	low := picture163()
	low.option, low.options = "ImageOptions", map[string]any{"MediaResolution": "low"}
	low.media, low.named = map[string]any{"mediaResolution": "MEDIA_RESOLUTION_LOW"}, "image/png (MediaResolution=low)"
	bitmap := picture163()
	bitmap.file, bitmap.mime, bitmap.named, bitmap.intrinsic = "a.bmp", "image/bmp", "image/bmp (MediaResolution=high)", nil
	scaled := picture163()
	scaled.mime, scaled.fileBytes = "image/jpeg", 5000
	scaledWebP := scaled
	scaledWebP.file, scaledWebP.named = "a.webp", "image/webp (MediaResolution=high)"
	ignored := media163Case{file: "a.pdf", mime: "application/pdf", note: noSlice163, named: "application/pdf",
		option: "DocumentOptions", options: map[string]any{"StartPage": 1, "EndPage": 1}, intrinsic: map[string]any{"pageCount": 1}}
	layers := map[string]any{"startPage": 0, "endPage": 10, "mediaResolution": "MEDIA_RESOLUTION_MEDIUM",
		"documentContentLayers": []string{"DOCUMENT_CONTENT_LAYER_PAGE_IMAGE"}}
	for name, c := range map[string]media163Case{
		"picture": picture163(), "picture at low resolution": low, "bitmap": bitmap,
		"scaled picture": scaled, "scaled WebP": scaledWebP,
		"page range": document163(), "ignored page range": ignored,
		"default pages": {file: "a.docx", mime: docx163, note: pages163, media: layers,
			named: docx163 + " (StartPage=1, EndPage=10, MediaResolution=medium, ContentLayers=[page_image])"},
		"video window": video163(),
		"default video": {file: "a.webm", mime: "video/webm", note: clip163, named: "video/webm (EndTime=60000, MediaResolution=low, ContentLayers=[frames,audio])",
			media: map[string]any{"endTimeMs": "60000", "mediaResolution": "MEDIA_RESOLUTION_LOW",
				"contentLayers": []string{"VIDEO_CONTENT_LAYER_FRAMES", "VIDEO_CONTENT_LAYER_AUDIO"}}},
		"sound": {file: "a.wav", mime: "audio/wav", note: strings.ReplaceAll(clip163, "60000", "300000"), named: "audio/wav (EndTime=300000)",
			media: map[string]any{"endTimeMs": "300000"}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := c.pair(t)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			bad := replace1216(t, shown, `"uri":"/stored/media_1"`, `"uri":"/stored/media_2"`)
			require1216(t, s, raw, bad, Incomplete)
		})
	}
}

// Every change is refused three ways: in the full response, in the ordinary
// response, and when all three copies agree but the record is not consistent.
func TestReferencedMedia163Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		c        media163Case
		old, new string
	}{
		"relative reference":    {picture163(), `"uri":"/stored/media_1"`, `"uri":"stored/media_1"`},
		"missing reference":     {picture163(), `,"uri":"/stored/media_1"`, ``},
		"data beside reference": {picture163(), `"inlineData":""`, `"inlineData":"AQ=="`},
		"no data field":         {picture163(), `"inlineData":"",`, ``},
		"other source":          {picture163(), `"sourceUri":"file:///fixture/a.png"`, `"sourceUri":"file:///fixture/b.png"`},
		"other name":            {picture163(), `"displayName":"a.png"`, `"displayName":"b.png"`},
		"other size":            {picture163(), `"sizeBytes":"100"`, `"sizeBytes":"99"`},
		"no size":               {picture163(), `"sizeBytes":"100",`, ``},
		"other type":            {picture163(), `"mimeType":"image/png"`, `"mimeType":"image/webp"`},
		"unknown type":          {picture163(), `"mimeType":"image/png"`, `"mimeType":"image/x-other"`},
		"other resolution":      {picture163(), `"MEDIA_RESOLUTION_HIGH"`, `"MEDIA_RESOLUTION_LOW"`},
		"unshown resolution":    {picture163(), `,"mediaResolution":"MEDIA_RESOLUTION_HIGH"`, ``},
		"pages on a picture":    {picture163(), `"mimeType"`, `"startPage":0,"endPage":1,"mimeType"`},
		"description":           {picture163(), `"mimeType"`, `"description":"x","mimeType"`},
		"other first page":      {document163(), `"startPage":1`, `"startPage":0`},
		"dropped first page":    {document163(), `,"startPage":1`, ``},
		"other layer":           {document163(), `"DOCUMENT_CONTENT_LAYER_PAGE_TEXT"`, `"DOCUMENT_CONTENT_LAYER_PAGE_IMAGE"`},
		"other start time":      {video163(), `"startTimeMs":"1000"`, `"startTimeMs":"1001"`},
		"other frame rate":      {video163(), `"fps":2`, `"fps":3`},
		"dropped video layer":   {video163(), `"contentLayers":["VIDEO_CONTENT_LAYER_FRAMES"],`, ``},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := tc.c.pair(t)
			s := snapshot1216(t, raw)
			bad, other := replace1216(t, raw, tc.old, tc.new), replace1216(t, shown, tc.old, tc.new)
			require1216(t, s, bad, shown, Incomplete)
			require1216(t, s, raw, other, Incomplete)
			require1216(t, snapshot1216(t, bad), bad, other, Unknown)
		})
	}
	t.Run("option of another type", func(t *testing.T) {
		c := picture163()
		c.option, c.options = "VideoOptions", map[string]any{"MediaResolution": "high"}
		raw, shown := c.pair(t)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	})
	t.Run("unfamiliar first line", func(t *testing.T) {
		c := picture163()
		c.note = "Something new.\n"
		raw, shown := c.pair(t)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	})
}

const stop163 = `{"cascadeId":"fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_ERROR","metadata":{"toolCall":{"name":"manage_subagents","argumentsJson":"{\"Action\":\"kill\",\"ConversationIds\":[\"child-1\"]}"},"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN","internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_ERROR"}]}},"error":{"shortError":"conversation \"child-1\" is not an active subagent of this conversation, so nothing was killed; run the \"list\" action to see the active subagents and their ids","fullError":"conversation \"child-1\" is not an active subagent of this conversation, so nothing was killed; run the \"list\" action to see the active subagents and their ids"},"generic":{"args":{"Action":"kill","ConversationIds":"[\"child-1\"]"}}}]}`

func TestFailedSubagentStop163(t *testing.T) {
	s := snapshot1216(t, stop163)
	requireOfflineMatchesRPC(t, s, stop163, stop163)
	for name, change := range map[string][2]string{
		"other error":    {`"fullError":"conversation \"child-1\" is not`, `"fullError":"conversation \"child-1\" is now`},
		"other id":       {`"ConversationIds":"[\"child-1\"]"`, `"ConversationIds":"[\"child-2\"]"`},
		"other action":   {`"Action":"kill"`, `"Action":"stop"`},
		"finished":       {`"status":"CORTEX_STEP_STATUS_ERROR"`, `"status":"CORTEX_STEP_STATUS_DONE"`},
		"unknown source": {`"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN",`, ``},
	} {
		t.Run(name, func(t *testing.T) {
			bad := replace1216(t, stop163, change[0], change[1])
			options145RequireBoth(t, s, stop163, bad)
			require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
		})
	}
}

func TestDocumentLayers163RejectUnknownFields(t *testing.T) {
	if _, err := decode("exa.codeium_common_pb.Media", bytesField(19, 1, 2)); err != nil {
		t.Fatalf("document layers: %v", err)
	}
	if _, err := decode("exa.codeium_common_pb.Media", bytesField(19, 9)); err == nil {
		t.Fatal("accepted an undeclared document layer")
	}
}

func TestFailedMediaOption163(t *testing.T) {
	const call = `"metadata":{"toolCall":{"name":"read_file","argumentsJson":"{\"DocumentOptions\":{\"StartPage\":1},\"Path\":\"/fixture/a.pptx\"}"}}`
	const failure = `"error":{"shortError":"binary file type \"x\" is not supported by the current model","fullError":"binary file type \"x\" is not supported by the current model"}`
	const head = `{"cascadeId":"fixture","metadata":{},"steps":[{"status":"CORTEX_STEP_STATUS_ERROR",` + call + `,` + failure
	const raw = head + `,"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"args":{"DocumentOptions":"{\"StartPage\":1}","Path":"/fixture/a.pptx"},"result":{"stepRenderInfo":{"titlePrefix":"Analyzing"}}}}]}`
	const shown = head + `,"type":"CORTEX_STEP_TYPE_VIEW_FILE","viewFile":{"absolutePathUri":"file:///fixture/a.pptx"}}]}`
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, replace1216(t, shown, `file:///fixture/a.pptx`, `file:///fixture/b.pptx`), Incomplete)
	for name, change := range map[string][2]string{
		"other option value":  {`"DocumentOptions":"{\"StartPage\":1}"`, `"DocumentOptions":"{\"StartPage\":2}"`},
		"line beside options": {`"args":{`, `"args":{"StartLine":"1",`},
		"unknown option":      {`DocumentOptions`, `OtherOptions`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := replace1216(t, raw, change[0], change[1])
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
}
