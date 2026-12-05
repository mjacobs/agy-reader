package completeness

import (
	"strings"
	"testing"
)

func scope1524Raw(scope string) string {
	customization := `{"type":"REFRESH_CUSTOMIZATION_TYPE_SKILL","name":"fixture-skill","scope":"SCOPE_GLOBAL","status":"STATUS_ENABLED"` + scope + `}`
	return `{"cascadeId":"scope1524-fixture","metadata":{},` +
		`"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"fixture"}}],` +
		`"executorMetadatas":[{"loadedCustomizations":{"customizations":[` + customization + `]}}]}`
}

const scope1524Global = `,"customizationScope":"CUSTOMIZATION_SCOPE_USER_GLOBAL"`

func TestCustomizationScope1524ComparedInBothResponses(t *testing.T) {
	raw := scope1524Raw(scope1524Global)
	snapshot := snapshot1216(t, raw)
	require1216(t, snapshot, raw, raw, Verified)
	changed := strings.Replace(raw, "CUSTOMIZATION_SCOPE_USER_GLOBAL", "CUSTOMIZATION_SCOPE_WORKSPACE", 1)
	options145RequireBoth(t, snapshot, raw, changed)
	options145RequireBoth(t, snapshot, raw, scope1524Raw(""))
}

func TestCustomizationScope1524AbsentStaysAbsent(t *testing.T) {
	raw := scope1524Raw("")
	snapshot := snapshot1216(t, raw)
	require1216(t, snapshot, raw, raw, Verified)
	options145RequireBoth(t, snapshot, raw, scope1524Raw(scope1524Global))
}

func TestCustomizationScope1524Wire(t *testing.T) {
	const message = "exa.cortex_pb.LoadedCustomizations.LoadedCustomization"
	if _, err := decode(message, options145Varint(10, 1)); err != nil {
		t.Fatalf("declared scope refused: %v", err)
	}
	if _, err := decode(message, options145Varint(11, 1)); err == nil {
		t.Fatal("accepted an undeclared field beside the scope")
	}
}

// agy 1.5.24 declares planner_response.raw_thinking with presence. An
// explicitly empty value must survive offline export and both comparisons.
func TestRawThinking1524ExplicitEmptyRetained(t *testing.T) {
	plan := func(thinking string) string {
		return `{"cascadeId":"fixture","metadata":{},"steps":[{` +
			`"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE",` +
			`"plannerResponse":{"response":"done"` + thinking + `}}]}`
	}
	empty, absent := plan(`,"rawThinking":""`), plan("")

	source := options145Snapshot(t, empty)
	require1216(t, source, empty, empty, Verified)
	offline, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(offline), `"rawThinking":""`) && !strings.Contains(string(offline), `"rawThinking": ""`) {
		t.Fatalf("offline JSON dropped the explicitly empty raw thinking: %s", offline)
	}
	require1216(t, source, empty, string(offline), Verified)
	options145RequireBoth(t, source, empty, absent)

	missing := options145Snapshot(t, absent)
	require1216(t, missing, absent, absent, Verified)
	options145RequireBoth(t, missing, absent, empty)
}
