package completeness

import (
	"strings"
	"testing"
)

// agy 1.5.30 rejected two bare filenames before opening either file. The
// ordinary response adds a leading slash without resolving the working directory.
const relativeReadFields = `"status":"CORTEX_STEP_STATUS_ERROR",
"metadata":{"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN","source":"CORTEX_STEP_SOURCE_MODEL",
"toolCall":{"name":"read_file","argumentsJson":"{\"Path\":\"notes.txt\"}"},
"internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_ERROR"}]}},
"error":{"shortError":"declaring permissions: failed to parse path: notes.txt must be an absolute path: path is not absolute",
"fullError":"declaring permissions: failed to parse path: notes.txt must be an absolute path: path is not absolute"}`
const relativeReadFull = `{"cascadeId":"read-fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC",` + relativeReadFields + `,"generic":{"args":{"Path":"notes.txt"}}}]}`
const relativeReadShown = `{"cascadeId":"read-fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_VIEW_FILE",` + relativeReadFields + `,"viewFile":{"absolutePathUri":"file:///notes.txt"}}]}`

func TestRelativeRead1530(t *testing.T) {
	s := snapshot1216(t, relativeReadFull)
	require1216(t, s, relativeReadFull, relativeReadShown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, relativeReadFull, string(offline), Verified)
	for _, changed := range []string{`"absolutePathUri":"file:///other.txt"`, ``, `"absolutePathUri":"file:///notes.txt","startLine":1`} {
		bad := replace1216(t, relativeReadShown, `"absolutePathUri":"file:///notes.txt"`, changed)
		require1216(t, s, relativeReadFull, bad, Incomplete)
	}
}

func TestRelativeRead1530Refusals(t *testing.T) {
	reject := func(raw string) {
		t.Helper()
		s := snapshot1216(t, raw)
		require1216(t, s, raw, relativeReadShown, Unknown)
		if _, err := s.OfflineJSON(); err == nil {
			t.Fatal("exported unsupported read")
		}
	}
	for _, path := range []string{"", ".", "..", "/notes.txt", "dir/notes.txt", "../notes.txt", "a b", "a%20b", "SKILL.md"} {
		t.Run("path "+path, func(t *testing.T) {
			reject(strings.ReplaceAll(relativeReadFull, "notes.txt", path))
		})
	}
	for _, tc := range []struct{ name, before, after string }{
		{"history", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_PENDING"},
		{"source", "CORTEX_COMPONENT_SOURCE_BUILTIN", "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION"},
		{"hook", `"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
		{"error", "parse path: notes.txt", "parse path: other.txt"},
		{"short only", `"fullError":`, `"errorId":`},
		{"argument", `"Path":"notes.txt"`, `"Path":"other.txt"`},
		{"retained argument", `\"notes.txt\"`, `\"other.txt\"`},
		{"more arguments", `"args":{`, `"args":{"StartLine":"1",`},
	} {
		t.Run(tc.name, func(t *testing.T) { reject(replace1216(t, relativeReadFull, tc.before, tc.after)) })
	}
}

func TestRelativeRead1530Profile(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-relativeread1530")
	if !ok || !strings.HasSuffix(previous, "-clisearch1526") {
		t.Fatal("missing relative read profile change")
	}
	s := snapshot1216(t, relativeReadFull)
	a, result := s.VerifyResponses([]byte(relativeReadFull), []byte(relativeReadShown))
	if result.State != Verified || a == nil {
		t.Fatalf("verification failed: %+v", result)
	}
	a.Profile = previous
	if result := s.CheckAttestation([]byte(relativeReadShown), a); result.State != Unknown {
		t.Fatalf("accepted an earlier profile: %+v", result)
	}
}
