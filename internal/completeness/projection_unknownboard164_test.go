package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

const unknownBoardText164 = "unknown tool: \"read_board\" — check spelling"

// unknownBoard164 is an invented step in the one accepted form: agy 1.6.4
// refusing a board read because it says it has no such tool. The daemon shows
// the step as stored, so it is both representations.
func unknownBoard164() string {
	b, _ := json.Marshal(map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": []any{map[string]any{
		"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_INVALID",
		"metadata": map[string]any{
			"internalMetadata": map[string]any{"statusTransitions": []any{
				map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
				map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_INVALID"},
			}},
			"toolCall": map[string]any{"name": "read_board", "argumentsJson": `{"since":0}`},
		},
		"error":   map[string]any{"shortError": unknownBoardText164, "fullError": unknownBoardText164},
		"generic": map[string]any{"args": map[string]any{"since": "0"}},
	}}})
	return string(b)
}

func TestUnknownBoard164(t *testing.T) {
	for _, since := range []string{"0", "7"} {
		raw := (denied1412Case{}).editStep(t, unknownBoard164(), func(x map[string]any) {
			setArgument(x, "since", since, json.RawMessage(since))
		})
		s := snapshot1216(t, raw)
		require1216(t, s, raw, raw, Verified)
		export, err := s.OfflineJSON()
		if err != nil {
			t.Fatal(err)
		}
		require1216(t, s, raw, string(export), Verified)
	}
}

func TestUnknownBoard164Refusals(t *testing.T) {
	args := func(stored map[string]any, call string) func(map[string]any) {
		return func(x map[string]any) {
			obj(x, "generic")["args"] = stored
			obj(x, "metadata", "toolCall")["argumentsJson"] = call
		}
	}
	errorText := func(short, full string) func(map[string]any) {
		return func(x map[string]any) { x["error"] = map[string]any{"shortError": short, "fullError": full} }
	}
	both := func(text string) func(map[string]any) { return errorText(text, text) }
	status := func(name string) func(map[string]any) {
		return func(x map[string]any) { x["status"] = "CORTEX_STEP_STATUS_" + name }
	}
	history := func(names ...string) func(map[string]any) {
		return func(x map[string]any) {
			list := []any{}
			for _, name := range names {
				list = append(list, map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_" + name})
			}
			obj(x, "metadata", "internalMetadata")["statusTransitions"] = list
		}
	}
	// Each other board tool gets the same form under its own name.
	otherTool := func(tool string) func(map[string]any) {
		return func(x map[string]any) {
			obj(x, "metadata", "toolCall")["name"] = tool
			both(strings.Replace(unknownBoardText164, "read_board", tool, 1))(x)
		}
	}
	zero := map[string]any{"since": "0"}
	for name, change := range map[string]func(map[string]any){
		"other text":           both("board is unavailable"),
		"prefix":               both("error: " + unknownBoardText164),
		"suffix":               both(unknownBoardText164 + "."),
		"short differs":        errorText("error: "+unknownBoardText164, unknownBoardText164),
		"full differs":         errorText(unknownBoardText164, unknownBoardText164+"."),
		"no short error":       errorText("", unknownBoardText164),
		"no full error":        errorText(unknownBoardText164, ""),
		"other error field":    func(x map[string]any) { obj(x, "error")["userErrorMessage"] = "more" },
		"error status":         status("ERROR"),
		"done status":          status("DONE"),
		"canceled status":      status("CANCELED"),
		"short history":        history("INVALID"),
		"ran":                  history("PENDING", "RUNNING", "INVALID"),
		"empty result":         func(x map[string]any) { obj(x, "generic")["result"] = map[string]any{} },
		"result":               func(x map[string]any) { obj(x, "generic")["result"] = map[string]any{"result": "posts"} },
		"extra step field":     func(x map[string]any) { x["taskDetails"] = map[string]any{"id": "unexpected"} },
		"extra argument":       args(map[string]any{"since": "0", "limit": "1"}, `{"since":0,"limit":1}`),
		"extra stored only":    args(map[string]any{"since": "0", "limit": "1"}, `{"since":0}`),
		"extra call only":      args(zero, `{"since":0,"limit":1}`),
		"tool summary":         args(map[string]any{"since": "0", "toolSummary": "read"}, `{"since":0,"toolSummary":"read"}`),
		"no arguments":         args(map[string]any{}, `{}`),
		"missing stored":       args(map[string]any{}, `{"since":0}`),
		"missing call":         args(zero, `{}`),
		"other argument":       args(map[string]any{"limit": "1"}, `{"limit":1}`),
		"argument differs":     args(zero, `{"since":1}`),
		"stored differs":       args(map[string]any{"since": "1"}, `{"since":0}`),
		"text in call":         args(zero, `{"since":"0"}`),
		"other spelling":       args(zero, `{"since":0.0}`),
		"negative":             args(map[string]any{"since": "-1"}, `{"since":-1}`),
		"not a number":         args(map[string]any{"since": "null"}, `{"since":null}`),
		"repeated argument":    args(zero, `{"since":1,"since":0}`),
		"post_message":         otherTool("post_message"),
		"swarm_wait":           otherTool("swarm_wait"),
		"other tool same text": func(x map[string]any) { obj(x, "metadata", "toolCall")["name"] = "swarm_wait" },
	} {
		t.Run(name, func(t *testing.T) {
			edit := func() string { return (denied1412Case{}).editStep(t, unknownBoard164(), change) }
			bad := snapshot1216(t, edit())
			require1216(t, bad, edit(), edit(), Unknown)
			if _, err := bad.OfflineJSON(); err == nil {
				t.Fatal("export accepted unsupported source")
			}
			good := snapshot1216(t, unknownBoard164())
			require1216(t, good, unknownBoard164(), edit(), Incomplete)
			require1216(t, good, edit(), unknownBoard164(), Incomplete)
		})
	}
}

func TestUnknownBoard164Profile(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-unknownboard164-timedprompt164-saved164-refused165-planreturn166-swarm166")
	if !ok || !strings.HasSuffix(previous, "-running164") {
		t.Fatal("missing unknown board tool profile change")
	}
	raw := unknownBoard164()
	s := snapshot1216(t, raw)
	a, result := s.VerifyResponses([]byte(raw), []byte(raw))
	if result.State != Verified || a == nil {
		t.Fatalf("verification failed: %+v", result)
	}
	a.Profile = previous
	if result := s.CheckAttestation([]byte(raw), a); result.State != Unknown {
		t.Fatal("accepted earlier profile")
	}
}
