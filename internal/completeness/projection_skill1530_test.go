package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

const skillHeader1531 = "Showing lines 1-6 of 8\n1: ---\n2: "
const skillHeader1530 = "Created At: 2026-01-01T00:00:00Z\nCompleted At: 2026-01-01T00:00:01Z\n" + skillHeader1531

// Older reads were saved with two timestamp lines. agy 1.5.31 saved synthetic
// skill reads without them, and its daemon showed the same metadata for both.
func TestSingleLineSkill1530(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-skillquoted1530-sources1532-config160-reads161-retained161-config162-edits162-skillunnumbered161-media163-subagentstop163-desktop243-failedread163-headless164-failedinvoke164-rejectedread164-mediawindow164-question164-workbook164-webview164-hookallowed164-prompts164-skillfrontmatter164-running164-unknownboard164-timedprompt164-saved164-refused165-planreturn166-swarm166")
	if !ok {
		t.Fatal("missing skill profile change")
	}
	for _, header := range []string{skillHeader1530, skillHeader1531} {
		for _, tc := range []struct{ body, description string }{
			{"name: \"sample\"\n3: description: \"Short text.\"\n4: ---", "Short text."},
			{"name: sample\n3: description: \"Use: sample.\"\n4: ---", "Use: sample."},
			{"name: sample\n3: description: 'Don''t omit: this.'\n4: ---", "Don't omit: this."},
			{"name: sample\n3: description: Short text.\n4: allowed-tools: Bash(example:*)\n5: hidden: true\n6: ---", "Short text."},
		} {
			raw, old := skill150Pair(header + tc.body)
			meta, _ := json.Marshal(map[string]string{"name": "sample", "description": tc.description})
			shown := replace1216(t, old, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":`+string(meta)+",")
			s := snapshot1216(t, raw)
			require1216(t, s, raw, old, Verified)
			require1216(t, s, raw, shown, Verified)
			require1216(t, s, raw, replace1216(t, shown, `"name":"sample"`, `"name":"other"`), Incomplete)
			a, _ := s.VerifyResponses([]byte(raw), []byte(shown))
			if a == nil {
				t.Fatal("no attestation")
			}
			a.Profile = previous
			if s.CheckAttestation([]byte(shown), a).State != Unknown {
				t.Fatal("accepted previous profile")
			}
			offline, err := s.OfflineJSON()
			if err != nil || !strings.Contains(string(offline), `"skillMetadata"`) {
				t.Fatalf("offline metadata missing: %v", err)
			}
			require1216(t, s, raw, string(offline), Verified)
		}
	}
}

func TestSingleLineSkill1530RejectsUnqualifiedFields(t *testing.T) {
	for _, body := range []string{
		"name: \"sample\"\n3: description: \"text\"\n4: argument-hint: \"file path\"\n5: ---",
		"name: sample\n3: description: 'Don't'\n4: ---",
		"name: sample\n3: description: \"escaped\\ntext\"\n4: ---",
		"name: sample\n3: description: 'text' # comment\n4: ---",
		"name: \"sample\"\n3: description: \"text\"\n4: name: duplicate\n5: ---",
		"name: sample\n3: description: text\n4: allowed-tools: Bash(example:*)\n5: hidden: false\n6: ---",
		"name: sample\n3: description: text\n4: other: value\n5: hidden: true\n6: ---",
	} {
		for _, header := range []string{skillHeader1530, skillHeader1531} {
			if _, ok := skillFrontmatter150(header + body); ok {
				t.Errorf("accepted %q", header+body)
			}
		}
	}
}

func TestSingleLineSkill1530PreservesEarlierProjections(t *testing.T) {
	literalRaw, literalOld := skill150Pair(skillHeader1530 + "name: first\n3: description: |\n4:   First line.\n5:   Second line.\n6: ---")
	quotedRaw, quotedOld := skill150Pair(skillHeader1530 + "name: second\n3: description: \"Text.\"\n4: ---")
	literal := replace1216(t, literalOld, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"first","description":"First line.\nSecond line."},`)
	quoted := replace1216(t, quotedOld, `"isSkillFile":true,`, `"isSkillFile":true,"skillMetadata":{"name":"second","description":"Text."},`)
	pair := func(a, b string) string {
		first, second := firstStep1216(t, a), firstStep1216(t, b)
		second["metadata"].(map[string]any)["toolCall"].(map[string]any)["id"] = "call-b"
		return trajectorySteps1523(t, first, second)
	}
	raw := pair(literalRaw, quotedRaw)
	s := snapshot1216(t, raw)
	require1216(t, s, raw, pair(literalOld, quotedOld), Verified)
	require1216(t, s, raw, pair(literal, quotedOld), Verified)
	require1216(t, s, raw, pair(literal, quoted), Verified)
	require1216(t, s, raw, pair(literalOld, quoted), Incomplete)
}
