package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

// An edit_file call that Antigravity desktop rejected for its missing Path
// (agy-reader#5rmg). The one saved example holds an ordered Edits list and no
// other argument; the daemon presents the step unchanged. The fixtures are
// synthetic and mirror that step: status INVALID, the history PENDING then
// INVALID, the error "invalid arguments:\n- missing property 'Path'" as short
// and full text, and a retained call that repeats the Edits.

// invalidEditPathStep builds the observed step. The edit function changes the
// decoded step before it is encoded again; every nested value is a plain map or
// list so the shared helpers (obj, setArgument, setError) apply.
func invalidEditPathStep(t *testing.T, edit func(step map[string]any)) map[string]any {
	t.Helper()
	edits := []map[string]string{
		{"Target": "old text", "Replacement": "new text"},
		{"Target": "second old", "Replacement": "second new"},
	}
	step, _ := desktopTool236(t, "edit_file", "INVALID", map[string]any{"Edits": edits}, "PENDING", "INVALID")
	setError(step, pathRejection)
	b, err := json.Marshal(step)
	if err != nil {
		t.Fatal(err)
	}
	var plain map[string]any
	if err := json.Unmarshal(b, &plain); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(plain)
	}
	return plain
}

func invalidEditPathTrajectory(t *testing.T, edit func(step map[string]any)) string {
	t.Helper()
	return desktopTrajectory236(t, invalidEditPathStep(t, edit))
}

func TestInvalidEditPathVerifies(t *testing.T) {
	raw := invalidEditPathTrajectory(t, nil)
	s := snapshot1216(t, raw)
	// The daemon presents the rejected call unchanged.
	require1216(t, s, raw, raw, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(offline), Verified)
	// Any difference in the presented step is a mismatch, not a pass-through.
	for name, change := range map[string]func(step map[string]any){
		"error text":   func(step map[string]any) { setError(step, "other") },
		"status":       func(step map[string]any) { step["status"] = "CORTEX_STEP_STATUS_ERROR" },
		"argument":     func(step map[string]any) { obj(step, "generic", "args")["Edits"] = `[]` },
		"another type": func(step map[string]any) { step["type"] = "CORTEX_STEP_TYPE_CODE_ACTION" },
	} {
		t.Run("presented "+name, func(t *testing.T) {
			require1216(t, s, raw, invalidEditPathTrajectory(t, change), Incomplete)
		})
	}
}

// Each edit to the source is refused with the reason that names the rule that
// refused it. The same edit in the presented step alone is a mismatch.
func TestInvalidEditPathRefusals(t *testing.T) {
	const rule = "unsupported invalid edit_file"
	const wrapper = "unsupported generic wrapper"
	setEdits := func(step map[string]any, edits string) {
		obj(step, "generic", "args")["Edits"] = edits
		obj(step, "metadata", "toolCall")["argumentsJson"] = `{"Edits":` + edits + `}`
	}
	for _, tc := range []struct {
		name, reason string
		edit         func(step map[string]any)
	}{
		// Another tool.
		{"write_file", wrapper, func(s map[string]any) { obj(s, "metadata", "toolCall")["name"] = "write_file" }},
		{"view_file", "unsupported invalid generic wrapper", func(s map[string]any) { obj(s, "metadata", "toolCall")["name"] = "view_file" }},
		// Another error.
		{"error names Edits", rule, func(s map[string]any) { setError(s, "invalid arguments:\n- missing property 'Edits'") }},
		{"error names toolSummary", rule, func(s map[string]any) { setError(s, "invalid arguments:\n- missing property 'toolSummary'") }},
		{"error names a second property", rule, func(s map[string]any) {
			setError(s, pathRejection+"\n- missing property 'toolSummary'")
		}},
		{"error not rejected for Path", rule, func(s map[string]any) {
			setError(s, "no edits were applied; fix these and send all the edits again")
		}},
		{"full error differs", rule, func(s map[string]any) { obj(s, "error")["fullError"] = "other" }},
		{"short error only", rule, func(s map[string]any) { delete(obj(s, "error"), "fullError") }},
		{"extra error field", rule, func(s map[string]any) { obj(s, "error")["errorId"] = "fixture" }},
		// A changed argument.
		{"Path given", rule, func(s map[string]any) {
			setArgument(s, "Path", "/fixture/code.go", json.RawMessage(`"/fixture/code.go"`))
		}},
		{"toolSummary given", rule, func(s map[string]any) { setArgument(s, "toolSummary", "Edit", json.RawMessage(`"Edit"`)) }},
		{"unknown argument", rule, func(s map[string]any) { setArgument(s, "Future", "x", json.RawMessage(`"x"`)) }},
		{"Target and Replacement instead", rule, func(s map[string]any) {
			delete(obj(s, "generic", "args"), "Edits")
			obj(s, "metadata", "toolCall")["argumentsJson"] = `{"Target":"old","Replacement":"new"}`
			obj(s, "generic", "args")["Target"], obj(s, "generic", "args")["Replacement"] = "old", "new"
		}},
		{"retained call differs", rule, func(s map[string]any) {
			obj(s, "metadata", "toolCall")["argumentsJson"] = `{"Edits":[{"Target":"other","Replacement":"new text"}]}`
		}},
		{"retained call without Edits", rule, func(s map[string]any) { obj(s, "metadata", "toolCall")["argumentsJson"] = `{}` }},
		{"empty list", rule, func(s map[string]any) { setEdits(s, `[]`) }},
		{"not a list", rule, func(s map[string]any) { setEdits(s, `"old"`) }},
		{"entry with an extra key", rule, func(s map[string]any) {
			setEdits(s, `[{"Target":"old","Replacement":"new","Other":"x"}]`)
		}},
		{"entry without Replacement", rule, func(s map[string]any) { setEdits(s, `[{"Target":"old"}]`) }},
		{"entry with a number", rule, func(s map[string]any) { setEdits(s, `[{"Target":"old","Replacement":1}]`) }},
		// A different status.
		{"status error", "unsupported generic result", func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_ERROR" }},
		{"status canceled", wrapper, func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_CANCELED" }},
		{"status done", wrapper, func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_DONE" }},
		// The rest of the step.
		{"another history", rule, func(s map[string]any) {
			internal := obj(s, "metadata", "internalMetadata")
			internal["statusTransitions"] = internal["statusTransitions"].([]any)[1:]
		}},
		{"history with a run", rule, func(s map[string]any) {
			internal := obj(s, "metadata", "internalMetadata")
			transitions := internal["statusTransitions"].([]any)
			internal["statusTransitions"] = []any{transitions[0], map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_RUNNING"}, transitions[1]}
		}},
		{"another tool source", rule, func(s map[string]any) { obj(s, "metadata")["toolSource"] = "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION" }},
		{"hook result", rule, func(s map[string]any) {
			obj(s, "metadata")["preToolHookResults"] = []any{map[string]any{"decision": "allow"}}
		}},
		{"extra wrapper field", rule, func(s map[string]any) { s["taskDetails"] = map[string]any{"id": "fixture"} }},
		{"permission record", wrapper + "|" + rule, func(s map[string]any) {
			s["permissions"] = map[string]any{"permissionGrants": []any{map[string]any{"allow": true}}}
		}},
		{"result", "", func(s map[string]any) {
			obj(s, "generic")["result"] = map[string]any{"result": "Edited."}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := invalidEditPathTrajectory(t, tc.edit)
			s := snapshot1216(t, bad)
			_, result := s.VerifyResponses([]byte(bad), []byte(bad))
			if result.State != Unknown {
				t.Fatalf("accepted an unqualified invalid edit_file: %+v", result)
			}
			if tc.reason != "" && !strings.Contains("|"+tc.reason+"|", "|"+result.Reason+"|") {
				t.Fatalf("got reason %q, want %q", result.Reason, tc.reason)
			}
			if _, err := s.OfflineJSON(); err == nil {
				t.Fatal("offline export accepted an unqualified invalid edit_file")
			}
			// The same edit in the presented step alone is a mismatch.
			good := invalidEditPathTrajectory(t, nil)
			require1216(t, snapshot1216(t, good), good, bad, Incomplete)
		})
	}
}
