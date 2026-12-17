package completeness

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func config160Raw(cascadeFields string) string {
	return `{"cascadeId":"config160-fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}],"executorMetadatas":[{"cascadeConfig":` + cascadeFields + `}]}`
}

func TestConfig160ComparedInBothResponses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		raw   string
		other string
	}{
		{
			name:  "executor background task idle nudge gate",
			raw:   config160Raw(`{"executorConfig":{"backgroundTaskIdleNudgeGateEnabled":true}}`),
			other: config160Raw(`{"executorConfig":{"backgroundTaskIdleNudgeGateEnabled":false}}`),
		},
		{
			name:  "log artifacts hide model thinking",
			raw:   config160Raw(`{"trajectoryConversionConfig":{"logArtifactsConfig":{"hideModelThinking":true}}}`),
			other: config160Raw(`{"trajectoryConversionConfig":{"logArtifactsConfig":{"hideModelThinking":false}}}`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := snapshot1216(t, tc.raw)
			require1216(t, snapshot, tc.raw, tc.raw, Verified)
			requireOfflineMatchesRPC(t, snapshot, tc.raw, tc.raw)
			options145RequireBoth(t, snapshot, tc.raw, tc.other)

			absent := config160Raw(`{}`)
			options145RequireBoth(t, snapshot, tc.raw, absent)

			explicitFalse := snapshot1216(t, tc.other)
			require1216(t, explicitFalse, tc.other, tc.other, Verified)
			options145RequireBoth(t, explicitFalse, tc.other, absent)
		})
	}
}

func TestConfig160RejectsUnobserved160Fields(t *testing.T) {
	for label, wire := range map[string]struct {
		message string
		data    []byte
	}{
		"EnterpriseToolConfig.enforce_all_command_review": {
			message: "exa.cortex_pb.EnterpriseToolConfig",
			data:    options145Varint(5, 1),
		},
		"gemini_coder.Trajectory.active_window": {
			message: "gemini_coder.Trajectory",
			data:    bytesField(11, options145Varint(1, 0)...),
		},
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := decode(protoreflect.FullName(wire.message), wire.data); err == nil {
				t.Fatalf("accepted unobserved agy 1.6.0 field %s", label)
			}
		})
	}
	if !strings.Contains(Profile, "-config160") {
		t.Fatalf("Profile missing -config160: %s", Profile)
	}
}

func TestImageReadMetadata160(t *testing.T) {
	raw, shown := convertedImage1410(t)
	// convertedImage1410 uses inlineData "aW1hZ2U=" (raw bytes "image") and path "/fixture/big.png".
	sum := sha256.Sum256([]byte("image"))
	shaHex := hex.EncodeToString(sum[:])
	richMedia := `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U=","displayName":"big.png","sourceUri":"file:///fixture/big.png","intrinsicMetadata":{"sizeBytes":"5","widthPx":400,"heightPx":2000,"sha256":"` + shaHex + `"}}`
	rawRich := replace1216(t, raw, `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U="}`, richMedia)
	shownRich := replace1216(t, shown, `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U="}`, richMedia)

	s := snapshot1216(t, rawRich)
	requireOfflineMatchesRPC(t, s, rawRich, shownRich)

	for name, mutation := range map[string][2]string{
		"altered displayName": {`"displayName":"big.png"`, `"displayName":"other.png"`},
		"altered sourceUri":   {`"sourceUri":"file:///fixture/big.png"`, `"sourceUri":"file:///fixture/other.png"`},
		"altered sha256":      {shaHex, strings.Repeat("0", 64)},
		"dropped sha256":      {`,"sha256":"` + shaHex + `"`, ""},
	} {
		t.Run("rpc/"+name, func(t *testing.T) {
			require1216(t, s, rawRich, replace1216(t, shownRich, mutation[0], mutation[1]), Incomplete)
			require1216(t, s, replace1216(t, rawRich, mutation[0], mutation[1]), shownRich, Incomplete)
		})
	}

	for name, change := range map[string][2]string{
		"wrong displayName": {`"displayName":"big.png"`, `"displayName":"other.png"`},
		"wrong sourceUri":   {`"sourceUri":"file:///fixture/big.png"`, `"sourceUri":"file:///fixture/other.png"`},
		"wrong sha256":      {shaHex, strings.Repeat("0", 64)},
	} {
		t.Run("refuse/"+name, func(t *testing.T) {
			badRaw := replace1216(t, rawRich, change[0], change[1])
			require1216(t, snapshot1216(t, badRaw), badRaw, shownRich, Unknown)
		})
	}

	pdfRaw, pdfShown := schedule1510Pair(t, "pdf")
	for name, field := range map[string]string{
		"displayName": `,"displayName":"doc.pdf"`,
		"sourceUri":   `,"sourceUri":"file:///fixture/doc.pdf"`,
	} {
		t.Run("refuse/pdf/"+name, func(t *testing.T) {
			badPDF := replace1216(t, pdfRaw, `"mimeType": "application/pdf"`, `"mimeType":"application/pdf"`+field)
			require1216(t, snapshot1216(t, badPDF), badPDF, pdfShown, Unknown)
		})
	}
}
