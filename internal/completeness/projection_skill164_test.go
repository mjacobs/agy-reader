package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentSkillsFrontmatter164(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-skillfrontmatter164-running164-unknownboard164-timedprompt164-saved164-refused165-planreturn166-swarm166")
	if !ok {
		t.Fatal("Profile missing -skillfrontmatter164-running164 suffix")
	}
	const partial = "Partial read (lines 1-800 of 805). Showing bytes 0-46080 of 95731 in this line range."
	const ts = "Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:01Z\n"

	for name, tc := range map[string]struct{ content, description string }{
		"allowed-tools plain": {
			"Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: Short text.\n4: allowed-tools: Bash, Read\n5: ---\n6: # Sample",
			"Short text.",
		},
		"allowed-tools timestamped": {
			ts + "Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: Short text.\n4: allowed-tools: Bash(python3 /path/script.py *), Read\n5: ---\n6: # Sample",
			"Short text.",
		},
		"allowed-tools unnumbered": {
			"Showing lines 1-6 of 8\n---\nname: sample\ndescription: Short text.\nallowed-tools: Bash, Read\n---\n# Sample",
			"Short text.",
		},
		"one-line folded with allowed-tools": {
			"Showing lines 1-7 of 8\n1: ---\n2: name: sample\n3: description: >-\n4:   Single folded line.\n5: allowed-tools: Bash, Read\n6: ---\n7: # Sample",
			"Single folded line.",
		},
		"multi-line folded with allowed-tools timestamped": {
			ts + "Showing lines 1-8 of 10\n1: ---\n2: name: sample\n3: description: >-\n4:   First line\n5:   second line.\n6: allowed-tools: Bash, Read\n7: ---\n8: # Sample",
			"First line second line.",
		},
		"version only": {
			"Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: Short text.\n4: version: 1.5.0\n5: ---\n6: # Sample",
			"Short text.",
		},
		"full agentskills metadata block": {
			"Showing lines 1-13 of 20\n1: ---\n2: name: sample\n3: version: 1.0.0\n4: author: alice\n5: license: MIT\n6: description: Short text.\n7: metadata:\n8:   runtime:\n9:     tags: [one, two]\n10:     related: [other]\n11: allowed-tools: Bash(/bin/tool *)\n12: ---\n13: # Sample",
			"Short text.",
		},
		"partial read with metadata and compatibility": {
			partial + "\n1: ---\n2: name: sample\n3: description: Short text.\n4: version: 1.2.3\n5: license: MIT\n6: compatibility: Any AI coding assistant\n7: metadata:\n8:   author: Alice\n9:   spec: \"1.0\"\n10: ---\n11: # Sample",
			"Short text.",
		},
		"folded clip before another key": {
			"Showing lines 1-9 of 10\n---\nname: sample\ndescription: >\n  First line\n  second line.\nlicense: MIT\n---\n# Sample",
			"First line second line.\n",
		},
		"literal before another key": {
			"Showing lines 1-9 of 10\n---\nname: sample\ndescription: |\n  First line\n  second line.\nlicense: MIT\n---\n# Sample",
			"First line\nsecond line.\n",
		},
		"literal last": {
			"Showing lines 1-9 of 10\n---\nname: sample\nlicense: MIT\ndescription: |\n  First line\n  second line.\n---\n# Sample",
			"First line\nsecond line.",
		},
		"folded clip block": {
			ts + "Showing lines 1-7 of 10\n1: ---\n2: name: sample\n3: description: >\n4:   First line\n5:   second line.\n6: ---\n7: # Sample",
			"First line second line.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			raw, old := skill150Pair(tc.content)
			meta, _ := json.Marshal(map[string]string{"name": "sample", "description": tc.description})
			shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":`+string(meta)+",")
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)
			require1216(t, s, raw, old, Verified)
			require1216(t, s, raw, replace1216(t, shown, `"name":"sample"`, `"name":"other"`), Incomplete)
			a, _ := s.VerifyResponses([]byte(raw), []byte(shown))
			if a == nil {
				t.Fatal("no attestation")
			}
			a.Profile = previous
			if s.CheckAttestation([]byte(shown), a).State != Unknown {
				t.Fatal("accepted previous profile")
			}
		})
	}

	// agy 1.6.4 showed no metadata for a metadata block that is not a valid
	// mapping, or for a repeated key.
	for name, block := range map[string]string{
		"second colon": "  a: b: c", "trailing colon": "  a: b:", "open list": "  a: [one",
		"uneven indentation": "    a: b\n  c: d", "text": "  just words", "repeated key": "  a: b\n  a: c",
		"list": "  - one", "nested under a value": "  a: b\n    c: d", "mapping in a list": "  a: [b: c]",
	} {
		t.Run("reject/metadata "+name, func(t *testing.T) {
			if _, ok := skillFrontmatter150("Showing lines 1-8 of 8\n---\nname: sample\ndescription: text\nmetadata:\n" + block + "\n---\n# Sample"); ok {
				t.Error("accepted")
			}
		})
	}
	const flag = "disable-slash-command: true\n"
	if _, ok := skillFrontmatter150("Showing lines 1-9 of 9\n---\nname: sample\ndescription: >-\n  First.\n  Second.\n" + flag + flag + "---\n"); ok {
		t.Error("accepted a repeated slash command flag")
	}

	for name, content := range map[string]string{
		"trailing colon in name": "Showing lines 1-6 of 8\n---\nname: sample:\ndescription: text\nlicense: MIT\n---\n# Sample",
		"unknown extra key":      "Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: text\n4: other: value\n5: ---\n6: # Sample",
		"duplicate version":      "Showing lines 1-7 of 8\n1: ---\n2: name: sample\n3: description: text\n4: version: 1.0\n5: version: 2.0\n6: ---\n7: # Sample",
		"empty metadata block":   "Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: text\n4: metadata:\n5: ---\n6: # Sample",
		"empty folded clip":      "Showing lines 1-5 of 8\n1: ---\n2: name: sample\n3: description: >\n4: ---\n5: # Sample",
		"hidden false":           "Showing lines 1-7 of 8\n1: ---\n2: name: sample\n3: description: text\n4: allowed-tools: Bash\n5: hidden: false\n6: ---\n7: # Sample",
		"metadata inline scalar": "Showing lines 1-6 of 8\n1: ---\n2: name: sample\n3: description: text\n4: metadata: inline\n5: ---\n6: # Sample",
	} {
		t.Run("reject/"+name, func(t *testing.T) {
			if _, ok := skillFrontmatter150(content); ok {
				t.Errorf("accepted %q", content)
			}
		})
	}
}
