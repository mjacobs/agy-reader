package render_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The FIND, READ_URL_CONTENT, LIST_RESOURCES and RPC_ACTION steps used to
// print "No additional details stored for this step type" in Markdown, though
// the JSON export carried their payloads (agy-reader#tdwv).

func readStoredToolsFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStoredToolStepsRenderTheirPayloads(t *testing.T) {
	md := renderString(t, decodeTrajectory(t, readStoredToolsFixture(t, "stored_tools")))
	for num, c := range []struct {
		typ   string
		wants []string
	}{
		{"FIND", []string{
			"### Find Files\n",
			"- **Directory:** `/fixture/project`\n",
			"- **Pattern:** `*.go`\n",
			"- **Excludes:** `build/**`, `.git/**`\n",
			"- **Total Results:** 2\n",
			"**Output:**\n```\nmain.go\nutil.go\n```\n",
		}},
		{"FIND", []string{"- **Pattern:** `*`\n", "> search directory /fixture/missing does not exist\n"}},
		{"READ_URL_CONTENT", []string{
			"### Read URL Content\n",
			"- **URL:** [https://example.test/page](https://example.test/page)\n",
			"- **Resolved URL:** [https://example.test/final](https://example.test/final)\n",
			"- **Latency:** 120 ms\n",
			"**Document:**\n- **Title:** `Live Content`\n",
			"**Summary:**\n```\nFetched live\n```\n",
			"**Content:**\n```\nfixture page\nsecond line\n```\n",
		}},
		{"READ_URL_CONTENT", []string{
			"- **URL:** [https://example.test/gone](https://example.test/gone)\n",
			"> Failed to fetch document content at https://example.test/gone\n",
		}},
		{"LIST_RESOURCES", []string{
			"### List Resources\n",
			"- **Server:** `fixture-server`\n",
			"- **Next Cursor:** `page-2`\n",
			"1. `a.txt`\n   - **URI:** `file:///fixture/a.txt`\n   - **Type:** `text/plain`\n   - **Description:** `The first resource`\n",
			"2. `b`\n   - **URI:** `fixture://b`\n",
		}},
		{"LIST_RESOURCES", []string{"- **Server:** `fixture-server`\n", "> fixture server unavailable\n"}},
		{"RPC_ACTION", []string{
			"### RPC Action\n",
			"- **Service:** `fixture.Service`\n",
			"- **Method:** `Run`\n",
			"**Arguments:**\n```json\n{\n  \"count\": 3,\n  \"dryRun\": false,\n  \"query\": \"a&b<c\",\n  \"target\": \"fixture\"\n}\n```\n",
			"**Result:**\n```json\n",
		}},
		{"RPC_ACTION", []string{"- **Error Message:** `permission denied`\n", "> rpc failed\n"}},
	} {
		sec := stepSection(t, md, num+1, c.typ)
		assertContainsAll(t, sec, c.wants...)
		if strings.Contains(sec, "No additional details") {
			t.Errorf("step %d (%s) says nothing was stored for a payload it stored:\n%s", num+1, c.typ, sec)
		}
		if strings.Contains(sec, "Other stored") {
			t.Errorf("step %d (%s) lists stored fields as not shown, though the renderer knows all of them:\n%s", num+1, c.typ, sec)
		}
	}
}

// Nothing a step stored may go missing from its Markdown: every text value of
// each stored payload must appear in the rendered step.
func TestStoredToolStepsShowEveryStoredValue(t *testing.T) {
	traj := decodeTrajectory(t, readStoredToolsFixture(t, "stored_tools"))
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
		// Read the payload back from the typed step, so a step type the typed
		// trajectory does not carry fails here rather than passing unseen.
		typed, err := json.Marshal(step)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(typed, &fields); err != nil {
			t.Fatal(err)
		}
		var payload json.RawMessage
		for _, key := range []string{"find", "readUrlContent", "listResources", "rpcAction"} {
			if p, ok := fields[key]; ok {
				payload = p
			}
		}
		if payload == nil {
			t.Fatalf("step %d (%s) carries none of the four payloads: the typed trajectory dropped it", i+1, step.Type)
		}
		var stored any
		if err := json.Unmarshal(payload, &stored); err != nil {
			t.Fatal(err)
		}
		var values []string
		leaves(stored, &values)
		sec := stepSection(t, md, i+1, strings.TrimPrefix(step.Type, "CORTEX_STEP_TYPE_"))
		for _, value := range values {
			// The step's own text is shown with its spaces collapsed where it
			// sits on a line, so compare the words.
			if !strings.Contains(sec, value) && !strings.Contains(sec, strings.Join(strings.Fields(value), " ")) {
				t.Errorf("step %d stored %q, which its Markdown does not show:\n%s", i+1, value, sec)
			}
		}
	}
}

// Stored text from a page, a tool server or a model must not become part of
// the transcript's own structure; a field or value the reader cannot show is
// printed as stored under a note, and a payload that is not an object is
// printed whole.
func TestStoredToolStepsSayWhatTheyCannotRender(t *testing.T) {
	md := renderString(t, decodeTrajectory(t, readStoredToolsFixture(t, "stored_tools_unusual")))

	find := stepSection(t, md, 1, "FIND")
	assertContainsAll(t, find,
		"**Output:**\n````\nmain.go\nutil.go\n```\n### not a heading of the transcript\n```\n````\n",
		"**Truncated Output:**\n```\nmain.go\n```\n",
		"**Other stored find fields (not shown above):**\n",
		`"futureField"`, `"totalResults": "two"`,
	)
	assertContainsAll(t, stepSection(t, md, 2, "FIND"),
		"The stored find is not in a shape this reader understands",
		`"an"`,
	)
	assertContainsAll(t, stepSection(t, md, 3, "FIND"), "No additional details stored for this step type")

	read := stepSection(t, md, 4, "READ_URL_CONTENT")
	assertContainsAll(t, read,
		"- **URL:** `javascript:alert(1)`\n",
		"- **Resolved URL:** [https://\\[::1\\]:8080/page](https://[::1]:8080/page)\n",
		"- **User Rejected:** yes\n",
		"**Summary:**\n```\n### A heading\n> [!WARNING]\n- [a link](https://example.net)\n```\n",
		"**Content, chunk 1 of 4, position 1:**\n```\nfirst chunk\n```\n",
		"**Content, chunk 2 of 4:**\n````\n```\nsecond chunk\n```\n````\n",
		"**Other stored URL read fields (not shown above):**\n",
		`"language": "go"`, `"text": "third chunk"`, `"futureField": 7`, `"timestamp": "2026-01-01T00:00:00Z"`,
		"embedded, not shown (4 base64 characters)",
	)
	if strings.Contains(read, "](javascript:") || strings.Contains(read, "QUJD") {
		t.Errorf("an unsafe address became a link, or inline media bytes were printed:\n%s", read)
	}

	list := stepSection(t, md, 5, "LIST_RESOURCES")
	assertContainsAll(t, list,
		"- **Cursor:** *(empty)*\n",
		"1. ``a `tick` name``\n   - **URI:** `fixture://a`\n",
		"2. *(not an object; shown below)*\n",
		"4. *(no name stored)*\n   - **URI:** `fixture://d`\n",
		"**Other stored resource listing fields (not shown above):**\n",
		`"audience": "user"`, `"description": "line one\nline two"`, `"not an object"`,
	)
	assertContainsAll(t, stepSection(t, md, 6, "LIST_RESOURCES"), "**Resources:** *(none stored)*\n")

	rpc := stepSection(t, md, 7, "RPC_ACTION")
	assertContainsAll(t, rpc,
		"**Error Message:**\n```\nfirst line\nsecond line\n```\n",
		"**Arguments:**\n````json\n",
		"embedded, not shown (4 base64 characters)",
		"**Result:**\n```json\n{}\n```\n",
		"**Other stored RPC action fields (not shown above):**\n",
		`"futureField": "kept"`,
	)
	if strings.Contains(rpc, "QUJD") {
		t.Errorf("inline media bytes were printed:\n%s", rpc)
	}
	assertContainsAll(t, stepSection(t, md, 8, "RPC_ACTION"), "No additional details stored for this step type")
}

// A pattern list keeps what it stored: a space, an empty entry or a line break
// in an entry would change in a code span, so such a list is printed as stored
// and never shown in a changed form. A list with plain entries is still shown
// in the lines above (the first step of the ordinary fixture).
func TestStoredToolStepsKeepPatternListsExact(t *testing.T) {
	md := renderString(t, decodeTrajectory(t, readStoredToolsFixture(t, "stored_tools_unusual")))
	sec := stepSection(t, md, 9, "FIND")
	assertContainsAll(t, sec,
		"- **Pattern:** `*`\n",
		"**Other stored find fields (not shown above):**\n",
		`"build  cache/**"`, `".git/**"`, `"go"`, `""`, `"docs/\nnotes/**"`, `"src/**"`,
	)
	for _, collapsed := range []string{"`build cache/**`", "- **Excludes:**", "- **Extensions:**", "- **Includes:**"} {
		if strings.Contains(sec, collapsed) {
			t.Errorf("a list that a code span would change is shown anyway (%s):\n%s", collapsed, sec)
		}
	}
}

// A nested bullet belongs to a numbered item only when it is indented as far as
// the item's text, which starts further right from item 10 and again from item
// 100 (agy-reader#jbxj).
func TestListResourcesIndentsDetailsToTheItemNumber(t *testing.T) {
	for _, n := range []int{9, 10, 11, 99, 100} {
		var entries, want []string
		for i := 1; i <= n; i++ {
			entries = append(entries, fmt.Sprintf(`{"name":"n%d","uri":"test://%d","mimeType":"text/plain","description":"d%d"}`, i, i, i))
			indent := strings.Repeat(" ", len(strconv.Itoa(i))+2)
			want = append(want, fmt.Sprintf("%d. `n%d`\n%s- **URI:** `test://%d`\n%s- **Type:** `text/plain`\n%s- **Description:** `d%d`\n",
				i, i, indent, i, indent, indent, i))
		}
		md := renderString(t, decodeTrajectory(t, `{"steps":[{"type":"CORTEX_STEP_TYPE_LIST_RESOURCES","listResources":{"resources":[`+strings.Join(entries, ",")+`]}}]}`))
		if list := "**Resources:**\n" + strings.Join(want, ""); !strings.Contains(md, list) {
			t.Errorf("%d resources: want\n%s\nin\n%s", n, list, md)
		}
	}
}
