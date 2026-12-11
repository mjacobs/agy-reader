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

// Synthetic values in the shape agy 1.5.26 to 1.5.28 saved for CLI web searches
// (agy-reader#vmek). The default Markdown export used to drop everything the
// search stored (agy-reader#3424c, agy-reader#s5ef).
const (
	searchExportConversation = "00000000-0000-4000-8000-000000000001"
	searchExportQuery        = `"fixture" query`
	searchExportSummary      = "fixture summary\nsecond line"
	searchExportNote         = "\n\nNote: Source URLs are HTTP redirects; check where they resolve if you need the direct link."
)

type searchExportShape struct {
	domain    string
	documents bool
	failed    bool
}

// searchExportTrajectory returns the saved trajectory of one CLI web search: a
// completed one, or the failed one with only its query and error.
func searchExportTrajectory(t *testing.T, shape searchExportShape) []byte {
	t.Helper()
	args := map[string]string{"query": searchExportQuery}
	parts := []any{map[string]any{"text": searchExportQuery}}
	if shape.domain != "" {
		args["domain"] = shape.domain
		parts = []any{map[string]any{"text": shape.domain}, map[string]any{"text": "for"}, parts[0]}
	}
	call, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	status := "CORTEX_STEP_STATUS_DONE"
	if shape.failed {
		status = "CORTEX_STEP_STATUS_ERROR"
	}
	metadata := map[string]any{
		"toolCall":    map[string]any{"name": "search_web", "argumentsJson": string(call)},
		"toolSource":  "CORTEX_COMPONENT_SOURCE_BUILTIN",
		"startedAt":   "2026-01-01T00:00:00Z",
		"completedAt": "2026-01-01T00:00:03.500Z",
		"internalMetadata": map[string]any{"statusTransitions": []any{
			map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
			map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_RUNNING"},
			map[string]any{"updatedStatus": status},
		}},
		"sourceTrajectoryStepInfo": map[string]any{
			"trajectoryId": "fixture-trajectory", "stepIndex": 7, "cascadeId": searchExportConversation,
		},
	}
	step := map[string]any{"type": "CORTEX_STEP_TYPE_GENERIC", "status": status, "metadata": metadata}
	if shape.failed {
		step["error"] = map[string]any{
			"shortError": "no summary returned from GenerateContent",
			"fullError":  "no summary returned from GenerateContent",
		}
		step["generic"] = map[string]any{"args": args, "result": map[string]any{
			"stepRenderInfo": map[string]any{
				"titlePrefix": "Searching", "icon": "search", "aggregationKey": "web", "titleParts": parts,
			},
		}}
	} else {
		payload := map[string]any{
			"@type":            "type.googleapis.com/exa.cortex.core.tools.SearchWeb",
			"query":            searchExportQuery,
			"summary":          searchExportSummary,
			"thirdPartyConfig": map[string]any{"provider": "THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI"},
		}
		if shape.domain != "" {
			payload["domain"] = shape.domain
		}
		if shape.documents {
			payload["webDocuments"] = []any{
				map[string]any{"documentId": "https://example.org/redirect/1", "url": "https://example.org/redirect/1", "title": "example.org"},
				map[string]any{"documentId": "https://example.org/redirect/2", "url": "https://example.org/redirect/2", "title": "example.net"},
			}
		}
		step["generic"] = map[string]any{"args": args, "result": map[string]any{
			"result": "The search for \"" + searchExportQuery + "\" returned the following summary:\n" +
				searchExportSummary + searchExportNote,
			"fullOutputUri": "file:///fixture/home/.gemini/antigravity-cli/brain/" + searchExportConversation +
				"/.system_generated/steps/7/output.txt",
			"payload": payload,
			"stepRenderInfo": map[string]any{
				"titlePrefix": "Searched", "icon": "search", "aggregationKey": "web", "titleParts": parts,
			},
		}}
	}
	raw, err := json.Marshal(map[string]any{
		"cascadeId": searchExportConversation, "metadata": map[string]any{}, "steps": []any{step},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func exportSearchOffline(t *testing.T, shape searchExportShape, format string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.db")
	if err := testfixture.Source(t, path, searchExportTrajectory(t, shape)).Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run([]string{"export-offline", "--format=" + format, path}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The default Markdown export must show what the JSON export carries for a
// saved web search: the query, the summary and every source.
func TestExportOfflineMarkdownShowsWebSearch(t *testing.T) {
	for name, shape := range map[string]searchExportShape{
		"documents":                {documents: true},
		"no documents":             {},
		"domain with documents":    {domain: "example.org", documents: true},
		"domain without documents": {domain: "example.org"},
	} {
		t.Run(name, func(t *testing.T) {
			markdown := exportSearchOffline(t, shape, "md")
			jsonOut := exportSearchOffline(t, shape, "json")
			for _, want := range []string{searchExportQuery, "fixture summary", "second line"} {
				if !strings.Contains(jsonOut, strings.ReplaceAll(strings.ReplaceAll(want, `"`, `\"`), "\n", `\n`)) {
					t.Fatalf("JSON export lacks %q: the fixture no longer shows the saved search\n%s", want, jsonOut)
				}
				if !strings.Contains(markdown, want) {
					t.Errorf("Markdown export lacks %q that the JSON export carries:\n%s", want, markdown)
				}
			}
			if shape.domain != "" && !strings.Contains(markdown, shape.domain) {
				t.Errorf("Markdown export lacks the domain %q:\n%s", shape.domain, markdown)
			}
			for _, source := range []string{"https://example.org/redirect/1", "https://example.org/redirect/2", "example.net"} {
				if got := strings.Contains(markdown, source); got != shape.documents {
					t.Errorf("Markdown export contains source %q = %v, want %v:\n%s", source, got, shape.documents, markdown)
				}
			}
			if strings.Contains(markdown, "No additional details stored") {
				t.Errorf("Markdown export says nothing was stored for a search that stored its query and summary:\n%s", markdown)
			}
		})
	}
}

// A failed search stores its query and the error. The error was already shown;
// the query was not.
func TestExportOfflineMarkdownShowsFailedWebSearch(t *testing.T) {
	markdown := exportSearchOffline(t, searchExportShape{domain: "example.org", failed: true}, "md")
	for _, want := range []string{searchExportQuery, "example.org", "no summary returned from GenerateContent"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("Markdown export of the failed search lacks %q:\n%s", want, markdown)
		}
	}
	if strings.Contains(markdown, "No additional details stored") {
		t.Errorf("Markdown export says nothing was stored for a failed search with a query:\n%s", markdown)
	}
}

// A search source whose address is an IPv6 literal keeps the brackets around
// the address in its link. They are part of the address, and percent-encoding
// them made a destination that cannot open (agy-reader#2nt5).
func TestExportOfflineMarkdownKeepsIPv6LiteralInSearchSourceLink(t *testing.T) {
	raw := searchExportTrajectory(t, searchExportShape{documents: true})
	for _, replace := range [][2]string{
		{"https://example.org/redirect/1", "http://[::1]:8080/guide"},
		{`"title":"example.org"`, `"title":"Guide"`},
	} {
		if bytes.Count(raw, []byte(replace[0])) == 0 {
			t.Fatalf("fixture lacks %q", replace[0])
		}
		raw = bytes.ReplaceAll(raw, []byte(replace[0]), []byte(replace[1]))
	}
	path := filepath.Join(t.TempDir(), "session.db")
	if err := testfixture.Source(t, path, raw).Close(); err != nil {
		t.Fatal(err)
	}
	var markdown, jsonOut bytes.Buffer
	if err := Run([]string{"export-offline", "--format=md", path}, &markdown, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"export-offline", "--format=json", path}, &jsonOut, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonOut.String(), `"url": "http://[::1]:8080/guide"`) {
		t.Fatalf("JSON export lacks the saved address:\n%s", jsonOut.String())
	}
	if !strings.Contains(markdown.String(), "1. [Guide](http://[::1]:8080/guide)\n") {
		t.Errorf("Markdown export lacks a link to the saved address:\n%s", markdown.String())
	}
	if strings.Contains(markdown.String(), "%5B") || strings.Contains(markdown.String(), "%5D") {
		t.Errorf("Markdown export percent-encodes the brackets of the address:\n%s", markdown.String())
	}
}
