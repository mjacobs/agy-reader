package completeness

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func prompts1525Pair(t *testing.T, name string) (string, string) {
	t.Helper()
	read := func(kind string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "prompts1525", name+"."+kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return read("full"), read("default")
}

// A sandboxed agy 1.5.25 command whose permission prompt was answered "No,
// cancel" is stored as a generic ERROR wrapper and presented as an unrun
// RUN_COMMAND by the ordinary response.
func TestRejectedCommand1525(t *testing.T) {
	raw, shown := prompts1525Pair(t, "rejected-command")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(offline), Verified)
	for _, tc := range []struct{ name, before, after string }{
		{"sandbox bypassed", `\"BypassSandbox\":false`, `\"BypassSandbox\":true`},
		{"another wait", `\"WaitMsBeforeAsync\":5000`, `\"WaitMsBeforeAsync\":10000`},
		{"wrong target", `"target": "head -1 fixture.txt"`, `"target":"another"`},
		{"allow instead of deny", `"persistGrants": {}`, `"allow":true,"persistGrants":{}`},
		{"other trigger", `"type": "TYPE_DEFAULT_FALLBACK"`, `"type":"TYPE_EFFECTIVE_GRANT"`},
		{"wrong response step", "\"stepIndex\": 0,\n      \"permission\"", "\"stepIndex\": 7,\n      \"permission\""},
		{"wrong response trajectory", "\"response\": {\n      \"trajectoryId\": \"fixture-trajectory\"", "\"response\": {\n      \"trajectoryId\": \"other\""},
		{"altered error", "user denied permission", "agent denied permission"},
		{"wrong transition", `"updatedStatus": "CORTEX_STEP_STATUS_WAITING"`, `"updatedStatus": "CORTEX_STEP_STATUS_PENDING"`},
		{"hook result", `"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
		{"unexpected result", `"args": {`, `"result":{"result":"fixture"},"args":{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := replace1216(t, raw, tc.before, tc.after)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
	for _, added := range []string{`"exitCode":0,`, `"cwd":"/fixture",`} {
		require1216(t, s, raw, replace1216(t, shown, `"runCommand": {`, `"runCommand":{`+added), Incomplete)
	}
	refusePromptBothSides1525(t, raw, shown, append(textArgs1525,
		struct{ name, before, after string }{"another suggested pattern", `"suggestedPersistPattern": "head"`, `"suggestedPersistPattern": "cat"`},
		struct{ name, before, after string }{"another suggestion type", `"persistSuggestionType": "PERSIST_SUGGESTION_TYPE_SUGGESTED"`, `"persistSuggestionType": "PERSIST_SUGGESTION_TYPE_UNSPECIFIED"`},
	))
	refuseNullSummary1525(t, raw, shown, "Show first line of fixture.txt")
	refuseLeadingSpace1525(t, raw, shown, "head -1 fixture.txt", "head")
}

// The wrapper keeps the sandbox flag and wait as text; the retained tool call
// must still store them as the JSON boolean and number agy 1.5.25 saved.
var textArgs1525 = []struct{ name, before, after string }{
	{"sandbox flag as text", `\"BypassSandbox\":false`, `\"BypassSandbox\":\"false\"`},
	{"wait as text", `\"WaitMsBeforeAsync\":5000`, `\"WaitMsBeforeAsync\":\"5000\"`},
}

// refuseNullSummary1525 stores the summary as JSON null, which the wrapper
// shows as the text "null"; the argument comparison treats the two as equal.
func refuseNullSummary1525(t *testing.T, raw, shown, summary string) {
	t.Helper()
	t.Run("null summary", func(t *testing.T) {
		inCall := `\"toolSummary\":\"` + summary + `\"`
		bad := replace1216(t, replace1216(t, raw, inCall, `\"toolSummary\":null`),
			`"toolSummary": "`+summary+`"`, `"toolSummary": "null"`)
		badShown := replace1216(t, shown, inCall, `\"toolSummary\":null`)
		require1216(t, snapshot1216(t, bad), bad, badShown, Unknown)
	})
}

// refuseLeadingSpace1525 prefixes the command with a space everywhere it
// appears, which leaves no first word to suggest persisting; the suggestion
// is either kept or emptied.
func refuseLeadingSpace1525(t *testing.T, raw, shown, command, pattern string, extra ...[2]string) {
	t.Helper()
	for _, emptied := range []bool{false, true} {
		t.Run("leading space, emptied suggestion "+strconv.FormatBool(emptied), func(t *testing.T) {
			bad := replace1216(t, raw, command, " "+command)
			badShown := replace1216(t, shown, command, " "+command)
			if emptied {
				edits := append([][2]string{{`"suggestedPersistPattern": "` + pattern + `"`, `"suggestedPersistPattern": ""`}}, extra...)
				for _, e := range edits {
					bad = replace1216(t, bad, e[0], e[1])
					badShown = replace1216(t, badShown, e[0], e[1])
				}
			}
			require1216(t, snapshot1216(t, bad), bad, badShown, Unknown)
		})
	}
}

// refusePromptBothSides1525 applies each change to the source and to the
// ordinary response alike, so only the rule itself can refuse it.
func refusePromptBothSides1525(t *testing.T, raw, shown string, cases []struct{ name, before, after string }) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := replace1216(t, raw, tc.before, tc.after)
			badShown := replace1216(t, shown, tc.before, tc.after)
			require1216(t, snapshot1216(t, bad), bad, badShown, Unknown)
		})
	}
}

// Answering the agy 1.5.25 prompt "Yes, and always allow in this conversation
// for commands that start with cat" keeps the request, the persisted rule and
// the grant on the RUN_COMMAND step the ordinary response presents.
func TestConversationApproval1525(t *testing.T) {
	raw, shown := prompts1525Pair(t, "approved-command")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(offline), Verified)
	for _, tc := range []struct{ name, before, after string }{
		{"sandbox bypassed", `\"BypassSandbox\":false`, `\"BypassSandbox\":true`},
		{"another wait", `\"WaitMsBeforeAsync\":5000`, `\"WaitMsBeforeAsync\":10000`},
		{"another persisted rule", `"command(cat)"`, `"command(head)"`},
		{"second persisted rule", `"command(cat)"`, `"command(cat)","command(ls)"`},
		{"pattern not the first word", `"suggestedPersistPattern": "cat"`, `"suggestedPersistPattern": "ca"`},
		{"other trigger", `"type": "TYPE_DEFAULT_FALLBACK"`, `"type":"TYPE_EFFECTIVE_GRANT"`},
		{"other shell", "\"shellName\": \"bash\"\n      }", "\"shellName\": \"zsh\"\n      }"},
		{"denied answer", `"allow": true,
       "persistGrants"`, `"persistGrants"`},
		{"scoped answer", `"allow": true,
       "persistGrants"`, `"allow": true, "scope": "PERMISSION_SCOPE_CONVERSATION",
       "persistGrants"`},
		{"wrong response step", "\"stepIndex\": 0,\n      \"permission\"", "\"stepIndex\": 7,\n      \"permission\""},
		{"wrong transition", `"updatedStatus": "CORTEX_STEP_STATUS_WAITING"`, `"updatedStatus": "CORTEX_STEP_STATUS_PENDING"`},
		{"hook result", `"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := replace1216(t, raw, tc.before, tc.after)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
	require1216(t, s, raw, replace1216(t, shown, `"waitMsBeforeAsync": "5000"`, `"waitMsBeforeAsync": "10000"`), Incomplete)
	refusePromptBothSides1525(t, raw, shown, textArgs1525)
	refuseNullSummary1525(t, raw, shown, "Display contents of fixture.txt")
	refuseLeadingSpace1525(t, raw, shown, "cat fixture.txt", "cat", [2]string{`"command(cat)"`, `"command()"`})
	for _, tc := range []struct {
		name  string
		edits [][2]string // applied to both responses where present
	}{
		{"ran outside the sandbox", [][2]string{{`"ranInSandbox": true`, `"ranInSandbox": false`}}},
		{"sandbox error", [][2]string{{`"ranInSandbox": true`, `"ranInSandbox": true, "sandboxErrors": "fixture"`}}},
		{"nonzero exit code", [][2]string{{`"shellName": "bash",
      "commandLine"`, `"shellName": "bash", "exitCode": 7,
      "commandLine"`}, {`"exitCode": 0,
    "combinedOutput"`, `"exitCode": 7,
    "combinedOutput"`}}},
		{"failed output text", [][2]string{{`Command exited with code 0.`, `Command exited with code 7.`}}},
		{"empty task record", [][2]string{{`"completedInteractions": [`, `"taskDetails": {}, "completedInteractions": [`}, {`"blocking": true`, `"blocking": false`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad, badShown := raw, shown
			for _, e := range tc.edits {
				if strings.Contains(bad, e[0]) {
					bad = replace1216(t, bad, e[0], e[1])
				}
				if strings.Contains(badShown, e[0]) {
					badShown = replace1216(t, badShown, e[0], e[1])
				}
			}
			if bad == raw || badShown == shown {
				t.Fatal("mutation must change both responses")
			}
			require1216(t, snapshot1216(t, bad), bad, badShown, Unknown)
		})
	}
}

// The approved command's render info and output link stay in the stored copy
// only, so a contradiction there must be refused by the rule itself: the
// ordinary response would still match.
func TestConversationApproval1525StoredResult(t *testing.T) {
	raw, shown := prompts1525Pair(t, "approved-command")
	const term = "\n         "
	for _, tc := range []struct{ name, before, after string }{
		{"terminal exit code", `"exitCode": 0,` + term + `"output"`, `"exitCode": 7,` + term + `"output"`},
		{"terminal exit code missing", `"exitCode": 0,` + term + `"output"`, `"output"`},
		{"terminal command", `"command": "cat fixture.txt",` + term + `"cwd"`, `"command": "cat other.txt",` + term + `"cwd"`},
		{"terminal working directory", `"cwd": "/fixture/ws",` + term + `"exitCode"`, `"cwd": "/fixture/other",` + term + `"exitCode"`},
		{"terminal output", `"output": "alpha line one`, `"output": "omega line one`},
		{"title", `"text": "display contents of fixture.txt"`, `"text": "delete fixture.txt"`},
		{"badge", `"tooltip": "Ran in the sandbox"`, `"tooltip": "Ran outside the sandbox"`},
		{"title prefix", `"titlePrefix": "Ran"`, `"titlePrefix": "Failed"`},
		{"extra render text", `"titlePrefix": "Ran"`, `"titlePrefix": "Ran", "markdown": "failed"`},
		{"output link", `"fullOutputUri": "file:///`, `"fullOutputUri": "https://`},
		{"output link with NUL", `"fullOutputUri": "file:///fixture/brain/`, `"fullOutputUri": "file:///fixture/brain/\u0000/`},
		{"output link with query", `/output.txt",`, `/output.txt?x=1",`},
		{"output link with encoded NUL", `/steps/21/output.txt",`, `/steps/21/%00/output.txt",`},
		{"output link with empty fragment", `/output.txt",`, `/output.txt#",`},
		{"empty title", `"text": "display contents of fixture.txt"`, `"text": ""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := replace1216(t, raw, tc.before, tc.after)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
	t.Run("output header", func(t *testing.T) {
		before, after := `code 0.\n\nCommand output:\n`, `code 0.\n\nOutput:\n`
		bad, badShown := replace1216(t, raw, before, after), replace1216(t, shown, before, after)
		require1216(t, snapshot1216(t, bad), bad, badShown, Unknown)
	})
}

// A summary's first letter is lowercased for the title; a literal U+FFFD is a
// valid character and is kept, while an empty or malformed summary has none.
func TestLowerFirst1525(t *testing.T) {
	for summary, want := range map[string]string{
		"Display contents": "display contents",
		"\uFFFDDisplay":    "\uFFFDDisplay",
		"Ünder":            "ünder",
		"":                 "",
		"\xffDisplay":      "",
	} {
		if got := lowerFirst1525(summary); got != want {
			t.Errorf("lowerFirst1525(%q) = %q, want %q", summary, got, want)
		}
	}
}

// The suggested pattern is the text before the first whitespace of any kind;
// a command starting with whitespace has none.
func TestFirstWord1525(t *testing.T) {
	for command, want := range map[string]string{
		"cat fixture.txt":        "cat",
		"head\t-1 fixture.txt":   "head",
		"ls":                     "ls",
		" head -1 fixture.txt":   "",
		"\t head -1 fixture.txt": "",
		"\u00a0head":             "",
		"":                       "",
	} {
		got, ok := firstWord1525(command)
		if got != want || ok != (want != "") {
			t.Errorf("firstWord1525(%q) = %q, %v; want %q", command, got, ok, want)
		}
	}
}
