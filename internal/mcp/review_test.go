package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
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
