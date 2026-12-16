package completeness

import (
	"strings"
	"testing"
)

// agy 1.5.32 names the step that sent each child message or task notice, and
// stores attached images as files. Both RPC verbosities return both records.
const sources1532 = `{"cascadeId":"fixture","metadata":{},"steps":[` +
	`{"type":"CORTEX_STEP_TYPE_SYSTEM_MESSAGE","status":"CORTEX_STEP_STATUS_DONE",` +
	`"metadata":{"sourceSteps":[{"conversationId":"child","stepIndex":4}]},"systemMessage":{"message":"fixture"}},` +
	`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{},` +
	`"userInput":{"userResponse":"fixture","media":[{"mimeType":"image/png","uri":"/fixture/a.png","sourceUri":"/fixture/original.png"}]}}]}`

func TestSources1532(t *testing.T) {
	s := snapshot1216(t, sources1532)
	requireOfflineMatchesRPC(t, s, sources1532, sources1532)
	for _, change := range []struct{ name, before, after string }{
		{"missing source step", `"sourceSteps":[{"conversationId":"child","stepIndex":4}]`, ``},
		{"other conversation", `"conversationId":"child"`, `"conversationId":"other"`},
		{"other step", `"stepIndex":4`, `"stepIndex":5`},
		{"step index dropped", `,"stepIndex":4`, ``},
		{"missing source file", `,"sourceUri":"/fixture/original.png"`, ``},
		{"other source file", `/fixture/original.png`, `/fixture/other.png`},
	} {
		t.Run(change.name, func(t *testing.T) {
			bad := replace1216(t, sources1532, change.before, change.after)
			require1216(t, s, sources1532, bad, Incomplete)
			require1216(t, s, bad, sources1532, Incomplete)
		})
	}

	// Step zero is a real step, so its index must survive as an explicit value.
	zero := replace1216(t, sources1532, `"stepIndex":4`, `"stepIndex":0`)
	s = snapshot1216(t, zero)
	require1216(t, s, zero, zero, Verified)
	require1216(t, s, zero, replace1216(t, zero, `,"stepIndex":0`, ``), Incomplete)
}

func TestSources1532Profile(t *testing.T) {
	if !strings.Contains(Profile, "-skillquoted1530-sources1532") {
		t.Fatal("missing agy 1.5.32 profile change")
	}
}
