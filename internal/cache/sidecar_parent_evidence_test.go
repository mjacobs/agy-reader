package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

func TestReadParentEvidenceKeepsOnlyLinkEvidence(t *testing.T) {
	const (
		selfID    = "11111111-1111-4111-8111-111111111111"
		parentA   = "22222222-2222-4222-8222-222222222222"
		parentB   = "33333333-3333-4333-8333-333333333333"
		childA    = "44444444-4444-4444-8444-444444444444"
		childB    = "55555555-5555-4555-8555-555555555555"
		childC    = "66666666-6666-4666-8666-666666666666"
		wfParent  = "77777777-7777-4777-8777-777777777777"
		promptOne = "Investigate cache behavior — café \u2603"
	)

	invokeArgs, err := json.Marshal(map[string]any{
		"subagents": []map[string]any{{"prompt": promptOne}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Put metadata BEFORE cascadeId, reversed step key orders, UTF-8 + escaped
	// strings, numbers with fractions/exponents, and large ignored fields.
	raw := `{
  "metadata": {
    "extraNumber": -123.45e+6,
    "parentConversationId": "` + strings.ToUpper(parentA) + `",
    "sourceMetadata": {
      "tool": {
        "conversationId": "` + strings.ToUpper(wfParent) + `",
        "stepIndex": 3,
        "toolCall": {"name":"run_workflow","id":"wf-1","argumentsJson":"{\"k\":1}"}
      }
    }
  },
  "cascade\u0049d": "` + strings.ToUpper(selfID) + `",
  "agyReader": {"parentCascadeId": "` + strings.ToUpper(parentA) + `", "future": [true, false, null, 0, -0.5e-2]},
  "executorMetadatas": [
    null,
    {"ignored":"héllo\\n\"quoted\"\\u0041","cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/brain/` + strings.ToUpper(parentB) + `/.agents/agents/a"}}}}
  ],
  "generatorMetadata": [
    {"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/brain/` + parentA + `/.agents/agents/b"}}}
  ],
  "steps": [
    {"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"   "}},
    {"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"ignored":true,"userResponse":"  first real prompt  "}},
    {"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second prompt ignored"}},
    {
      "metadata":{"toolCall":{"name":"run_workflow","id":"wf-parent","argumentsJson":"{\"a\":true}"}},
      "status":"CORTEX_STEP_STATUS_DONE",
      "type":"CORTEX_STEP_TYPE_GENERIC",
      "generic":{"large":"` + strings.Repeat(`abcde\"\\`, 20) + `"}
    },
    {
      "invokeSubagent":{"results":[{"conversationId":"` + strings.ToUpper(childA) + `"},{"conversationId":"` + childA + `"},{"conversationId":"not-a-uuid"}]},
      "type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT"
    },
    {
      "type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE",
      "plannerResponse":{
        "thinking":"` + strings.Repeat("thinking café \\\" \\n \\u0020 ", 30) + `",
        "toolCalls":[
          {"name":"write_file","argumentsJson":"` + strings.Repeat("skipped payload ", 40) + `"},
          {"argumentsJson":` + string(mustMarshal(t, string(invokeArgs))) + `,"name":"Spawn_Agents"}
        ]
      }
    },
    {
      "type":"CORTEX_STEP_TYPE_VIEW_FILE",
      "plannerResponse":null,
      "viewFile":{"content":"` + strings.Repeat("line of code\\n", 50) + `"}
    },
    {
      "type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE",
      "plannerResponse":{
        "response":"Finished ` + strings.ToUpper(childB) + `",
        "steps":[{"content":{"content":[{"text":{"text":"and ` + childC + `"}}]}}],
        "toolCalls":[]
      }
    },
    {
      "type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE",
      "plannerResponse":{}
    }
  ]
}`

	dir := t.TempDir()
	path := filepath.Join(dir, selfID+".trajectory.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify cache.Read succeeds on the exact same fixture.
	traj, err := Read(path)
	if err != nil {
		t.Fatalf("cache.Read failed on test fixture: %v", err)
	}

	want := &ParentEvidence{
		RawCascadeID:          strings.ToUpper(selfID),
		CascadeID:             selfID,
		RawParentStamp:        strings.ToUpper(parentA),
		StampedParent:         parentA,
		AgentPathParents:      []string{parentA, parentB},
		NativeParent:          parentA,
		WorkflowOrigin:        &WorkflowOrigin{ParentCascadeID: wfParent, StepIndex: 3, ToolCall: daemon.ToolCall{Name: "run_workflow", ID: "wf-1", ArgumentsJSON: `{"k":1}`}},
		WorkflowSteps:         []WorkflowStep{{StepIndex: 3, ToolCall: daemon.ToolCall{Name: "run_workflow", ID: "wf-parent", ArgumentsJSON: `{"a":true}`}}},
		InvokeSubagentResults: []string{childA, childA},
		FirstUserPrompt:       "first real prompt",
		Invocations:           []InvocationCandidate{{Prompts: []string{promptOne}, ChildIDs: []string{childB, childC}}},
	}

	got, err := ReadParentEvidence(path)
	if err != nil {
		t.Fatalf("ReadParentEvidence: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadParentEvidence mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
	if !reflect.DeepEqual(got.AgentPathParents, traj.AgentPathParentCascadeIDs()) {
		t.Fatalf("AgentPathParents %v != Trajectory %v", got.AgentPathParents, traj.AgentPathParentCascadeIDs())
	}

	// Also verify ReadParentEvidenceIn with *os.Root.
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	gotIn, err := ReadParentEvidenceIn(root, selfID+".trajectory.json")
	if err != nil {
		t.Fatalf("ReadParentEvidenceIn: %v", err)
	}
	if !reflect.DeepEqual(gotIn, want) {
		t.Fatalf("ReadParentEvidenceIn mismatch:\ngot:  %#v\nwant: %#v", gotIn, want)
	}
	if _, err := ReadParentEvidenceIn(nil, "x.trajectory.json"); err == nil {
		t.Fatal("ReadParentEvidenceIn(nil, ...) should fail")
	}
}

func TestReadParentEvidenceUnexpectedRawMessageShapes(t *testing.T) {
	// Fields typed as json.RawMessage on daemon.Trajectory/Step must tolerate
	// valid JSON of unexpected shapes without failing the sidecar.
	const id = "11111111-1111-4111-8111-111111111111"
	raw := `{
		"cascadeId": "` + id + `",
		"executorMetadatas": [123, {"cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/brain/22222222-2222-4222-8222-222222222222/.agents/agents/a"}}}}],
		"generatorMetadata": "unexpected-string",
		"metadata": {"parentConversationId": 123, "sourceMetadata": [1,2,3]},
		"steps": [
			{"type": "CORTEX_STEP_TYPE_INVOKE_SUBAGENT", "invokeSubagent": "not-an-object"},
			null
		]
	}`
	dir := t.TempDir()
	path := filepath.Join(dir, id+".trajectory.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	traj, err := Read(path)
	if err != nil {
		t.Fatalf("cache.Read failed: %v", err)
	}
	ev, err := ReadParentEvidence(path)
	if err != nil {
		t.Fatalf("ReadParentEvidence failed on valid unexpected shapes: %v", err)
	}
	if ev.CascadeID != id || len(ev.AgentPathParents) != 0 || len(traj.AgentPathParentCascadeIDs()) != 0 || ev.NativeParent != "" {
		t.Fatalf("unexpected evidence: %#v (traj agentPathParents=%v)", ev, traj.AgentPathParentCascadeIDs())
	}
}

func TestReadParentEvidenceRefusesWhatReadRefuses(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   \n\t  "},
		{"null", "null"},
		{"array", "[]"},
		{"string", `"hello"`},
		{"number", "42"},
		{"truncated object", `{"cascadeId":"11111111-1111-4111-8111-111111111111"`},
		{"truncated string", `{"cascadeId":"abc`},
		{"truncated escape", `{"cascadeId":"abc\`},
		{"truncated unicode escape", `{"cascadeId":"abc\u12"}`},
		{"invalid escape in skipped string", `{"skip":"bad\xescape"}`},
		{"unescaped control in skipped string", "{\"skip\":\"line1\nline2\"}"},
		{"truncated skipped string", `{"skip":"unterminated`},
		{"truncated number dot", `{"n":1.}`},
		{"truncated number exp", `{"n":1e}`},
		{"leading zero number", `{"n":01}`},
		{"bad literal", `{"b":tru}`},
		{"trailing comma object", `{"a":1,}`},
		{"trailing comma array", `{"steps":[{},]}`},
		{"trailing garbage", `{"cascadeId":"11111111-1111-4111-8111-111111111111"} trailing`},
		{"wrong type cascadeId", `{"cascadeId":123}`},
		{"wrong type agyReader", `{"agyReader":"bad"}`},
		{"wrong type metadata", `{"metadata":"bad"}`},
		{"wrong type steps", `{"steps":"bad"}`},
		{"wrong type step elem", `{"steps":[123]}`},
		{"wrong type plannerResponse", `{"steps":[{"plannerResponse":"bad"}]}`},
		{"wrong type userInput", `{"steps":[{"userInput":123}]}`},
		{"wrong type toolCalls", `{"steps":[{"plannerResponse":{"toolCalls":"bad"}}]}`},
		// Fields that carry no link evidence still decide whether a sidecar is readable.
		{"wrong type exitCode", `{"steps":[{"runCommand":{"exitCode":"0"}}]}`},
		{"huge numBytes", `{"steps":[{"viewFile":{"numBytes":1e400}}]}`},
		{"wrong type trajectoryType", `{"trajectoryType":4}`},
		{"wrong type createdAt", `{"metadata":{"createdAt":5}}`},
		{"wrong type toolCall id", `{"steps":[{"plannerResponse":{"toolCalls":[{"name":"x","id":7}]}}]}`},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".trajectory.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			_, readErr := Read(path)
			_, evErr := ReadParentEvidence(path)
			if readErr == nil {
				t.Fatalf("expected cache.Read to reject %q", tc.raw)
			}
			if evErr == nil || evErr.Error() != readErr.Error() {
				t.Fatalf("ReadParentEvidence err = %v, want cache.Read's %v", evErr, readErr)
			}
		})
	}

	// Missing file returns fs.ErrNotExist.
	_, err := ReadParentEvidence(filepath.Join(dir, "missing.trajectory.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file err = %v, want fs.ErrNotExist", err)
	}
}

// Read lets the last of two keys that name the same field win, and merges
// repeated objects. The evidence must follow the same trajectory.
func TestReadParentEvidenceRepeatedKeysFollowRead(t *testing.T) {
	const (
		id = "11111111-1111-4111-8111-111111111111"
		p  = "22222222-2222-4222-8222-222222222222"
		q  = "33333333-3333-4333-8333-333333333333"
	)
	dir := t.TempDir()
	path := filepath.Join(dir, id+".trajectory.json")
	for _, tc := range []struct{ name, raw, native, stamp string }{
		{"other case", `{"cascadeId":"` + id + `","metadata":{"parentConversationId":"` + p + `"},"Metadata":{"parentConversationId":"` + q + `"}}`, q, ""},
		{"merged object", `{"cascadeId":"` + id + `","agyReader":{"parentCascadeId":"` + q + `"},"agyReader":{}}`, "", q},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			traj, err := Read(path)
			if err != nil {
				t.Fatal(err)
			}
			ev, err := ReadParentEvidence(path)
			if err != nil {
				t.Fatal(err)
			}
			if ev.NativeParent != tc.native || ev.StampedParent != tc.stamp || ev.StampedParent != traj.StampedParentCascadeID() {
				t.Fatalf("native %q stamp %q, want %q %q", ev.NativeParent, ev.StampedParent, tc.native, tc.stamp)
			}
		})
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSpace(buf.Bytes())
}
