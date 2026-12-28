package mcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// borders stand directly before a word, though each ends in a letter or a digit:
// escapes as JSON, source code and shells write them, and terminal codes.
var borders = map[string]string{
	"line break":         `\n`,
	"carriage return":    `\r`,
	"tab":                `\t`,
	"both":               `\r\n`,
	"form feed":          `\f`,
	"hex":                `\x0a`,
	"unicode":            `\u000a`,
	"octal":              `\012`,
	"zero":               `\0`,
	"in JSON":            `\\n`,
	"in JSON twice":      `\\\\n`,
	"colour":             "\x1b[31m",
	"reset":              "\x1b[m",
	"rgb":                "\x1b[38;2;1;22;133m",
	"underline style":    "\x1b[4:3m",
	"clear line":         "\x1b[K",
	"clear screen":       "\x1b[2J",
	"cursor":             "\x1b[12;40H",
	"private mode":       "\x1b[?25l",
	"cursor shape":       "\x1b[2 q",
	"one-byte start":     "\u009b1m",
	"character set":      "\x1b(B",
	"restore cursor":     "\x1b8",
	"written colour":     `\u001b[31m`,
	"written upper case": `\u001B[1;31m`,
	"written clear":      `\u001b[K`,
	"written hex":        `\x1b[0m`,
	"written octal":      `\033[0m`,
	"written for printf": `\0033[0m`,
	"written short":      `\e[0m`,
	"written in JSON":    `\\u001b[36m`,
	"break and colour":   `\n\u001b[32m`,
	"colour and break":   "\x1b[0m\\n",
	"full reset":         "\x1bc",
	"next line":          "\x1bE",
	"written for bash":   `\E[31m`,
	"short octal colour": `\33[1;31m`,
	"short octal":        `\12`,
	"written for Rust":   `\u{1b}[31m`,
	"written for Perl":   `\x{1b}[31m`,
	"shown by cat":       `^[[31m`,
	"syslog colour":      `#033[31m`,
	"syslog break":       `#012`,
	"encoded break":      `%5Cn`,
	"encoded code":       `%1B%5B31m`,
}

// signs are borders too when JSON writes them as escapes.
var signs = map[string]string{
	"ampersand":          `\u0026`,
	"less than":          `\u003c`,
	"greater than":       `\u003e`,
	"greater, capitals":  `\u003E`,
	"apostrophe":         `\u0027`,
	"quote":              `\u0022`,
	"slash":              `\u002f`,
	"equals":             `\u003d`,
	"at sign":            `\u0040`,
	"bracket":            `\u005b`,
	"backquote":          `\u0060`,
	"brace":              `\u007b`,
	"no-break space":     `\u00a0`,
	"line separator":     `\u2028`,
	"kanji":              `\u65e5`,
	"hex quote":          `\x22`,
	"hex ampersand":      `\x26`,
	"hex letter":         `\xc3\xa9`,
	"ampersand in JSON":  `\\u0026`,
	"in JSON three deep": `\\\\u003c`,
	"encoded ampersand":  `%5Cu0026`,
}

func init() { maps.Copy(borders, signs) }

// wordKeys has a key for each pattern that begins at the start of a word. "%s"
// stands for the part that must not show.
var wordKeys = map[string]struct{ text, secret string }{
	"jwt":           {"ey" + "J%s." + fill, fill},
	"stripe":        {"s" + "k_live_%s", fill},
	"stripe limits": {"r" + "k_test_%s", fill},
	"openai":        {"s" + "k-%s", fill},
	"anthropic":     {"s" + "k-ant-%s", fill},
	"github":        {"gh" + "p_%s", fill},
	"github app":    {"gh" + "s_%s", fill},
	"github new":    {"github" + "_pat_%s", fill},
	"gitlab":        {"gl" + "pat-%s", fill},
	"slack":         {"xo" + "xb-%s", fill},
	"slack app":     {"xa" + "pp-%s", fill},
	"aws":           {"AK" + "IA%s", "ABCDEFGHIJKLMNOP"},
	"aws session":   {"AS" + "IA%s", "ABCDEFGHIJKLMNOP"},
	"google":        {"AI" + "za%s", fill},
	"google access": {"ya" + "29.%s", fill},
	"google client": {"GOC" + "SPX-%s", fill},
	"google again":  {"1/" + "/0%s", fill},
	"npm":           {"np" + "m_%s", fill},
	"pypi":          {"py" + "pi-%s", fill},
	"hugging face":  {"h" + "f_%s", fill},
	"sendgrid":      {"S" + "G.%s." + fill, fill},
	"webhook":       {"wh" + "sec_%s", fill},
	"vault":         {"hv" + "s.%s", fill},
	"digitalocean":  {"do" + "p_v1_%s", strings.Repeat("0a1b2c3d", 5)},
	"tailscale":     {"ts" + "key-%s", fill},
	"grafana":       {"gl" + "sa_%s", fill},
	"shopify":       {"shp" + "at_%s", strings.Repeat("0a1b2c3d", 5)},
	"linear":        {"lin" + "_api_%s", fill},
	"age":           {"AGE-SECRET" + "-KEY-1%s", strings.Repeat("A1B2C3D4", 5)},
	"telegram":      {"1234567890:" + "AA%s", fill},
	"other vendor":  {"abcdefghijkl_%s", fill},
	"cookie":        {"Cookie: sid=%s", fakeValue},
	"authorization": {"Authorization: Custom-1 %s", fakeValue},
	"digest":        {`Proxy-Authorization: Digest username="u", response="%s"`, fakeValue},
	"bearer":        {"Bearer %s", fakeValue},
	"bearer plus":   {"Bearer+%s==", "ABCDEF0123456789"},
	"variable":      {"REGION_NAME=%s", fakeValue},
	"quoted":        {`REGION_NAME='%s'`, fakeValue},
	"password":      {"password=%s", fakeValue},
	"token prose":   {"token is %s", "0f9a8b7c-1234-4abc-8def-0123456789ab"},
	"uuid key":      {"key `%s`", "0f9a8b7c-1234-4abc-8def-0123456789ab"},
	"curl":          {"curl -s -" + "u me:%s", fakeValue},
	"sshpass":       {"sshpass -p %s", fakeValue},
	"url password":  {"postgres://app:%s@db/app", fakeValue},
	"slack webhook": {"https://hooks.slack." + "com/services/T0/B0/%s", fill},
}

// The end of a terminal hyperlink is ESC and a backslash, with nothing after the sign.
func TestAWordAfterATerminalHyperlinkIsRead(t *testing.T) {
	const link = "\x1b]8;;https://example.com/\x1b\\"
	for text, want := range map[string]string{
		link + "keys.go" + "\x1b]8;;\x1b\\":      "keys.go",
		"\x1b\\token.txt":                        "token.txt",
		link + "API_TOKEN=made-up-value-1234567": "API_TOKEN=[REDACTED]",
	} {
		if got := redactText(text); !strings.Contains(got, want) || strings.Contains(got, "made-up-value") {
			t.Errorf("redactText(%q) = %q, want it to hold %q", text, got, want)
		}
	}
}

func TestKeyAfterBorder(t *testing.T) {
	for borderName, border := range borders {
		for name, key := range wordKeys {
			for _, before := range []string{"", "done", `{"out":"it's`, "MODE=fast"} {
				if _, ok := signs[borderName]; ok && before == "MODE=fast" {
					continue // the value goes on, as over a plain "&"
				}
				text := before + border + fmt.Sprintf(key.text, key.secret)
				got := redactText(text)
				if strings.Contains(got, key.secret) {
					t.Errorf("%s, %s: shown in %q", borderName, name, got)
				}
				if before != "MODE=fast" && !strings.HasPrefix(got, before+border) {
					t.Errorf("%s, %s: the border is gone: %q", borderName, name, got)
				}
				if again := redactText(got); again != got {
					t.Errorf("%s, %s: not idempotent:\n%q\n%q", borderName, name, got, again)
				}
			}
		}
	}
}

// What is hidden after a space is hidden after a border too.
func TestSecretAfterBorderIsHiddenAsAfterSpace(t *testing.T) {
	for name, c := range secretCases {
		if strings.Contains(redactText("out: "+c.text), c.secret) {
			continue // only at the start of a line
		}
		for borderName, border := range borders {
			if got := redactText("out:" + border + c.text); strings.Contains(got, c.secret) {
				t.Errorf("%s, %s: shown in %q", borderName, name, got)
			}
		}
	}
}

// A name whose first letter follows a backslash reads as an escape too.
func TestNameBehindBackslashStaysHidden(t *testing.T) {
	for _, name := range []string{"token", "nats_password", "refresh_token", "bot_token", "access_token", "x1b_token"} {
		for _, value := range []string{fakeValue, "key-" + fakeValue} { // "key" after \t can start one
			if got := redactText(`run \` + name + "=" + value); strings.Contains(got, fakeValue) {
				t.Errorf("shown: %q", got)
			}
		}
	}
}

func TestOrdinaryTextAfterBorderStays(t *testing.T) {
	for _, border := range borders {
		for _, text := range []string{
			"skills and tasks", "sk-learn is a package", "keys: 3", "nothing", "token", "tokens: 12", "bearer of news",
			"cookie", "curl https://x.example", "commit 7fdc3005334abae495e90947b1f210ec3b3df870",
			"test_renders_a_transcript_with_several_steps", "PATH=$PATH make", "asia-east1", "password: string",
		} {
			for _, whole := range []string{border + text, `fmt.Print("` + border + text + `")`} {
				if got := redactText(whole); got != whole {
					t.Errorf("changed ordinary text\n in: %q\nout: %q", whole, got)
				}
			}
		}
	}
}

// A name behind a border that shows only once it is decoded hides its whole value.
func TestEncodedNameAfterBorder(t *testing.T) {
	for _, border := range []string{`\n`, "\x1b[31m", `%5Cn`} {
		if got := redactText(border + "REGION%5FNAME=one%2Ctwo"); strings.Contains(got, "two") {
			t.Errorf("%q: shown in %q", border, got)
		}
	}
}

// A signature in an address is hidden after an "&" that JSON writes as an escape.
func TestSignatureAfterWrittenAmpersand(t *testing.T) {
	for _, and := range []string{`\u0026`, `\\u0026`, `\u003f`, `\u003F`, `\x26`} {
		for _, name := range []string{"sig", "X-Amz-Signature", "code"} {
			text := `{"url":"https://x.example/a?b=1` + and + name + "=" + fakeValue + and + `page=2"}`
			if got := redactText(text); strings.Contains(got, fakeValue) || !strings.Contains(got, "page=2") {
				t.Errorf("got %q", got)
			}
		}
	}
}

// The rules for whole lines hold behind a terminal code too: a value on the lines
// below its name, and a run of assignments, where a value can hold blanks.
func TestLineRulesAfterTerminalCode(t *testing.T) {
	for _, code := range []string{"\x1b[31m", "\x1b[1m\x1b[K"} {
		for _, text := range []string{
			code + "password: |\n  walrus74\n  otter83\nport: 1",
			"db:\n  " + code + "password: |-\n    walrus74\n    otter83\n  port: 1",
			code + "AREA_NAME=one walrus74\n" + code + "ZONE_NAME=two otter83\n" + code + "SIZE_NAME=3",
		} {
			if got := redactText(text); strings.Contains(got, "walrus74") || strings.Contains(got, "otter83") {
				t.Errorf("shown: %q", got)
			}
		}
	}
}

// A run of assignments with lower-case names is hidden behind a terminal code at the
// start of each line as it is without the codes.
func TestColouredAssignmentsAreHidden(t *testing.T) {
	for _, code := range []string{"", "\x1b[31m", "\x1b[1m\x1b[K", "\x1b[32m+\x1b[m\x1b[32m", "  \x1b(B", "\x1b[31m-", "\x1b[32m+", "\x1b[1m  ", "\u009b1m", `\u001b[31m`, `^[[31m`} {
		for _, names := range [][]string{{"MODE", "region", "ZONE"}, {"mode", "region", "zone"}, {"export mode", "export region", "export zone"}, {"MODE", "region_token", "zone"}} {
			text := code + names[0] + "=fast\n" + code + names[1] + "=europe west walrus74\n" + code + names[2] + "=west otter83\x1b[m"
			got := redactText(text)
			if strings.Contains(got, "walrus74") || strings.Contains(got, "otter83") || !strings.HasPrefix(got, code+names[0]+"=[REDACTED]\n"+code) {
				t.Errorf("%q: got %q", text, got)
			}
			message, _ := json.Marshal(text)
			root, dir := emptyRoot(t)
			write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", step("USER_INPUT", stamp(1), `"userInput":{"userResponse":`+string(message)+`}`)), day(1))
			c := connect(t, root)
			shown, _ := c.call("get_session", map[string]any{"session_id": idNew})
			var found searchOutput
			c.decode("search_sessions", map[string]any{"query": "walrus74"}, &found)
			if strings.Contains(shown, "walrus74") || len(found.Sessions) != 0 {
				t.Errorf("%q: found %d in %s", text, len(found.Sessions), shown)
			}
		}
		for _, text := range []string{"mode=fast\n" + code + "region=europe west", code + "a = 1\n" + code + "b = 2\n" + code + "c = 3", code + "one\n" + code + "x=y\n" + code + "two"} {
			if got := redactText(text); got != text {
				t.Errorf("changed %q to %q", text, got)
			}
		}
	}
}

// In a coloured list of variables, a quoted value over several lines stays hidden to its
// end. The list is what git diff --color prints for a changed .env file.
func TestQuotedValueInColouredListIsHidden(t *testing.T) {
	const added = "\x1b[32m+\x1b[m\x1b[32m"
	diff := "\x1b[1m--- a/.env\x1b[m\n\x1b[1m+++ b/.env\x1b[m\n\x1b[36m@@ -1 +1,6 @@\x1b[m\n\x1b[31m-SIZE=1\x1b[m\n" +
		added + "MODE=fast\x1b[m\n" + added + "REGION=west\x1b[m\n" + added + "DB_NOTE=\"walrus one\x1b[m\n" +
		added + "walrus two\x1b[m\n" + added + "walrus three\"\x1b[m\n" + added + "ZONE=q\x1b[m\n"
	for _, text := range []string{diff, "\x1b[31mCONFIG='north\n\x1b[31mregion=europe\n\x1b[31mmode=fast\nwalrus74'"} {
		message, _ := json.Marshal(text)
		root, dir := emptyRoot(t)
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", step("USER_INPUT", stamp(1), `"userInput":{"userResponse":`+string(message)+`}`)), day(1))
		c := connect(t, root)
		shown, _ := c.call("get_session", map[string]any{"session_id": idNew})
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": "walrus"}, &found)
		if strings.Contains(shown, "walrus") || len(found.Sessions) != 0 {
			t.Errorf("found %d in %q", len(found.Sessions), shown)
		}
	}
}

// A text without borders or escapes needs no record of its lines, however many it has.
func TestShortLinesTakeLittleMemory(t *testing.T) {
	text := "Bearer+reference text\n" + strings.Repeat("ok\n", 200_000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	redactText(text)
	runtime.ReadMemStats(&after)
	if times := (after.TotalAlloc - before.TotalAlloc) / uint64(len(text)); times > 40 {
		t.Errorf("allocated %d bytes for each byte", times)
	}
}

// The second look, at the text with marks for the borders, judges only the lines that
// differ, and what the two looks hide is what they hide without that.
func TestSecondLookPassesOverTheSameLines(t *testing.T) {
	plain := "see password=" + fakeValue + "\nsee AREA_NAME='one\ntwo' and more\n"
	for text, judged := range map[string]int{
		plain + "\x1b[31mtoken=" + fakeValue + "\n" + plain:                1,
		plain + `\npassword="` + "one\n" + plain:                           1, // up to the next quote
		"\x1b[31mAREA_NAME=a b\nZONE_NAME=c walrus\nSIZE_NAME=d\n" + plain: 3, // now a run of three
	} {
		written := tracked(text)
		written.pieces = []piece{}
		written.redact(nil)
		bordered := withBorders(tracked(text))[0]
		bordered.pieces = []piece{}
		all := bordered
		bordered.redact(written.pieces)
		all.redact(nil)
		if len(bordered.pieces) != judged || len(all.pieces) <= judged {
			t.Errorf("%q: judged %d of %d pieces, want %d", text, len(bordered.pieces), len(all.pieces), judged)
		}
		if got, want := union(append(written.hidden, bordered.hidden...)), union(append(written.hidden, all.hidden...)); !slices.Equal(got, want) {
			t.Errorf("%q:\n got %v\nwant %v", text, got, want)
		}
	}
}

// A value goes on over a sign that is written as an escape, also behind a border.
func TestValueGoesOnOverWrittenSign(t *testing.T) {
	for _, sign := range signs {
		for _, name := range []string{"REGION_NAME=", "password="} {
			if got := redactText(`\n` + name + "one" + sign + "key-" + fakeValue); strings.Contains(got, fakeValue) {
				t.Errorf("shown: %q", got)
			}
		}
	}
}

// Only "&" opens a parameter: "code=" after another sign is ordinary text.
func TestParameterNameAfterOtherSignStays(t *testing.T) {
	for _, sign := range []string{`\u002f`, `\\u002F`, `\u0022`, `\u0020`, `\u65e5`} {
		text := `{"url":"https://x.example/f?path=docs` + sign + `code=walrus"}`
		if got := redactText(text); got != text {
			t.Errorf("changed %q to %q", text, got)
		}
	}
}

// A letter, a digit or "_" that is written as an escape is part of the word.
func TestWrittenLetterIsNoBorder(t *testing.T) {
	for _, code := range []string{"0030", "0039", "0041", "005a", "005A", "005f", "0061", "007a"} {
		for _, letter := range []string{`\u` + code, `\x` + code[2:]} {
			if withBorders(passage{text: letter + "s" + "k-" + fill}) != nil {
				t.Errorf("%s is a border", letter)
			}
		}
	}
}

// The escape is no part of the value in front of it.
func TestValueBeforeEscapeIsJudgedWithoutIt(t *testing.T) {
	for _, text := range []string{`self.token = None\nself.token = None`, `self.token = None\\nself.token = None`} {
		if got := redactText(text); got != text {
			t.Errorf("changed %q to %q", text, got)
		}
	}
}

// The tools show no part of a key after a border, wherever a page or a title
// cuts the text.
func TestToolsHideKeysAfterBorders(t *testing.T) {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	secret := strings.Repeat("Qz7Wx9", 6)
	var steps []string
	for _, border := range []string{`\n`, `\\n`, `\u001b[31m`, "\x1b[31m", "\x1b[K"} {
		for pad := 100; pad < 165; pad += 7 {
			text := quote("walrus " + strings.Repeat("a ", pad/2) + "x" + border + "s" + "k-" + secret + " end")
			args := quote(`{"CommandLine":` + text + `}`)
			steps = append(steps,
				step("USER_INPUT", stamp(3), `"userInput":{"userResponse":`+text+`}`),
				step("RUN_COMMAND", stamp(3), `"runCommand":{"commandLine":`+text+`,"exitCode":1,"combinedOutput":{"full":`+text+`}}`),
				step("PLANNER_RESPONSE", stamp(3), `"plannerResponse":{"response":`+text+`,"toolCalls":[{"id":"c","name":"run_command","argumentsJson":`+args+`}]}`))
		}
	}
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/work/alpha", "Gemini Pro", stamp(3), "", steps...), day(3))
	c := connect(t, root)
	check := func(what, text string) {
		t.Helper()
		for i := 0; i+6 <= len(secret); i += 6 {
			if at := strings.Index(text, secret[i:i+6]); at >= 0 {
				t.Fatalf("%s shows a key: %q", what, text[max(0, at-60):at+6])
			}
		}
	}
	for tool, args := range map[string]map[string]any{
		"list_sessions":   nil,
		"search_sessions": {"query": "walrus", "matches_per_session": 20},
		"get_tool_calls":  {"session_id": idNew, "include_results": true, "max_chars": 20000},
	} {
		text, failed := c.call(tool, args)
		if failed {
			t.Fatalf("%s failed: %s", tool, text)
		}
		check(tool, text)
	}
	if text, _ := c.call("search_sessions", map[string]any{"query": secret[:12]}); strings.Contains(text, idNew) {
		t.Errorf("a search confirms a hidden key: %s", text)
	}
	next := regexp.MustCompile(`start_step=(\d+)(?:, step_offset=(\d+))?\n$`)
	args := map[string]any{"session_id": idNew, "max_chars": 300}
	for pages := 0; ; pages++ {
		text, failed := c.call("get_session", args)
		if failed {
			t.Fatal(text)
		}
		check("get_session", text)
		m := next.FindStringSubmatch(text)
		if m == nil {
			if pages < len(steps)/2 {
				t.Errorf("only %d pages", pages)
			}
			break
		}
		start, _ := strconv.Atoi(m[1])
		offset, _ := strconv.Atoi("0" + m[2])
		args["start_step"], args["step_offset"] = start, offset
	}
	store := NewStore([]string{root})
	found, _ := store.Find(idNew)
	shown, _, err := store.Read(t.Context(), found[0], 0, 0)
	if err != nil || strings.Count(shown, redacted) < len(steps) {
		t.Fatalf("show: %v, %d markers for %d steps", err, strings.Count(shown, redacted), len(steps))
	}
	check("show", shown)
	b, err := store.Brief(t.Context(), found[0])
	if err != nil {
		t.Fatal(err)
	}
	brief, _ := json.Marshal(b)
	check("brief", string(brief))
}

// Long runs of what a border is made of are read in one pass.
func TestRunsOfBordersTakeLinearTime(t *testing.T) {
	for _, piece := range []string{`\`, "\x1b", "\x1b[", `\u001b[`, "\x1b[1;", `\n`, "\\nA", "\u009b", `\u0026`, `\u0026key`} {
		start := time.Now()
		redactText(strings.Repeat(piece, 100_000/len(piece)))
		if spent := time.Since(start); spent > 5*time.Second {
			t.Errorf("%q took %s", piece, spent)
		}
	}
}
