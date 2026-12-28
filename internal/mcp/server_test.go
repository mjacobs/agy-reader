package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const (
	idNew    = "11111111-1111-4111-8111-111111111111"
	idOld    = "22222222-2222-4222-8222-222222222222"
	idChild  = "33333333-3333-4333-8333-333333333333"
	idDB     = "44444444-4444-4444-8444-444444444444"
	idBroken = "55555555-5555-4555-8555-555555555555"
)

// step builds a step with a payload given as JSON members.
func step(kind, at, members string) string {
	if members != "" {
		members = "," + members
	}
	return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_%s","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q}%s}`, kind, at, members)
}

func session(id, workspace, model, created, extra string, steps ...string) string {
	return fmt.Sprintf(`{"cascadeId":%q,"metadata":{"createdAt":%q,"workspaces":[{"workspaceFolderAbsoluteUri":"file://%s"}]%s},
		"generatorMetadata":[{"chatModel":{"modelDisplayName":%q}}],"steps":[%s]}`, id, created, workspace, extra, model, strings.Join(steps, ","))
}

func write(t *testing.T, dir, name, content string, mod time.Time) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func day(d int) time.Time { return time.Date(2026, 3, d, 12, 0, 0, 0, time.UTC) }

func stamp(d int) string { return day(d).Format(time.RFC3339Nano) }

// fixtureRoot is a store with a session of every kind the server meets.
func fixtureRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(`{"CommandLine":"make check","Cwd":"/work/alpha"}`)
	toolStep := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_ERROR","metadata":{"createdAt":%q,
		"toolCall":{"id":"c1","name":"run_command","argumentsJson":%s}},"error":{"shortError":"exit 2"},
		"runCommand":{"commandLine":"make check","cwd":"/work/alpha","exitCode":2,"combinedOutput":{"full":"Zebra crossing failed\npassword: %s"}}}`, stamp(10), args, fakeValue)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/work/alpha", "Gemini Pro", stamp(9), "",
		step("USER_INPUT", stamp(9), `"userInput":{"userResponse":"Fix the   zebra\ntest, my token is `+fakeGH+`"}`),
		step("PLANNER_RESPONSE", stamp(9), `"plannerResponse":{"response":"Running the checks.","toolCalls":[{"id":"c1","name":"run_command","argumentsJson":`+string(args)+`},{"id":"c2","name":"write_file","argumentsJson":"{}"}]}`),
		toolStep,
	), day(10))
	write(t, dir, idOld+sidecarSuffix, session(idOld, "/work/beta", "Gemini Flash", stamp(1), "",
		step("USER_INPUT", stamp(1), `"userInput":{"userResponse":"Describe the giraffe"}`)), day(1))
	write(t, dir, idChild+sidecarSuffix, session(idChild, "/work/alpha", "Gemini Flash", stamp(5), `,"parentConversationId":"`+idNew+`","subagentSpec":{"initialPrompt":"Count the zebras"}`,
		step("SYSTEM_MESSAGE", stamp(5), `"systemMessage":{"message":"Count the zebras"}`)), day(5))
	write(t, dir, idBroken+sidecarSuffix, `{"cascadeId":"`+idBroken+`","steps":[{"type":`, day(2))

	// A session the watcher has not synced, still open in WAL mode.
	path := filepath.Join(dir, idDB+".db")
	db := testfixture.Source(t, path, []byte(`{"trajectoryId":"`+idDB+`","cascadeId":"`+idDB+`","trajectoryType":"CORTEX_TRAJECTORY_TYPE_CASCADE","source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{"createdAt":"2026-03-07T12:00:00Z"},
		"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-03-07T12:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Feed the walrus"}},
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-03-07T12:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Deleted later"}}]}`))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
	testfixture.Exec(t, db, "DELETE FROM steps WHERE idx=1") // only the log knows
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture has no active WAL: %v", err)
	}
	return root
}

type client struct {
	t       *testing.T
	session *sdk.ClientSession
}

func connect(t *testing.T, roots ...string) client {
	t.Helper()
	ctx := context.Background()
	near, far := sdk.NewInMemoryTransports()
	server, err := NewServer(NewStore(roots), "test").Connect(ctx, near, nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, far, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close(); _ = server.Wait() })
	return client{t, session}
}

func (c client) call(tool string, args map[string]any) (string, bool) {
	c.t.Helper()
	res, err := c.session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		c.t.Fatal(err)
	}
	return res.Content[0].(*sdk.TextContent).Text, res.IsError
}

func (c client) decode(tool string, args map[string]any, out any) {
	c.t.Helper()
	text, failed := c.call(tool, args)
	if failed {
		c.t.Fatalf("%s failed: %s", tool, text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		c.t.Fatal(err)
	}
}

func TestToolsAreReadOnly(t *testing.T) {
	c := connect(t, t.TempDir())
	res, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if a := tool.Annotations; a == nil || !a.ReadOnlyHint || *a.DestructiveHint || *a.OpenWorldHint {
			t.Errorf("%s is not marked read-only and local", tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"get_handoff", "get_session", "get_tool_calls", "list_sessions", "search_sessions"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v", names)
	}
}

func TestListSessions(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"all, newest first": {nil, []string{idNew, idDB, idChild, idOld}},
		"workspace":         {map[string]any{"workspace": "ALPHA"}, []string{idNew, idChild}},
		"model":             {map[string]any{"model": "flash"}, []string{idChild, idOld}},
		"both":              {map[string]any{"model": "flash", "workspace": "beta"}, []string{idOld}},
		"since":             {map[string]any{"since": "2026-03-06T00:00:00Z"}, []string{idNew, idDB}},
		"until":             {map[string]any{"until": "2026-03-05T12:00:01Z"}, []string{idChild, idOld}},
		"active in range":   {map[string]any{"since": "2026-03-09T18:00:00Z", "until": "2026-03-09T19:00:00Z"}, []string{idNew}},
		"nothing":           {map[string]any{"workspace": "gamma"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var out listOutput
			c.decode("list_sessions", tc.args, &out)
			var got []string
			for _, s := range out.Sessions {
				got = append(got, s.ID)
			}
			if !slices.Equal(got, tc.want) || out.Total != len(tc.want) {
				t.Errorf("got %v (total %d), want %v", got, out.Total, tc.want)
			}
		})
	}

	var out listOutput
	c.decode("list_sessions", nil, &out)
	first := out.Sessions[0]
	if !strings.HasPrefix(first.Title, "Fix the zebra test, my token is "+redacted) || first.Steps != 3 || first.Source != "sidecar" {
		t.Errorf("summary = %+v", first)
	}
	if !slices.Equal(first.Workspaces, []string{"/work/alpha"}) || !slices.Equal(first.Models, []string{"Gemini Pro"}) {
		t.Errorf("summary = %+v", first)
	}
	if s := out.Sessions[1]; s.Source != "offline" || s.Title != "Feed the walrus" {
		t.Errorf("unsynced session = %+v", s)
	}
	if s := out.Sessions[2]; s.ParentID != idNew || s.Title != "Count the zebras" {
		t.Errorf("subagent = %+v", s)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], idBroken) {
		t.Errorf("warnings = %q", out.Warnings)
	}

	var ids []string
	for offset := 0; ; {
		var page listOutput
		c.decode("list_sessions", map[string]any{"limit": 3, "offset": offset}, &page)
		for _, s := range page.Sessions {
			ids = append(ids, s.ID)
		}
		if offset = page.NextOffset; offset == 0 {
			break
		}
	}
	if !slices.Equal(ids, []string{idNew, idDB, idChild, idOld}) {
		t.Errorf("pages gave %v", ids)
	}
	if text, failed := c.call("list_sessions", map[string]any{"since": "yesterday"}); !failed || !strings.Contains(text, "YYYY-MM-DD") {
		t.Errorf("bad date: %q", text)
	}
}

func TestUntilDateIncludesTheDay(t *testing.T) {
	f, err := newFilter("", "2026-03-05", "", "")
	if want := time.Date(2026, 3, 6, 0, 0, 0, 0, time.Local); err != nil || !f.until.Equal(want) {
		t.Errorf("until = %v, %v", f.until, err)
	}
}

func TestSearchSessions(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	for query, want := range map[string][]string{
		"ZEBRA":             {idNew, idChild},
		"zebra crossing":    {idNew},
		"walrus":            {idDB},
		`"zebra crossing"`:  {idNew},
		`"crossing zebra"`:  nil,
		"zebra giraffe":     nil,
		"nothing like this": nil,
	} {
		var out searchOutput
		c.decode("search_sessions", map[string]any{"query": query}, &out)
		var got []string
		for _, s := range out.Sessions {
			got = append(got, s.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", query, got, want)
		}
	}
	var out searchOutput
	c.decode("search_sessions", map[string]any{"query": "crossing"}, &out)
	if m := out.Sessions[0].Matches[0]; m.Step != 3 || m.Type != "RUN_COMMAND" || !strings.Contains(m.Snippet, "Zebra crossing failed") {
		t.Errorf("match = %+v", m)
	}
	c.decode("search_sessions", map[string]any{"query": "zebra", "limit": 1}, &out)
	if len(out.Sessions) != 1 || out.NextOffset != 1 {
		t.Errorf("first page = %+v", out)
	}
	c.decode("search_sessions", map[string]any{"query": "zebra", "model": "flash"}, &out)
	if len(out.Sessions) != 1 || out.Sessions[0].ID != idChild {
		t.Errorf("filtered = %+v", out)
	}
	if _, failed := c.call("search_sessions", map[string]any{"query": ` "" `}); !failed {
		t.Error("an empty query should fail")
	}
}

// A right guess at a hidden value must look like a wrong one.
func TestSearchDoesNotConfirmSecrets(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	for _, guess := range []string{fakeValue, "correct", fakeGH, fakeGH[:12]} {
		var out searchOutput
		c.decode("search_sessions", map[string]any{"query": guess}, &out)
		if len(out.Sessions) != 0 {
			t.Errorf("search found hidden text %q: %+v", guess, out.Sessions)
		}
	}
}

func TestGetSessionPages(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var steps []string
	for i := range 12 {
		text := fmt.Sprintf("marker%d ", i+1)
		if i == 5 { // longer than a page, with a secret on every possible cut
			text += strings.Repeat("é"+fakeGH+" ", 40)
		}
		steps = append(steps, step("USER_INPUT", stamp(1), `"userInput":{"userResponse":"`+text+`"}`))
	}
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", steps...), day(1))
	c := connect(t, root)

	next := regexp.MustCompile(`start_step=(\d+)(?:, step_offset=(\d+))?\n$`)
	args := map[string]any{"session_id": idNew, "max_chars": 300, "max_steps": 4}
	var all strings.Builder
	pages := 0
	for {
		text, failed := c.call("get_session", args)
		if failed || pages > 100 {
			t.Fatalf("page %d: %s", pages, text)
		}
		if strings.Contains(text, fill[:8]) {
			t.Fatalf("a page break exposed part of a token: %s", text)
		}
		pages++
		all.WriteString(text)
		m := next.FindStringSubmatch(text)
		if m == nil {
			if !strings.HasSuffix(text, "End of session.\n") {
				t.Fatalf("page has no ending: %s", text)
			}
			break
		}
		args["start_step"], _ = strconv.Atoi(m[1])
		args["step_offset"], _ = strconv.Atoi(m[2])
	}
	for i := range 12 {
		if want := fmt.Sprintf("## Step %d: USER_INPUT", i+1); strings.Count(all.String(), want+" ") != 1 {
			t.Errorf("%q appears %d times", want, strings.Count(all.String(), want+" "))
		}
		if !strings.Contains(all.String(), fmt.Sprintf("marker%d ", i+1)) && !strings.Contains(all.String(), fmt.Sprintf("marker%d\n", i+1)) {
			t.Errorf("step %d lost its text", i+1)
		}
	}
	if pages < 4 {
		t.Errorf("only %d pages", pages)
	}
	for _, bad := range []map[string]any{
		{"session_id": idNew, "start_step": 13},
		{"session_id": idNew, "step_offset": 100000},
		{"session_id": "../../etc/passwd"},
		{"session_id": ""},
	} {
		if text, failed := c.call("get_session", bad); !failed {
			t.Errorf("%v should fail, got %s", bad, text)
		}
	}
}

func TestGetSessionReadsUnsyncedDatabase(t *testing.T) {
	text, failed := connect(t, fixtureRoot(t)).call("get_session", map[string]any{"session_id": strings.ToUpper(idDB)})
	if failed || !strings.Contains(text, "Feed the walrus") || !strings.Contains(text, "- Source: offline") || strings.Contains(text, "Deleted later") {
		t.Errorf("got %s", text)
	}
}

// A sidecar older than its session file loses to the file, and still serves
// when the file cannot be decoded.
func TestStaleSidecar(t *testing.T) {
	root := fixtureRoot(t)
	dir := filepath.Join(root, "conversations")
	old := session(idDB, "/w", "m", stamp(3), "", step("USER_INPUT", stamp(3), `"userInput":{"userResponse":"older copy"}`))
	write(t, dir, idDB+sidecarSuffix, old, day(3))
	text, _ := connect(t, root).call("get_session", map[string]any{"session_id": idDB})
	if !strings.Contains(text, "Feed the walrus") || strings.Contains(text, "older copy") {
		t.Errorf("stale sidecar won: %s", text)
	}

	write(t, dir, idOld+".db", "not a database", day(20))
	text, _ = connect(t, root).call("get_session", map[string]any{"session_id": idOld})
	if !strings.Contains(text, "giraffe") || !strings.Contains(text, "Warning: this transcript may miss") {
		t.Errorf("stale sidecar was not used, or not marked: %s", text)
	}
}

func TestGetToolCalls(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	var out callsOutput
	c.decode("get_tool_calls", map[string]any{"session_id": idNew}, &out)
	if out.Total != 2 || len(out.Calls) != 2 {
		t.Fatalf("calls = %+v", out)
	}
	if p := out.Calls[0]; p.Name != "write_file" || p.Status != "NOT_RUN" || p.Step != 2 {
		t.Errorf("proposed call = %+v", p)
	}
	ran := out.Calls[1]
	if ran.ID != "c1" || ran.Name != "run_command" || ran.Status != "ERROR" || ran.Error != "exit 2" || ran.Step != 3 || ran.Result != "" {
		t.Errorf("call = %+v", ran)
	}
	if !strings.Contains(ran.Arguments, `"CommandLine":"make check"`) {
		t.Errorf("arguments = %s", ran.Arguments)
	}
	c.decode("get_tool_calls", map[string]any{"session_id": idNew, "name": "RUN", "include_results": true}, &out)
	if out.Total != 1 || !strings.Contains(out.Calls[0].Result, "Zebra crossing failed") || strings.Contains(out.Calls[0].Result, fakeValue) {
		t.Errorf("result = %+v", out)
	}
	c.decode("get_tool_calls", map[string]any{"session_id": idNew, "include_results": true, "max_chars": 20, "limit": 1, "offset": 1}, &out)
	if got := out.Calls[0]; !got.Truncated || len([]rune(got.Result)) != 20 {
		t.Errorf("truncated call = %+v", got)
	}
}

// snapshot records every file's content and times under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := ""
		if !d.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		out[path] = fmt.Sprint(info.Mode(), info.Size(), info.ModTime().UnixNano(), sum)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestServerLeavesStoreUntouched(t *testing.T) {
	root := fixtureRoot(t)
	// A cleanly closed WAL database: opening it in place would create -wal and
	// -shm files beside it.
	quiet := filepath.Join(root, "conversations", idOld+".db")
	db := testfixture.Source(t, quiet, []byte(`{"trajectoryId":"`+idOld+`","cascadeId":"`+idOld+`","trajectoryType":"CORTEX_TRAJECTORY_TYPE_CASCADE","source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{}}`))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	// Use a sentinel after fixture creation. Even a create/delete pair that
	// leaves no files behind must be detected by the directory timestamp.
	if err := os.Chtimes(filepath.Dir(quiet), day(1), day(1)); err != nil {
		t.Fatal(err)
	}

	before := snapshot(t, root)
	c := connect(t, root)
	c.call("list_sessions", nil)
	c.call("search_sessions", map[string]any{"query": "zebra"})
	for _, id := range []string{idNew, idOld, idDB, idBroken} {
		c.call("get_session", map[string]any{"session_id": id})
		c.call("get_tool_calls", map[string]any{"session_id": id, "include_results": true})
		c.call("get_handoff", map[string]any{"session_id": id})
	}
	after := snapshot(t, root)
	for path, want := range before {
		if after[path] != want {
			t.Errorf("%s changed: %s -> %s", path, want, after[path])
		}
	}
	if len(after) != len(before) {
		t.Errorf("store has %d entries, had %d", len(after), len(before))
	}
	if left := snapshot(t, temp); len(left) != 1 {
		t.Errorf("private copies left behind: %v", left)
	}
}

// No tool may return a planted secret, whatever field it sits in.
func TestNoToolReturnsPlantedSecrets(t *testing.T) {
	c := connect(t, fixtureRoot(t))
	for tool, args := range map[string]map[string]any{
		"list_sessions":   nil,
		"search_sessions": {"query": "zebra", "matches_per_session": 20},
		"get_session":     {"session_id": idNew},
		"get_handoff":     {"session_id": idNew},
		"get_tool_calls":  {"session_id": idNew, "include_results": true, "max_chars": 20000},
	} {
		text, failed := c.call(tool, args)
		if failed {
			t.Errorf("%s failed: %s", tool, text)
		}
		for _, secret := range []string{fakeValue, fill} {
			if strings.Contains(text, secret) {
				t.Errorf("%s returned a planted secret: %s", tool, text)
			}
		}
	}
}
