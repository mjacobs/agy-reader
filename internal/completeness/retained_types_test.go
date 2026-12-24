package completeness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// typedArgumentCases names, for each tool and argument in typedToolArguments,
// a supported pair (persisted source, daemon presentation) whose retained
// call carries that argument. Captures are used where one exists; the
// synthetic pairs cover the rest.
func typedArgumentCases(t *testing.T) map[[2]string][2]string {
	t.Helper()
	file := func(path ...string) string {
		b, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	capture := func(dir, name string) [2]string {
		return [2]string{file(dir, name+".full.json"), file(dir, name+".default.json")}
	}
	artifact, artifactShown := createFeedback1526Pair(t)
	search, searchShown := search1526LiteralPair(t)
	media := func(c media163Case) [2]string {
		raw, shown := c.pair(t)
		return [2]string{raw, shown}
	}
	workbook, workbookShown := spreadsheetPair161(t, true)
	return map[[2]string][2]string{
		{"define_subagent", "EnableMCPTools"}:      capture("tools158", "define"),
		{"define_subagent", "EnableSubagentTools"}: capture("tools158", "define"),
		{"define_subagent", "EnableWriteTools"}:    capture("tools158", "define"),
		{"read_file", "AudioOptions"}:              media(sound163()),
		{"read_file", "DocumentOptions"}:           media(document163()),
		{"read_file", "ImageOptions"}:              media(lowPicture163()),
		{"read_file", "SpreadsheetOptions"}:        {workbook, workbookShown},
		{"read_file", "VideoOptions"}:              media(video163()),
		{"read_file", "EndLine"}:                   capture("tools158", "inverted-read"),
		{"read_file", "StartLine"}:                 capture("tools158", "inverted-read"),
		{"run_command", "BypassSandbox"}:           capture("prompts1525", "approved-command"),
		{"run_command", "IsDaemon"}:                {daemon1411Raw, daemon1411Shown},
		{"run_command", "WaitMsBeforeAsync"}:       capture("prompts1525", "approved-command"),
		{"run_workflow", "WaitMsBeforeAsync"}:      capture("workflow159", "inline"),
		{"schedule", "DurationSeconds"}:            capture("schedule1510", "running"),
		{"schedule", "IsDaemon"}:                   capture("runtime157", "cron-canceled"),
		{"search_web", "domain"}:                   {search, searchShown},
		{"search_web", "query"}:                    {search, searchShown},
		{"swarm", "all"}:                           capture("runtime157", "swarm-models"),
		{"write_file", "Append"}:                   capture("runtime157", "append"),
		{"write_file", "ArtifactMetadata"}:         {artifact, artifactShown},
		{"write_file", "Overwrite"}:                capture("acp1516", "write"),
	}
}

// retypeArgument rewrites, in every retained call of tool in doc, the
// argument name as a JSON string of its saved text when retype is set, and
// otherwise only re-encodes the call. A string-typed argument goes the other
// way: its text, itself a JSON literal such as true, replaces the string. It
// returns how many calls it changed.
func retypeArgument(t *testing.T, raw, tool, name string, retype bool) (string, int) {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader([]byte(raw)))
	d.UseNumber()
	var doc any
	if err := d.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	changed := 0
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if call, ok := v["toolCall"].(map[string]any); ok && call["name"] == tool {
				if text, ok := call["argumentsJson"].(string); ok {
					d := json.NewDecoder(bytes.NewReader([]byte(text)))
					d.UseNumber()
					var args map[string]json.RawMessage
					if err := d.Decode(&args); err != nil {
						t.Fatal(err)
					}
					if value, found := args[name]; found {
						if retype && typedToolArguments[tool][name] == 's' {
							var text string
							if err := json.Unmarshal(value, &text); err != nil || !json.Valid([]byte(text)) || text == "" || text[0] == '"' {
								t.Fatalf("fixture %s %s is not a string holding a JSON literal: %s", tool, name, value)
							}
							args[name] = json.RawMessage(text)
						} else if retype {
							quoted, _ := json.Marshal(string(value))
							args[name] = quoted
						}
						b, _ := json.Marshal(args)
						call["argumentsJson"] = string(b)
						changed++
					}
				}
			}
			for _, e := range v {
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), changed
}

// A retained call that saves a typed argument of a built-in tool as a JSON
// string of the same text, such as "true" for the boolean true or "5000" for
// the number 5000, is refused for every tool and argument the allowlist names
// (agy-reader#jz9a). So is a string-typed argument saved as the literal its
// text spells, such as the boolean true for the query "true" (rv-81b2.2). The
// wrapper keeps the text either way, so before, these verified and exported.
func TestRetainedArgumentTypesPerShape(t *testing.T) {
	cases := typedArgumentCases(t)
	for tool, args := range typedToolArguments {
		for name := range args {
			pair, ok := cases[[2]string{tool, name}]
			if !ok {
				t.Errorf("no case for %s %s", tool, name)
				continue
			}
			t.Run(tool+"/"+name, func(t *testing.T) {
				raw, n := retypeArgument(t, pair[0], tool, name, false)
				shown, _ := retypeArgument(t, pair[1], tool, name, false)
				if n == 0 {
					t.Fatalf("fixture has no %s call with %s", tool, name)
				}
				s := snapshot1216(t, raw)
				if _, r := s.VerifyResponses([]byte(raw), []byte(shown)); r.State != Verified {
					t.Fatalf("re-encoded fixture: %+v", r)
				}
				if _, err := s.OfflineJSON(); err != nil {
					t.Fatalf("re-encoded fixture offline: %v", err)
				}
				raw, _ = retypeArgument(t, pair[0], tool, name, true)
				shown, _ = retypeArgument(t, pair[1], tool, name, true)
				s = snapshot1216(t, raw)
				if _, r := s.VerifyResponses([]byte(raw), []byte(shown)); r.State == Verified {
					t.Fatalf("VerifyResponses verified %s %s saved as a string", tool, name)
				}
				if out, err := s.OfflineJSON(); err == nil {
					t.Fatalf("OfflineJSON exported %s %s saved as a string: %.300s", tool, name, out)
				}
			})
		}
	}
}

// A caller-defined field of a structured finish result may share a typed
// argument's name with any JSON type; only the built-in tool that owns the
// name is typed (agy-reader#4bz4, review rv-g5tg.1).
func TestFinishResultFieldNamedLikeTypedArgument(t *testing.T) {
	raw := replace1216(t, finish147Raw, "summary", "Overwrite")
	shown := replace1216(t, finish147Shown, "summary", "Overwrite")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	if _, err := s.OfflineJSON(); err != nil {
		t.Fatalf("OfflineJSON: %v", err)
	}
}

// An ordinary file creation, without artifact metadata or Append, is refused
// when its retained call saves Overwrite as the string "true"; it never
// reached the shared argument comparison (agy-reader#byyd, review rv-g5tg.3).
func TestOrdinaryCreateOverwriteType(t *testing.T) {
	var pair [2]string
	for _, f := range tool143Fixtures {
		if f.name == "empty file" {
			pair[0], pair[1] = f.pair()
		}
	}
	if pair[0] == "" {
		t.Fatal("empty file fixture missing")
	}
	call := `"toolCall":{"name":"write_file"}`
	for i, typed := range []string{`true`, `"true"`} {
		args := `{\"Path\":\"/fixture/empty.txt\",\"Content\":\"\",\"Overwrite\":` + map[bool]string{true: `true`, false: `\"true\"`}[i == 0] + `}`
		raw := replace1216(t, pair[0], call, `"toolCall":{"name":"write_file","argumentsJson":"`+args+`"}`)
		shown := replace1216(t, pair[1], call, `"toolCall":{"name":"write_file","argumentsJson":"`+args+`"}`)
		s := snapshot1216(t, raw)
		_, r := s.VerifyResponses([]byte(raw), []byte(shown))
		_, err := s.OfflineJSON()
		if i == 0 && (r.State != Verified || err != nil) {
			t.Fatalf("Overwrite %s: %+v, %v", typed, r, err)
		}
		if i == 1 && (r.State == Verified || err == nil) {
			t.Fatalf("Overwrite %s verified or exported: %+v, %v", typed, r, err)
		}
	}
}
