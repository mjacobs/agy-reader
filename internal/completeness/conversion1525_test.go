package completeness

import (
	"strings"
	"testing"
)

func conversion1525Raw(setting string) string {
	return `{"cascadeId":"conversion1525-fixture","metadata":{},` +
		`"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"fixture"}}],` +
		`"executorMetadatas":[{"cascadeConfig":{"trajectoryConversionConfig":{` + setting + `}}}]}`
}

const conversion1525True = `"requireUserTurnBeforeContextRole":true`

// agy 1.5.25 saves TrajectoryConversionConfig field 24 in every executor
// record's cascade configuration, and both RPC verbosities present it.
func TestTrajectoryConversion1525ComparedInBothResponses(t *testing.T) {
	raw := conversion1525Raw(conversion1525True)
	snapshot := snapshot1216(t, raw)
	require1216(t, snapshot, raw, raw, Verified)
	options145RequireBoth(t, snapshot, raw, strings.Replace(raw, ":true", ":false", 1))
	options145RequireBoth(t, snapshot, raw, conversion1525Raw(""))

	offline, err := snapshot.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(offline), " ", ""), conversion1525True) {
		t.Fatalf("offline JSON dropped the conversion setting: %s", offline)
	}
	require1216(t, snapshot, raw, string(offline), Verified)
}

func TestTrajectoryConversion1525AbsentStaysAbsent(t *testing.T) {
	raw := conversion1525Raw("")
	snapshot := snapshot1216(t, raw)
	require1216(t, snapshot, raw, raw, Verified)
	options145RequireBoth(t, snapshot, raw, conversion1525Raw(conversion1525True))
}

func TestTrajectoryConversion1525Wire(t *testing.T) {
	const message = "exa.cortex_pb.TrajectoryConversionConfig"
	if _, err := decode(message, options145Varint(24, 1)); err != nil {
		t.Fatalf("declared setting refused: %v", err)
	}
	if _, err := decode(message, options145Varint(25, 1)); err == nil {
		t.Fatal("accepted an undeclared field beside the setting")
	}
}
