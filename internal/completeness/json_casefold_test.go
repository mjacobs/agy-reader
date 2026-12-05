package completeness

import (
	"strings"
	"testing"
)

func TestTrajectoryRejectsCaseFoldedJSONFields(t *testing.T) {
	raw, shown := imageReadPair147("image/png")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)

	for _, tc := range []struct {
		name        string
		original    string
		replacement string
	}{
		{"trajectory field", `"cascadeId":"fixture-parent"`, `"cascadeId":"fixture-parent","CascadeId":"stale"`},
		{"step field", `"status":"CORTEX_STEP_STATUS_DONE"`, `"status":"CORTEX_STEP_STATUS_DONE","Status":"CORTEX_STEP_STATUS_ERROR"`},
		{"nested typed field", `"content":"Showing binary file of type image/png"`, `"content":"Showing binary file of type image/png","Content":"stale"`},
		{"absent canonical spelling", `"viewFile":{`, `"viewFile":{"IsSkillFile":null,`},
		{"protobuf field name", `"numBytes":5`, `"numBytes":5,"NUM_BYTES":6`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := strings.Replace(shown, tc.original, tc.replacement, 1)
			if mutated == shown {
				t.Fatal("fixture does not contain", tc.original)
			}
			require1216(t, s, raw, mutated, Unknown)
		})
	}
}

func TestTrajectoryVerifiesCaseSensitiveStructKeys(t *testing.T) {
	const raw = `{
		"steps": [{
			"type": "CORTEX_STEP_TYPE_GENERIC",
			"generic": {
				"args": {"result": "first", "Result": "second"},
				"result": {
					"payload": {
						"@type": "type.googleapis.com/google.protobuf.Struct",
						"value": {"fields": "current", "Fields": "stale"}
					}
				}
			}
		}]
	}`
	projected, err := rpcMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if result := compareProjection(projected, []byte(raw)); result.State != Verified {
		t.Fatal(result)
	}
	mutated := strings.Replace(raw, `"Fields": "stale"`, `"Fields": "changed"`, 1)
	if result := compareProjection(projected, []byte(mutated)); result.State != Incomplete {
		t.Fatal("mixed-case Struct key was not compared", result)
	}
}
