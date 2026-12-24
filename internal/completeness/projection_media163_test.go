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
	source                  string // percent-escaped path, when it differs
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
	source := c.source
	if source == "" {
		source = path
	}
	intrinsic := map[string]any{"sizeBytes": "100"}
	maps.Copy(intrinsic, c.intrinsic)
	media := map[string]any{"mimeType": c.mime, "inlineData": "", "uri": "/stored/media_1", "displayName": c.file,
		"sourceUri": "file://" + source, "intrinsicMetadata": intrinsic}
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

func lowPicture163() media163Case {
	c := picture163()
	c.option, c.options = "ImageOptions", map[string]any{"MediaResolution": "low"}
	c.media, c.named = map[string]any{"mediaResolution": "MEDIA_RESOLUTION_LOW"}, "image/png (MediaResolution=low)"
	return c
}

func sound163() media163Case {
	return media163Case{file: "a.wav", mime: "audio/wav", note: "Showing 500–1500 ms.\n", named: "audio/wav (StartTime=500, EndTime=1500)",
		option: "AudioOptions", options: map[string]any{"StartTime": 500, "EndTime": 1500},
		media: map[string]any{"startTimeMs": "500", "endTimeMs": "1500"}}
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
	bitmap := picture163()
	bitmap.file, bitmap.mime, bitmap.named, bitmap.intrinsic = "a.bmp", "image/bmp", "image/bmp (MediaResolution=high)", nil
	scaled := picture163()
	scaled.mime, scaled.fileBytes = "image/jpeg", 5000
	flat := picture163()
	flat.fileBytes = 40 // scaled down, still a PNG, and larger than the plain file
	scaledJPEG := scaled
	scaledJPEG.file, scaledJPEG.named = "a.jpg", "image/jpeg (MediaResolution=high)"
	onePage := document163()
	onePage.note, onePage.options = "Showing page 2.\n", map[string]any{"StartPage": 2, "EndPage": 2}
	onePage.named, onePage.media = "application/pdf (StartPage=2, EndPage=2)", map[string]any{"startPage": 1, "endPage": 2}
	animation := scaled
	animation.file, animation.named = "a.gif", "image/gif (MediaResolution=high)"
	spaced := picture163()
	spaced.file, spaced.source = "my shot #1 (é).png", "/fixture/my%20shot%20%231%20%28%C3%A9%29.png"
	plain := picture163() // accepted before 1.6.3, so still accepted
	plain.file = "my shot.png"
	capped := document163()
	capped.note, capped.options = "Requested pages 1–150; showing 1–100 (max per view). Continue from page 101.\n", map[string]any{"StartPage": 1, "EndPage": 150}
	capped.named, capped.media = "application/pdf (StartPage=1, EndPage=100)", map[string]any{"startPage": 0, "endPage": 100}
	slow := video163()
	slow.note = "Requested 0–900000 ms; showing 0–600000 ms (max per view). Continue from 600000 ms.\n"
	slow.named, slow.media = "video/mp4 (EndTime=600000, FPS=0.5)", map[string]any{"endTimeMs": "600000", "fps": 0.5}
	scaledWebP := scaled
	scaledWebP.file, scaledWebP.named = "a.webp", "image/webp (MediaResolution=high)"
	ignored := media163Case{file: "a.pdf", mime: "application/pdf", note: noSlice163, named: "application/pdf",
		option: "DocumentOptions", options: map[string]any{"StartPage": 1, "EndPage": 1}, intrinsic: map[string]any{"pageCount": 1}}
	layers := map[string]any{"startPage": 0, "endPage": 10, "mediaResolution": "MEDIA_RESOLUTION_MEDIUM",
		"documentContentLayers": []string{"DOCUMENT_CONTENT_LAYER_PAGE_IMAGE"}}
	for name, c := range map[string]media163Case{
		"picture": picture163(), "picture at low resolution": lowPicture163(), "sound window": sound163(), "bitmap": bitmap,
		"scaled picture": scaled, "scaled WebP": scaledWebP, "scaled PNG": flat, "scaled JPEG": scaledJPEG, "one page": onePage, "scaled GIF": animation,
		"escaped name": spaced, "plain name": plain, "capped pages": capped, "capped video": slow,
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
		"other document size":   {document163(), `"sizeBytes":"100"`, `"sizeBytes":"99"`},
		"no size":               {picture163(), `"sizeBytes":"100",`, ``},
		"other type":            {picture163(), `"mimeType":"image/png"`, `"mimeType":"image/webp"`},
		"unknown kind":          {picture163(), `"mimeType":"image/png"`, `"mimeType":"application/x-other"`},
		"no picture size":       {picture163(), `"sizeBytes":"100"`, `"sizeBytes":"0"`},
		"other resolution":      {picture163(), `"MEDIA_RESOLUTION_HIGH"`, `"MEDIA_RESOLUTION_LOW"`},
		"hash of absent data":   {picture163(), `"sizeBytes":"100"`, `"sha256":"00","sizeBytes":"100"`},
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
	t.Run("saved options differ from the call", func(t *testing.T) {
		raw, shown := document163().pair(t)
		bad := replace1216(t, raw, `"DocumentOptions":"{\"EndPage\":3,\"StartPage\":2}"`, `"DocumentOptions":"{\"EndPage\":9,\"StartPage\":2}"`)
		require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
	})
	t.Run("backwards pages", func(t *testing.T) {
		c := document163()
		c.media["startPage"], c.media["endPage"] = 3, 2
		c.named = "application/pdf (StartPage=4, EndPage=2, MediaResolution=medium, ContentLayers=[page_image,page_text])"
		raw, shown := c.pair(t)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	})
	t.Run("too many first lines", func(t *testing.T) {
		c := document163()
		c.note = strings.Repeat(c.note, 3)
		raw, shown := c.pair(t)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	})
	t.Run("option of another type", func(t *testing.T) {
		c := picture163()
		c.option, c.options = "VideoOptions", map[string]any{"MediaResolution": "high"}
		raw, shown := c.pair(t)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	})
	t.Run("resolution note the resized record lacks", func(t *testing.T) {
		c := picture163()
		c.mime, c.fileBytes, c.media = "image/jpeg", 5000, nil
		raw, shown := c.pair(t)
		s := snapshot1216(t, raw)
		require1216(t, s, raw, shown, Unknown)
		if _, err := s.OfflineJSON(); err == nil {
			t.Error("exported a resolution note beside a record without one")
		}
		// Without the note, the same record and another type still agree.
		c.named = "image/png"
		raw, shown = c.pair(t)
		requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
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
	// The error names the first of several that is not running.
	two := strings.NewReplacer(`[\"child-1\"]`, `[\"child-2\",\"child-1\"]`).Replace(stop163)
	requireOfflineMatchesRPC(t, snapshot1216(t, two), two, two)
	// A hook result stays on the step, which both responses repeat in full.
	hooked := replace1216(t, stop163, `"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`)
	h := snapshot1216(t, hooked)
	requireOfflineMatchesRPC(t, h, hooked, hooked)
	options145RequireBoth(t, h, hooked, stop163)
	other := strings.NewReplacer(`\"Action\":\"kill\"`, `\"Action\":\"stop\"`, `"Action":"kill"`, `"Action":"stop"`).Replace(stop163)
	require1216(t, snapshot1216(t, other), other, other, Unknown)
	for name, change := range map[string][2]string{
		"never ran":      {`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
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

// The cases are the failed reads agy 1.6.3 and Antigravity desktop 2.43.0 were
// asked for, with the lines and skill flag each daemon presented.
func TestFailedRead163(t *testing.T) {
	const missing, folder = "/fixture/absent.txt", "/fixture/folder"
	const skill = "/fixture/skills/none/SKILL.md"
	const unsupported = `binary file type "video/mp4" is not supported by the current model`
	build := func(path, failure string, args, view map[string]any) (string, string) {
		called := map[string]any{"Path": path}
		maps.Copy(called, args)
		step, generic := desktopTool236(t, "read_file", "ERROR", called, "PENDING", "RUNNING", "ERROR")
		step["error"] = map[string]string{"shortError": failure, "fullError": failure}
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Analyzing"}}
		shown := map[string]any{"absolutePathUri": "file://" + path}
		maps.Copy(shown, view)
		return desktopTrajectory236(t, step), desktopPresentation236(t, step, "VIEW_FILE", "viewFile", shown)
	}
	type m = map[string]any
	for name, tc := range map[string]struct {
		path, failure string
		args, view    m
	}{
		"path alone":           {missing, missingFileError, nil, nil},
		"end line alone":       {missing, missingFileError, m{"EndLine": 5}, m{"endLine": 4}},
		"start line alone":     {missing, missingFileError, m{"StartLine": 5}, m{"startLine": 4}},
		"line one":             {missing, missingFileError, m{"StartLine": 1, "EndLine": 1}, nil},
		"range":                {missing, missingFileError, m{"StartLine": 3, "EndLine": 9}, m{"startLine": 2, "endLine": 8}},
		"skill":                {skill, missingFileError, nil, m{"isSkillFile": true}},
		"skill range":          {skill, missingFileError, m{"StartLine": 1, "EndLine": 40}, m{"endLine": 39, "isSkillFile": true}},
		"folder":               {folder, "path is a directory, not a file", nil, nil},
		"inverted range":       {missing, "invalid line range: StartLine 2 is greater than EndLine 1", m{"StartLine": 2, "EndLine": 1}, m{"startLine": 1}},
		"lines of a video":     {"/fixture/a.mp4", unsupported, m{"StartLine": 2, "EndLine": 4}, m{"startLine": 1, "endLine": 3}},
		"document pages":       {"/fixture/a.pdf", missingFileError, m{"DocumentOptions": m{"StartPage": 1, "EndPage": 2}}, nil},
		"picture resolution":   {"/fixture/a.png", missingFileError, m{"ImageOptions": m{"MediaResolution": "low"}}, nil},
		"unsupported document": {"/fixture/a.pptx", unsupported, m{"DocumentOptions": m{"StartPage": 1}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := build(tc.path, tc.failure, tc.args, tc.view)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			wrong := m{"startLine": 7}
			_, other := build(tc.path, tc.failure, tc.args, wrong)
			require1216(t, s, raw, other, Incomplete)
			if tc.args == nil && tc.failure == missingFileError || tc.args["StartLine"] != nil && tc.failure == missingFileError {
				// The oldest saved form of the same failure has no result at all.
				bare := mutateJSON158(t, raw, func(step map[string]any) { delete(step["generic"].(map[string]any), "result") })
				requireOfflineMatchesRPC(t, snapshot1216(t, bare), bare, shown)
			}
			if tc.view["isSkillFile"] != nil {
				_, plain := build(tc.path, tc.failure, tc.args, m{"endLine": tc.view["endLine"]})
				require1216(t, s, raw, plain, Incomplete)
			}
		})
	}
	t.Run("other render information", func(t *testing.T) {
		raw, shown := build(folder, "path is a directory, not a file", nil, nil)
		for _, extra := range []string{`"contentBlocks":[{"markdown":"note"}]`, `"titleParts":[{"file":{"uri":"file:///fixture/other"}}]`, `"titleParts":[{"text":"note"}]`} {
			bad := replace1216(t, raw, `"titlePrefix":"Analyzing"`, `"titlePrefix":"Analyzing",`+extra)
			if _, ok := projectFailedRead163Of(t, bad); ok {
				t.Errorf("dropped %s", extra)
			}
		}
		requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
	})
	for name, tc := range map[string]struct {
		failure string
		args    m
	}{
		"inverted range with another error": {missingFileError, m{"StartLine": 2, "EndLine": 1}},
		"inverted range naming other lines": {"invalid line range: StartLine 3 is greater than EndLine 1", m{"StartLine": 2, "EndLine": 1}},
		"line zero":                         {missingFileError, m{"EndLine": 0}},
		"lines beside options":              {missingFileError, m{"StartLine": 1, "DocumentOptions": m{"StartPage": 1}}},
		"two options":                       {missingFileError, m{"ImageOptions": m{}, "DocumentOptions": m{}}},
		"unknown option":                    {missingFileError, m{"OtherOptions": m{}}},
		"options as text":                   {missingFileError, m{"DocumentOptions": `{"StartPage":1}`}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := build(missing, tc.failure, tc.args, nil)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
	}
}

// agy 1.6.3 asked before reading outside the workspace. An approved read keeps
// its grant and request; a denied one keeps the request and the error.
func TestPromptedRead163(t *testing.T) {
	const path = "/fixture/outside.png"
	denied := "permission check failed for read_file \"" + path + "\": user denied permission for read_file(" + path + ")\n" + rejectedCommandAdvice
	build := func(status string) (raw, shown string, edit func(string, func(map[string]any)) string) {
		step, generic := desktopTool236(t, "read_file", status, map[string]any{"Path": path}, "PENDING", "RUNNING", "WAITING", "RUNNING", status)
		resource := map[string]string{"action": "read_file", "target": path}
		answer := map[string]any{"persistGrants": map[string]any{}}
		view := map[string]any{"absolutePathUri": "file://" + path}
		if status == "ERROR" {
			step["error"] = map[string]string{"shortError": denied, "fullError": denied}
			delete(generic, "result")
		} else {
			answer["allow"] = true
			step["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true, "action": "read_file", "target": path, "resource": resource}}}
			media := map[string]any{"mimeType": "image/png", "inlineData": "", "uri": "/stored/media_1", "displayName": "outside.png",
				"sourceUri": "file://" + path, "mediaResolution": "MEDIA_RESOLUTION_HIGH", "intrinsicMetadata": map[string]any{"sizeBytes": "100"}}
			text := "Showing binary file of type image/png (MediaResolution=high)"
			generic["result"] = map[string]any{"result": text, "media": []any{media},
				"payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": path, "fileNumBytes": 100}}
			view["content"], view["mediaData"], view["numBytes"] = text, media, 100
		}
		metadata := step["metadata"].(map[string]any)
		metadata["sourceTrajectoryStepInfo"] = map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 1}
		step["completedInteractions"] = []any{map[string]any{
			"request": map[string]any{"permission": map[string]any{"resource": resource, "actionDescription": "Analyzing outside.png",
				"triggerSource": map[string]string{"type": "TYPE_DEFAULT_FALLBACK"}}},
			"response": map[string]any{"trajectoryId": "fixture-trajectory", "stepIndex": 1, "permission": answer}}}
		return desktopTrajectory236(t, step), desktopPresentation236(t, step, "VIEW_FILE", "viewFile", view), func(raw string, change func(map[string]any)) string {
			return mutateJSON158(t, raw, change)
		}
	}
	for _, status := range []string{"DONE", "ERROR"} {
		t.Run(status, func(t *testing.T) {
			raw, shown, edit := build(status)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			drop := func(step map[string]any) { delete(step, "completedInteractions") }
			require1216(t, s, raw, edit(shown, drop), Incomplete)
			for name, change := range map[string][2]string{
				"another file":   {`"resource":{"action":"read_file","target":"/fixture/outside.png"}`, `"resource":{"action":"read_file","target":"/fixture/other.png"}`},
				"no prompt":      {"CORTEX_STEP_STATUS_WAITING", "CORTEX_STEP_STATUS_RUNNING"},
				"another reason": {"Analyzing outside.png", "Analyzing other.png"},
			} {
				bad := replace1216(t, raw, change[0], change[1])
				if _, err := snapshot1216(t, bad).OfflineJSON(); err == nil {
					t.Errorf("accepted %s", name)
				}
			}
			moved := edit(raw, func(step map[string]any) {
				step["completedInteractions"].([]any)[0].(map[string]any)["response"].(map[string]any)["stepIndex"] = 9
			})
			if _, err := snapshot1216(t, moved).OfflineJSON(); err == nil {
				t.Error("accepted the answer to another step")
			}
			if _, err := snapshot1216(t, edit(raw, drop)).OfflineJSON(); err == nil {
				t.Error("accepted a prompt without its request")
			}
		})
	}
}

// projectFailedRead163Of applies the rule alone. Older rules may still accept
// the same step without a permission record.
func projectFailedRead163Of(t *testing.T, raw string) (string, bool) {
	t.Helper()
	step := tool143Get(trajectory1216(t, raw).ProtoReflect(), "steps").List().Get(0).Message()
	generic := tool143Get(step, "generic").Message()
	out, ok := projectFailedRead163(step, generic, tool143Get(generic, "result").Message())
	if !ok {
		return "", false
	}
	return string(out.ProtoReflect().Descriptor().FullName()), true
}

// An approved read refuses extra saved output, which its view would lose.
func TestApprovedFailedReadKeepsOutput163(t *testing.T) {
	raw, shown := acpMissingRead1518Pair(t)
	bad := replace1216(t, raw, `"stepRenderInfo":{`, `"stepRenderInfo":{"contentBlocks":[{"markdown":"note"}],`)
	s := snapshot1216(t, bad)
	require1216(t, s, bad, shown, Unknown)
	if _, err := s.OfflineJSON(); err == nil {
		t.Fatal("exported an approved read without its saved output")
	}
}
