package render_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The search steps of testdata/search_web.trajectory.json, rendered one at a
// time, with the Markdown each must contain (agy-reader#3424c, agy-reader#s5ef).
func TestSearchWebStepRendersQuerySummaryAndSources(t *testing.T) {
	data, err := os.ReadFile("testdata/search_web.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	md := renderString(t, decodeTrajectory(t, string(data)))
	for num, wants := range [][]string{
		{
			"### Web Search\n",
			"- **Query:** `\"fixture\" query`\n",
			"**Summary:**\n```\nfixture summary\nsecond line\n```\n",
			"1. [example.org](https://example.org/redirect/1)\n",
			"2. [example.net](https://example.org/redirect/2)\n",
		},
		{
			"- **Query:** `fixture`\n",
			"- **Domain:** `example.org`\n",
			"**Summary:**\n```\nThe domain has no page about it.\n```\n",
			"**Sources:** *(none stored)*\n",
		},
		{
			"1. [First](https://example.org/1) (ID `1`)\n",
			"2. [Second](https://example.org/2) (ID `2`)\n",
		},
		{
			"- **Query:** `fixture`\n",
			"- **Domain:** `example.org`\n",
			"> no summary returned from GenerateContent\n",
		},
	} {
		sec := stepSection(t, md, num+1, "SEARCH_WEB")
		assertContainsAll(t, sec, wants...)
		if strings.Contains(sec, "No additional details") {
			t.Errorf("step %d says nothing was stored for a search that stored its query:\n%s", num+1, sec)
		}
	}
	if strings.Contains(stepSection(t, md, 4, "SEARCH_WEB"), "**Summary:**") {
		t.Error("a failed search shows a summary it never stored")
	}
}

// Nothing a search stored may go missing from its Markdown: every text value of
// the stored payload must appear in the rendered step. The search type of an
// ordinary web search is the one value left unsaid.
func TestSearchWebStepShowsEveryStoredValue(t *testing.T) {
	data, err := os.ReadFile("testdata/search_web.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	traj := decodeTrajectory(t, string(data))
	md := renderString(t, traj)
	var leaves func(v any, out *[]string)
	leaves = func(v any, out *[]string) {
		switch t := v.(type) {
		case string:
			*out = append(*out, t)
		case []any:
			for _, e := range t {
				leaves(e, out)
			}
		case map[string]any:
			for _, e := range t {
				leaves(e, out)
			}
		}
	}
	for i, step := range traj.Steps {
		var stored any
		if err := json.Unmarshal(step.SearchWeb, &stored); err != nil {
			t.Fatal(err)
		}
		var values []string
		leaves(stored, &values)
		sec := stepSection(t, md, i+1, "SEARCH_WEB")
		for _, value := range values {
			if value != "SEARCH_WEB_TYPE_WEB" && !strings.Contains(sec, value) {
				t.Errorf("step %d stored %q, which its Markdown does not show:\n%s", i+1, value, sec)
			}
		}
	}
}

// Text from the search provider must not become part of the transcript's own
// structure, and a source address is linked only when it is a clean web link.
func TestSearchWebStepKeepsProviderTextInert(t *testing.T) {
	data, err := os.ReadFile("testdata/search_web_unusual.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	md := renderString(t, decodeTrajectory(t, string(data)))
	sec := stepSection(t, md, 1, "SEARCH_WEB")
	assertContainsAll(t, sec,
		"**Summary:**\n````\n### A heading\n> [!WARNING]\n```\nnot a fence of the transcript\n```\n- [a link](https://example.net)\n````\n",
		"**Query:**\n```\nfirst line\nsecond line\n```\n",
		"1. [A \\[bracketed\\] \\*title\\*](https://example.org/a_%28b%29)\n",
		"2. `Not a web link`: `javascript:alert(1)` (ID `doc-2`)\n",
		"3. `https://example.org/has space` (ID `doc-3`)\n",
		"6. `Entity-like address`: `https://example.org/?a=1&copy;=2`\n",
	)
	if strings.Contains(sec, "](javascript:") || strings.Contains(sec, "](https://example.org/has") {
		t.Errorf("an unsafe address became a link:\n%s", sec)
	}
}

// A stored field the reader does not know is printed as stored, not dropped,
// and a payload it cannot read at all is printed whole with a note saying so.
func TestSearchWebStepSaysWhatItCannotRender(t *testing.T) {
	data, err := os.ReadFile("testdata/search_web_unusual.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	md := renderString(t, decodeTrajectory(t, string(data)))

	extra := stepSection(t, md, 2, "SEARCH_WEB")
	assertContainsAll(t, extra,
		"**Other stored search fields (not shown above):**\n",
		`"futureField"`, `"FUTURE_MODEL"`, `"Stored per source"`, `"2026-01-01T00:00:00Z"`,
		"embedded, not shown (4 base64 characters)",
	)
	if strings.Contains(extra, "QUJD") {
		t.Errorf("inline media bytes were printed:\n%s", extra)
	}

	unreadable := stepSection(t, md, 3, "SEARCH_WEB")
	assertContainsAll(t, unreadable,
		"not in a shape this reader understands",
		`"query": 5`, "The query is not text",
	)

	for _, num := range []int{4, 5} {
		assertContainsAll(t, stepSection(t, md, num, "SEARCH_WEB"), "No additional details stored for this step type")
	}
}
