package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func search(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"search"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

type searchResultJSON struct {
	Sessions []struct {
		ID, Title, Store, State, Source string
		MatchingSteps                   int `json:"matching_steps"`
		Matches                         []struct {
			mcp.Match
			Open string
		}
	}
	NextOffset int `json:"next_offset"`
	Warnings   []string
}

func searchJSON(t *testing.T, args ...string) searchResultJSON {
	t.Helper()
	out, msg, err := search(append(args, "--format=json")...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, msg)
	}
	var page searchResultJSON
	if err := json.Unmarshal([]byte(out), &page); err != nil || page.Sessions == nil {
		t.Fatalf("%v: expected a sessions array: %v\n%s", args, err, out)
	}
	return page
}

// Let the shell parse the printed command, then pass its arguments to the
// real dispatch without relying on an installed agy-reader.
func openSearchMatch(t *testing.T, command string) string {
	t.Helper()
	args, err := parseCommand(t, command)
	if err != nil {
		t.Fatalf("parse %q: %v", command, err)
	}
	if len(args) < 3 || args[0] != "agy-reader" || args[1] != "show" {
		t.Fatalf("want a show command, got %q", args)
	}
	var out, msg bytes.Buffer
	if err := Run(args[1:], &out, &msg); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, &msg)
	}
	return out.String()
}

func TestSearchSampleAndOpenEachStep(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store's $backup")
	sample, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(root, "conversations", shSample+".trajectory.json"), sample)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	for query, steps := range map[string][]int{"health check": {1, 3, 5}, "handler.go": {3}} {
		out, msg, err := search(query)
		if err != nil || msg != "" {
			t.Fatalf("%s: %v\n%s", query, err, msg)
		}
		page := searchJSON(t, query)
		if len(page.Sessions) != 1 || len(page.Warnings) > 0 || page.NextOffset != 0 {
			t.Fatalf("%s: %+v", query, page)
		}
		h := page.Sessions[0]
		if h.ID != shSample || h.Store != root || h.Title != "The health check returns 200 even when the database is down. Fix it." ||
			h.State != "copy only" || h.Source != "sidecar" || h.MatchingSteps != len(steps) || len(h.Matches) != len(steps) {
			t.Fatalf("%s: %+v", query, h)
		}
		contains(t, "text", out, h.Title, root, h.State)
		if strings.Count(out, "agy-reader show ") != len(steps) {
			t.Errorf("wrong number of commands:\n%s", out)
		}
		for i, m := range h.Matches {
			if m.Step != steps[i] || !strings.Contains(m.Snippet, query) || len([]rune(m.Snippet)) > 300 {
				t.Errorf("%s: match %d: %+v", query, i, m)
			}
			contains(t, "text", out, strings.TrimPrefix(m.Snippet, "## "), m.Open)
			lacks(t, "text", out, fmt.Sprintf("Step %d: ## Step", m.Step))
			context := openSearchMatch(t, m.Open)
			contains(t, "show", context, fmt.Sprintf("## Step %d: %s", m.Step, m.Type),
				fmt.Sprintf("Steps: %d to %d of 5", max(1, m.Step-2), min(5, m.Step+2)), "- Store: "+root)
		}
	}
	if page := searchJSON(t, "handler.go", "unreachable"); len(page.Sessions) != 0 {
		t.Fatalf("words in different steps matched: %+v", page)
	}
}

func TestSearchAcrossStores(t *testing.T) {
	first, dir := showStore(t)
	second, other := showStore(t)
	save := func(dir, id, workspace, model, message string, day int) {
		at := time.Date(2026, 1, day, 12, 0, 0, 0, time.Local).Format(time.RFC3339)
		raw := fmt.Appendf(nil, `{"metadata":{"workspaceUris":[%q]},"generatorMetadata":[{"chatModel":{"modelDisplayName":%q}}],
			"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","metadata":{"createdAt":%q},"userInput":{"userResponse":%q}}]}`, workspace, model, at, message)
		saveAt(t, filepath.Join(dir, id+".trajectory.json"), raw, 10-day) // file order reverses activity
	}
	save(dir, exHealth, "file:///work/alpha", "Blue", "Try the health check", 1)
	save(other, exPricing, "file:///work/beta", "Gold", "Check system health", 2)
	save(other, exHealth, "file:///work/beta", "Gold", "Shadow copy", 3)
	roots := []string{"--root", first, "--root", second, "--root", first}
	for _, tc := range []struct {
		args []string
		ids  []string
		next int
	}{
		{[]string{"HEALTH", "check"}, []string{exPricing, exHealth}, 0},
		{[]string{`"health check"`}, []string{exHealth}, 0},
		{[]string{"check", "--workspace=ALPH"}, []string{exHealth}, 0},
		{[]string{"--model", "olD", "health"}, []string{exPricing}, 0},
		{[]string{"health", "--since=2026-01-02"}, []string{exPricing}, 0},
		{[]string{"--until=2026-01-01", "health"}, []string{exHealth}, 0},
		{[]string{"health", "--model=gold", "--workspace=alpha"}, nil, 0},
		{[]string{"health", "--limit=1"}, []string{exPricing}, 1},
		{[]string{"--offset=1", "health", "--limit=1"}, []string{exHealth}, 0},
		{[]string{"health", "--offset=2"}, nil, 0},
		{[]string{"shadow"}, nil, 0},
	} {
		page := searchJSON(t, append(roots, tc.args...)...)
		var ids []string
		for _, h := range page.Sessions {
			ids = append(ids, h.ID)
			want := map[string]string{exHealth: first, exPricing: second}[h.ID]
			if h.Store != want {
				t.Errorf("store for %s = %q, want %q", h.ID, h.Store, want)
			}
			contains(t, "open", openSearchMatch(t, h.Matches[0].Open), "- Store: "+want, h.Title)
		}
		if !slices.Equal(ids, tc.ids) || page.NextOffset != tc.next || len(page.Warnings) != 0 {
			t.Errorf("%v: got %+v, want %v, next %d", tc.args, page, tc.ids, tc.next)
		}
	}
	out, _, err := search("health", "--limit=1", "--root", first, "--root", second)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "page", out, "--offset=1")
	lacks(t, "page", out, exHealth)
}

func TestSearchBoundsPages(t *testing.T) {
	root, dir := showStore(t)
	step := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"beacon"}}`
	raw := []byte(`{"steps":[` + strings.Repeat(step+",", 20) + step + `]}`)
	for i := range 51 {
		saveAt(t, filepath.Join(dir, fmt.Sprintf("session-%d.trajectory.json", i)), raw, 2)
	}
	for _, tc := range []struct{ limit, per, sessions, matches int }{
		{1, 2, 1, 2}, {0, 0, 10, 3}, {500, 100, 50, 20},
	} {
		page := searchJSON(t, "--root", root, "beacon", fmt.Sprintf("--limit=%d", tc.limit), fmt.Sprintf("--matches-per-session=%d", tc.per))
		if len(page.Sessions) != tc.sessions || page.NextOffset != tc.sessions {
			t.Fatalf("got %d sessions, next %d", len(page.Sessions), page.NextOffset)
		}
		for _, h := range page.Sessions {
			if h.MatchingSteps != 21 || len(h.Matches) != tc.matches {
				t.Fatalf("count or page size: %+v", h)
			}
		}
	}
	// Even a very large offset must scan through the last batch.
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte("{"), 1)
	page := searchJSON(t, "--root", root, "beacon", fmt.Sprintf("--offset=%d", math.MaxInt))
	if len(page.Sessions) != 0 || len(page.Warnings) != 1 {
		t.Errorf("offset past the end lost a warning: %+v", page)
	}
	out, _, err := search("--root", root, "beacon", "--offset=51")
	if err != nil || !strings.Contains(out, "on this page") {
		t.Errorf("a later empty page should not imply no hits: %q %v", out, err)
	}
}

func TestSearchEmptyUnreadableAndOlderCopies(t *testing.T) {
	root, dir := showStore(t)
	args := []string{"--root", root, "missing"}
	out, msg, err := search(args...)
	if err != nil || msg != "" || !strings.Contains(out, "No matches") {
		t.Fatalf("empty store: %v %q %q", err, out, msg)
	}
	if page := searchJSON(t, args...); len(page.Sessions) != 0 || len(page.Warnings) != 0 {
		t.Fatalf("empty store: %+v", page)
	}
	saveAt(t, filepath.Join(dir, exPricing+".trajectory.json"), []byte(`{"steps":null}`), 1)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "older message", ""), 1)
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), exportSession(exHealth, "alpha", "missing from copy", ""), 2)
	for _, filter := range []string{"--workspace=alpha", "--format=text"} {
		partial, msg, err := search(append(args, filter)...)
		if err != nil || partial == out {
			t.Errorf("incomplete search: %v %q", err, partial)
		}
		contains(t, "warning", msg, "1 session(s) could not be read", "1 session(s) were searched in a saved copy older")
	}
	page := searchJSON(t, args...)
	if len(page.Sessions) != 0 || len(page.Warnings) != 2 {
		t.Fatalf("partial miss: %+v", page)
	}
	page = searchJSON(t, "--root", root, "older")
	if len(page.Sessions) != 1 || page.Sessions[0].State != "older copy" || page.Sessions[0].Source != "stale-sidecar" || len(page.Warnings) != 2 {
		t.Fatalf("stale hit: %+v", page)
	}
}

func TestSearchOfflineReadOnlyAndMasked(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	root, dir := showStore(t)
	testfixture.AdvertiseCLIDaemon(t, root, server.URL)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	// Same guesses as TestSearchDoesNotConfirmSecrets in internal/mcp.
	token := "gh" + "p_" + strings.Repeat("a1B2c3D4", 6)
	const password = "correct-horse-battery"
	raw := exportSession(exHealth, "alpha", "Zebra "+token+"\npassword: "+password, "")
	saveAt(t, filepath.Join(dir, token+".trajectory.json"), raw, 1)
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), raw, 2)
	scratch := t.TempDir()
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CACHE_HOME", "USERPROFILE", "TMP", "TEMP", "LOCALAPPDATA"} {
		t.Setenv(name, scratch)
	}
	setDay(t, dir, 1)
	before := testfixture.SnapshotTree(t, root)
	for _, format := range []string{"--format=json", "--format=text"} {
		miss, missMsg, err := search("no-such-word", format)
		if err != nil {
			t.Fatal(err)
		}
		for _, guess := range []string{password, "correct", token, token[:12]} {
			out, msg, err := search(guess, format)
			if err != nil || out != miss || msg != missMsg {
				t.Errorf("hidden value differs from miss: %v %q %q", err, out, msg)
			}
		}
		out, msg, err := search("zebra", format)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, "visible hit", out, "Zebra", "[REDACTED]", "original", "copy only")
		lacks(t, "hit", out+msg, token[4:16], "correct")
	}
	if !maps.Equal(before, testfixture.SnapshotTree(t, root)) || len(testfixture.SnapshotTree(t, scratch)) != 0 || calls.Load() != 0 {
		t.Errorf("store, home or temp files changed or daemon contacted (%d calls)", calls.Load())
	}
}

func TestSearchMasksStoreNamesAndReportsListingFailures(t *testing.T) {
	token := "gh" + "p_" + strings.Repeat("a1B2c3D4", 6)
	root := filepath.Join(t.TempDir(), token)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	if _, _, err := search("beacon"); err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("missing root: %v", err)
	}
	dir := filepath.Join(root, "conversations")
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "beacon", ""), 1)
	page := searchJSON(t, "beacon")
	h := page.Sessions[0]
	contains(t, "masked store", h.Store, "[REDACTED]")
	lacks(t, "masked result", fmt.Sprint(h), token[4:20])
	contains(t, "open", openSearchMatch(t, h.Matches[0].Open), "beacon")

	name := token + ".db"
	if err := os.Symlink(name, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	out, msg, err := search("--root", root, "beacon", "--format=json")
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 1 {
		t.Fatalf("unreadable entry: %v", err)
	}
	contains(t, "partial page", out, "beacon", "warnings", "[REDACTED]")
	contains(t, "message", msg, "warning:", "[REDACTED]")
	lacks(t, "listing failure", out+msg+err.Error(), token[4:20])
}

func TestSearchUsage(t *testing.T) {
	out, msg, err := search("--help")
	if err != nil || out != "" {
		t.Fatalf("help: %v %q", err, out)
	}
	contains(t, "help", msg, "agy-reader search", "phrase", "-root", "-workspace", "-model", "-since", "-until", "-limit", "-offset", "-matches-per-session", "-format")
	for _, args := range [][]string{nil, {` "" `}, {"word", "--root="}, {"word", "--since=yesterday"}, {"--until=bad", "word"},
		{"word", "--offset=-1"}, {"word", "--limit=-1"}, {"word", "--matches-per-session=-1"}, {"word", "--format=md"}} {
		if out, _, err := search(append(args, "--root", t.TempDir())...); err == nil || out != "" {
			t.Errorf("%v: got %q, %v", args, out, err)
		}
	}
}

func TestSearchLiteralIDs(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "newer", ""), 2)
	for _, id := range []string{"last", "latest", " padded ", "-odd'雪"} {
		saveAt(t, filepath.Join(dir, id+".trajectory.json"), exportSession(id, "beta", "match "+id, ""), 1)
	}
	page := searchJSON(t, "--root", root, "match")
	if len(page.Sessions) != 4 {
		t.Fatalf("got %d matches", len(page.Sessions))
	}
	for _, h := range page.Sessions {
		t.Run(h.ID, func(t *testing.T) {
			out := openSearchMatch(t, h.Matches[0].Open)
			contains(t, "context", out, "# Antigravity session "+h.ID+"\n", "match "+h.ID)
		})
	}
}

func TestSearchTerminalSafePaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store\n\x1b[31m")
	if _, _, err := search("--root", root, "word"); err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Errorf("missing root with terminal controls: %q", err)
	}
	if runtime.GOOS == "windows" {
		// NTFS cannot create these names via Win32. Render the same hit directly.
		hit := mcp.SearchHit{Root: root, Matches: []mcp.Match{{Step: 1}}}
		hit.ID = exHealth
		h := describeSearchHit(hit)
		var out bytes.Buffer
		if err := (searchPage{Sessions: []searchSession{h}}).writeText(&out, 0); err != nil {
			t.Fatal(err)
		}
		lacks(t, "terminal controls", out.String(), "\x1b", "store\n")
		contains(t, "open", out.String(), h.Matches[0].Open)
		checkShowArgs(t, h.Matches[0].Open, root, exHealth)
		return
	}
	writeFileT(t, filepath.Join(root, "conversations", exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "word", ""))
	out, msg, err := search("--root", root, "word")
	if err != nil || strings.Contains(out+msg, "\x1b") || !strings.Contains(out, `\0012\0033[31m')" -- `) {
		t.Fatalf("unsafe text: %q %q %v", out, msg, err)
	}
	page := searchJSON(t, "--root", root, "word")
	contains(t, "open", openSearchMatch(t, page.Sessions[0].Matches[0].Open), "word")
}

func TestSearchFiltersCannotConfirmHiddenValues(t *testing.T) {
	root, dir := showStore(t)
	token := "gh" + "p_" + strings.Repeat("a1B2c3D4", 6)
	raw := fmt.Appendf(nil, `{"metadata":{"workspaceUris":["file:///work/%s"]},
		"generatorMetadata":[{"chatModel":{"modelDisplayName":"Blue %s"}}],
		"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"visible"}}]}`, token, token)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), raw)
	for _, flag := range []string{"--model", "--workspace"} {
		for _, guess := range []string{token, token[4:16]} {
			page := searchJSON(t, "--root", root, flag, guess, "visible")
			if len(page.Sessions) != 0 || len(page.Warnings) != 0 {
				t.Errorf("%s confirmed a hidden value: %+v", flag, page)
			}
		}
	}
	if page := searchJSON(t, "--root", root, "--model=blue", "visible"); len(page.Sessions) != 1 {
		t.Errorf("visible part of model did not match: %+v", page)
	}
}

func TestSearchWarnsAboutSkippedStepsEvenOnMiss(t *testing.T) {
	root, dir := showStore(t)
	raw := []byte(`{"steps":[null,{"type":7},"text",
		{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"exitCode":"bad"}},
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"visible"}}]}`)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), raw)
	for _, query := range []string{"absent", "bad", "visible"} {
		page := searchJSON(t, "--root", root, query)
		contains(t, query, strings.Join(page.Warnings, " "), "4 step(s) could not be decoded")
		if query == "visible" {
			if len(page.Sessions) != 1 || page.Sessions[0].Matches[0].Step != 5 {
				t.Errorf("lost a good step beside unreadable steps: %+v", page)
			}
		} else if len(page.Sessions) != 0 {
			t.Errorf("matched an unreadable step: %+v", page)
		}
	}
}

func TestSearchWarnsWhenOlderCopyFailsFilter(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "early", ""), 1)
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), exportSession(exHealth, "beta", "later", ""), 2)
	page := searchJSON(t, "--root", root, "--workspace=beta", "later")
	if len(page.Sessions) != 0 || len(page.Warnings) != 1 {
		t.Fatalf("an older copy cannot rule out a match: %+v", page)
	}
	contains(t, "warning", page.Warnings[0], "older")
}

func TestSearchUnreadableNewerCopy(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "early", ""))
	name := exHealth + ".trajectory.unverified.json"
	if err := os.Symlink(name, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	out, msg, err := search("--root", root, "early", "--format=json")
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 1 {
		t.Errorf("listing failure: %v", err)
	}
	contains(t, "page", out, "warnings", "older copy", "early")
	contains(t, "warning", msg, name)

	// The copy that was read still dates the conversation.
	setDay(t, filepath.Join(dir, exHealth+".trajectory.json"), 5)
	out, _, _ = search("--root", root, "early", "--since=2026-01-02")
	contains(t, "since", out, "Step 1")
	list, _, _ := show("--root", root, "--list")
	contains(t, "list", list, "2026-01-05")
}

func TestSearchCommandEvidence(t *testing.T) {
	root, dir := showStore(t)
	raw := []byte(`{"steps":[
		{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","runCommand":{"proposedCommandLine":"echo planned","combinedOutput":{}}},
		{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo actual"}}]}`)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), raw)
	page := searchJSON(t, "--root", root, "echo")
	if len(page.Sessions) != 1 || len(page.Sessions[0].Matches) != 2 {
		t.Fatalf("missing commands: %+v", page)
	}
	proposal, actual := page.Sessions[0].Matches[0], page.Sessions[0].Matches[1]
	contains(t, "proposal", proposal.Snippet, "Proposed", "planned")
	lacks(t, "proposal", proposal.Snippet, "Command Execution")
	contains(t, "actual", actual.Snippet, "actual", "Exit Code:** `unknown`")
	contains(t, "context", openSearchMatch(t, proposal.Open), "Proposed", "planned")
}

func TestSearchEscapesAndLongQueries(t *testing.T) {
	root, dir := showStore(t)
	long := strings.Repeat("界", 600)
	raw := fmt.Appendf(nil, `{"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT",
		"userInput":{"userResponse":"\u0062eacon 🌊 check --dry-run %s"}}]}`, long)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), raw)
	if page := searchJSON(t, "--root", root, "BEACON"); len(page.Sessions) != 1 {
		t.Errorf("missed a JSON escape: %+v", page)
	}
	page := searchJSON(t, "--root", root, long)
	if len(page.Sessions) != 1 || len([]rune(page.Sessions[0].Matches[0].Snippet)) > 300 {
		t.Error("long query must return a short excerpt")
	}
	out, msg, err := search("--root", root, "--", "check", "--dry-run")
	if err != nil || !strings.Contains(out, "🌊 check --dry-run") {
		t.Errorf("literal arguments after --: %v %q %q", err, out, msg)
	}
	// A -- supplied as a flag's value does not end flag parsing.
	if page := searchJSON(t, "--root", root, "--model", "--", "check"); len(page.Sessions) != 0 {
		t.Errorf("unexpected model match: %+v", page)
	}
}

func TestSearchCanceled(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "visible", ""))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out, msg bytes.Buffer
	err := RunSearch(ctx, []string{"--root", root, "visible"}, &out, &msg)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 || msg.Len() != 0 {
		t.Errorf("canceled search: %v %q %q", err, &out, &msg)
	}
}

func TestSearchMasksSecretsSplitByInvisibleCharacters(t *testing.T) {
	root, dir := showStore(t)
	secret := "ghp_\u200b" + strings.Repeat("Ab3dEf6h", 5)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "alpha", "deploy "+secret, ""))
	out, msg, err := search("--root", root, "deploy")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, "text", out+msg, "Ab3dEf6h")
	contains(t, "text", out, "deploy [REDACTED]")
}
