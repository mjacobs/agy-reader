package completeness

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Each file combines the same four steps from the SQLite snapshots or
// corresponding RPC responses. The two finish rejections cover one and two
// missing fields. The two denials came from one plan-mode conversation.
// Identifiers, signatures, timestamps and unrelated context were removed.
// Review text, the plan, hook text and edit arguments use fixture values.
func rejected1530(t *testing.T, source string, index int) string {
	t.Helper()
	b, err := os.ReadFile("testdata/rejected1530/" + source + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var x struct{ Steps []json.RawMessage }
	if err = json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	return `{"cascadeId":"fixture","metadata":{},"steps":[` + string(x.Steps[index]) + `]}`
}

func TestRejected1530(t *testing.T) {
	for i, name := range []string{"finish", "finishTwo", "exit", "edit"} {
		t.Run(name, func(t *testing.T) {
			raw, full, shown := rejected1530(t, "native", i), rejected1530(t, "full", i), rejected1530(t, "ordinary", i)
			s := snapshot1216(t, raw)
			require1216(t, s, full, shown, Verified)
			export, err := s.OfflineJSON()
			if err != nil {
				t.Fatal(err)
			}
			require1216(t, s, full, string(export), Verified)
			mutate := func(x string, edit func(map[string]any)) string { return (denied1412Case{}).editStep(t, x, edit) }
			changes := map[string]func(map[string]any){
				"status":    func(x map[string]any) { x["status"] = "CORTEX_STEP_STATUS_DONE" },
				"error":     func(x map[string]any) { obj(x, "error")["shortError"] = "other" },
				"extra":     func(x map[string]any) { x["taskDetails"] = map[string]any{"id": "unexpected"} },
				"arguments": func(x map[string]any) { obj(x, "metadata", "toolCall")["argumentsJson"] = "{}" },
			}
			if i >= 2 {
				changes["hook"] = func(x map[string]any) {
					hooks := obj(x, "metadata")["preToolHookResults"].([]any)
					hooks[len(hooks)-1].(map[string]any)["decision"] = "allow"
				}
			}
			for label, change := range changes {
				t.Run(label, func(t *testing.T) {
					require1216(t, s, full, mutate(shown, change), Incomplete)
					require1216(t, s, mutate(full, change), shown, Incomplete)
					bad := snapshot1216(t, mutate(raw, change))
					if _, err := bad.OfflineJSON(); err == nil {
						t.Fatal("export accepted unsupported source")
					}
				})
			}
			if i == 3 {
				require1216(t, s, full, replace1216(t, shown, "file:///fixture/example.txt", "file:///fixture/other.txt"), Incomplete)
			}
		})
	}
}

func TestRejected1530Bounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		index  int
		change func(map[string]any)
	}{
		{"wrong finding", 0, func(x map[string]any) {
			setArgument(x, "findings", `[{"end_line":2}]`, json.RawMessage(`[{"end_line":2}]`))
		}},
		{"missing second finding", 1, func(x map[string]any) { setArgument(x, "findings", `[{}]`, json.RawMessage(`[{}]`)) }},
		{"empty plan", 2, func(x map[string]any) { setArgument(x, "plan", "", json.RawMessage(`""`)) }},
		{"wrong hook order", 3, func(x map[string]any) { h := obj(x, "metadata")["preToolHookResults"].([]any); h[0], h[1] = h[1], h[0] }},
		{"relative path", 3, func(x map[string]any) { setArgument(x, "Path", "relative", json.RawMessage(`"relative"`)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := (denied1412Case{}).editStep(t, rejected1530(t, "native", tc.index), tc.change)
			s := snapshot1216(t, raw)
			require1216(t, s, raw, raw, Unknown)
			if _, err := s.OfflineJSON(); err == nil {
				t.Fatal("accepted unsupported source")
			}
		})
	}
}

func TestRejected1530Profile(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-rejected1530")
	if !ok || !strings.HasSuffix(previous, "-relativeread1530") {
		t.Fatal("missing rejected call profile change")
	}
	raw := rejected1530(t, "native", 3)
	shown := rejected1530(t, "ordinary", 3)
	s := snapshot1216(t, raw)
	a, result := s.VerifyResponses([]byte(raw), []byte(shown))
	if result.State != Verified || a == nil {
		t.Fatalf("verification failed: %+v", result)
	}
	a.Profile = previous
	if result := s.CheckAttestation([]byte(shown), a); result.State != Unknown {
		t.Fatal("accepted earlier profile")
	}
}
