package mcp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// handoffOf renders a conversation made of these steps.
func handoffOf(t *testing.T, excerpts bool, extra string, steps ...string) string {
	t.Helper()
	root, dir := emptyRoot(t)
	write(t, dir, idOld+sidecarSuffix, `{"cascadeId":"`+idOld+`","metadata":{"workspaces":[{"workspaceFolderAbsoluteUri":"file:///home/alex/app"}]},"steps":[`+strings.Join(steps, ",")+`]`+extra+`}`, day(1))
	s := NewStore([]string{root})
	found, _ := s.Find(idOld)
	if len(found) != 1 {
		t.Fatalf("found %d", len(found))
	}
	text, err := s.Handoff(t.Context(), found[0], excerpts)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func quoted(text string) string {
	b, _ := json.Marshal(text)
	return string(b)
}

func asks(text string) string {
	return step("USER_INPUT", stamp(1), `"userInput":{"userResponse":`+quoted(text)+`}`)
}

func replies(text string) string {
	return step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"response":`+quoted(text)+`}`)
}

func runs(command, output, exit string) string {
	return step("RUN_COMMAND", stamp(1), `"runCommand":{"commandLine":`+quoted(command)+`,"combinedOutput":{"full":`+quoted(output)+`}`+exit+`}`)
}

// noPartOf fails when text holds any eight characters in a row of the secret.
func noPartOf(t *testing.T, what, text, secret string) {
	t.Helper()
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(text, secret[i:i+8]) {
			t.Fatalf("%s shows %q:\n%s", what, secret[i:i+8], text)
		}
	}
}

func TestHandoffSecretsAcrossCuts(t *testing.T) {
	const secret = "gh" + "p_" + "Ab3dEf6hJk9mNp2qRs5tUv8wXy1zAb3dEf6h"
	for _, limit := range []int{160, messageChars, excerptChunk} {
		for shift := -2; shift <= len(secret)+2; shift += 3 {
			pad := strings.Repeat("x ", (limit-shift)/2) + strings.Repeat(" ", (limit-shift)%2)
			text := pad + secret + " end"
			out := handoffOf(t, limit == excerptChunk, "", asks(text), replies(text), runs("echo "+text, text, `,"exitCode":1`), runs("go test "+text, text, ""),
				step("VIEW_FILE", stamp(1), `"error":{"shortError":`+quoted(text)+`}`))
			noPartOf(t, "a cut", out, secret)
		}
	}
	for name, text := range map[string]string{
		"fence":           "Use this:\n```\ntoken = " + secret + "\n```\n",
		"open fence":      "Use this:\n```\n" + secret,
		"around a fence":  secret + "```\nx\n```" + secret,
		"nested fence":    "````md\n```sh\n" + secret + "\n```\n" + secret + "\n````",
		"after a path":    "/home/alex/" + secret + "/x and /home/alex/app/" + secret,
		"invisible parts": secret[:12] + "\u200b" + secret[12:],
	} {
		for _, excerpts := range []bool{false, true} {
			noPartOf(t, name, handoffOf(t, excerpts, "", asks(text), replies(text), runs("echo "+text, text, "")), secret)
		}
	}
	pieces := step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"`+secret[:14]+`"}},{"text":{"text":"`+secret[14:]+`"}}]}}]}`)
	noPartOf(t, "reply in pieces", handoffOf(t, false, "", pieces), secret)
}

func TestHandoffLeavesOutPrivateContent(t *testing.T) {
	message := "See /home/alex/app/api/x.go, [log](file:///home/alex/my.log) and \"/home/alex smith/n\".\n" +
		"Here it is: ```\nLOGLINE\n```\n~~~\nLOGLINE\n```\nLOGLINE\n~~~\n![shot](data:image/png;base64,QUJD) <!-- <details>\n# Heading\nGET /health"
	steps := []string{
		asks(message), replies(message),
		step("USER_INPUT", stamp(1), `"userInput":{"userResponse":"","media":[{"mimeType":"image/png","inlineData":"QUJD"}]}`),
		runs("cat /home/alex/app/a.txt /home/alex/b.txt", "LOGLINE", `,"exitCode":0`),
		step("CODE_ACTION", stamp(1), `"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":"file:///home/alex/.profile"}}},"actionResult":{"edit":{"diff":{"unifiedDiff":{"lines":[{"text":"LOGLINE"}]}}}}}`),
	}
	out := handoffOf(t, false, "", steps...)
	for _, bad := range []string{"alex", "smith", "file:", "LOGLINE", "QUJD", "<!--", "<details", "\n# Heading"} {
		if strings.Contains(out, bad) {
			t.Errorf("default handoff has %q:\n%s", bad, out)
		}
	}
	for _, want := range []string{"[workspace]/api/x.go", "GET /health", "- Command, step 4: `cat [workspace]/a.txt [local path]`: exit 0", "a file outside the recorded workspace: step 5",
		"- 4 code block(s)", "- 1 attachment(s)", "(no text)", "can miss secrets", "a log pasted without a code block"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	out = handoffOf(t, true, "", steps...)
	if !strings.Contains(out, "LOGLINE") || strings.Contains(out, "alex") || strings.Contains(out, "file:") || strings.Contains(out, "QUJD") {
		t.Errorf("excerpts:\n%s", out)
	}
}

func TestHandoffKeepsClaimsApartFromResults(t *testing.T) {
	out := handoffOf(t, false, `,"executorMetadatas":[{"lastStepIdx":6,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`,
		asks("Fix it"), runs("go vet ./...", "", `,"exitCode":1`), runs("go test ./...", "", `,"exitCode":2`), runs("go test ./...", "", `,"exitCode":0`),
		replies("Everything passes."), runs("pytest", "passed", ""), asks("And the docs?"))
	claims := out[strings.Index(out, "## Decisions"):strings.Index(out, "## Files changed")]
	if strings.Count(out, "Everything passes.") != 1 || !strings.Contains(claims, "> Everything passes.") || strings.Contains(claims, "exit") {
		t.Errorf("claims:\n%s", out)
	}
	for _, want := range []string{"Checked: `go test ./...` ended with exit 0 (step 4)", "Open: `go vet ./...` failed", "Open: `pytest` has no recorded result (step 6)",
		"Open: The turn ending at step 7 was canceled", "Open: the last request has no recorded reply", "- Check, step 3: `go test ./...`: exit 2", "- Check, step 6: `pytest`: exit unknown"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Open: `go test") {
		t.Errorf("a check that passed later is open:\n%s", out)
	}
}

func TestHandoffIsBounded(t *testing.T) {
	var steps []string
	for range 60 {
		long := strings.Repeat("`<b ", 2000)
		steps = append(steps, asks(long), replies(long), runs(long, long, `,"exitCode":1`), runs("go test "+long, long, `,"exitCode":1`), runs("go vet "+long, long, ""),
			step("VIEW_FILE", stamp(1), `"error":{"shortError":`+quoted(long)+`}`))
	}
	for excerpts, limit := range map[bool]int{false: 30000, true: 60000} {
		out := handoffOf(t, excerpts, "", steps...)
		if n := utf8.RuneCountInString(out); n > limit {
			t.Errorf("%d characters, want at most %d", n, limit)
		}
		for _, want := range []string{"earlier message(s) and event(s)", "long text(s) cut short", "item(s) that did not fit", "## Before you share this", "of 7999 characters)"} {
			if !strings.Contains(out, want) {
				t.Errorf("excerpts %v: no %q", excerpts, want)
			}
		}
	}
}

func TestHandoffOfSubagentAndEmptySession(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	text, failed := c.call("get_handoff", map[string]any{"session_id": idChild})
	if failed || !strings.Contains(text, "Starting prompt:\n\n> Count the zebras") {
		t.Errorf("subagent: %s", text)
	}
	if text, failed := c.call("get_handoff", map[string]any{"session_id": "none"}); !failed || !strings.Contains(text, "no session") {
		t.Errorf("missing: %s", text)
	}
	if out := handoffOf(t, false, ""); !strings.Contains(out, "Nothing recorded.") || !strings.Contains(out, "no check with a recorded exit code") {
		t.Errorf("empty: %s", out)
	}
}

func TestHidePaths(t *testing.T) {
	roots := []string{"/home/alex/app/web", "/home/alex/app"}
	for text, want := range map[string]string{
		"open /home/alex/x.txt.":                           "open [local path].",
		"/home/alex/app/web/a.ts:3 /home/alex/app/b.go":    "[workspace]/a.ts:3 [workspace 2]/b.go",
		"file:///home/alex/app/b.go":                       "[workspace 2]/b.go",
		"in /home/alex/app. And /home/alex/app-old/x":      "in [workspace 2]. And [local path]",
		"/home/alex/app/home/alex/app":                     "[workspace 2]/home/alex/app",
		"cc -I/home/alex/inc --root=/srv/alex/x":           "cc -I[local path] --root=[local path]",
		"scp box:/home/alex/a .":                           "scp box:[local path] .",
		"PATH=/opt/a/bin:/home/alex/bin":                   "PATH=[local path]",
		`cat "/Users/Alex B/n.txt" && ls`:                  `cat "[local path]" && ls`,
		`cat '/Users/Alex B/n…`:                            `cat '[local path]`,
		`/home/alex\ b/n.txt`:                              "[local path]",
		`C:\Users\Alex\x and \\box\alex\x`:                 "[local path] and [local path]",
		"~/x ~alex/x":                                      "[local path] [local path]",
		"FILE:/home/alex/x and File:///home/alex/x":        "[local path] and [local path]",
		"vscode://file/home/alex/x":                        "vscode://file[local path]",
		"https://example.com/open?f=/home/alex/x":          "https://example.com/open?f[local path]",
		"https://example.com/open?f=%2Fhome%2Falex":        "https://example.com/open?f[local path]",
		"**/home/alex/x**":                                 "**[local path]**",
		"/home/alex/[REDACTED]/x":                          "[local path]",
		"GET /health, /api/users/5 and /v1/items/2":        "GET /health, /api/users/5 and /v1/items/2",
		"https://example.com/users/5/posts":                "https://example.com/users/5/posts",
		"src/users/list.go ./a/b ../a/b $DIR/a part-a/b/c": "src/users/list.go ./a/b ../a/b $DIR/a part-a/b/c",
		"go test ./... > /dev/null 2>&1":                   "go test ./... > /dev/null 2>&1",
		"either/or, 1/2 // note":                           "either/or, 1/2 // note",
	} {
		if got, _ := hidePaths(text, roots); got != want {
			t.Errorf("%q\n got %q\nwant %q", text, got, want)
		}
	}
}

// Marks that a shell, an editor or an encoding puts before a path.
func TestHidePathsAfterMarks(t *testing.T) {
	for _, text := range []string{
		"see @/home/alexzz/n.txt", "curl -d @/srv/alexzz/b.json", `@"/home/alexzz/a b"`, "-v/home/alexzz/x:/x", "_/home/alexzz/x_", "$/home/alexzz/x", "%/home/alexzz/x", "]/home/alexzz/x",
		")/home/alexzz/x", "}/home/alexzz/x", "-/home/alexzz/x", "/home/alexzz", "//home/alexzz/x", "“/home/alexzz/a alexzz/x”", "[x](</home/alexzz/a alexzz>)",
		"diff --git a/home/alexzz/x b/home/alexzz/x", "../../home/alexzz/x", "/api/home/alexzz/x", `\/home\/alexzz\/x`, `s/\/home\/alexzz/x/`, `\u002fhome\u002falexzz`,
		"file%3A%2F%2F%2Fhome%2Falexzz%2Fx", "file%3A%2F%2Fsrv%2Falexzz", "%252Fhome%252Falexzz", `\\?\C:\Users\alexzz`, `C:\\Users\\alexzz`, `https://e.example/open?f=C:\Users\alexzz\x`,
		"https://e.example/?f=C%3A%5CUsers%5Calexzz", "https://e.example/?p=~/alexzz/x", "cci:1://file:///home/alexzz/x:1:1",
		`a\n\t/home/alexzz/a.go:12`, `dir=\n/srv/alexzz/a`, `\r\n~/alexzz`, `\n"/home/alexzz/a alexzz"`, "[36m/home/alexzz/a.ts[0m:3:5", "[1;34m/srv/alexzz/a[0m", `[1mC:\alexzz\x`,
		`"$HOME"/alexzz`, `$HOME/"alexzz"`, `/home/'alexzz'/x`, "/home/{alexzz,b}/x", `$env:USERPROFILE\alexzz`, `%HOMEDRIVE%%HOMEPATH%\alexzz`, `\users\alexzz`, `\x2fhome\x2falexzz`,
		"$HOME/alexzz/x", "${HOME}/alexzz", `%USERPROFILE%\alexzz`, "cd ~alexzz",
		"/home/me/app/../alexzz/x", "file:///home/me/app/a/../../alexzz", `"/home/me/app/../alexzz alexzz"`,
	} {
		if got, n := hidePaths(text, []string{"/home/me/app"}); strings.Contains(got, "alexzz") || n == 0 {
			t.Errorf("%q shows %q", text, got)
		}
	}
	for _, text := range []string{`grep '[^\/]+' x`, `\/health`, "src/home/a.go", "../home/a.go", "@scope/pkg/x", "/dev/null", "[REDACTED]/a/b", "$(pwd)/a/b", "-Isrc/include/x", "${API}/users/5", `"/health" "x"`, `a[m]/b/c`} {
		if got, _ := hidePaths(text, nil); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
	if got, _ := hidePaths(`/home/me/app/home/a.go /home/me/app/a/../b\n/home/me/app/c`, []string{"/home/me/app"}); got != `[workspace]/home/a.go [workspace]/a/../b\n[workspace]/c` {
		t.Errorf("inside the workspace: %q", got)
	}
}

// ranIn is a command that ended in a folder of the workspace.
func ranIn(folder, command string, exit int) string {
	return step("RUN_COMMAND", stamp(1), fmt.Sprintf(`"runCommand":{"commandLine":%s,"cwd":"/home/alex/app%s","exitCode":%d}`, quoted(command), folder, exit))
}

// called is a command that only the tool call's arguments name.
func called(command, folder string, exit int) string {
	args, _ := json.Marshal(map[string]string{"CommandLine": command, "Cwd": folder})
	return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"run_command","argumentsJson":%s}},"runCommand":{"exitCode":%d}}`, quoted(string(args)), exit)
}

func TestHandoffOpenWork(t *testing.T) {
	many := func(command string, exit int, before ...string) []string {
		for i := range 12 {
			before = append(before, ranIn("", fmt.Sprintf(command, i), exit))
		}
		return before
	}
	edit := step("CODE_ACTION", stamp(1), `"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":"file:///home/alex/app/a.go"}}},"actionResult":{"edit":{}}}`)
	long := "go test " + strings.Repeat("./pkg/with/a/long/name ", 8)
	const nothing = "Open: nothing recorded"
	for name, tc := range map[string]struct {
		steps       []string
		want, never []string
	}{
		"two folders": {[]string{ranIn("/api", "go test ./...", 1), ranIn("/web/", "go test ./...", 0)},
			[]string{"Open: `go test ./...` in `[workspace]/api` failed: exit 1 (step 1)", "Checked: `go test ./...` in `[workspace]/web` ended with exit 0"}, []string{nothing}},
		"same folder":         {[]string{ranIn("/api", "go test ./...", 1), ranIn("/api/", "go test ./...", 0)}, []string{nothing}, nil},
		"old failure":         {many("go test ./p%d", 1, ranIn("", "go test ./billing", 1)), []string{"Open: `go test ./billing`", "Open: `go test ./p0`"}, []string{nothing, "Check, step 1:"}},
		"old failure cleared": {many("go test ./p%d", 0, ranIn("", "go test ./billing", 1), ranIn("", "go test ./billing", 0)), []string{nothing}, nil},
		"ten events":          {many("echo %d", 0), []string{"Command, step 3:", "- 2 earlier message(s) and event(s)"}, []string{"Command, step 2:"}},
		"many open": {many("./deploy.sh %d", 1, many("go test ./q%d", 1)...),
			[]string{"Open: `go test ./q0`", "(step 12), with no later result for it\n- Open: `./deploy.sh 4`", "Open: `./deploy.sh 11`", "Open: 4 older"}, []string{"Open: `./deploy.sh 3`"}},
		"many checks": {many("go test ./r%d", 1, many("go test ./q%d", 1)...), []string{"Open: `go test ./r11`", "Open: `go test ./q4`", "Open: 4 older"}, []string{"Open: `go test ./q3`"}},
		"answers":     {[]string{ranIn("", "grep -rn x .", 1), ranIn("", "/usr/bin/rg 'a|b' >o", 1), ranIn("", "git grep x", 1), ranIn("", "git diff --exit-code", 1), ranIn("", "diff a b", 1), ranIn("", "test -f a", 1), ranIn("", "which a", 1), ranIn("", "grep "+strings.Repeat("'long' ", 40), 1)}, []string{nothing, "Command, step 1: `grep -rn x .` in `[workspace]`: exit 1"}, nil},
		"not answers": {[]string{ranIn("", "grep x nofile", 2), ranIn("", "git push", 1), ranIn("", "test -f a && ./x", 1), ranIn("", "go test ./...", 1)}, []string{"Open: `grep x nofile`", "Open: `git push`", "Open: `test -f a", "Open: `go test"}, nil},
		"tool arguments": {[]string{called("go test ./a", "/home/alex/app", 1), called("go test ./b", "/home/alex/app", 0), called("go vet", "/home/alex/app/x", 1), called("go vet", "/home/alex/app/y", 0), called("go vet ./c", "/home/alex/app", 1), called("go vet ./c", "/home/alex/app", 0)},
			[]string{"Open: `go test ./a` in `[workspace]` failed", "Open: `go vet` in `[workspace]/x` failed"}, []string{"Open: `go vet ./c`"}},
		"unknown commands":    {[]string{called("", "", 1), called("", "", 0)}, []string{"Open: `unknown command` failed: exit 1 (step 1)"}, []string{nothing}},
		"masked commands":     {[]string{ranIn("", "go test -token=aB3dEf6hJk9mNp2q", 1), ranIn("", "go test -token=zY8xWv5uTs2rQp7o", 0)}, []string{"failed: exit 1 (step 1)"}, []string{nothing}},
		"long cleared":        {[]string{ranIn("", long+"-run A", 1), ranIn("", long+"-run A", 0)}, []string{nothing}, nil},
		"long, others":        {[]string{ranIn("", long+"-run A", 1), ranIn("", long+"-run B", 0)}, []string{"failed: exit 1 (step 1)"}, []string{nothing}},
		"command list":        {[]string{ranIn("", "cd api && go test ./...", 1)}, []string{"Open: `cd api && go test ./...` in `[workspace]` failed: exit 1 (step 1)"}, []string{nothing}},
		"folder outside":      {[]string{step("RUN_COMMAND", stamp(1), `"runCommand":{"commandLine":"go vet","cwd":"/acme","exitCode":1}`)}, []string{"`go vet` in a folder outside the recorded workspace failed"}, []string{"acme"}},
		"tool failure":        {[]string{step("VIEW_FILE", stamp(1), `"error":{"shortError":"no such file"}`)}, []string{"Open: VIEW_FILE: no such file (step 1)"}, []string{nothing}},
		"edits after a check": {[]string{edit, ranIn("", "go test ./...", 0), edit, edit}, []string{"Not checked: 2 edit(s) came after"}, []string{"what the last check covered"}},
	} {
		out := handoffOf(t, false, "", append([]string{asks("Go")}, append(tc.steps, replies("Done"))...)...)
		// The request took step 1.
		out = regexp.MustCompile(`step \d+`).ReplaceAllStringFunc(out, func(s string) string {
			var n int
			_, _ = fmt.Sscanf(s, "step %d", &n)
			return fmt.Sprintf("step %d", n-1)
		})
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q:\n%s", name, want, out)
			}
		}
		for _, bad := range tc.never {
			if strings.Contains(out, bad) {
				t.Errorf("%s: has %q:\n%s", name, bad, out)
			}
		}
	}
}

func TestHandoffExcerptsLeaveOutThinkingAndAttachments(t *testing.T) {
	out := handoffOf(t, true, "",
		step("USER_INPUT", stamp(1), `"userInput":{"userResponse":"Review this draft","items":[{"item":{"textBlock":{"label":"editor","content":"EDITORTEXT"}}}],"media":[{"mimeType":"image/png","uri":"file:///home/alex/app/MEDIA.png"}]}`),
		step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"response":"I read it","thinking":"THOUGHT","media":[{"mimeType":"image/png","uri":"file:///home/alex/app/MEDIA.png"}]}`),
		runs("ls", "OUTPUT", `,"exitCode":0`))
	for _, want := range []string{"Review this draft\n```", "Response\nI read it", "OUTPUT"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"EDITORTEXT", "THOUGHT", "MEDIA"} {
		if strings.Contains(out, bad) {
			t.Errorf("excerpts have %q:\n%s", bad, out)
		}
	}
}

func TestHandoffDropsWholeCodeBlocks(t *testing.T) {
	for text, want := range map[string]string{
		"See:\n```text\nprinted ``` as a mark\nLOG\n```\nFix it.":    "See:\n[code block left out]\nFix it.",
		"See: ```\nprinted ``` as a mark\nLOG\n```\nFix it.":         "See: [code block left out]\nFix it.",
		"Run ```LOG``` and ~~~LOG~~~ now.":                           "Run [code block left out] and [code block left out] now.",
		"````md\n```go\nLOG\n```\nLOG\n````\nFix it.\n```\nLOG\n```": "[code block left out]\nFix it.\n[code block left out]",
		"```\nLOG\n~~~\nLOG\n`````  \nFix it.":                       "[code block left out]\nFix it.",
		// Without a mark that can be the end, or with several.
		"See:\n```\nLOG ``` a\nLOG":                    "See:\n[code block without a clear end left out, with the rest of the message]",
		"> ```\n> LOG ```\n> LOG\n> ```\nFix it.":      "> [text left out: a code block without a clear end]\nFix it.",
		"```\nLOG\nLOG```\nFix\n```\nLOG\n```\nThanks": "[text left out: a code block without a clear end]\nThanks",
		"```\nLOG\nLOG```\nFix it.":                    "[code block left out]\nFix it.",
		"```\nLOG\n``` fix it":                         "[code block left out] fix it",
		"~~~text title=~~~incident\nLOG\n~~~\nFix it.": "[text left out: a code block without a clear end]\nFix it.",
		"~~~text title=~~~\nLOG\n~~~\nFix it.":         "[text left out: a code block without a clear end]\nFix it.",
		"```npm test``` fails":                         "[code block left out] fails",
		"```npm test``` fails\n```\nLOG\n```\nFix it.": "[text left out: a code block without a clear end]\nFix it.",
	} {
		if got, _ := dropCode(text); got != want {
			t.Errorf("%q\n got %q\nwant %q", text, got, want)
		}
	}
}

func TestHandoffSameFileInTwoWorkspaces(t *testing.T) {
	edit := func(folder string) string {
		return step("CODE_ACTION", stamp(1), `"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":"file://`+folder+`/src/a.go","workspaceUrisToRelativePaths":{"file://`+folder+`":"src/a.go"}}}},"actionResult":{"edit":{}}}`)
	}
	out := handoffOf(t, false, "", edit("/home/alex/app"), edit("/home/alex/admin"), edit("/home/alex/app"))
	for _, want := range []string{"- `[workspace]/src/a.go`: step 2\n", "- `[workspace 2]/src/a.go`: step 1, step 3\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
}

// A workspace opened through a link has edits under the folder it leads to.
func TestHandoffWorkspaceThroughLink(t *testing.T) {
	edit := func(name string) string {
		return step("CODE_ACTION", stamp(1), `"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":"file:///mnt/alexzz/app/src/`+name+`","workspaceUrisToRelativePaths":{"file:///home/alex/app":"src/`+name+`"}}}},"actionResult":{"edit":{}}}`)
	}
	out := handoffOf(t, false, "", edit("a.go"), edit("b.go"))
	if !strings.Contains(out, "- `src/a.go`: step 1\n- `src/b.go`: step 2\n") || strings.Contains(out, "alexzz") {
		t.Errorf("files: %s", out)
	}
}

func TestHandoffExcerptsOfOpenWork(t *testing.T) {
	steps := []string{step("GREP_SEARCH", stamp(1), `"error":{"shortError":"stopped"},"grepSearch":{"query":"feed","results":[{"relativePath":"zoo/k.go","content":"feed(walrus)","lineNumber":41}]}`), runs("go test ./old", "OLDOUTPUT", `,"exitCode":1`)}
	for i := range 11 {
		steps = append(steps, runs(fmt.Sprintf("go test ./p%d", i), "", `,"exitCode":1`))
	}
	out := handoffOf(t, true, "", steps...)
	for _, want := range []string{"42: feed(walrus)", "OLDOUTPUT"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
}
