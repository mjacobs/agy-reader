package completeness

import "testing"

func edit162Step(t *testing.T, ordered bool) (map[string]any, string) {
	t.Helper()
	args, status, history := map[string]any{"Path": "/fixture/config", "Target": "size = 12"}, "ERROR", []string{"PENDING", "RUNNING", "ERROR"}
	message := missingReplacement
	if ordered {
		args = map[string]any{"Path": "/fixture/config", "Edits": []map[string]string{
			{"Target": "first", "Replacement": "one"}, {"Target": "second"}, {"Target": "third", "Replacement": ""},
		}}
		status, history = "INVALID", []string{"PENDING", "INVALID"}
		message = "invalid arguments:\n- at '/Edits/1': missing property 'Replacement'"
	}
	step, _ := desktopTool236(t, "edit_file", status, args, history...)
	setError(step, message)
	return step, desktopTrajectory236(t, step)
}

func TestMissingReplacement162(t *testing.T) {
	step, raw := edit162Step(t, false)
	shown := desktopPresentation236(t, step, "CODE_ACTION", "codeAction", map[string]any{
		"actionSpec": map[string]any{"command": map[string]any{"isEdit": true, "file": map[string]string{"absoluteUri": "file:///fixture/config"}}},
	})
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)
	require1216(t, s, raw, raw, Incomplete)
	for _, change := range [][2]string{{"/fixture/config", "/fixture/other"}, {"an empty string", "nothing"}, {`"isEdit":true`, `"isEdit":false`}} {
		require1216(t, s, raw, replace1216(t, shown, change[0], change[1]), Incomplete)
	}
	for _, change := range [][2]string{
		{"to delete the Target", "to delete the Target now"},
		{`"/fixture/config"`, `"fixture/config"`},
		{`"Target":"size = 12"`, `"Target":"size = 13"`},
		{`"Target":"size = 12"`, `"Target":"size = 12","Replacement":"x"`},
		{"STATUS_RUNNING", "STATUS_WAITING"},
		{"SOURCE_BUILTIN", "SOURCE_UNSPECIFIED"},
		{`"generic":{`, `"generic":{"result":{"result":"text"},`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		if _, err := snapshot1216(t, bad).OfflineJSON(); err == nil {
			t.Errorf("accepted %s -> %s", change[0], change[1])
		}
	}
}

func TestMissingOrderedReplacement162(t *testing.T) {
	_, raw := edit162Step(t, true)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	require1216(t, s, raw, replace1216(t, raw, "/Edits/1", "/Edits/2"), Incomplete)
	for _, change := range [][2]string{
		{"/Edits/1", "/Edits/0"},
		{"missing property 'Replacement'", "missing property 'Target'"},
		{"STATUS_INVALID", "STATUS_ERROR"},
		{"SOURCE_BUILTIN", "SOURCE_UNSPECIFIED"},
		{"/fixture/config", "fixture/config"},
		{`{\"Target\":\"second\"}`, `{\"Extra\":\"\",\"Target\":\"second\"}`},
		{`{\"Target\":\"second\"}`, `{\"Replacement\":\"\",\"Target\":\"second\"}`},
		{`{\"Replacement\":\"one\",\"Target\":\"first\"}`, `{\"Target\":\"first\"}`},
	} {
		bad := replace1216(t, raw, change[0], change[1])
		if _, err := snapshot1216(t, bad).OfflineJSON(); err == nil {
			t.Errorf("accepted %s -> %s", change[0], change[1])
		}
	}
}

// The text copy of a null argument reads "null", so only the call shows that
// the model sent no target.
func TestMissingReplacement162RefusesNullTarget(t *testing.T) {
	_, raw := edit162Step(t, false)
	bad := replace1216(t, raw, `\"Target\":\"size = 12\"`, `\"Target\":null`)
	bad = replace1216(t, bad, `"Target":"size = 12"`, `"Target":"null"`)
	if _, err := snapshot1216(t, bad).OfflineJSON(); err == nil {
		t.Fatal("accepted a null target")
	}
}
