package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

// An artifact written with write_file whose ArtifactMetadata asks for feedback
// (agy-reader#1xmt). agy 1.5.26 saved one: a plan written into the
// conversation's brain directory with Overwrite=true, which the daemon
// presented as a created file (kind CREATE) that keeps requestFeedback and
// userFacing. Before, the reader accepted feedback only on an overwrite and
// refused the whole conversation as "unsupported 1.4.3 tool projection".
// These fixtures are synthetic and extend the IDE 2.25.0 artifact creation
// (ide225ArtifactPair) with the saved metadata.

const (
	createFeedbackMeta = `"artifactMetadata":{"requestFeedback":true,"summary":"Fixture plan","updatedAt":"2026-01-01T00:00:01Z","userFacing":true}`
	createFeedbackCall = `\"ArtifactMetadata\":{\"RequestFeedback\":true,\"Summary\":\"Fixture plan\",\"UserFacing\":true}`
)

func createFeedback1526Pair(t *testing.T) (string, string) {
	t.Helper()
	raw, shown := ide225ArtifactPair(true)
	for _, text := range []*string{&raw, &shown} {
		*text = replace1216(t, *text, ide225ArtifactMeta, createFeedbackMeta)
		*text = replace1216(t, *text, `\"RequestFeedback\":false`, `\"RequestFeedback\":true`)
	}
	return raw, shown
}

func TestCreateFeedback1526Verifies(t *testing.T) {
	raw, shown := createFeedback1526Pair(t)
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(offline), Verified)
	// The presentation keeps the feedback request and the creation.
	for name, change := range map[string][2]string{
		"feedback dropped":  {`"requestFeedback":true,`, ``},
		"overwrite flagged": {`"createFile":{"path":`, `"createFile":{"overwrite":true,"path":`},
		"not a creation":    {`"createFile":true,`, ``},
		"summary changed":   {`"summary":"Fixture plan"`, `"summary":"Other plan"`},
	} {
		t.Run("presented "+name, func(t *testing.T) {
			require1216(t, s, raw, replace1216(t, shown, change[0], change[1]), Incomplete)
		})
	}
	// A completed overwrite that asks for feedback was already accepted and is
	// presented as an overwrite.
	overwrite := replace1216(t, raw, `"kind":"CREATE"`, `"kind":"OVERWRITE"`)
	overwriteShown := replace1216(t, replace1216(t, shown, `"createFile":{"path":`, `"createFile":{"overwrite":true,"path":`), `"createFile":true,`, ``)
	require1216(t, snapshot1216(t, overwrite), overwrite, overwriteShown, Verified)
}

func TestCreateFeedback1526Refusals(t *testing.T) {
	raw, shown := createFeedback1526Pair(t)
	call := func(before, after string) [2]string { return [2]string{before, after} }
	for name, changes := range map[string][][2]string{
		"not user facing": {
			call(`\"UserFacing\":true`, `\"UserFacing\":false`),
			call(`"requestFeedback":true,"summary":"Fixture plan","updatedAt":"2026-01-01T00:00:01Z","userFacing":true`, `"requestFeedback":true,"summary":"Fixture plan","updatedAt":"2026-01-01T00:00:01Z"`),
		},
		"empty summary": {
			call(`\"Summary\":\"Fixture plan\"`, `\"Summary\":\"\"`),
			call(`"summary":"Fixture plan",`, ``),
		},
		"overwrite false": {
			call(`"Overwrite":"true"`, `"Overwrite":"false"`),
			call(`\"Overwrite\":true`, `\"Overwrite\":false`),
		},
		"overwrite missing": {
			call(`,"Overwrite":"true"`, ``),
			call(`,\"Overwrite\":true`, ``),
		},
		"append given": {
			call(`"Overwrite":"true"`, `"Overwrite":"true","Append":"false"`),
			call(`\"Overwrite\":true`, `\"Overwrite\":true,\"Append\":false`),
		},
		"another argument": {
			call(`"args":{`, `"args":{"Unexpected":"value",`),
		},
		"path differs from the payload": {
			call(`"Path":"/fixture/empty.txt"`, `"Path":"/fixture/other.txt"`),
			call(`\"Path\":\"/fixture/empty.txt\"`, `\"Path\":\"/fixture/other.txt\"`),
		},
		"another tool": {
			call(`"name":"write_file"`, `"name":"edit_file"`),
		},
		"call asks for no feedback": {
			call(createFeedbackCall, `\"ArtifactMetadata\":{\"RequestFeedback\":false,\"Summary\":\"Fixture plan\",\"UserFacing\":true}`),
		},
		"metadata asks for no feedback": {
			call(`"requestFeedback":true,`, ``),
		},
		"not an artifact file": {
			call(`"isArtifactFile":true`, `"isArtifactFile":false`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := raw
			for _, c := range changes {
				bad = replace1216(t, bad, c[0], c[1])
			}
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
			if _, err := snapshot1216(t, bad).OfflineJSON(); err == nil {
				t.Fatal("offline export accepted an unqualified artifact creation")
			}
		})
	}
	for _, status := range []string{"RUNNING", "ERROR", "CANCELED"} {
		t.Run("status "+status, func(t *testing.T) {
			bad := replace1216(t, raw, `"status":"CORTEX_STEP_STATUS_DONE"`, `"status":"CORTEX_STEP_STATUS_`+status+`"`)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
}

// An edit that carries metadata asking for feedback stays refused: feedback was
// observed on a creation and on an overwrite, not on an edit.
func TestCreateFeedback1526RefusesEditFeedback(t *testing.T) {
	build := func(feedback bool) (string, string) {
		flag, native := "false", ""
		if feedback {
			flag, native = "true", `"requestFeedback":true,`
		}
		meta := `"artifactMetadata":{` + native + `"summary":"Fixture plan","updatedAt":"2026-01-01T00:00:01Z","userFacing":true}`
		argument := `{\"RequestFeedback\":` + flag + `,\"Summary\":\"Fixture plan\",\"UserFacing\":true}`
		f := tool143Fixtures[4]
		f.payload += `,"isArtifactFile":true,` + meta
		f.presented = strings.Replace(f.presented, `"codeAction":{`, `"codeAction":{"isArtifactFile":true,`+meta+`,`, 1)
		f.args += `,"ArtifactMetadata":"` + argument + `"`
		raw, shown := f.pair()
		call := `"toolCall":{"name":"edit_file","argumentsJson":"{\"Path\":\"/fixture/notes.txt\",\"Target\":\"old\",\"Replacement\":\"fixture\",\"ArtifactMetadata\":` + argument + `}"}`
		raw = replace1216(t, raw, `"toolCall":{"name":"edit_file"}`, call)
		shown = replace1216(t, shown, `"toolCall":{"name":"edit_file"}`, call)
		return raw, shown
	}
	// Control: the same edit with feedback disabled verifies.
	raw, shown := build(false)
	require1216(t, snapshot1216(t, raw), raw, shown, Verified)
	raw, shown = build(true)
	require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
}

// The wrapper keeps every argument as text, so a retained call that stored
// Overwrite as the string "true", or ArtifactMetadata as a string holding the
// object's text, matched it as well as the saved boolean and object did. Each
// artifact write shape now requires the retained call's JSON types
// (agy-reader#jz9a, review rv-8vs0.1): overwrite with feedback, creation
// without feedback and creation with feedback.
func TestArtifactWriteRetainedArgumentTypes(t *testing.T) {
	withFeedback, withFeedbackShown := createFeedback1526Pair(t)
	noFeedback, noFeedbackShown := ide225ArtifactPair(true)
	overwrite := replace1216(t, withFeedback, `"kind":"CREATE"`, `"kind":"OVERWRITE"`)
	overwriteShown := replace1216(t, replace1216(t, withFeedbackShown, `"createFile":{"path":`, `"createFile":{"overwrite":true,"path":`), `"createFile":true,`, ``)
	shapes := []struct {
		name, raw, shown, metadata string
	}{
		{"overwrite with feedback", overwrite, overwriteShown, createFeedbackCall},
		{"create without feedback", noFeedback, noFeedbackShown, `\"ArtifactMetadata\":{\"RequestFeedback\":false,\"Summary\":\"Fixture plan\",\"UserFacing\":true}`},
		{"create with feedback", withFeedback, withFeedbackShown, createFeedbackCall},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			s := snapshot1216(t, shape.raw)
			require1216(t, s, shape.raw, shape.shown, Verified)
			if _, err := s.OfflineJSON(); err != nil {
				t.Fatalf("unchanged shape: %v", err)
			}
			// The metadata object's text as a JSON string: {\"A\":...} becomes
			// \"{\\\"A\\\":...}\" inside argumentsJson.
			object := strings.TrimPrefix(shape.metadata, `\"ArtifactMetadata\":`)
			asString := `\"ArtifactMetadata\":\"` + strings.ReplaceAll(object, `\"`, `\\\"`) + `\"`
			for name, change := range map[string][2]string{
				"overwrite as string": {`\"Overwrite\":true`, `\"Overwrite\":\"true\"`},
				"metadata as string":  {shape.metadata, asString},
			} {
				t.Run(name, func(t *testing.T) {
					raw := replace1216(t, shape.raw, change[0], change[1])
					shown := replace1216(t, shape.shown, change[0], change[1])
					requireRetainedString(t, raw, change[0])
					s := snapshot1216(t, raw)
					if _, result := s.VerifyResponses([]byte(raw), []byte(shown)); result.State == Verified {
						t.Fatalf("VerifyResponses = %+v; want the retained %s refused", result, name)
					}
					if out, err := s.OfflineJSON(); err == nil {
						t.Fatalf("OfflineJSON = %s; want the retained %s refused", out, name)
					}
				})
			}
		})
	}
}

// requireRetainedString checks that the mutated retained call is valid JSON
// and holds the named argument as a JSON string, so a refusal is the type
// check's and not a parse failure's.
func requireRetainedString(t *testing.T, raw, mutated string) {
	t.Helper()
	name := strings.TrimPrefix(mutated, `\"`)
	name = name[:strings.Index(name, `\"`)]
	var doc struct {
		Steps []struct {
			Metadata struct {
				ToolCall struct {
					ArgumentsJSON string `json:"argumentsJson"`
				} `json:"toolCall"`
			} `json:"metadata"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	for _, step := range doc.Steps {
		if step.Metadata.ToolCall.ArgumentsJSON == "" {
			continue
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(step.Metadata.ToolCall.ArgumentsJSON), &args); err != nil {
			t.Fatalf("retained call is not JSON: %v", err)
		}
		if _, ok := args[name].(string); !ok {
			t.Fatalf("retained %s = %#v, want a JSON string", name, args[name])
		}
		return
	}
	t.Fatal("no retained call")
}
