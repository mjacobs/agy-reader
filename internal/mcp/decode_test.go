package mcp

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
)

// escapeAll writes every byte of s as an escape, times times over.
func escapeAll(s string, times int) string {
	for range times {
		var b strings.Builder
		for i := range len(s) {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
		s = b.String()
	}
	return s
}

// readings is text as written and as someone reads it after decoding it.
func readings(text string) []string {
	text = strings.ReplaceAll(text, `\_`, "_") // a link's label escapes it
	out := []string{text}
	for hasEscape(text) {
		p, _ := decodeOnce(tracked(text), false)
		text = p.text
		out = append(out, text)
	}
	return out
}

// A token in an attachment's address is hidden in the link's label and in the
// address, however the address encodes it.
func TestEncodedTokenInAttachmentAddress(t *testing.T) {
	tokens := map[string]string{
		"underscore":            strings.Replace(fakeGH, "_", "%5F", 1),
		"lower-case hex":        strings.Replace(fakeGH, "_", "%5f", 1),
		"underscore twice":      strings.Replace(fakeGH, "_", "%255F", 1),
		"underscore four times": strings.Replace(fakeGH, "_", "%2525255F", 1),
		"digits of the escape":  strings.Replace(fakeGH, "_", "%%35%46", 1),
		"first letter":          "%67" + fakeGH[1:],
		"in the middle":         fakeGH[:12] + escapeAll(fakeGH[12:14], 1) + fakeGH[14:],
		"every character":       escapeAll(fakeGH, 1),
		"every character twice": escapeAll(fakeGH, 2),
		"after an escape":       "%20" + fakeGH,
	}
	addresses := map[string]string{
		"https query":  "https://host.example/f?t=%s",
		"https alone":  "https://host.example?t=%s",
		"https path":   "https://host.example/a/%s",
		"file":         "file:///fixture/%s",
		"file on host": "file://localhost/fixture/%s.png",
		"plain path":   "/fixture/%s",
		"broken":       "https://host.example/%%zz/%s%%5",
	}
	for _, field := range []string{"uri", "sourceUri"} {
		for where, address := range addresses {
			for how, token := range tokens {
				t.Run(field+"/"+where+"/"+how, func(t *testing.T) {
					address := fmt.Sprintf(address, token)
					root, dir := emptyRoot(t)
					call := step("GENERIC", stamp(1), "")
					call = strings.Replace(call, `"metadata":{`, fmt.Sprintf(`"metadata":{"toolCall":{"id":"a","name":"open","argumentsJson":%q},`, fmt.Sprintf(`{"address":%q}`, address)), 1)
					write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{field: address}), call), day(1))
					c := connect(t, root)
					for tool, args := range map[string]map[string]any{
						"get_session":     {"session_id": idNew},
						"get_tool_calls":  {"session_id": idNew, "include_results": true},
						"search_sessions": {"query": "attached"},
					} {
						text, failed := c.call(tool, args)
						if failed {
							t.Fatalf("%s failed: %s", tool, text)
						}
						for _, reading := range readings(text) {
							if strings.Contains(reading, fill[:12]) || strings.Contains(reading, fill[len(fill)-12:]) {
								t.Errorf("%s shows the token: %s", tool, text)
								break
							}
						}
					}
					for _, query := range []string{fakeGH, fakeGH[:12], token} {
						var found searchOutput
						c.decode("search_sessions", map[string]any{"query": query}, &found)
						if len(found.Sessions) != 0 {
							t.Errorf("search confirms %q: %+v", query, found)
						}
					}
				})
			}
		}
	}
}

// A secret in one part of an attachment's address leaves the file name as it is
// without the secret, in the link's label, in its target and for a search.
func TestSecretInAddressKeepsTheFileName(t *testing.T) {
	encoded := strings.Replace(fakeGH, "_", "%5F", 1)
	for _, c := range []struct{ field, address, name string }{
		{"sourceUri", "file:///fixture/%s/final%%20report.pdf", "final report.pdf"},
		{"sourceUri", "file:///fixture/%s/100%%2525.pdf", "100%25.pdf"},
		{"uri", "file://localhost/fixture/%s/final%%20report.pdf", "final report.pdf"},
		{"uri", "https://host.example/%s/final%%20report.pdf", "final report.pdf"},
		{"uri", "https://host.example/final%%20report.pdf?t=%s", "final report.pdf"},
		{"uri", "https://%s@host.example/final%%20report.pdf", "final report.pdf"},
		{"uri", "https://me:%s@host.example/final%%20report.pdf", "final report.pdf"},
		{"sourceUri", `file://C:\fixture\%s\final%%20report.pdf`, "final report.pdf"},
		// These are read as plain paths, so the escape is part of the name.
		{"uri", `file://C:\fixture\%s\final%%20report.pdf`, "final%20report.pdf"},
		{"uri", "file:///fixture/%s/final%%20report.pdf", "final%20report.pdf"},
		{"uri", "/fixture/%s/final%%20report.pdf", "final%20report.pdf"},
		{"sourceUri", "file:///fixture/a b/%s/final%%20report.pdf", "final%20report.pdf"},
	} {
		for _, token := range []string{encoded, fakeGH} {
			link := func(folder string) string {
				root, dir := emptyRoot(t)
				address := fmt.Sprintf(c.address, folder)
				write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{c.field: address})), day(1))
				client := connect(t, root)
				var found searchOutput
				client.decode("search_sessions", map[string]any{"query": `"` + c.name + `"`}, &found)
				if len(found.Sessions) != 1 {
					t.Errorf("%s: search misses %q", address, c.name)
				}
				text, _ := client.call("get_session", map[string]any{"session_id": idNew})
				_, line, _ := strings.Cut(text, ":** [")
				line, _, _ = strings.Cut(line, "\n")
				return line
			}
			got, want := link(token), link("walrus")
			if !strings.HasPrefix(got, c.name+"](") || strings.Contains(got, fill) {
				t.Errorf("%s: got [%s", c.address, got)
			}
			same := strings.NewReplacer("%5BREDACTED%5D", "walrus", redacted, "walrus")
			if got, want = same.Replace(got), same.Replace(want); got != want {
				t.Errorf("%s:\n got [%s\nwant [%s", c.address, got, want)
			}
		}
	}
}

// Search reads an attachment's name as its link shows it, also when the address
// escapes letters, and never confirms a word that is masked there.
func TestSearchReadsEscapedLettersInAttachmentNames(t *testing.T) {
	for _, c := range []struct{ address, name string }{
		{"https://host.example/a/%66inal%20report.pdf", "final report.pdf"},
		{"https://host.example/" + fakeGH + "/%66inal%20report.pdf", "final report.pdf"},
		{"https://host.example/a/fi%6eal%20r%65port%32.pdf", "final report2.pdf"},
		{"https://host.example/a/%46INAL.pdf", "FINAL.pdf"},
		{"https://host.example/a/%66%69%6E%61%6C", "final"},
		{"https://host.example/a/boo%E2%84%AA.pdf", "boo\u212a.pdf"}, // its lower case is an ASCII "k"
		{"file://localhost/fixture/%66inal%20report.pdf", "final report.pdf"},
	} {
		checkAttachment(t, c.address, c.name, false)
	}
	for _, address := range []string{
		"https://host.example/a/" + escapeAll(fakeGH, 1),
		"https://host.example/a/%67" + fakeGH[1:] + "%20walrus.pdf",
		"https://host.example/a/pass%77ord%3D" + fill,
	} {
		for _, word := range []string{fakeGH, fakeGH[4:16], fill, fill[len(fill)-12:]} {
			checkAttachment(t, address, word, true)
		}
	}
}

// The display name says how an address is read, also when part of it is hidden.
func TestSecretInAddressKeepsTheDisplayName(t *testing.T) {
	for display, want := range map[string]string{
		"final report.pdf":   "[final report.pdf](file:///fixture/%5BREDACTED%5D/final%20report.pdf)",
		"final%20report.pdf": "[final%20report.pdf](file:///fixture/%5BREDACTED%5D/final%2520report.pdf)",
	} {
		for _, field := range []string{"uri", "sourceUri"} {
			root, dir := emptyRoot(t)
			media := attachment(t, map[string]string{field: "file:///fixture/" + fakeGH + "/final%20report.pdf", "displayName": display})
			write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", media), day(1))
			if text, _ := connect(t, root).call("get_session", map[string]any{"session_id": idNew}); !strings.Contains(text, want) {
				t.Errorf("%s, %q: no %s in %s", field, display, want, text)
			}
		}
	}
}

// Text in an argument named "media" is withheld like any other text beside a
// secrets file or a command that prints the environment.
func TestMediaArgumentIsWithheld(t *testing.T) {
	const body = "plain words walrusvalue"
	for _, name := range []string{"media", "note"} {
		for _, action := range []string{`"path":"/w/.env"`, `"command":"env"`} {
			for _, value := range []string{`"` + body + `"`, `["` + body + `"]`, `[{"text":"` + body + `","displayName":"` + body + `"}]`, `{"text":"` + body + `"}`} {
				args := fmt.Sprintf(`{%s,%q:%s}`, action, name, value)
				root, dir := emptyRoot(t)
				planner := step("PLANNER_RESPONSE", stamp(1), fmt.Sprintf(`"plannerResponse":{"response":"Working.","toolCalls":[{"id":"a","name":"open","argumentsJson":%q}]}`, args))
				write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", planner), day(1))
				c := connect(t, root)
				text, _ := c.call("get_session", map[string]any{"session_id": idNew})
				calls, _ := c.call("get_tool_calls", map[string]any{"session_id": idNew})
				var found searchOutput
				c.decode("search_sessions", map[string]any{"query": "walrusvalue"}, &found)
				if strings.Contains(text+calls, "walrusvalue") || len(found.Sessions) != 0 {
					t.Errorf("%s: shown or found (%d)", args, len(found.Sessions))
				}
			}
		}
	}
}

// Only the secret goes: the address around it keeps its spelling.
func TestEncodedSecretsAreCutFromTheirText(t *testing.T) {
	token := strings.Replace(fakeGH, "_", "%5F", 1)
	for text, want := range map[string]string{
		"https://host.example/a%20b?t=" + token + "&p=%282%29":      "https://host.example/a%20b?t=[REDACTED]&p=%282%29",
		token + " and " + token:                                     "[REDACTED] and [REDACTED]",
		"%zz" + "%20" + token + "%5":                                "%zz%20[REDACTED]%5",
		fakeGH + " then a%20b":                                      "[REDACTED] then a%20b",
		"https://host.example/?api%5Fkey=" + fakeValue + "&p=%28":   "https://host.example/?api%5Fkey=[REDACTED]",
		"https%3A%2F%2Fme%3A" + fakeValue + "%40host.example%2F":    "https%3A%2F%2Fme%3A[REDACTED]%40host.example%2F",
		"Authorization%3A%20Bearer%20" + fakeValue:                  "Authorization%3A%20[REDACTED]",
		"token%0Ais%0A" + fakeValue + "1 a":                         "token%0Ais%0A[REDACTED] a",
		"a%3D1%0Aregion%3Dx%20" + fakeValue + "%0Ab%3D2":            "a%3D[REDACTED]%0Aregion%3D[REDACTED]%0Ab%3D[REDACTED]",
		escapeAll(fakePEM, 1) + "%20after":                          "[REDACTED]%20after",
		"password=" + fakeValue + "%2C" + fakeValue + " next%20one": "password=[REDACTED]", // hidden as written too
		// As written this is an access key id. Decoded, it is not.
		"%" + "AB" + "IA" + "0123456789ABCDEF": "%[REDACTED]",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
}

// A query writes the space after "Bearer" as "+", which a token can hold too.
func TestBearerTokenAfterPlus(t *testing.T) {
	for text, want := range map[string]string{
		"https://host.example/f?h=Bearer+" + fakeValue + "&p=1":      "https://host.example/f?h=Bearer+[REDACTED]&p=1",
		"https://host.example/f?h=bearer%2B" + fakeValue:             "https://host.example/f?h=bearer%2B[REDACTED]",
		"https://host.example/f?h=X%3A+Bearer+" + fakeValue + "%20a": "https://host.example/f?h=X%3A+Bearer+[REDACTED]%20a",
		"Bearer+" + fakeValue + "/KEY= a":                            "Bearer+[REDACTED] a",
		"Bearer++" + fakeValue + " a":                                "Bearer+[REDACTED] a",
		"Bearer+ " + fakeValue + " a":                                "Bearer+ [REDACTED] a",
		"Bearer +" + fakeValue + "+a/b== a":                          "Bearer [REDACTED] a",
		// What was hidden before the "+" counted stays hidden.
		"Bearer+some.words.Bearer " + fakeValue:   "Bearer+[REDACTED] [REDACTED]",
		"Bearer+some_words_api_key=" + fakeValue:  "Bearer+[REDACTED]api_key=[REDACTED]",
		"Bearer+some.words.MY_VALUE=" + fakeValue: "Bearer+[REDACTED].MY_VALUE=[REDACTED]",
		"Bearer+Authorization: a b":               "Bearer+Authorization: [REDACTED]",
		"Bearer+some/Authorization: a b":          "Bearer+[REDACTED]/Authorization: [REDACTED]",
		"Bearer+some.words.password: a%29b":       "Bearer+[REDACTED].password: [REDACTED]",
		// No token.
		"the bearer+holder of it": "the bearer+holder of it",
		"forbearer+" + fakeValue:  "forbearer+" + fakeValue,
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
	root, dir := emptyRoot(t)
	media := attachment(t, map[string]string{"uri": "https://host.example/f?h=Bearer+" + fakeValue})
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", media), day(1))
	c := connect(t, root)
	if text, _ := c.call("get_session", map[string]any{"session_id": idNew}); strings.Contains(text, fakeValue) {
		t.Error(text)
	}
	var found searchOutput
	c.decode("search_sessions", map[string]any{"query": fakeValue}, &found)
	if len(found.Sessions) != 0 {
		t.Errorf("search confirms the token: %+v", found)
	}
}

// A token of capital letters and digits that ends in one "=" reads like the name
// of an environment variable, whatever stands behind it.
func TestPaddedBearerTokenIsNotAName(t *testing.T) {
	const token = "ABCDEF01234567A"
	for text, want := range map[string]string{
		"https://host.example/f?h=Bearer+" + token + "=&p=1":                      "https://host.example/f?h=Bearer+[REDACTED]",
		"https://host.example/f?h=Bearer%2B" + token + "%3D&p=1":                  "https://host.example/f?h=Bearer%2B[REDACTED]",
		"https://host.example/f?h=Bearer+ab_cd." + token + "=&p=1":                "https://host.example/f?h=Bearer+[REDACTED]",
		"https://host.example/f?h=Bearer+" + token + "=&token=alpha&p=1":          "https://host.example/f?h=Bearer+[REDACTED]",
		"https://host.example/f?h=Bearer+" + token + "=#part":                     "https://host.example/f?h=Bearer+[REDACTED]",
		"https://host.example/f?h=Bearer+" + token + "=&flag x":                   "https://host.example/f?h=Bearer+[REDACTED] x",
		"https://host.example/Bearer+" + token + "=/next x":                       "https://host.example/Bearer+[REDACTED] x",
		"https://host.example/f?h=Bearer+" + token + "=%26p%3D1":                  "https://host.example/f?h=Bearer+[REDACTED]",
		`https://host.example/f?h=Bearer+` + token + `=\u0026p=1 x`:               "https://host.example/f?h=Bearer+[REDACTED] x",
		"<https://host.example/f?h=Bearer+" + token + "=> x":                      "<https://host.example/f?h=Bearer+[REDACTED] x",
		"[https://host.example/f?h=Bearer+" + token + "=] x":                      "[https://host.example/f?h=Bearer+[REDACTED]] x",
		"`https://host.example/f?h=Bearer+" + token + "=` x":                      "`https://host.example/f?h=Bearer+[REDACTED]` x",
		`{"a":"see https://host.example/f?h=Bearer+` + token + `="}`:              `{"a":"see https://host.example/f?h=Bearer+[REDACTED]"}`,
		`"https://host.example/f?h=Bearer+` + token + `=" x`:                      `"https://host.example/f?h=Bearer+[REDACTED]" x`,
		`"https://host.example/f?h=Bearer+` + token + `=", "p": "x"`:              `"https://host.example/f?h=Bearer+[REDACTED]p": "x"`,
		`\"https://host.example/f?h=Bearer+` + token + `=\" x`:                    `\"https://host.example/f?h=Bearer+[REDACTED]\" x`,
		"https://host.example/f?h=Bearer+" + token + "=/Bearer+" + token + "=/ x": "https://host.example/f?h=Bearer+[REDACTED] x",
		`Bearer+` + token + `=|a"Bearer+` + token + `=|" x`:                       `Bearer+[REDACTED]"Bearer+[REDACTED]" x`,
		"`https://host.example/a%20b?h=Bearer%2B" + token + "%3D` x":              "`https://host.example/a%20b?h=Bearer%2B[REDACTED]` x",
		"https://host.example/f?h=Bearer+" + token + "==&MY_VALUE=alpha":          "https://host.example/f?h=Bearer+[REDACTED]&MY_VALUE=[REDACTED]",
		// The rest of a longer value stays hidden.
		"SERVICE_URL=https://host.example/f?h=Bearer+" + token + "=&p=alpha x": "SERVICE_URL=[REDACTED] x",
		"see token=Bearer+abcdefghij0123A==:alpha more":                        "see token=[REDACTED] more",
		`curl -H "X-Token: Bearer+abcdefghij0123A==:alpha"`:                    `curl -H "X-Token: [REDACTED]"`,
		// These can be names, and the value behind them is hidden.
		`Bearer+some.words.MY_VALUE="alpha"`: "Bearer+[REDACTED].MY_VALUE=[REDACTED]",
		"Bearer+some.words.MY_VALUE=&alpha":  "Bearer+[REDACTED]",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
	// A value that holds many more tokens is read once.
	if got := redactText(strings.Repeat("Bearer+"+token+"=/", 20_000)); got != "Bearer+"+redacted {
		t.Errorf("a long run gives %d bytes", len(got))
	}
	checkAttachment(t, "https://host.example/f?h=Bearer+"+token+"=&p=1", token, true)
}

// checkAttachment looks for word in the transcript of a step with an attachment
// at address, and searches for it.
func checkAttachment(t *testing.T, address, word string, hide bool) {
	t.Helper()
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{"uri": address})), day(1))
	c := connect(t, root)
	text, _ := c.call("get_session", map[string]any{"session_id": idNew})
	var found searchOutput
	c.decode("search_sessions", map[string]any{"query": `"` + word + `"`}, &found)
	if strings.Contains(text, word) == hide || len(found.Sessions) == 1 == hide {
		t.Errorf("%s: found %d in %s", address, len(found.Sessions), text)
	}
}

// Withheld contents keep the names of their fields, but not those of environment
// variables.
func TestWithheldContentsHideEnvironmentNames(t *testing.T) {
	for _, path := range []string{"/w/.env", "/w/%2Eenv"} {
		args := fmt.Sprintf(`{"path":%q,"content":{"lines":{"walrus":"a"},"env":{"OTTER":{"b":"c"}},"client_secret":{"zebra":"d"}}}`, path)
		got, _ := redactArguments(args, false).(string)
		if !strings.Contains(got, "walrus") || strings.Contains(got, "OTTER") || strings.Contains(got, "zebra") {
			t.Errorf("%s: %s", path, got)
		}
	}
}

// A secrets file is known by its path however the path is encoded.
func TestEncodedPathOfSecretsFile(t *testing.T) {
	const body = "plain words walrusvalue"
	call := func(args string) string {
		return step("PLANNER_RESPONSE", stamp(1), fmt.Sprintf(`"plannerResponse":{"response":"Working.","toolCalls":[{"id":"a","name":"open","argumentsJson":%q}]}`, args))
	}
	tool := func(name, value string) string { return call(fmt.Sprintf(`{%q:%q,"note":%q}`, name, value, body)) }
	view := func(uri string) string {
		return step("VIEW_FILE", stamp(1), fmt.Sprintf(`"viewFile":{"absolutePathUri":%q,"content":%q}`, uri, body))
	}
	run := func(command string) string {
		return step("RUN_COMMAND", stamp(1), fmt.Sprintf(`"runCommand":{"commandLine":%q,"cwd":"/w","exitCode":0,"combinedOutput":{"full":%q}}`, command, body))
	}
	workspace := func(dir, file string) string {
		return call(fmt.Sprintf(`{"file":{"workspaceUrisToRelativePaths":{%q:%q}},"note":%q}`, dir, file, body))
	}
	for name, c := range map[string]struct {
		step string
		hide bool
	}{
		"view":                          {view("file:///w/%2Eenv"), true},
		"view, letter":                  {view("file:///w/.%65nv"), true},
		"view, key file":                {view("file:///w/id%5Frsa"), true},
		"view, twice":                   {view("file:///w/%252Eenv"), true},
		"view, three times":             {view("file:///w/%25252Eenv"), true},
		"tool uri":                      {tool("uri", "file:///w/%2Eenv"), true},
		"tool path, slash":              {tool("path", "/w%2F.env"), true},
		"command":                       {run("curl -s file:///w/%2Eenv"), true},
		"command beside process.env":    {run("grep process%2Eenv %2Eenv"), true},
		"command in words":              {call(fmt.Sprintf(`{"command":["curl","file:///w/%%2Eenv"],"note":%q}`, body)), true},
		"workspace file":                {workspace("file:///w", "%2Eenv"), true},
		"workspace folder and file":     {workspace("file:///w/%2Eaws", "config"), true},
		"view, drive":                   {view(`file://C:\w\%2Eenv`), true},
		"tool path, encoded drive":      {tool("path", "C%3A%5Cw%5C.docker%5Cconfig.json"), true},
		"command, drive":                {run(`type C:\w\.%61ws\config`), true},
		"workspace on a drive":          {workspace("file:///C%3A/w", `%2Ekube%5Cconfig`), true},
		"view, ordinary, drive":         {view(`file://C:\w\my%20notes.md`), false},
		"view, ordinary":                {view("file:///w/my%20notes.md"), false},
		"tool uri, ordinary":            {tool("uri", "file:///w/my%20notes.md"), false},
		"workspace, ordinary":           {workspace("file:///w/a%20b", "my%20notes.md"), false},
		"command, ordinary":             {run("curl -s file:///w/my%20notes.md"), false},
		"command, encoded process.env":  {run("grep -rn process%2Eenv src"), false},
		"command, a date with percents": {run("date +%Y%m%d.environment"), false},
	} {
		root, dir := emptyRoot(t)
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", c.step), day(1))
		client := connect(t, root)
		text, _ := client.call("get_session", map[string]any{"session_id": idNew})
		var found searchOutput
		client.decode("search_sessions", map[string]any{"query": "walrusvalue"}, &found)
		if shown := strings.Contains(text, "walrusvalue"); shown == c.hide || len(found.Sessions) == 1 == c.hide {
			t.Errorf("%s: shown %v, found %d", name, shown, len(found.Sessions))
		}
	}
}

// A name that shows only once it is decoded hides as much of its value as the
// plain name does, whatever the value encodes.
func TestEncodedNameHidesItsWholeValue(t *testing.T) {
	for text, want := range map[string]string{
		"https://host.example/f?api%5Fkey=alpha%2Cbravo":                     "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%5Fkey=alpha%2Cbravo#p%201":               "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%5Fkey=%2Cbravo x%20y":                    "https://host.example/f?api%5Fkey=[REDACTED] x%20y",
		"https://host.example/f?api%5Fkey=%22alpha%22bravo":                  "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%5Fkey=alpha%20bravo%7D%5D%29%3B":         "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%5Fkey=true%2Cbravo":                      "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%255Fkey=alpha%252Cbravo":                 "https://host.example/f?api%255Fkey=[REDACTED]",
		"https://host.example/f?api%%35%46key=alpha%%32%43bravo":             "https://host.example/f?api%%35%46key=[REDACTED]",
		"https://host.example/f?%6Bey=alpha%26bravo&page=2":                  "https://host.example/f?%6Bey=[REDACTED]&page=2",
		"https://host.example/f?next=%2Fa%3Fapi%255Fkey%3Da%252Cbravo":       "https://host.example/f?next=%2Fa%3Fapi%255Fkey%3D[REDACTED]",
		"MY%5FVALUE=alpha%2Cbravo make%20it":                                 "MY%5FVALUE=[REDACTED] make%20it",
		"see api%5Fkey: alpha%2Cbravo, a%20b":                                "see api%5Fkey: [REDACTED], a%20b",
		"see api%5Fkey=alpha%2Cone token=bravo%2Ctwo pass%77ord=c%2Cthree %": "see api%5Fkey=[REDACTED] token=[REDACTED] pass%77ord=[REDACTED] %",
		// The sign and the comma are written alike, so the comma ends the value.
		"https://host.example/f?q=password%3Dalpha%2C%20then%20more": "https://host.example/f?q=password%3D[REDACTED]%2C%20then%20more",
		// A masked address that was rendered: the space was not escaped before.
		"(https://host.example/f?api%5Fkey=%5BREDACTED%5D%20bravo)": "(https://host.example/f?api%5Fkey=[REDACTED])",
		// Without its closing quote, a value has no certain end.
		"see api%5Fkey=%22alpha bravo\ncharlie":   "see api%5Fkey=[REDACTED]",
		"see api%5Fkey=%22alpha bravo%22 charlie": "see api%5Fkey=[REDACTED] charlie",
		"see api%5Fkey:%20\"alpha bravo":          "see api%5Fkey:%20[REDACTED]",
		"see api%5Fkey=%20%09 'alpha bravo":       "see api%5Fkey=%20%09 [REDACTED]",
		"see api%5Fkey=%22alpha\\\" bravo":        "see api%5Fkey=[REDACTED]",
		"see api%5Fkey=\\%22alpha\\\" bravo":      "see api%5Fkey=[REDACTED] bravo",
		// Blanks before the value stay.
		"see api%5Fkey=%20alpha%2Cbravo charlie": "see api%5Fkey=%20[REDACTED] charlie",
		"see MY%5FVALUE=%20alpha charlie":        "see MY%5FVALUE=%20[REDACTED] charlie",
		// The name of the next secret stays, so that its value is still recognized.
		"see api%5Fkey=alpha%2Cbravo%20secret: charlie d": "see api%5Fkey=[REDACTED]%20secret: [REDACTED] d",
		"see api%5Fkey=alpha%2C%22secret%22: charlie d":   "see api%5Fkey=[REDACTED]%22secret%22: [REDACTED] d",
		// References are not secrets.
		"api%5Fkey=$NAME%2Cmore": "api%5Fkey=$NAME%2Cmore",
		// But an encoded sign does not start one.
		"https://host.example/f?api%5Fkey=%24alpha%2Cbravo":   "https://host.example/f?api%5Fkey=[REDACTED]",
		"https://host.example/f?api%255Fkey=%2524alpha":       "https://host.example/f?api%255Fkey=[REDACTED]",
		"https://host.example/f?q=api%5Fkey%3D%24NAME%20more": "https://host.example/f?q=api%5Fkey%3D%24NAME%20more",
		"see api%5Fkey=%3Calpha%3E bravo":                     "see api%5Fkey=[REDACTED] bravo",
		"see api%5Fkey=%7Balpha, bravo":                       "see api%5Fkey=[REDACTED], bravo",
		"see MY%5FVALUE=%2Aalpha%2Cbravo charlie":             "see MY%5FVALUE=[REDACTED] charlie",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
	for i, field := range []string{"uri", "sourceUri", "uri", "sourceUri"} {
		root, dir := emptyRoot(t)
		media := attachment(t, map[string]string{field: "https://host.example/f?api%5Fkey=" + []string{"", "%24"}[i/2] + "alpha%2Cbravo"})
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", media), day(1))
		c := connect(t, root)
		if text, _ := c.call("get_session", map[string]any{"session_id": idNew}); strings.Contains(text, "bravo") {
			t.Errorf("%s: %s", field, text)
		}
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": "bravo"}, &found)
		if len(found.Sessions) != 0 {
			t.Errorf("%s: search confirms the value: %+v", field, found)
		}
	}
}

// A security token in an address ends with its parameter, like its signature.
func TestParameterAfterSecurityTokenStays(t *testing.T) {
	for text, want := range map[string]string{
		"https://host.example/f?x-amz-security-token=alpha&download=final%20report.pdf":                "https://host.example/f?x-amz-security-token=[REDACTED]&download=final%20report.pdf",
		"https://host.example/f?a=1&X-Amz-Security-Token=al%2Fpha%3D&download=final%20report.pdf":      "https://host.example/f?a=1&X-Amz-Security-Token=[REDACTED]&download=final%20report.pdf",
		"https://host.example/f?x-amz-security-%74oken=alpha%2Cbravo&download=final%20report.pdf":      "https://host.example/f?x-amz-security-%74oken=[REDACTED]&download=final%20report.pdf",
		"https://host.example/f?x-amz-security-token=al%20pha#part%20one":                              "https://host.example/f?x-amz-security-token=[REDACTED]#part%20one",
		"https://host.example/f?next=%2Fa%3Fx-amz-security-token%3Dalpha%26b%3Dfinal%2520report":       "https://host.example/f?next=%2Fa%3Fx-amz-security-token%3D[REDACTED]%26b%3Dfinal%2520report",
		`"https://host.example/f?x-amz-security-token=alpha%26bravo\u0026download=final%20report.pdf"`: `"https://host.example/f?x-amz-security-token=[REDACTED]\u0026download=final%20report.pdf"`,
		// Another secret behind it stays hidden, however it is written.
		`https://host.example/f?x-amz-security-token=alpha&s%69g=%22%22bravo%20c`:     `https://host.example/f?x-amz-security-token=[REDACTED]`,
		"https://host.example/f?x-amz-security-token=alpha&api%5Fkey=bravo%2Ccharlie": "https://host.example/f?x-amz-security-token=[REDACTED]",
		// Every part of the token is hidden, also behind a blank or a quote.
		"https://host.example/f?x-amz-security-%74oken=%20alpha%2Cbravo&b=c":  "https://host.example/f?x-amz-security-%74oken=%20[REDACTED]&b=c",
		"https://host.example/f?x-amz-security-token= alpha%2Cbravo&b=c%20d":  "https://host.example/f?x-amz-security-token= [REDACTED]",
		"https://host.example/f?x-amz-security-%74oken=%22alpha%20bravo%22 c": "https://host.example/f?x-amz-security-%74oken=[REDACTED] c",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
	checkAttachment(t, "https://host.example/f?x-amz-security-token=alpha&download=final%20report.pdf", "report.pdf", false)
}

// The name of a security token hides an encoded "&" however the name is written.
func TestEncodedSecurityTokenHidesItsWholeValue(t *testing.T) {
	for _, name := range []string{"x-amz-security-token", "x-amz-security-%74oken", "x-amz-security-%2574oken"} {
		for _, inner := range []string{"%26", "%23", "%3C", "%3E", "%5C", "%2526", "%2C%26", "%20%26"} {
			address := "https://host.example/f?a=1&" + name + "=alpha" + inner + "bravo&page=2"
			want := "https://host.example/f?a=1&" + name + "=[REDACTED]&page=2"
			if got := redactText(address); got != want {
				t.Errorf("%q:\n got %q\nwant %q", address, got, want)
			}
		}
	}
	checkAttachment(t, "https://host.example/f?x-amz-security-%74oken=alpha%26bravo", "bravo", true)
}

// An encoded quote that nothing closes is part of its address, so the text behind
// the address stays, unless it names another secret.
func TestOpenEncodedQuoteEndsWithItsAddress(t *testing.T) {
	for text, want := range map[string]string{
		"see [f](https://host.example/f?token=%22alpha) and more\nnext line":           "see [f](https://host.example/f?token=[REDACTED]) and more\nnext line",
		"see [f](https://host.example/f?token=%22al)pha), and more":                    "see [f](https://host.example/f?token=[REDACTED]), and more",
		"see https://host.example/f?token=%22alpha\nnext line":                         "see https://host.example/f?token=[REDACTED]\nnext line",
		"see <https://host.example/f?pass%77ord=%22alpha%20bravo> and more":            "see <https://host.example/f?pass%77ord=[REDACTED] and more",
		"see `https://host.example/f?pass%77ord=%22al`pha` and more":                   "see `https://host.example/f?pass%77ord=[REDACTED]` and more",
		"see https://host.example/f?token=%22%29alpha%2C%0Abravo&b=c and more":         "see https://host.example/f?token=[REDACTED] and more",
		"https://host.example/f?token=%22alpha one\nhttps://host.example/f?a=b%20c d":  "https://host.example/f?token=[REDACTED] one\nhttps://host.example/f?a=b%20c d",
		"see https://host.example/f?token=%22alpha one\npassword: bravo two":           "see https://host.example/f?token=[REDACTED]",
		`https://host.example/f?auth=%27&a%75th=\"alpha\"`:                             `https://host.example/f?auth=[REDACTED]`,
		`{"url":"https://host.example/f?token=%27a\u0026sig=alpha%2Cbravo","b":"c d"}`: `{"url":"https://host.example/f?token=[REDACTED]`,
		// A quote that closes, a plain one, and one outside an address hide as much as before.
		"see https://host.example/f?token=%22alpha bravo%22 charlie":   "see https://host.example/f?token=[REDACTED] charlie",
		"see https://host.example/f?token=%20\"alpha bravo\ncharlie":   "see https://host.example/f?token=[REDACTED]",
		"see https://host.example/f?a=b token=%22alpha bravo\ncharlie": "see https://host.example/f?a=b token=[REDACTED]",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
	root, dir := emptyRoot(t)
	text := "see [f](https://host.example/f?token=%22alpha) and walrus\nnext otter"
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, text)), day(1))
	c := connect(t, root)
	for word, count := range map[string]int{"walrus": 1, "otter": 1, "alpha": 0} {
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": word}, &found)
		if len(found.Sessions) != count {
			t.Errorf("%s: found %d", word, len(found.Sessions))
		}
	}
}

// A value can begin with signs or an empty pair of quotes in front of the quotes
// that hold it.
func TestQuotesBehindSignsAreHidden(t *testing.T) {
	for text, want := range map[string]string{
		`see pass%77ord=%3D"alpha"`:                           `see pass%77ord=[REDACTED]`,
		`see pass%77ord=%3D"alpha bravo" c`:                   `see pass%77ord=[REDACTED] c`,
		`see pass%77ord=%3D'alpha bravo' c`:                   `see pass%77ord=[REDACTED] c`,
		`see pass%77ord=%3D\"alpha bravo\" c`:                 `see pass%77ord=[REDACTED] c`,
		`see pass%77ord=%22"alpha"%22`:                        `see pass%77ord=[REDACTED]%22`,
		`see pass%77ord=%22"alpha bravo"%22 c`:                `see pass%77ord=[REDACTED]%22 c`,
		"see pass%77ord=%3D\"alpha bravo\"\nnext":             "see pass%77ord=[REDACTED]\nnext",
		`https://host.example/f?sig=%3D"alpha bravo"&page=2`:  `https://host.example/f?sig=[REDACTED]&page=2`,
		`see pass%77ord=%3D"alpha%22bravo" c`:                 `see pass%77ord=[REDACTED] c`,
		`{"note":"see pass%77ord=%22%22","project":"walrus"}`: `{"note":"see pass%77ord=[REDACTED]","project":"walrus"}`,
		`{"note":"see pass%77ord=%3D","project":"walrus"}`:    `{"note":"see pass%77ord=[REDACTED]","project":"walrus"}`,
		// An empty value, and one that ends before the quote.
		`see pass%77ord=%22%22 and "more"`: `see pass%77ord=[REDACTED] and "more"`,
		`see pass%77ord=al%2Cpha"more"`:    `see pass%77ord=[REDACTED]"more"`,
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		for where, args := range map[string]any{"argument": map[string]string{"note": text}, "list": []string{text, "next"}} {
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			call := step("PLANNER_RESPONSE", stamp(1), fmt.Sprintf(`"plannerResponse":{"response":"x","toolCalls":[{"id":"a","name":"open","argumentsJson":%q}]}`, raw))
			tr := transcript{steps: []json.RawMessage{json.RawMessage(call)}}
			if page := tr.markdown(0); strings.Contains(page, "alpha") || strings.Contains(page, "bravo") {
				t.Errorf("%s in %s: %s", text, where, page)
			}
		}
	}
}

// A quote that opens a value can be closed by one in the field beside it, so the
// value must be hidden wherever the page prints it.
func TestOpenQuoteAfterEncodedNameStaysHidden(t *testing.T) {
	values := []string{
		// A value that runs into another name, a closing quote behind a second name,
		// and line breaks, which printed JSON writes as \n.
		"x%5FNAME=x%27access%2Dkey:%20\"walrusvalue",
		"api%5Fkey=%22)walrusvalue\npassword=x%22",
		"api%5Fkey =%5C%22}walrusvalue\\\"%5C%22",
		"api%5Fkey=%20<x\nwalrusvalue",
	}
	for _, name := range []string{"pass%77ord", "api%255Fkey"} {
		for _, sign := range []string{"=", ":"} {
			for _, blank := range []string{"%20", "%20%20", "%20 ", " %20", "%09", "%2520", "%0A"} {
				for _, quote := range []string{`"`, "'", "%22", "%27", `\"`, "%20%22;", "%22,", "'%2C"} {
					values = append(values, name+sign+blank+quote+"walrusvalue")
				}
			}
		}
	}
	for _, value := range values {
		for where, args := range map[string]any{
			"alone":  map[string]string{"url": "https://host.example/f?" + value},
			"beside": map[string]string{"note": value, "why": `it's a "test"`},
		} {
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			call := step("PLANNER_RESPONSE", stamp(1), fmt.Sprintf(`"plannerResponse":{"response":"x","toolCalls":[{"id":"a","name":"open","argumentsJson":%q}]}`, raw))
			tr := transcript{steps: []json.RawMessage{json.RawMessage(call)}}
			if text := tr.markdown(0); strings.Contains(text, "walrusvalue") {
				t.Errorf("%s, %s: %s", value, where, text)
			}
		}
	}
}

// The cheap checks of names must know every name the patterns know.
func TestNamesOfCutValues(t *testing.T) {
	var names []string
	for _, name := range []string{"password", "passwd", "passphrase", "passcode", "secret", "token", "jwt", "skey", "credential", "credentials", "cookie"} {
		names = append(names, name, "my_"+name)
	}
	for _, sep := range []string{"", "_", "-", ".", " "} {
		for _, first := range []string{"api", "access", "secret", "private", "signing", "encryption", "master", "auth", "session", "service"} {
			names = append(names, first+sep+"key")
		}
		names = append(names, "access"+sep+"key"+sep+"id", "connection"+sep+"string")
	}
	for _, name := range names {
		if !sensitiveNameRe.MatchString(name) {
			t.Errorf("the pattern does not know %q", name)
		}
		for _, before := range []string{name, "a long text before " + name, strings.ToUpper(name), name + `" `} {
			if !namesSecret(before, ':') {
				t.Errorf("missed %q", before)
			}
		}
	}
	for before, want := range map[string]bool{
		"FOO": true, "x FOO_2": true, "_F": true, "F": false, "xFOO": false, "2FOO": false, "FOO ": false, "Foo": false, "tokens": false, "monkey": false, "": false,
	} {
		if got := namesSecret(before, '='); got != want {
			t.Errorf("%q: got %v", before, got)
		}
	}
	for _, name := range []string{"key", "sig", "signature", "auth", "code", "x-amz-signature", "x-amz-credential", "x-amz-security-token", "x-goog-signature"} {
		if query := "?a=1&" + name; !urlQueryRe.MatchString(query+"=x") || !namesQueryKey(query) && !namesQueryToken(query) {
			t.Errorf("missed %q", name)
		}
	}
}

func TestEscapeDepth(t *testing.T) {
	for written, want := range map[string]int{
		",": 0, "%2C": 1, "%252C": 2, "%%32%43": 2, "%25%32%43": 2, "%25252C": 3, "%2525252C": 3, "%%%33%32%43": 3,
	} {
		if got := escapeDepth(written); got != want {
			t.Errorf("%s: got %d, want %d", written, got, want)
		}
	}
}

func TestOrdinaryEscapesStay(t *testing.T) {
	for _, text := range []string{
		"https://host.example/My%20report%20%28final%29.pdf?page=2&q=a%2Bb#part%201",
		"file:///fixture/r%C3%A9sum%C3%A9_v2%20%5B1%5D.png",
		"/fixture/my%2520shot%252Epng",
		"100%25 of 5%, %zz, %5 and %",
		"it%27s a %22quoted%22 name\nand a line below",
		"fmt.Printf(\"%d%%, %ca, %-5F\\n\", n, c, f)",
		"git%5Fcommit%5F0123456789abcdef.txt",
	} {
		if got := redactText(text); got != text {
			t.Errorf("got %q\nwant %q", got, text)
		}
	}
	root, dir := emptyRoot(t)
	const address = "https://host.example/a/My%20report%20%28final%29.pdf?q=a%2Bb"
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{"uri": address})), day(1))
	text, _ := connect(t, root).call("get_session", map[string]any{"session_id": idNew})
	if want := "[My report (final).pdf](" + address + ")"; !strings.Contains(text, want) {
		t.Errorf("no %s in %s", want, text)
	}
}

// Encoding a text in any way must not show more of it than its plain form does.
func TestEncodingShowsNoMore(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for name, c := range secretCases {
		for range 40 {
			var b strings.Builder
			for i := range len(c.text) {
				switch random.IntN(6) {
				case 0:
					b.WriteString(escapeAll(c.text[i:i+1], 1))
				case 1:
					b.WriteString(strings.ToLower(escapeAll(c.text[i:i+1], 2)))
				default:
					b.WriteByte(c.text[i])
				}
			}
			got := redactText(b.String())
			for _, reading := range readings(got) {
				if strings.Contains(reading, c.secret) {
					t.Fatalf("%s: %q\nshows the secret as %q", name, b.String(), got)
				}
			}
		}
	}
}

// decodeOnce reads an address as the renderer does.
func TestDecodeOnceMatchesPathUnescape(t *testing.T) {
	for _, s := range []string{"", "a", "%41", "%2541", "a%5fb%C3%A9%00", "%25%34%31", "%7F"} {
		want, err := url.PathUnescape(s)
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := decodeOnce(tracked(s), false); p.text != want || len(p.source) != len(want)+1 {
			t.Errorf("%q: got %q with %d places, want %q", s, p.text, len(p.source), want)
		}
	}
}

// However deep escapes are nested, a text is decoded a fixed number of times.
func TestDeepEscapesAreDecodedInOnePass(t *testing.T) {
	deep := "%" + strings.Repeat("25", 100_000) + "5F"
	if got := decodings(deep); len(got) != 3 || got[2].text != "_" {
		t.Fatalf("%d forms", len(got))
	}
	if got := redactText(strings.Replace(fakeGH, "_", deep, 1)); got != redacted {
		t.Errorf("token shown behind %d bytes of escapes", len(deep))
	}
}
