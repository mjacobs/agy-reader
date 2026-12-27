package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
)

func emptyRoot(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	dir = filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return root, dir
}

func message(d int, text string) string {
	return step("USER_INPUT", stamp(d), fmt.Sprintf(`"userInput":{"userResponse":%q}`, text))
}

func TestTitleOfLongQuotedSecret(t *testing.T) {
	got := title(`password: "` + strings.Repeat("fixture words ", 2000) + `"`)
	if strings.Contains(got, "fixture") {
		t.Errorf("title = %q", got)
	}
}

// A damaged sidecar must not stand in for a readable session file.
func TestDamagedSidecarFallsBackToDatabase(t *testing.T) {
	for _, damaged := range []string{"null", `{"steps":[`, "", `{"steps":{}}`, `{"steps":null}`} {
		root := fixtureRoot(t)
		write(t, filepath.Join(root, "conversations"), idDB+sidecarSuffix, damaged, day(28).AddDate(5, 0, 0))
		c := connect(t, root)
		for range 2 { // what the first search learns must not mislead the next
			var found searchOutput
			c.decode("search_sessions", map[string]any{"query": "walrus"}, &found)
			if len(found.Sessions) != 1 {
				t.Errorf("%q: search found %+v", damaged, found)
			}
		}
		if text, _ := c.call("get_session", map[string]any{"session_id": idDB}); !strings.Contains(text, "Feed the walrus") {
			t.Errorf("%q: got %s", damaged, text)
		}
	}
}

func TestLinkedDatabaseUsesItsLog(t *testing.T) {
	root, dir := emptyRoot(t)
	real := filepath.Join(fixtureRoot(t), "conversations", idDB+".db")
	if err := os.Symlink(real, filepath.Join(dir, idDB+".db")); err != nil {
		t.Skip(err)
	}
	text, failed := connect(t, root).call("get_session", map[string]any{"session_id": idDB})
	if failed || !strings.Contains(text, "Feed the walrus") || strings.Contains(text, "Deleted later") {
		t.Errorf("got %s", text)
	}
	// A copy newer than the link but older than the linked log is stale.
	old := session(idDB, "/w", "m", stamp(3), "", message(3, "older copy"))
	link, err := os.Lstat(filepath.Join(dir, idDB+".db"))
	if err != nil {
		t.Fatal(err)
	}
	later := link.ModTime().Add(time.Hour)
	write(t, dir, idDB+sidecarSuffix, old, later)
	if err := os.Chtimes(real+"-wal", later.Add(time.Hour), later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if text, _ := connect(t, root).call("get_session", map[string]any{"session_id": idDB}); !strings.Contains(text, "Feed the walrus") {
		t.Errorf("stale copy of a linked database won: %s", text)
	}
}

// A leftover copy in one store must not hide the session file in another.
func TestSessionFileBeatsLeftoverCopy(t *testing.T) {
	one, oneDir := emptyRoot(t)
	write(t, oneDir, idDB+sidecarSuffix, `{"steps":[`, day(20))
	c := connect(t, one, fixtureRoot(t))
	var found searchOutput
	c.decode("search_sessions", map[string]any{"query": "walrus"}, &found)
	if len(found.Sessions) != 1 {
		t.Errorf("found %+v", found)
	}
}

// Once agy has deleted the session file, the unverified transcript saved beside
// an older sidecar is the only copy of the later steps.
func TestNewerUnverifiedTranscriptIsReadWithoutSessionFile(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "early words")), day(1))
	write(t, dir, idNew+cache.NewerSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "early words"), message(2, "later words")), day(2))
	write(t, dir, idOld+cache.NewerSuffix, session(idOld, "/w", "m", stamp(1), "", message(1, "no sidecar left")), day(1))
	c := connect(t, root)
	var list listOutput
	c.decode("list_sessions", nil, &list)
	if list.Total != 2 {
		t.Errorf("listed %+v", list.Sessions)
	}
	for id, want := range map[string]string{idNew: "later words", idOld: "no sidecar left"} {
		if text, failed := c.call("get_session", map[string]any{"session_id": id}); failed || !strings.Contains(text, want) {
			t.Errorf("%s: got %s", id, text)
		}
	}

	// It also stands in for a session file that cannot be read.
	write(t, dir, idNew+".db", "not a database", day(3))
	if text, failed := c.call("get_session", map[string]any{"session_id": idNew}); failed || !strings.Contains(text, "later words") {
		t.Errorf("got %s", text)
	}

	// Access lost and restored must not leave the older copy in the listing.
	newer := filepath.Join(dir, idNew+cache.NewerSuffix)
	c = connect(t, root)
	for _, step := range []struct {
		mode  os.FileMode
		steps int
	}{{0, 1}, {0o600, 2}} {
		if err := os.Chmod(newer, step.mode); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(newer); err == nil && step.mode == 0 {
			break // this process can read mode 000
		}
		fresh := listOutput{}
		c.decode("list_sessions", nil, &fresh)
		for _, s := range fresh.Sessions {
			if s.ID == idNew && s.Steps != step.steps {
				t.Errorf("mode %o: listed %+v", step.mode, s)
			}
		}
	}
	if err := os.Chmod(newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, idNew+".db")); err != nil {
		t.Fatal(err)
	}

	// Syncing a fork's original file gives the older transcript a later time.
	if err := os.Chtimes(filepath.Join(dir, idNew+sidecarSuffix), day(9), day(9)); err != nil {
		t.Fatal(err)
	}
	if text, _ := c.call("get_session", map[string]any{"session_id": idNew}); !strings.Contains(text, "later words") {
		t.Errorf("got %s", text)
	}

	// A damaged newer transcript must not hide the older one.
	write(t, dir, idNew+cache.NewerSuffix, `{"steps":[`, day(3))
	text, failed := c.call("get_session", map[string]any{"session_id": idNew})
	if failed || !strings.Contains(text, "early words") || !strings.Contains(text, "may miss the most recent steps") {
		t.Errorf("got %s", text)
	}
}

// An id names the same copy in every tool.
func TestFirstStoreWins(t *testing.T) {
	one, oneDir := emptyRoot(t)
	two, twoDir := emptyRoot(t)
	write(t, oneDir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "first copy")), day(1))
	write(t, twoDir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(2), "", message(2, "second copy"), message(2, "violet bicycle")), day(2))
	write(t, twoDir, idOld+sidecarSuffix, session(idOld, "/w", "m", stamp(2), "", message(2, "only here")), day(2))
	c := connect(t, one, two)
	var list listOutput
	c.decode("list_sessions", nil, &list)
	if list.Total != 2 {
		t.Errorf("listed %+v", list.Sessions)
	}
	var found searchOutput
	c.decode("search_sessions", map[string]any{"query": "violet"}, &found)
	if len(found.Sessions) != 0 {
		t.Errorf("search used a copy get_session cannot open: %+v", found)
	}
	c.decode("search_sessions", map[string]any{"query": "only here"}, &found)
	if len(found.Sessions) != 1 {
		t.Errorf("second store not searched: %+v", found)
	}
}

func TestSearchFoldsUnicode(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "Meet in \u0130stanbul")), day(1))
	c := connect(t, root)
	for _, query := range []string{"istanbul", "\u0130stanbul"} {
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": query}, &found)
		if len(found.Sessions) != 1 {
			t.Errorf("%s: %+v", query, found)
		}
	}
}

func TestToolStepWithoutCallMetadata(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "",
		step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"toolCalls":[{"id":"c9","name":"run_command","argumentsJson":"{}"}]}`),
		step("RUN_COMMAND", stamp(1), `"runCommand":{"commandLine":"go test ./internal/health","cwd":"/w","exitCode":0}`),
		step("FIND", stamp(1), `"find":{"pattern":"*.go"}`),
		step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"toolCalls":[{"id":"p1","name":"write_file","argumentsJson":"{}"}]}`),
		step("FINISH", stamp(1), `"finish":{"outputString":"final answer"}`)), day(1))
	var out callsOutput
	connect(t, root).decode("get_tool_calls", map[string]any{"session_id": idNew}, &out)
	if len(out.Calls) != 5 || out.Calls[0].Status != "UNKNOWN" {
		t.Fatalf("calls = %+v", out.Calls)
	}
	if out.Calls[2].Name != "find_by_name" || out.Calls[3].Status != "NOT_RUN" {
		t.Errorf("calls = %+v", out.Calls[2:])
	}
	if got := out.Calls[1]; got.Name != "run_command" || got.Status != "DONE" || !strings.Contains(got.Arguments, "go test ./internal/health") {
		t.Errorf("call = %+v", got)
	}
}

func TestFinishWithoutCallMetadata(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "",
		step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"toolCalls":[{"id":"f1","name":"finish","argumentsJson":"{}"},{"id":"w1","name":"write_file","argumentsJson":"{}"}]}`),
		step("FINISH", stamp(1), `"finish":{"outputString":"done"}`)), day(1))
	var out callsOutput
	connect(t, root).decode("get_tool_calls", map[string]any{"session_id": idNew}, &out)
	var got []string
	for _, c := range out.Calls {
		got = append(got, c.Name+" "+c.Status)
	}
	if want := "finish UNKNOWN, write_file NOT_RUN, finish DONE"; strings.Join(got, ", ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRevealingCommandLists(t *testing.T) {
	for args, want := range map[string]bool{
		`{"command":["env","GOOS=linux","go","build"]}`:   false,
		`{"command":["env","LC_ALL=C"]}`:                  true,
		`{"command":["env","BUILD_LABEL=nightly build"]}`: true,
		`{"command":["env","A=b","nightly build"]}`:       true,
		`{"command":["env"]}`:                             true,
		`{"command":["cat","/w/.env"]}`:                   true,
		`{"commands":["env","ls"]}`:                       true,
		`{"commands":["make","ls"]}`:                      false,
	} {
		v, err := decodeJSON([]byte(args))
		if err != nil {
			t.Fatal(err)
		}
		if got := revealingArgs(v); got != want {
			t.Errorf("%s: %v", args, got)
		}
	}
}

// A stale copy does not know when its session was last active.
func TestSinceKeepsStaleSessions(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(9), "", message(9, "before the date")), day(9))
	write(t, dir, idNew+".db", "newer, and unreadable", day(10))
	c := connect(t, root)
	since := map[string]any{"since": "2026-03-10T00:00:00Z"}
	var list listOutput
	c.decode("list_sessions", since, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].Source != "stale-sidecar" {
		t.Errorf("listed %+v", list)
	}
	since["query"] = "before"
	var found searchOutput
	c.decode("search_sessions", since, &found)
	if len(found.Sessions) != 1 || len(found.Warnings) != 1 {
		t.Errorf("found %+v", found)
	}
}

// Wherever a page ends, the pages add up to the same text.
func TestPageSizeDoesNotChangeText(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "token = cfg.Auth.Token and password: "+fakeValue)), day(1))
	c := connect(t, root)
	body := regexp.MustCompile(`(?s)- Steps: [^\n]*\n\n(.*)\n---\n[^\n]*\n$`)
	next := regexp.MustCompile(`step_offset=(\d+)\n$`)
	read := func(size int) string {
		var all strings.Builder
		offset := 0
		for {
			text, failed := c.call("get_session", map[string]any{"session_id": idNew, "max_chars": size, "start_step": 1, "step_offset": offset})
			if failed {
				t.Fatal(text)
			}
			all.WriteString(body.FindStringSubmatch(text)[1])
			m := next.FindStringSubmatch(text)
			if m == nil {
				return strings.TrimSpace(all.String())
			}
			_, _ = fmt.Sscan(m[1], &offset)
		}
	}
	want := read(5000)
	if !strings.Contains(want, "cfg.Auth.Token") || strings.Contains(want, fakeValue) {
		t.Fatalf("got %s", want)
	}
	for size := 40; size < 140; size++ {
		if got := read(size); got != want {
			t.Fatalf("size %d:\n%s\nwant\n%s", size, got, want)
		}
	}
}

func TestOneStepPages(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "walrus one"), message(1, "walrus two")), day(1))
	c := connect(t, root)
	for i, want := range []string{"walrus one", "walrus two"} {
		text, failed := c.call("get_session", map[string]any{"session_id": idNew, "start_step": i + 1, "max_steps": 1})
		if failed || !strings.Contains(text, want) || strings.Contains(text, "start_step=2") != (i == 0) {
			t.Errorf("step %d: %s", i+1, text)
		}
	}
}

func TestArgumentsOfFailedGenericCall(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "",
		`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_ERROR","metadata":{"toolCall":{"name":"write_to_file"}},
		"generic":{"args":{"TargetFile":"/fixture/notes.md","password":"fixture words"}}}`), day(1))
	var out callsOutput
	connect(t, root).decode("get_tool_calls", map[string]any{"session_id": idNew}, &out)
	if len(out.Calls) != 1 || !strings.Contains(out.Calls[0].Arguments, "/fixture/notes.md") || strings.Contains(out.Calls[0].Arguments, "fixture words") {
		t.Errorf("calls = %+v", out.Calls)
	}
}

func TestModelRecordedWithUsage(t *testing.T) {
	c, err := parseSummary([]byte(`{"steps":[],"generatorMetadata":[{"chatModel":{"usage":{"model":"M2"}}}]}`))
	if err != nil || len(c.summary.Models) != 1 || c.summary.Models[0] != "M2" {
		t.Errorf("models = %v, err = %v", c.summary.Models, err)
	}
}

func TestListRecoversAfterPermissionRepair(t *testing.T) {
	root, dir := emptyRoot(t)
	path := filepath.Join(dir, idNew+sidecarSuffix)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "walrus")), day(1))
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		t.Skip("permissions are not enforced here")
	}
	c := connect(t, root)
	var out listOutput
	c.decode("list_sessions", nil, &out)
	if len(out.Sessions) != 0 {
		t.Fatalf("listed an unreadable session: %+v", out)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	out = listOutput{}
	c.decode("list_sessions", nil, &out)
	if len(out.Sessions) != 1 {
		t.Errorf("after the repair: %+v", out)
	}
}

func grepStep(query string, results ...grepResult) string {
	b, err := json.Marshal(results)
	if err != nil {
		panic(err)
	}
	return step("GREP_SEARCH", stamp(1), fmt.Sprintf(`"grepSearch":{"query":%q,"searchPathUri":"file:///w","matchPerLine":true,"results":%s}`, query, b))
}

func TestSearchFindsSavedFileMatches(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", grepStep("feed",
		grepResult{RelativePath: "zoo/keeper.go", AbsolutePath: "/w/zoo/keeper.go", Content: "\tfeed(walrus) // ```\n", LineNumber: 41},
		grepResult{RelativePath: "zoo/keeper.go", AbsolutePath: "/w/zoo/keeper.go", Content: "\tfeed(otter)\n", LineNumber: 57},
		grepResult{AbsolutePath: "/w/zoo/list.txt"},
	)), day(1))
	c := connect(t, root)
	for _, query := range []string{"walrus", "list.txt", `"42: feed(walrus)"`} {
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": query}, &found)
		if want := query != `"42: feed(walrus)"`; (len(found.Sessions) == 1) != want { // a tab is no space
			t.Errorf("%s: %+v", query, found)
		}
	}
	// What a search finds, the transcript shows.
	text, _ := c.call("get_session", map[string]any{"session_id": idNew})
	if want := "````\nzoo/keeper.go\n42: \tfeed(walrus) // ```\n--\n58: \tfeed(otter)\n/w/zoo/list.txt\n````\n"; !strings.Contains(text, want) {
		t.Errorf("got %s", text)
	}
}

// Showing the matches must not show what they hold.
func TestSavedFileMatchesHideSecrets(t *testing.T) {
	const hidden = "cedar"
	line := func(path string, n int, content string) grepResult {
		return grepResult{RelativePath: path, AbsolutePath: "/w/" + path, Content: content, LineNumber: n}
	}
	for name, results := range map[string][]grepResult{
		"secrets file":       {line("notes.md", 1, "plain walrus"), line(".env", 2, "region cedar")},
		"absolute path only": {line("notes.md", 1, "plain walrus"), {AbsolutePath: "/w/tls/server.key", Content: "cedar"}},
		"phrase":             {line("notes.md", 1, "plain walrus"), line("a.yaml", 1, "password: amber cedar")},
		"value on two lines": {line("notes.md", 1, "plain walrus"), line("a.yaml", 1, "  password: amber\n"), line("a.yaml", 2, "    quiet cedar\n")},
		"yaml block":         {line("notes.md", 1, "plain walrus"), line("a.yaml", 1, "password: |"), line("a.yaml", 2, "  quiet cedar")},
		"env block": {line("notes.md", 1, "plain walrus"), line("a.yaml", 8, "  environment:"), line("a.yaml", 9, "    region: cedar"),
			line("a.yaml", 10, "    zone: quiet cedar")},
		"env block, gap": {line("notes.md", 1, "plain walrus"), line("a.yaml", 1, "env:"), line("a.yaml", 5, "  region: cedar")},
		"env list":       {line("notes.md", 1, "plain walrus"), line("a.yaml", 1, "env:"), line("a.yaml", 2, "- name: region"), line("a.yaml", 3, "  value: cedar")},
		// Assignments give each other away, also from separate lines and files.
		"assignments, gaps":  {line("notes.md", 1, "plain walrus"), line("a", 1, "a=1"), line("a", 5, "region=x cedar"), line("a", 9, "b=2")},
		"assignments, files": {line("notes.md", 1, "plain walrus"), line("a", 1, "a=1"), line("b", 1, "region=x cedar"), line("c", 1, "b=2")},
		"quoted, two lines":  {line("notes.md", 1, "plain walrus"), line("a.toml", 1, `password = "amber`), line("a.toml", 2, `cedar"`)},
		// A lone line from an env block, without the heading that says so.
		"lone yaml pair":      {line("notes.md", 1, "plain walrus"), line("compose.yaml", 9, "      region: amber cedar")},
		"lone list value":     {line("notes.md", 1, "plain walrus"), line("a.yml", 9, "          value: cedar")},
		"lone list item":      {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "      - region=cedar")},
		"lone flow map":       {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "    env: {region: cedar}")},
		"lone default":        {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "      region: ${REGION:-cedar}")},
		"lone dollar value":   {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "      region: $amber cedar")},
		"lone json pair":      {line("notes.md", 1, "plain walrus"), line("a.json", 9, `    "region": "amber cedar",`)},
		"lone compact json":   {line("notes.md", 1, "plain walrus"), line("a.json", 1, `{"x":{"region":"cedar"}}`)},
		"lone toml pair":      {line("notes.md", 1, "plain walrus"), line("a.toml", 9, `region = "cedar"`)},
		"lone unit setting":   {line("notes.md", 1, "plain walrus"), line("a.service", 9, "Environment=region=cedar")},
		"lone plist string":   {line("notes.md", 1, "plain walrus"), line("a.plist", 9, "    <string>cedar</string>")},
		"lone block text":     {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "        quiet cedar")},
		"lone block base64":   {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "        cedar==")},
		"lone user and value": {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "        cedar:amber")},
		"lone disabled pair":  {line("notes.md", 1, "plain walrus"), line("a.yaml", 9, "      # region: cedar")},
		"lone line, template": {line("notes.md", 1, "plain walrus"), line("A.YAML.j2", 9, "      region: cedar")},
		"lone line, absolute": {line("notes.md", 1, "plain walrus"), {RelativePath: ".", AbsolutePath: "/w/a.yaml", Content: "region: cedar"}},
		"private key":         {line("notes.md", 1, "plain walrus"), line("a.txt", 1, strings.Split(fakePEM, "\n")[0]), line("a.txt", 2, "cedar")},
	} {
		tr := transcript{steps: []json.RawMessage{json.RawMessage(grepStep("x", results...))}}
		text := tr.markdown(0)
		if strings.Contains(text, hidden) || !strings.Contains(text, "[REDACTED") || !strings.Contains(text, "plain walrus") {
			t.Errorf("%s: %s", name, text)
		}
	}
	// Numbers from grep -n or cat -n do not hide the block either.
	for _, text := range []string{
		"8:  environment:\n9:    region: cedar\n10:    zone: quiet cedar\n11:  image: x",
		"     8\t  environment:\n     9\t    region: cedar\n    10\t    zone: quiet cedar\n    11\t  image: x",
		"1: env:\n2: - name: region\n3:   value: cedar\n4: image: x",
	} {
		if got := redactText(text); strings.Contains(got, hidden) || !strings.HasSuffix(got, "image: x") {
			t.Errorf("got %q", got)
		}
	}
	// A search in a secrets file hides everything it found.
	all := strings.Replace(grepStep("x", line("a", 1, "cedar")), "file:///w", "file:///w/.env", 1)
	if text := (transcript{steps: []json.RawMessage{json.RawMessage(all)}}).markdown(0); strings.Contains(text, hidden) {
		t.Errorf("got %s", text)
	}
}

// Hiding the values of settings files must leave what says where they are, and
// leave other files alone.
func TestSavedFileMatchesKeepSettingNames(t *testing.T) {
	line := func(path, content string) grepResult { return grepResult{RelativePath: path, Content: content} }
	for _, test := range []struct{ path, content, want string }{
		{"a.yaml", "      region: amber", "      region: [REDACTED]"},
		{"a.yaml", "    environment:", "    environment:"},
		{"a.yaml", "  - name:", "  - name:"},
		{"a.yaml", "  script: |", "  script: |"},
		{"a.yaml", "  region: ${REGION}", "  region: ${REGION}"},
		{"a.yaml", "  # Where the walrus lives", "  # Where the walrus lives"},
		{"a.json", `  "environment": {`, `  "environment": {`},
		{"a.json", "  },", "  },"},
		{"a.toml", "[zoo.walrus]", "[zoo.walrus]"},
		{"a.toml", `region = "amber"`, "region = [REDACTED]"},
		{"zoo.go", "\tregion: amber,", "\tregion: amber,"},
		{"yaml.md", "region: amber", "region: amber"},
	} {
		tr := transcript{steps: []json.RawMessage{json.RawMessage(grepStep("x", line(test.path, test.content)))}}
		if text := tr.markdown(0); !strings.Contains(text, "\n1: "+test.want+"\n") {
			t.Errorf("%s: %q: got %s", test.path, test.content, text)
		}
	}
	// A search of one file may not repeat its path.
	one := strings.Replace(grepStep("x", line("", "region: amber")), "file:///w", "file:///w/a.yaml", 1)
	if text := (transcript{steps: []json.RawMessage{json.RawMessage(one)}}).markdown(0); strings.Contains(text, "amber") {
		t.Errorf("got %s", text)
	}
}

func TestSearchFindsWordSavedInPieces(t *testing.T) {
	reply := func(pieces ...string) string {
		var items []string
		for _, p := range pieces {
			items = append(items, fmt.Sprintf(`{"text": {"text": %q}}`, p))
		}
		return step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"steps":[{"content":{"content":[`+strings.Join(items, ",")+`]}}]}`)
	}
	for _, pieces := range [][]string{
		{"Feed the wal", "rus now"},
		{"Feed the \"w", "a", "l", "rus\" now"},
		{"wal", "rus"},
		{"wal", "", "rus"},
		{"WAL", "RUS"},
	} {
		root, dir := emptyRoot(t)
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", message(1, "hello"), reply(pieces...)), day(1))
		c := connect(t, root)
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": "walrus"}, &found)
		if len(found.Sessions) != 1 || found.Sessions[0].Matches[0].Step != 2 {
			t.Errorf("%q: %+v", pieces, found)
		}
		// Text of separate steps is not one word.
		c.decode("search_sessions", map[string]any{"query": "hellofeed"}, &found)
		if len(found.Sessions) != 0 {
			t.Errorf("%q: %+v", pieces, found)
		}
	}
}

// Other records with a "text" string can be saved between two pieces of a reply.
func TestSearchFindsWordAroundOtherTexts(t *testing.T) {
	for name, content := range map[string]string{
		"thought":                        `{"text":{"text":"Feed the wal"}},{"thought":{"summary":[{"text":{"text":"thinking"}}]}},{"text":{"text":"rus now"}}`,
		"citation":                       `{"text":{"text":"Feed the wal","annotations":[{"wordInfo":{"text":"other"}}]}},{"text":{"text":"rus now"}}`,
		"tool call":                      `{"text":{"text":"Feed the w"}},{"toolCall":{"functionCall":{"arguments":{"text":"x"}}}},{"text":{"text":"al"}},{"toolResult":{"functionResult":{"structResult":{"text":""}}}},{"text":{"text":"rus now"}}`,
		"a text that looks like a start": `{"text":{"text":"Feed the wal"}},{"thought":{"summary":[{"text":{"text":"w"}},{"text":{"text":"walr"}}]}},{"text":{"text":"r"}},{"text":{"text":"us now"}}`,
	} {
		root, dir := emptyRoot(t)
		reply := step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"steps":[{"content":{"content":[`+content+`]}}]}`)
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", reply), day(1))
		var found searchOutput
		connect(t, root).decode("search_sessions", map[string]any{"query": "walrus"}, &found)
		if len(found.Sessions) != 1 {
			t.Errorf("%s: %+v", name, found)
		}
	}
}

// The byte filter may pass too much, but every way of cutting a word must pass,
// whatever is saved between the pieces.
func TestPrefilterPassesEverySplit(t *testing.T) {
	const word = "walrus"
	text := func(s string) string { return fmt.Sprintf(`{"text":{"text":%q}}`, s) }
	for cuts := range 1 << (len(word) - 1) {
		var pieces []string
		from := 0
		for i := 1; i <= len(word); i++ {
			if i == len(word) || cuts&(1<<(i-1)) != 0 {
				pieces = append(pieces, text(word[from:i]))
				from = i
			}
		}
		for _, between := range []string{",", "," + text("thinking") + ",", "," + text("w") + "," + text("") + "," + text("s") + ","} {
			data := "[" + strings.Join(pieces, between) + "]"
			if !holdsRuns([]byte(data), []string{word}) {
				t.Errorf("rejected %s", data)
			}
		}
	}
	for _, data := range []string{
		"[" + text("wal") + "," + text("thinking") + "]",
		"[" + text("us now") + "," + text("Feed the wal") + "]",
		`[{"text":"wal"},{"other":"rus"}]`,
	} {
		if holdsRuns([]byte(data), []string{word}) {
			t.Errorf("passed %s", data)
		}
	}
}

// replaceOnce puts a new version of a file in place the first time a search
// looks at its context after every session has been summarized.
type replaceOnce struct {
	context.Context
	store   *Store
	replace func()
	done    bool
}

func (c *replaceOnce) Err() error {
	c.store.mu.Lock()
	summarized := len(c.store.summaries) > 0
	c.store.mu.Unlock()
	if summarized && !c.done {
		c.done = true
		c.replace()
	}
	return c.Context.Err()
}

// The count, times and matches of a hit describe one version of the file, even
// when watch replaces it during the search.
func TestSearchHitComesFromOneRead(t *testing.T) {
	version := func(model string, steps ...string) string {
		return session(idNew, "/w", model, stamp(1), "", steps...)
	}
	old := version("m", message(1, "walrus"))
	grown := version("m", message(1, "walrus"), message(2, "walrus again"))
	for name, f := range map[string]filter{"unfiltered": {}, "filtered": {workspace: "/w"}} {
		for _, warm := range []bool{false, true} {
			// The new copy either grows or gives the word its only occurrence.
			for _, first := range []string{old, version("m", message(1, "otter"))} {
				root, dir := emptyRoot(t)
				write(t, dir, idNew+sidecarSuffix, first, day(1))
				store := NewStore([]string{root})
				entries, _ := store.entries()
				replace := func() { write(t, dir, idNew+sidecarSuffix, grown, day(2)) }
				var ctx context.Context = &replaceOnce{Context: context.Background(), store: store, replace: replace}
				if warm {
					store.summarize(context.Background(), entries[0])
					replace()
					ctx = context.Background()
				}
				res, err := store.search(ctx, entries, f, "walrus", 0, 10, 10)
				if err != nil || len(res.hits) != 1 {
					t.Fatalf("%s, warm %v: %+v, %v", name, warm, res, err)
				}
				hit := res.hits[0]
				if hit.Steps != 2 || hit.MatchingSteps != 2 || hit.Updated != day(2).Format(time.RFC3339) || hit.Source != "sidecar" || hit.ID != idNew {
					t.Errorf("%s, warm %v: %+v", name, warm, hit)
				}
			}
		}
	}

	// A new copy that the filter no longer selects is not a hit.
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, old, day(1))
	store := NewStore([]string{root})
	entries, _ := store.entries()
	ctx := &replaceOnce{Context: context.Background(), store: store, replace: func() {
		write(t, dir, idNew+sidecarSuffix, version("other", message(1, "walrus")), day(2))
	}}
	res, err := store.search(ctx, entries, filter{model: "m"}, "walrus", 0, 10, 10)
	if err != nil || len(res.hits) != 0 {
		t.Errorf("%+v, %v", res, err)
	}
}

func attachment(t *testing.T, media map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(media)
	if err != nil {
		t.Fatal(err)
	}
	return step("USER_INPUT", stamp(1), `"userInput":{"userResponse":"See attached","media":[`+string(raw)+`]}`)
}

// An attachment can be searched by the name its link shows.
func TestSearchFindsAttachmentNames(t *testing.T) {
	for _, name := range []string{
		"draft_v2(final).pdf", "résumé_final.pdf", "report_final (1).pdf", "scan[1].png", "a*b.png",
		"~old~ notes.txt", "a`b.txt", "<b>.png", "x&amp;y.txt", "_x_ (2).md",
	} {
		root, dir := emptyRoot(t)
		media := attachment(t, map[string]string{"uri": "/fixture/" + name})
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", media), day(1))
		var found searchOutput
		connect(t, root).decode("search_sessions", map[string]any{"query": `"` + name + `"`}, &found)
		if len(found.Sessions) != 1 || !strings.Contains(found.Sessions[0].Matches[0].Snippet, "["+name+"](") {
			t.Errorf("%q: %+v", name, found)
		}
	}
}

// Every name of up to three of these pieces reads back from either link line.
func TestShownNamesReadsBackEveryName(t *testing.T) {
	pieces := []string{"a", "_", "*", "~", "`", "\\", "[", "]", "<", ">", "&", "amp;", "#91;", "(", ")", " ", "é", "lt;"}
	var names []string
	for _, a := range pieces {
		for _, b := range pieces {
			for _, c := range pieces {
				names = append(names, "n"+a+b+c+".x")
			}
		}
	}
	for _, field := range []string{"uri", "sourceUri"} {
		for _, name := range names {
			media := attachment(t, map[string]string{field: "/fixture/" + name})
			tr := transcript{steps: []json.RawMessage{json.RawMessage(media)}}
			if text := shownNames(tr.rawMarkdown(0)); !strings.Contains(text, "** ["+name+"](") {
				t.Fatalf("%s %q:\n%s", field, name, text)
			}
		}
	}
}

// A step that viewed or edited a file can be searched by the name its "File:"
// line shows.
func TestSearchFindsFileNames(t *testing.T) {
	kinds := map[string]string{
		"view":          `"viewFile":{"absolutePathUri":%q,"content":"text"}`,
		"view of lines": `"viewFile":{"absolutePathUri":%q,"startLine":3,"endLine":9,"content":"text"}`,
		"picture":       `"viewFile":{"absolutePathUri":%q,"mediaData":{"mimeType":"image/png","uri":"file:///fixture/x.png"}}`,
		"edit":          `"codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":%q}}}}`,
	}
	for kind, members := range kinds {
		stepType := map[bool]string{true: "CODE_ACTION", false: "VIEW_FILE"}[kind == "edit"]
		for _, address := range []string{"file:///fixture/", "/fixture/", "remote://host.example/"} {
			for _, name := range []string{"plain.md", "my_notes (old).md", "draft_v2 final.md", "a_b*c.txt", "x_[1] <b>.md", "x_&amp; (Lines 1-2).md"} {
				root, dir := emptyRoot(t)
				write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", step(stepType, stamp(1), fmt.Sprintf(members, address+name))), day(1))
				var found searchOutput
				connect(t, root).decode("search_sessions", map[string]any{"query": `"` + name + `"`}, &found)
				if len(found.Sessions) != 1 || !strings.Contains(found.Sessions[0].Matches[0].Snippet, name) {
					t.Errorf("%s of %s%s: %+v", kind, address, name, found)
				}
			}
		}
	}
}

// Every form of a "File:" line gives the name back, and other lines stay.
func TestShownNamesOfFileLines(t *testing.T) {
	for line, want := range map[string]string{
		`**File:** [my\_a (b).md](file:///w/my_a%20%28b%29.md)`:              `**File:** [my_a (b).md](file:///w/my_a%20%28b%29.md)`,
		`**File:** [my\_a.md](file:///w/my_a.md) (Lines 1-20)`:               `**File:** [my_a.md](file:///w/my_a.md) (Lines 1-20)`,
		`**File:** [my\_a.md](file:///w/my_a.md) (From line 7)`:              `**File:** [my_a.md](file:///w/my_a.md) (From line 7)`,
		`- **File:** [my\_a.png](file:///w/my_a.png)`:                        `- **File:** [my_a.png](file:///w/my_a.png)`,
		`**File:** [\[\\\&lt;\]\*.md](file:///w/x)`:                          `**File:** [[\&lt;]*.md](file:///w/x)`,
		"text\n**File:** [a\\_b](file:///w/a_b)\nmore \\_ text":              "text\n**File:** [a_b](file:///w/a_b)\nmore \\_ text",
		`**File:** [my\_a.md](file:///w/my_a.md) and more`:                   `**File:** [my\_a.md](file:///w/my_a.md) and more`,
		`> **File:** [my\_a.md](file:///w/my_a.md)`:                          `> **File:** [my\_a.md](file:///w/my_a.md)`,
		`- **Source File:** [my\_a&#91;1&#93;.md](file:///w/my_a%5B1%5D.md)`: `- **Source File:** [my_a[1].md](file:///w/my_a%5B1%5D.md)`,
	} {
		if got := shownNames(line); got != want {
			t.Errorf("%s:\n got %s\nwant %s", line, got, want)
		}
	}
}

// The plain form of a file's name shows and confirms nothing that is hidden.
func TestSearchDoesNotConfirmSecretFileNames(t *testing.T) {
	for _, name := range []string{fakeGH + " (old).md", "x_y " + fakeGH + ".md", "api_key=correct-horse (a).txt"} {
		root, dir := emptyRoot(t)
		view := step("VIEW_FILE", stamp(1), fmt.Sprintf(`"viewFile":{"absolutePathUri":%q,"content":"text"}`, "file:///fixture/"+name))
		write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", view), day(1))
		c := connect(t, root)
		for _, query := range []string{name, fakeGH[:12], "correct-horse"} {
			var found searchOutput
			c.decode("search_sessions", map[string]any{"query": `"` + query + `"`}, &found)
			if len(found.Sessions) != 0 {
				t.Errorf("%q: %+v", query, found)
			}
		}
	}
}

// A name that reads as a token only once its escapes are gone stays hidden.
func TestSearchDoesNotConfirmSecretAttachmentNames(t *testing.T) {
	root, dir := emptyRoot(t)
	// This location holds the token only once it is decoded.
	media := attachment(t, map[string]string{"sourceUri": "file:///fixture/" + strings.Replace(fakeGH, "_", "%5F", 1)})
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", media), day(1))
	c := connect(t, root)
	for _, query := range []string{fakeGH, fakeGH[:12]} {
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": query}, &found)
		if len(found.Sessions) != 0 {
			t.Errorf("%q: %+v", query, found)
		}
	}
}

// A copied or restored file is newer than the session in it.
func TestSearchOrdersByActivity(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idOld+sidecarSuffix, session(idOld, "/w", "m", stamp(1), "", message(1, "walrus")), day(20))
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(9), "", message(9, "walrus")), day(9))
	for i := range 40 { // more than the first batch
		id := fmt.Sprintf("66666666-6666-4666-8666-%012d", i)
		write(t, dir, id+sidecarSuffix, session(id, "/w", "m", stamp(2), "", message(2, "otter")), day(19))
	}
	c := connect(t, root)
	var got []string
	for offset := range 2 {
		var found searchOutput
		c.decode("search_sessions", map[string]any{"query": "walrus", "limit": 1, "offset": offset}, &found)
		if len(found.Sessions) != 1 {
			t.Fatalf("page %d: %+v", offset, found)
		}
		got = append(got, found.Sessions[0].ID)
	}
	if got[0] != idNew || got[1] != idOld {
		t.Errorf("order = %v", got)
	}
}
