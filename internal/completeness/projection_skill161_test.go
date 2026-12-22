package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

// agy 1.6.1 and later save a skill read without line numbers. The daemon shows
// the same metadata as for the numbered form.
func TestUnnumberedSkill161(t *testing.T) {
	const partial = "Partial read (lines 1-90 of 90). Showing bytes 0-40 of 900 in this line range."
	for name, tc := range map[string]struct{ content, description string }{
		"plain":           {"Showing lines 1-6 of 6\n---\nname: sample\ndescription: Short text.\n---\n\n# Sample", "Short text."},
		"range":           {"Showing lines 1-5 of 90\n---\nname: sample\ndescription: Short text.\n---\n# Sample", "Short text."},
		"quoted":          {"Showing lines 1-5 of 5\n---\nname: sample\ndescription: \"Use: sample.\"\n---\n# Sample", "Use: sample."},
		"folded":          {"Showing lines 1-7 of 7\n---\nname: sample\ndescription: >-\n  First line\n  second line.\n---\n# Sample", "First line second line."},
		"literal":         {"Showing lines 1-7 of 7\n---\nname: sample\ndescription: |\n  First line.\n  Second line.\n---\n# Sample", "First line.\nSecond line."},
		"literal blank":   {"Showing lines 1-8 of 8\n---\nname: sample\ndescription: |\n  First line.\n\n  Second line.\n---\n# Sample", "First line.\n\nSecond line."},
		"partial folded":  {partial + "\n---\nname: sample\ndescription: >-\n  First line\n  second line.\n---\n\n# Sam", "First line second line."},
		"numbered before": {"Showing lines 1-5 of 5\n1: ---\n2: name: sample\n3: description: Short text.\n4: ---\n5: # Sample", "Short text."},
	} {
		t.Run(name, func(t *testing.T) {
			raw, old := skill150Pair(tc.content)
			meta, _ := json.Marshal(map[string]string{"name": "sample", "description": tc.description})
			shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":`+string(meta)+",")
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			// A sidecar saved from an earlier presentation still verifies.
			require1216(t, s, raw, old, Verified)
			require1216(t, s, raw, replace1216(t, shown, `"name":"sample"`, `"name":"other"`), Incomplete)
			if offline, err := s.OfflineJSON(); err != nil || !strings.Contains(string(offline), `"skillMetadata"`) {
				t.Fatalf("offline metadata missing: %v", err)
			}
		})
	}
	for name, content := range map[string]string{
		"no header":         "---\nname: sample\ndescription: text\n---\n# Sample",
		"later range":       "Showing lines 2-5 of 9\n---\nname: sample\ndescription: text\n---",
		"later bytes":       "Partial read (lines 1-90 of 90). Showing bytes 40-80 of 900 in this line range.\n---\nname: sample\ndescription: >-\n  one\n  two\n---\n# Sample",
		"cut at the fence":  partial + "\n---\nname: sample\ndescription: >-\n  one\n  two\n---",
		"no closing fence":  "Showing lines 1-4 of 9\n---\nname: sample\ndescription: text\n# Sample",
		"extra key":         "Showing lines 1-5 of 9\n---\nname: sample\ndescription: text\nother: value\n---",
		"numbers from two":  "Showing lines 1-4 of 4\n---\n2: name: sample\n3: description: text\n4: ---",
		"indented fence":    "Showing lines 1-4 of 4\n ---\nname: sample\ndescription: text\n---",
		"header alone":      "Showing lines 1-1 of 1",
		"numbered then not": "Showing lines 1-4 of 4\n1: ---\nname: sample\ndescription: text\n---",
	} {
		if _, ok := skillFrontmatter150(content); ok {
			t.Errorf("%s: accepted %q", name, content)
		}
	}
}
