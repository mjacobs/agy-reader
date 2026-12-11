package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// nativeStepSession returns a saved conversation of one step. With a tool it is
// the wrapper agy 1.2.x stored around a native tool step (the shape the
// completeness projection unwraps); without one it is the native step alone.
// Values are synthetic.
func nativeStepSession(t *testing.T, tool, nativeType, field string, arguments map[string]any, body any, failure string) []byte {
	t.Helper()
	status := "CORTEX_STEP_STATUS_DONE"
	if failure != "" {
		status = "CORTEX_STEP_STATUS_ERROR"
	}
	called := map[string]any{"toolAction": "Fixture action", "toolSummary": "Fixture summary"}
	wrapperArgs := map[string]string{"toolAction": "Fixture action", "toolSummary": "Fixture summary"}
	for k, v := range arguments {
		called[k] = v
		if s, ok := v.(string); ok {
			wrapperArgs[k] = s
		} else {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			wrapperArgs[k] = string(b)
		}
	}
	calledJSON, err := json.Marshal(called)
	if err != nil {
		t.Fatal(err)
	}
	native := map[string]any{
		"type":   nativeType,
		"status": status,
		field:    body,
	}
	if tool == "" {
		native["metadata"] = map[string]any{"completedAt": "2026-01-01T00:00:01Z"}
		if failure != "" {
			native["error"] = map[string]any{"shortError": failure}
		}
	} else {
		native["metadata"] = map[string]any{
			"toolCall":    map[string]any{"id": "call-fixture", "name": tool, "argumentsJson": string(calledJSON)},
			"completedAt": "2026-01-01T00:00:01Z",
		}
		if failure != "" {
			native["error"] = map[string]any{"shortError": failure}
		}
	}
	step := native
	if tool != "" {
		payload := map[string]any{"@type": "type.googleapis.com/gemini_coder.Step"}
		for k, v := range native {
			payload[k] = v
		}
		step = map[string]any{
			"type":     "CORTEX_STEP_TYPE_GENERIC",
			"status":   status,
			"metadata": map[string]any{"toolCall": map[string]any{"id": "call-fixture", "name": tool}, "completedAt": "2026-01-01T00:00:02Z"},
			"generic": map[string]any{
				"args": wrapperArgs,
				"result": map[string]any{
					"result":        "Fixture result text",
					"fullOutputUri": "file:///fixture/output.txt",
					"payload":       payload,
				},
			},
		}
		if failure != "" {
			step["error"] = map[string]any{"shortError": failure, "fullError": "fixture: " + failure}
		}
	}
	raw, err := json.Marshal(map[string]any{"cascadeId": "native-step-fixture", "metadata": map[string]any{}, "steps": []any{step}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func exportNativeStep(t *testing.T, raw []byte, format string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.db")
	if err := testfixture.Source(t, path, raw).Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run([]string{"export-offline", "--format=" + format, path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The default Markdown export must show what the JSON export carries for a
// saved FIND, READ_URL_CONTENT, LIST_RESOURCES or RPC_ACTION step, done or
// failed, whether it was stored alone or inside the tool wrapper
// (agy-reader#tdwv). Each value must be one the JSON export has.
func TestExportOfflineMarkdownShowsStepTypesItUsedToDrop(t *testing.T) {
	const pageFailure = "Failed to fetch document content at https://example.test/page"
	for _, tc := range []struct {
		name  string
		field string // the step's payload field in the JSON export
		raw   func(t *testing.T) []byte
		wants []string
	}{
		{"find", "find", func(t *testing.T) []byte {
			return nativeStepSession(t, "find_by_name", "CORTEX_STEP_TYPE_FIND", "find",
				map[string]any{"Pattern": "*.go", "SearchDirectory": "/fixture/project"},
				map[string]any{"searchDirectory": "/fixture/project", "pattern": "*.go", "truncatedOutput": "main.go\nutil.go", "truncatedTotalResults": 2, "totalResults": 2, "rawOutput": "main.go\nutil.go"}, "")
		}, []string{"### Find Files", "- **Pattern:** `*.go`", "- **Directory:** `/fixture/project`", "main.go\nutil.go"}},
		{"read_url_content", "readUrlContent", func(t *testing.T) []byte {
			return nativeStepSession(t, "read_url_content", "CORTEX_STEP_TYPE_READ_URL_CONTENT", "readUrlContent",
				map[string]any{"Url": "https://example.test/page"},
				map[string]any{"url": "https://example.test/page", "resolvedUrl": "https://example.test/page", "latencyMs": 120, "contentPath": "/fixture/content.md",
					"webDocument": map[string]any{"documentId": "https://example.test/page", "url": "https://example.test/page", "title": "Live Content", "summary": "Fetched live",
						"chunks": []any{map[string]any{"markdownChunk": map[string]any{"text": "fixture page"}}}}}, "")
		}, []string{"### Read URL Content", "[https://example.test/page](https://example.test/page)", "`Live Content`", "Fetched live", "fixture page", "`/fixture/content.md`"}},
		{"failed read_url_content", "readUrlContent", func(t *testing.T) []byte {
			return nativeStepSession(t, "read_url_content", "CORTEX_STEP_TYPE_READ_URL_CONTENT", "readUrlContent",
				map[string]any{"Url": "https://example.test/page"},
				map[string]any{"url": "https://example.test/page", "resolvedUrl": "https://example.test/page"}, pageFailure)
		}, []string{"### Read URL Content", "[https://example.test/page](https://example.test/page)", pageFailure}},
		{"failed list_resources", "listResources", func(t *testing.T) []byte {
			return nativeStepSession(t, "list_resources", "CORTEX_STEP_TYPE_LIST_RESOURCES", "listResources",
				map[string]any{"ServerName": "fixture-server"},
				map[string]any{"serverName": "fixture-server"}, "fixture server unavailable")
		}, []string{"### List Resources", "- **Server:** `fixture-server`", "fixture server unavailable"}},
		{"native list_resources", "listResources", func(t *testing.T) []byte {
			return nativeStepSession(t, "", "CORTEX_STEP_TYPE_LIST_RESOURCES", "listResources", nil,
				map[string]any{"serverName": "fixture-server", "nextCursor": "page-2", "resources": []any{
					map[string]any{"uri": "file:///fixture/a.txt", "name": "a.txt", "mimeType": "text/plain"}}}, "")
		}, []string{"### List Resources", "1. `a.txt`", "- **URI:** `file:///fixture/a.txt`", "- **Type:** `text/plain`", "- **Next Cursor:** `page-2`"}},
		{"native rpc_action", "rpcAction", func(t *testing.T) []byte {
			return nativeStepSession(t, "", "CORTEX_STEP_TYPE_RPC_ACTION", "rpcAction", nil,
				map[string]any{"serviceName": "fixture.Service", "methodName": "Run", "arguments": map[string]any{"target": "fixture-target"}, "result": map[string]any{"ok": true}}, "")
		}, []string{"### RPC Action", "- **Service:** `fixture.Service`", "- **Method:** `Run`", `"target": "fixture-target"`, `"ok": true`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw(t)
			markdown := exportNativeStep(t, raw, "md")
			jsonOut := exportNativeStep(t, raw, "json")
			if strings.Contains(markdown, "No additional details stored") {
				t.Errorf("Markdown export says nothing was stored for a step with a payload:\n%s", markdown)
			}
			for _, want := range tc.wants {
				if !strings.Contains(markdown, want) {
					t.Errorf("Markdown export lacks %q:\n%s", want, markdown)
				}
			}
			// The fixture must really be a payload the JSON export carries.
			if !strings.Contains(jsonOut, `"`+tc.field+`": {`) {
				t.Errorf("JSON export lacks the %s payload: the fixture no longer shows the saved step\n%s", tc.field, jsonOut)
			}
		})
	}
}
