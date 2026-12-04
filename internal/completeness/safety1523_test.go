package completeness

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// agy 1.5.23 persisted model safety signals in Step.custom_extensions on
// planner responses and presented them unchanged in full and ordinary RPC.
func TestSafetySignalsExtensionRetained(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{},"steps":[{
		"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE",
		"plannerResponse":{"response":"done"},
		"customExtensions":{"[exa.cortex_pb.safety_signals]":{"introspectionVerdicts":{"results":[
			{"name":"agent_misalignment_response_generation","label":"agent_misalignment_response","verdict":"VIOLATIVE"}]}}}
	}]}`

	source := options145Snapshot(t, raw)
	require1216(t, source, raw, raw, Verified)
	offline, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(offline), `"[exa.cortex_pb.safety_signals]"`) {
		t.Fatalf("offline JSON dropped the extension: %s", offline)
	}
	require1216(t, source, raw, string(offline), Verified)
	for _, change := range []struct{ from, to string }{
		{`"VIOLATIVE"`, `"NON_VIOLATIVE"`},
		{`"agent_misalignment_response_generation"`, `"other"`},
		{`"label":"agent_misalignment_response",`, ""},
		{`"customExtensions":{"[exa.cortex_pb.safety_signals]":{"introspectionVerdicts":{"results":[
			{"name":"agent_misalignment_response_generation","label":"agent_misalignment_response","verdict":"VIOLATIVE"}]}}}`, `"customExtensions":{}`},
	} {
		t.Run(change.from, func(t *testing.T) {
			changed := strings.Replace(raw, change.from, change.to, 1)
			if changed == raw {
				t.Fatal("change did not apply")
			}
			options145RequireBoth(t, source, raw, changed)
		})
	}
	// An unset stored verdict must not match an unsupported name that
	// protojson would otherwise discard along with the unknown enum value.
	unset := strings.Replace(raw, `,"verdict":"VIOLATIVE"`, "", 1)
	unsetSource := options145Snapshot(t, unset)
	require1216(t, unsetSource, unset, unset, Verified)
	unknown := strings.Replace(raw, `"VIOLATIVE"`, `"VERDICT_NEW"`, 1)
	for name, pair := range map[string][2]string{"full": {unknown, unset}, "default": {unset, unknown}} {
		t.Run("unknown verdict name "+name, func(t *testing.T) {
			if _, r := unsetSource.VerifyResponses([]byte(pair[0]), []byte(pair[1])); r.State != Unknown {
				t.Fatalf("unknown enum name inside the extension: %+v", r)
			}
		})
	}
}

// The safety1523 overlay declares GenerateContentResponse and its Metadata
// without their fields. Neither may decode an Any payload, where it would
// silently drop the fields the payload really carries.
func TestSafetySignalsNamespacesAreNotAnyPayloads(t *testing.T) {
	const plain = `{"cascadeId":"fixture","metadata":{},"steps":[{
		"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE",
		"plannerResponse":{"response":"done"}}]}`
	for _, typ := range []string{
		"google.internal.cloud.code.v1internal.GenerateContentResponse",
		"google.internal.cloud.code.v1internal.GenerateContentResponse.Metadata",
	} {
		t.Run(typ, func(t *testing.T) {
			withAny := strings.Replace(plain, `"response":"done"`,
				`"response":"done","passbackContext":[{"@type":"type.googleapis.com/`+typ+`"}]`, 1)
			p := filepath.Join(t.TempDir(), "source.db")
			testfixture.Source(t, p, []byte(withAny))
			if _, err := ReadSnapshot(t.Context(), p); err == nil {
				t.Fatal("source with a namespace-only Any payload was accepted")
			}
			// Decode each response on its own, so a mismatch with the saved
			// conversation cannot stand in for the refusal.
			traced := strings.Replace(withAny, `/`+typ+`"`, `/`+typ+`","traceId":"rpc-only-trace"`, 1)
			for _, response := range []string{withAny, traced} {
				if _, err := rpcMessage([]byte(response)); err == nil {
					t.Fatalf("RPC response with a namespace-only Any payload decoded: %s", response)
				}
			}
		})
	}
}
