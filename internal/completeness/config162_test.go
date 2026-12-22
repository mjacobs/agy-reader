package completeness

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestConfig162ComparedInBothResponses(t *testing.T) {
	absent := config160Raw(`{}`)
	for name, tc := range map[string]struct{ saved, other, zero string }{
		"parallel tools":  {`{"executorConfig":{"maxParallelTools":16}}`, `{"executorConfig":{"maxParallelTools":8}}`, `{"executorConfig":{"maxParallelTools":0}}`},
		"retained skills": {`{"checkpointConfig":{"maxRetainedSkills":10}}`, `{"checkpointConfig":{"maxRetainedSkills":3}}`, `{"checkpointConfig":{"maxRetainedSkills":0}}`},
	} {
		t.Run(name, func(t *testing.T) {
			raw, zero := config160Raw(tc.saved), config160Raw(tc.zero)
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, raw)
			options145RequireBoth(t, s, raw, config160Raw(tc.other))
			options145RequireBoth(t, s, raw, absent)
			// Both limits keep an explicit zero distinct from an absent one.
			explicit := snapshot1216(t, zero)
			require1216(t, explicit, zero, zero, Verified)
			options145RequireBoth(t, explicit, zero, absent)
		})
	}
}

func TestConfig162RejectsUnobservedFields(t *testing.T) {
	for name, tc := range map[string]struct {
		message string
		wire    []byte
	}{
		"model features": {"exa.codeium_common_pb.ModelFeatures", options145Varint(33, 1)},
		"text block":     {"exa.codeium_common_pb.TextBlock", bytesField(6, 'x')},
		"prompt section": {"exa.cortex_pb.PromptSectionCustomizationConfig", bytesField(6)},
	} {
		if _, err := decode(protoreflect.FullName(tc.message), tc.wire); err == nil {
			t.Errorf("accepted the unobserved 1.6.2 field on %s", name)
		}
	}
}
