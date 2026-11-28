package completeness

import (
	"strings"
	"testing"
)

func TestMessageOriginAndExecutorIdleNudge(t *testing.T) {
	const raw = `{"cascadeId":"fixture","metadata":{},"steps":[{
		"type":"CORTEX_STEP_TYPE_SYSTEM_MESSAGE","status":"CORTEX_STEP_STATUS_DONE",
		"systemMessage":{"agentMessage":{"sourceMetadata":{"tool":{},"conversationId":"sender",
		"stepIndex":0,"rootConversationId":"parent","contentKind":"CONTENT_KIND_NOTICE"}}}
	}],"executorMetadatas":[{"cascadeConfig":{"executorConfig":{"backgroundTaskIdleNudgeSeconds":17}}}]}`

	source := options145Snapshot(t, raw)
	require1216(t, source, raw, raw, Verified)
	offline, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, source, raw, string(offline), Verified)
	for _, change := range []struct{ from, to string }{
		{`"sender"`, `"other"`},
		{`"stepIndex":0,`, ""},
		{`"parent"`, `"other"`},
		{`"CONTENT_KIND_NOTICE"`, `"CONTENT_KIND_CONVERSATION"`},
		{`"backgroundTaskIdleNudgeSeconds":17`, `"backgroundTaskIdleNudgeSeconds":18`},
	} {
		t.Run(change.from, func(t *testing.T) {
			options145RequireBoth(t, source, raw, strings.Replace(raw, change.from, change.to, 1))
		})
	}
}
