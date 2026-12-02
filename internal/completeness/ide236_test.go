package completeness

import (
	"encoding/json"
	"testing"
)

func TestDesktop236PersistedFields(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{},"steps":[
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"clientMessageId":"message-fixture","userResponse":"Hello"}}],
		"generatorMetadata":[{"plannerConfig":{"toolConfig":{"antigravityBrowser":{"browserSubagentWebviewModel":""}}}}],
		"executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"toolConfig":{"antigravityBrowser":{"browserSubagentWebviewModel":"fixture-model"}}}}}]}`
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, raw, Verified)
	export, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, source, raw, string(export), Verified)
	a, r := source.VerifyResponses([]byte(raw), []byte(raw))
	if r.State != Verified || len(a.SourceOnly) != 0 {
		t.Fatalf("the new fields must participate in full and ordinary verification: %+v", r)
	}
	for _, tc := range []struct{ name, field, change string }{
		{"message ID changed", `"clientMessageId":"message-fixture"`, `"clientMessageId":"another-message"`},
		{"model changed", `"browserSubagentWebviewModel":"fixture-model"`, `"browserSubagentWebviewModel":"another-model"`},
		{"explicit empty model removed", `"browserSubagentWebviewModel":""`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options145RequireBoth(t, source, raw, replace1216(t, raw, tc.field, tc.change))
		})
	}
}

func TestDesktop236FocusAndClearedStepsRemainGeneric(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{},"steps":[
		{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE",
		 "metadata":{"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN",
		  "toolCall":{"name":"update_focus","argumentsJson":"{\"focus\":\"fixture focus\"}"},
		  "internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},
		   {"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_DONE"}]}},
		 "generic":{"args":{"focus":"fixture focus"},"result":{"result":"Focus saved","stepRenderInfo":{"title":"Focus"}}}},
		{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_CLEARED",
		 "metadata":{"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN","toolCall":{"name":"read_file"}},
		 "generic":{"result":{"stepRenderInfo":{"hidden":true}}}}
	]}`
	source := options145Snapshot(t, raw)
	require1216(t, source, raw, raw, Verified)
	for _, tc := range []struct{ field, change string }{
		{`"result":"Focus saved"`, `"result":"Focus changed"`},
		{`"hidden":true`, `"hidden":false`},
	} {
		options145RequireBoth(t, source, raw, replace1216(t, raw, tc.field, tc.change))
	}
}

func TestDesktop236CanceledFileAndCommand(t *testing.T) {
	cases := []struct {
		tool, args, nativeType, nativeField, presentation string
	}{
		{"edit_file", `{"Path":"/fixture/note.txt","Target":"old","Replacement":"new"}`, "CODE_ACTION", "codeAction",
			`{"actionSpec":{"command":{"file":{"absoluteUri":"file:///fixture/note.txt"},"isEdit":true}}}`},
		{"write_file", `{"Path":"/fixture/note.txt","Content":"new","Overwrite":true}`, "CODE_ACTION", "codeAction",
			`{"actionSpec":{"createFile":{"path":{"absoluteUri":"file:///fixture/note.txt"},"overwrite":true}}}`},
		{"run_command", `{"CommandLine":"echo fixture","BypassSandbox":true,"WaitMsBeforeAsync":10000,"toolSummary":"Print fixture"}`,
			"RUN_COMMAND", "runCommand", `{"commandLine":"echo fixture","proposedCommandLine":"echo fixture","blocking":true,"combinedOutput":{}}`},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			args := map[string]json.RawMessage{}
			if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
				t.Fatal(err)
			}
			genericArgs := map[string]string{}
			for name, value := range args {
				genericArgs[name] = string(value)
				if text, ok := literalString(value); ok {
					genericArgs[name] = text
				}
			}
			callArgs, _ := json.Marshal(tc.args)
			wrapperArgs, _ := json.Marshal(genericArgs)
			prefix := `{"cascadeId":"fixture","metadata":{},"steps":[{"status":"CORTEX_STEP_STATUS_CANCELED",
				"metadata":{"completedAt":"2026-01-01T00:00:01Z","toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN",
				"toolCall":{"name":"` + tc.tool + `","argumentsJson":` + string(callArgs) + `},
				"internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},
				{"updatedStatus":"CORTEX_STEP_STATUS_CANCELED"}]}},`
			raw := prefix + `"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"args":` + string(wrapperArgs) + `}}]}`
			shown := prefix + `"type":"CORTEX_STEP_TYPE_` + tc.nativeType + `","` + tc.nativeField + `":` + tc.presentation + `}]}`
			source := options145Snapshot(t, raw)
			require1216(t, source, raw, shown, Verified)
			require1216(t, source, raw, replace1216(t, shown, tc.presentation, "{}"), Incomplete)
		})
	}
}

func TestDesktop236SavedFileApproval(t *testing.T) {
	const approval = `
		"permissions":{"permissionGrants":[{"allow":true,"action":"write_file","target":"/fixture/**",
		 "scope":"PERMISSION_SCOPE_GLOBAL","resource":{"action":"write_file","target":"/fixture/**"}}]},
		"completedInteractions":[{"request":{"permission":{"resource":{"action":"write_file","target":"/fixture/note.txt"},
		 "actionDescription":"Edit the note","triggerSource":{"type":"TYPE_DEFAULT_FALLBACK"}}},
		 "response":{"trajectoryId":"fixture","stepIndex":4,"permission":{"allow":true,
		 "scope":"PERMISSION_SCOPE_GLOBAL","persistGrants":{"allow":["write_file(/fixture/**)"]}}}}],`
	const prefix = `{"cascadeId":"fixture","metadata":{},"steps":[{"status":"CORTEX_STEP_STATUS_DONE",
		"metadata":{"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN","sourceTrajectoryStepInfo":{"trajectoryId":"fixture","stepIndex":4},
		 "toolCall":{"name":"edit_file","argumentsJson":"{\"Path\":\"/fixture/note.txt\",\"Target\":\"old\",\"Replacement\":\"new\"}"},
		 "internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},
		  {"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},
		  {"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_DONE"}]}},` + approval
	const raw = prefix + `"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"args":{"Path":"/fixture/note.txt",
		"Target":"old","Replacement":"new"},"result":{"payload":{"@type":"type.googleapis.com/exa.cortex.core.tools.FileEdit",
		 "kind":"EDIT","path":"/fixture/note.txt","diff":{"unifiedDiff":{"lines":[{"text":"new","type":"UNIFIED_DIFF_LINE_TYPE_INSERT"}]}}}}}}]}`
	source := options145Snapshot(t, raw)
	presentation, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, source, raw, string(presentation), Verified)
	const rule = `write_file(/fixture/**)`
	changed := replace1216(t, raw, rule, `write_file(/other/**)`)
	invalid := options145Snapshot(t, changed)
	require1216(t, invalid, changed, string(presentation), Unknown)
	require1216(t, source, raw, replace1216(t, string(presentation), rule, `write_file(/other/**)`), Incomplete)
}
