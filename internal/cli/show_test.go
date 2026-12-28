package cli

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/testperm"
)

const shSample = "22222222-2222-2222-2222-222222222222"

// show runs agy-reader show and returns its output, its messages and its error.
func show(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"show"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

func showStore(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	markCLIRoot(t, root)
	return root, filepath.Join(root, "conversations")
}

// saveAt writes a file last changed on the given day of January 2026.
func saveAt(t *testing.T, path string, data []byte, day int) {
	t.Helper()
	writeFileT(t, path, data)
	setDay(t, path, day)
}

func setDay(t *testing.T, path string, day int) {
	t.Helper()
	at := time.Date(2026, 1, day, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func saveDatabase(t *testing.T, path string, raw []byte, day int) {
	t.Helper()
	if err := testfixture.Source(t, path, raw).Close(); err != nil {
		t.Fatal(err)
	}
	setDay(t, path, day)
}

func contains(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q:\n%s", what, want, text)
		}
	}
}

func lacks(t *testing.T, what, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Errorf("%s has %q:\n%s", what, bad, text)
		}
	}
}

func rowOf(out, id string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, id) {
			return strings.Join(strings.Fields(line), " ")
		}
	}
	return ""
}

func TestShowOpensTheSampleFromItsCopyAlone(t *testing.T) {
	root, dir := showStore(t)
	sample, err := os.ReadFile("../render/testdata/readme_sample.trajectory.json")
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(dir, shSample+".trajectory.json"), sample)

	out, msg, err := show("--list", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 19, 0, time.UTC).Local().Format("2006-01-02 15:04")
	if want := shSample + " " + at + " cli copy only The health check returns 200 even when the database is down. Fix it."; rowOf(out, shSample) != want {
		t.Errorf("row = %q, want %q", rowOf(out, shSample), want)
	}
	contains(t, "message", msg, "agy-reader show latest")

	for _, name := range []string{"latest", "last", shSample, "22222222", "2"} {
		out, msg, err := show(name, "--root", root)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		contains(t, name, out, "- Steps: 1 to 5 of 5\n", "- Source: saved copy, not verified\n", "- Store: "+root+"\n",
			"## Step 3: CODE_ACTION", "+	if err := h.db.PingContext", "## Step 4: RUN_COMMAND", "`go test ./internal/health`", "**Exit Code:** `0`")
		contains(t, "warning", msg, "the session file is gone; showing the saved copy, not verified")
	}

	for _, tc := range []struct {
		args  []string
		steps string
	}{
		{[]string{"--around", "3", "22222222"}, "1 to 5 of 5"},
		{[]string{"22222222", "--around=3", "--context=1"}, "2 to 4 of 5"},
		{[]string{"latest", "--around=3", "--context=0"}, "3 to 3 of 5"},
		{[]string{"latest", "--around=1", "--context=1"}, "1 to 2 of 5"},
		{[]string{"latest", "--around=5", "--context=9223372036854775807"}, "1 to 5 of 5"},
	} {
		out, _, err := show(append(tc.args, "--root", root)...)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		var first, last, total int
		if _, err := fmt.Sscanf(tc.steps, "%d to %d of %d", &first, &last, &total); err != nil {
			t.Fatal(err)
		}
		contains(t, fmt.Sprint(tc.args), out, "- Steps: "+tc.steps+"\n")
		for i := 1; i <= total; i++ {
			if got, want := strings.Contains(out, fmt.Sprintf("## Step %d:", i)), i >= first && i <= last; got != want {
				t.Errorf("%v: step %d shown = %v, want %v", tc.args, i, got, want)
			}
		}
	}
}

func TestShowRefusesUnclearArguments(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "Only step", ""))
	for want, args := range map[string][]string{
		"show needs --list":               nil,
		"or one conversation id":          {"aaaa", "bbbb"},
		"show needs --list, latest":       {" "},
		"leave it out":                    {"--list", "aaaa"},
		"leave it out to open one":        {"--list", "--around=1"},
		"counts steps from 1":             {"--around=0", "aaaa"},
		"cannot be negative":              {"--context=-1", "aaaa"},
		"has 1 step(s); there is no step": {"--around=2", "aaaa"},
		`starts with "ffff"`:              {"ffff"},
	} {
		out, _, err := show(append(args, "--root", root)...)
		if err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("%v: error %v, want %q; output %q", args, err, want, out)
		}
	}
}

// Every source state in one store: what the list calls it, and what opens.
func TestShowSourceStates(t *testing.T) {
	const (
		original  = "aaaa0001-0000-4000-8000-000000000001"
		both      = "aaaa0002-0000-4000-8000-000000000002"
		stale     = "aaaa0003-0000-4000-8000-000000000003"
		staleOnly = "aaaa0004-0000-4000-8000-000000000004"
		blocked   = "aaaa0005-0000-4000-8000-000000000005"
		damaged   = "aaaa0006-0000-4000-8000-000000000006"
		broken    = "aaaa0007-0000-4000-8000-000000000007"
		neither   = "aaaa0008-0000-4000-8000-000000000008"
		copyOnly  = "aaaa0009-0000-4000-8000-000000000009"
	)
	root, dir := showStore(t)
	db := func(id string) string { return filepath.Join(dir, id+".db") }
	sidecar := func(id string) string { return filepath.Join(dir, id+".trajectory.json") }
	text := func(id, message string) []byte { return exportSession(id, "shop-api", message, "") }

	saveDatabase(t, db(original), text(original, "From the original"), 1)
	saveDatabase(t, db(both), text(both, "From the original"), 2)
	saveAt(t, sidecar(both), text(both, "From the copy"), 2)
	saveDatabase(t, db(stale), text(stale, "From the original"), 4)
	saveAt(t, sidecar(stale), text(stale, "From the copy"), 3)
	saveAt(t, db(staleOnly), []byte("not a database"), 6)
	saveAt(t, sidecar(staleOnly), text(staleOnly, "From the copy"), 5)
	if err := os.Symlink(filepath.Base(db(blocked)), db(blocked)); err != nil {
		t.Fatal(err)
	}
	saveAt(t, sidecar(blocked), text(blocked, "From the copy"), 7)
	saveDatabase(t, db(damaged), text(damaged, "From the original"), 8)
	saveAt(t, sidecar(damaged), []byte(`{"steps":[{"type":`), 8)
	saveAt(t, sidecar(broken), []byte(`{"steps":[{"type":`), 9)
	saveAt(t, db(neither), []byte("not a database"), 10)
	saveAt(t, sidecar(neither), []byte("null"), 10)
	saveAt(t, sidecar(copyOnly), text(copyOnly, "From the copy"), 11)

	list, msg, err := show("--list", "--root", root)
	// The user named the store, so an entry that cannot be listed is an error.
	if err == nil || !strings.Contains(err.Error(), blocked+".db") {
		t.Errorf("error = %v, want one that names %s.db", err, blocked)
	}
	contains(t, "message", msg, damaged+": the saved copy "+damaged+".trajectory.json could not be read",
		broken+": read "+broken+".trajectory.json", neither+": read "+neither+".trajectory.json",
		"3 conversation(s) are listed from a copy older")

	for _, tc := range []struct{ id, state, title, opens, source, warning string }{
		{original, "original", "From the original", "From the original", "session file", ""},
		{both, "original+copy", "From the copy", "From the original", "session file", ""},
		{stale, "older copy", "From the copy", "From the original", "session file", ""},
		{staleOnly, "older copy", "From the copy", "From the copy", "saved copy, not verified", "showing a saved copy older than it"},
		{blocked, "older copy", "From the copy", "From the copy", "saved copy, not verified", "could not be read; showing the saved copy, which may miss"},
		{damaged, "original", "From the original", "From the original", "session file", ""},
		{broken, "unreadable", "(could not be read)", "", "", broken + ".trajectory.json"},
		{neither, "unreadable", "(could not be read)", "", "", neither + ".db"},
		{copyOnly, "copy only", "From the copy", "From the copy", "saved copy, not verified", "the session file is gone"},
	} {
		if row := rowOf(list, tc.id); !strings.HasSuffix(row, " cli "+tc.state+" "+tc.title) {
			t.Errorf("row = %q, want state %q and title %q", row, tc.state, tc.title)
		}
		out, msg, err := show(tc.id, "--root", root)
		if tc.opens == "" {
			if err == nil || !strings.Contains(err.Error(), tc.warning) || out != "" {
				t.Errorf("%s: error = %v, want %q; output %q", tc.id, err, tc.warning, out)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.id, err)
			continue
		}
		contains(t, tc.id, out, tc.opens, "- Source: "+tc.source+"\n")
		contains(t, tc.id+" warnings", msg, tc.warning)
		if tc.warning == "" && strings.Contains(msg, "showing") {
			t.Errorf("%s: unexpected fallback warning: %s", tc.id, msg)
		}
	}

	// The unreadable ones are newer than nothing here but copyOnly.
	if err := os.Remove(sidecar(copyOnly)); err != nil {
		t.Fatal(err)
	}
	out, msg, err := show("latest", "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest", out, "# Antigravity session "+damaged)
	contains(t, "latest warnings", msg, "skipping "+neither, "skipping "+broken, blocked+".db")
}

// An older .pb must not pass for the .db that replaced it and cannot be opened.
func TestShowOlderSessionFile(t *testing.T) {
	root, dir := showStore(t)
	testfixture.LegacySource(t, filepath.Join(dir, exHealth+".pb"), exportSession(exHealth, "shop-api", "Before the fork", ""))
	if err := os.Symlink(exHealth+".db", filepath.Join(dir, exHealth+".db")); err != nil {
		t.Fatal(err)
	}
	list, _, _ := show("--list", "--root", root)
	contains(t, "list", list, "older copy", "Before the fork")
	out, msg, err := show(exHealth, "--root", root)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "transcript", out, "Before the fork", "- Source: older session file")
	contains(t, "warnings", msg, "current session file could not be opened")

	// A saved copy can hold what followed the fork, so it goes first.
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "After the fork", ""))
	if out, _, err = show(exHealth, "--root", root); err != nil {
		t.Fatal(err)
	}
	contains(t, "transcript", out, "After the fork", "- Source: saved copy, not verified")

	// The older file can be a worker's. latest opens the copy, so it goes by that.
	testfixture.LegacySource(t, filepath.Join(dir, exHealth+".pb"),
		exportSession(exHealth, "shop-api", "Old worker", `,"parentConversationId":"`+exHealth2+`"`))
	for _, command := range []string{"show", "brief"} {
		var stdout, stderr bytes.Buffer
		if err := Run([]string{command, "--root", root, "latest"}, &stdout, &stderr); err != nil {
			t.Fatalf("%s: %v\n%s", command, err, stderr.String())
		}
		contains(t, command, stdout.String(), "After the fork")
	}
}

func TestShowAsksWhichConversation(t *testing.T) {
	first, firstDir := showStore(t)
	second, secondDir := showStore(t)
	saveAt(t, filepath.Join(firstDir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "First store", ""), 1)
	saveAt(t, filepath.Join(secondDir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "Second store", ""), 3)
	saveAt(t, filepath.Join(secondDir, exPricing+".trajectory.json"), exportSession(exPricing, "website", "Pricing", ""), 2)
	both := []string{"--root", first, "--root", second}

	list, _, err := show(append(both, "--list")...)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "list", list, first+"  copy only  First store", second+"  copy only  Second store")

	for name, rows := range map[string][]string{
		"aaaa":                    {"First store", "Second store", "Pricing"},
		exHealth:                  {"First store", "Second store"},
		strings.ToUpper(exHealth): {"First store", "Second store"},
		"latest":                  {"First store", "Second store"},
	} {
		out, msg, err := show(append(both, name)...)
		if err == nil || !strings.Contains(err.Error(), "--root=PATH") || out != "" {
			t.Errorf("%s: error = %v, output %q", name, err, out)
		}
		contains(t, name, msg, append(rows, first, second)...)
	}
	out, _, err := show("--root", second, exHealth)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "narrowed", out, "Second store")
	out, _, err = show(append(both, "aaaa2")...)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "unique prefix", out, "Pricing")
}

// Two ids in one store that differ only in letter case stay reachable.
func TestShowTellsLetterCaseApart(t *testing.T) {
	root, dir := showStore(t)
	upper := strings.ToUpper(exChild)
	writeFileT(t, filepath.Join(dir, exChild+".trajectory.json"), exportSession(exChild, "a", "Lower", ""))
	writeFileT(t, filepath.Join(dir, upper+".trajectory.json"), exportSession(upper, "a", "Upper", ""))
	if entries, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(entries) != 2 {
		t.Skip("the file system folds letter case")
	}
	for id, want := range map[string]string{exChild: "Lower", upper: "Upper"} {
		out, _, err := show("--root", root, id)
		if err != nil {
			t.Fatal(err)
		}
		contains(t, id, out, want)
	}
	if _, _, err := show("--root", root, "Cccc4444"); err == nil {
		t.Error("chose between two ids")
	}
}

func TestShowLatestSkipsSubagents(t *testing.T) {
	root := exportStore(t)
	older := "ffff7777-7777-4777-8777-777777777777"
	raw := append([]byte(`{"executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/.gemini/antigravity-cli/brain/`+exHealth2+`/.agents/agents/worker"}}}}],`),
		exportSession(older, "website", "Older worker", "")[1:]...)
	writeFileT(t, filepath.Join(root, "conversations", older+".trajectory.json"), raw)
	out, _, err := show("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest", out, "Add a Health badge")
	list, _, err := show("--root", root, "--list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "list", list, "[subagent] Check the badge colours")
}

// A subagent's conversation that says so nowhere in its messages, and one whose
// evidence is in the log of a database that cannot be opened in place.
func TestShowLatestKnowsASubagentWithoutAMessage(t *testing.T) {
	worker := `{"cascadeId":"` + exChild + `","metadata":{"subagentSpec":{"typeName":"researcher"}},"steps":[]}`
	older := `{"executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/.gemini/antigravity-cli/brain/` + exHealth2 + `/.agents/agents/worker"}}}}],` +
		string(exportSession(exChild, "website", "Older worker", "")[1:])
	for name, save := range map[string]func(t *testing.T, dir string){
		"copy without a message": func(t *testing.T, dir string) {
			saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte(worker), 2)
		},
		"older one in a read-only store": func(t *testing.T, dir string) {
			live := filepath.Join(t.TempDir(), "live.db")
			db := testfixture.Source(t, live, []byte(older))
			testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
			testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
			testfixture.Exec(t, db, "CREATE TABLE extra(x)")
			testfixture.Exec(t, db, "DROP TABLE extra")
			for _, suffix := range []string{"", "-wal"} {
				data, err := os.ReadFile(live + suffix)
				if err != nil {
					t.Fatal(err)
				}
				saveAt(t, filepath.Join(dir, exChild+".db"+suffix), data, 2)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "My conversation", ""), 1)
			save(t, dir)
			out, _, err := show("--root", root, "latest")
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "latest", out, "My conversation")
			list, _, err := show("--root", root, "--list")
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "row", rowOf(list, exChild), "[subagent] ")
		})
	}
}

// A worker may not say so itself; the conversation that started it does.
func TestShowLatestKnowsAWorkerFromItsParent(t *testing.T) {
	const parentID, childID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for _, copies := range []bool{false, true} {
		t.Run(fmt.Sprintf("JSON copies %v", copies), func(t *testing.T) {
			isolateCLIEnv(t)
			root, dir := showStore(t)
			parent, child := seedParentChildSQLite(t, root, parentID, childID, false)
			suffix := ".db"
			if copies {
				suffix = ".trajectory.json"
				for id, raw := range map[string][]byte{parentID: parent, childID: child} {
					if err := os.Remove(filepath.Join(dir, id+".db")); err != nil {
						t.Fatal(err)
					}
					writeFileT(t, filepath.Join(dir, id+suffix), raw)
				}
			}
			setDay(t, filepath.Join(dir, parentID+suffix), 1)
			setDay(t, filepath.Join(dir, childID+suffix), 2)
			list, _, err := show("--root", root, "--list")
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "worker", rowOf(list, childID), "[subagent] child prompt")
			if strings.Contains(rowOf(list, parentID), "[subagent") {
				t.Errorf("the parent's row is marked: %s", list)
			}
			for _, command := range []string{"show", "brief"} {
				var out, msg bytes.Buffer
				if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
					t.Fatal(err)
				}
				contains(t, command, out.String(), "parent prompt")
			}
		})
	}
}

func TestShowReadsWhichWorkersAParentStarted(t *testing.T) {
	invoke := func(source, results string) string {
		return `{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","metadata":{` + source + `},"invokeSubagent":{"results":[` + results + `]}}`
	}
	named := func(id string) string { return `{"conversationId":"` + id + `"}` }
	inherited := `"sourceTrajectoryStepInfo":{"cascadeId":"` + exPricing + `"}`
	for name, tc := range map[string]struct {
		step   string
		marked bool
	}{
		"named":                        {invoke("", named(exChild)), true},
		"named in another case":        {invoke("", named(strings.ToUpper(exChild))), true},
		"the only worker, on the step": {`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"conversationId":"` + exChild + `"}}`, true},
		"a damaged id on the step":     {`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"conversationId":7,"results":[` + named(exChild) + `]}}`, true},
		"beside a damaged result":      {invoke("", `{"conversationId":7},`+named(exChild)), true},
		"own step, source recorded":    {invoke(`"sourceTrajectoryStepInfo":{"cascadeId":"`+exHealth+`"}`, named(exChild)), true},
		"inherited step":               {invoke(inherited, named(exChild)), false},
		"a conversation itself":        {invoke("", named(exHealth)), false},
		"results that are not a list":  {`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":"lost"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			// The named one is damaged, so only its parent can tell.
			saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte(`{"steps":[]}`), 1)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), []byte(`{"cascadeId":"`+exHealth+`","steps":[`+tc.step+`]}`), 2)
			list, _, err := show("--root", root, "--list")
			if err != nil {
				t.Fatal(err)
			}
			want := "[subagent?] "
			if tc.marked {
				want = "[subagent] "
			}
			contains(t, "row", rowOf(list, exChild), want)
			if strings.Contains(rowOf(list, exHealth), "[subagent") {
				t.Errorf("the parent's row is marked: %s", list)
			}
		})
	}
}

// A copy from before a restore can hide that the session file is a worker's.
func TestShowLatestAsksTheSessionFileItIsAboutToOpen(t *testing.T) {
	older := func(t *testing.T) string {
		root := exportStore(t)
		saveAt(t, filepath.Join(root, "conversations", exChild+".trajectory.json"), exportSession(exChild, "website", "Old user conversation", ""), 2)
		return root
	}
	root := older(t)
	for _, command := range []string{"show", "brief"} {
		var out, msg bytes.Buffer
		if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
			t.Fatal(err)
		}
		contains(t, command, out.String(), "Add a Health badge")
		contains(t, command+" warnings", msg.String(), "skipping "+exChild, "subagent's")
	}
	list, _, err := show("--root", root, "--list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "row", rowOf(list, exChild), "Old user conversation")
	out, _, err := show("--root", root, exChild)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "by id", out, "Check the badge colours")

	// A session file that cannot be read leaves the choice to the copy.
	root = older(t)
	saveAt(t, filepath.Join(root, "conversations", exChild+".db"), []byte("not a database"), 4)
	out, msg, err := show("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "unreadable session file", out, "Old user conversation")
	if strings.Contains(msg, "skipping") {
		t.Errorf("skipped it: %s", msg)
	}
}

// After a restore a file can hold another conversation than it is named for.
// The id inside it says whether a parent started it.
func TestShowLatestJudgesAWorkerByTheIDInside(t *testing.T) {
	parent := []byte(`{"cascadeId":"` + exHealth + `","steps":[
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"parent prompt"}},
		{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"` + exChild + `"}]}}]}`)
	for name, tc := range map[string]struct {
		file, holds string
		worker      bool
	}{
		"the user's under the worker's name": {exChild, exPricing, false},
		"the worker's under another name":    {exPricing, exChild, true},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), parent, 1)
			saveAt(t, filepath.Join(dir, tc.file+".trajectory.json"), exportSession(tc.holds, "shop-api", "newer prompt", ""), 2)
			list, _, err := show("--root", root, "--list")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(rowOf(list, tc.file), "[subagent]"); got != tc.worker {
				t.Errorf("marked %v, want %v: %s", got, tc.worker, list)
			}
			want := "newer prompt"
			if tc.worker {
				want = "parent prompt"
			}
			for _, command := range []string{"show", "brief"} {
				var out, msg bytes.Buffer
				if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
					t.Fatal(err)
				}
				contains(t, command, out.String(), want)
			}
		})
	}
}

// After a restore the session file can hold another conversation than the copy
// beside it. The session file opens, so latest and the list go by that.
func TestShowLatestJudgesTheFileThatOpens(t *testing.T) {
	parent := []byte(`{"cascadeId":"` + exHealth + `","steps":[
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"parent prompt"}},
		{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"` + exChild + `"}]}}]}`)
	for name, tc := range map[string]struct {
		copyHolds, databaseHolds string
		copyDay                  int
		damaged                  bool // the database
		row, latest              string
	}{
		"the user's beside a worker's copy":        {exChild, exPricing, 2, false, "original database prompt", "database prompt"},
		"the same, with a copy that looks newer":   {exChild, exPricing, 4, false, "original database prompt", "database prompt"},
		"a worker's beside the user's copy":        {exPricing, exChild, 2, false, "original [subagent] database prompt", "parent prompt"},
		"a database that cannot be read, a copy":   {exPricing, exPricing, 2, true, "older copy copy prompt", "copy prompt"},
		"a database that cannot be read, a worker": {exChild, exPricing, 2, true, "older copy [subagent] copy prompt", "parent prompt"},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), parent, 1)
			saveAt(t, filepath.Join(dir, exPricing+".trajectory.json"), exportSession(tc.copyHolds, "shop-api", "copy prompt", ""), tc.copyDay)
			database := filepath.Join(dir, exPricing+".db")
			saveDatabase(t, database, exportSession(tc.databaseHolds, "shop-api", "database prompt", ""), 3)
			if tc.damaged {
				saveAt(t, database, []byte("not a database"), 3)
			}
			list, msg, err := show("--root", root, "--list")
			if err != nil {
				t.Fatal(err)
			}
			if row := rowOf(list, exPricing); !strings.HasSuffix(row, " cli "+tc.row) {
				t.Errorf("row = %q, want %q", row, tc.row)
			}
			if !tc.damaged {
				contains(t, "message", msg, exPricing+".trajectory.json holds another conversation")
			}
			for _, command := range []string{"show", "brief"} {
				var out, msg bytes.Buffer
				if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
					t.Fatal(err)
				}
				contains(t, command, out.String(), tc.latest)
			}
		})
	}
}

// timed is a conversation with a first and a last request at noon on the given
// days of January 2026, which on the last day started the named workers.
func timed(id, message string, first, last int, workers ...string) []byte {
	at := func(day int) string {
		return time.Date(2026, 1, day, 12, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
	}
	request := func(day int) string {
		return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","metadata":{"createdAt":%q},"userInput":{"userResponse":%q}}`, at(day), message)
	}
	steps := request(first) + "," + request(last)
	for _, w := range workers {
		steps += fmt.Sprintf(`,{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","metadata":{"createdAt":%q},"invokeSubagent":{"results":[{"conversationId":%q}]}}`, at(last), w)
	}
	return fmt.Appendf(nil, `{"cascadeId":%q,"metadata":{},"steps":[%s]}`, id, steps)
}

// Only the parent says that it started the worker, and its copy is from before.
func TestShowLatestAsksAParentWithAnOlderCopy(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), timed(exHealth, "parent prompt", 1, 1), 1)
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), timed(exHealth, "parent prompt", 1, 2, exChild), 2)
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), timed(exChild, "worker prompt", 2, 3), 3)
	for _, command := range []string{"show", "brief"} {
		var out, msg bytes.Buffer
		if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
			t.Fatal(err)
		}
		contains(t, command, out.String(), "parent prompt")
		contains(t, command+" warnings", msg.String(), "skipping "+exChild, "subagent's")
	}
}

// What cannot be read may have started the one that opens, if it changed since.
func TestShowLatestSaysWhenAParentCannotBeRead(t *testing.T) {
	const unsure = "cannot tell for certain that " + exChild
	for name, save := range map[string]func(t *testing.T, dir string, day int){
		"damaged": func(t *testing.T, dir string, day int) {
			saveAt(t, filepath.Join(dir, exHealth+".db"), []byte("not a database"), day)
		},
		"damaged beside an older copy": func(t *testing.T, dir string, day int) {
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), timed(exHealth, "parent prompt", 1, 1), 1)
			saveAt(t, filepath.Join(dir, exHealth+".db"), []byte("not a database"), day)
		},
		"newest copy damaged, no session file": func(t *testing.T, dir string, day int) {
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), timed(exHealth, "parent prompt", 1, 1), 1)
			saveAt(t, filepath.Join(dir, exHealth+cache.NewerSuffix), []byte(`{"steps":[{"type":`), day)
		},
		"closed": func(t *testing.T, dir string, day int) {
			if day > 3 { // a closed file does not tell when it changed
				closedLink(t, dir, exHealth, ".db", "parent prompt", true)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for day, want := range map[int]bool{2: false, 4: true} {
				root, dir := showStore(t)
				saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), timed(exChild, "newest prompt", 3, 5), 5)
				save(t, dir, day)
				out, msg, err := show("--root", root, "latest")
				if err != nil {
					t.Fatal(err)
				}
				contains(t, "latest", out, "newest prompt")
				if strings.Contains(msg, unsure) != want {
					t.Errorf("changed on day %d: said it is not sure %v, want %v: %s", day, !want, want, msg)
				}
			}
		})
	}
}

// A legacy file and its copy, renamed together, hold one conversation. Only the
// copy has the parent that sync recorded.
func TestShowLatestKeepsTheParentInARenamedCopy(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "My conversation", ""), 1)
	raw := exportSession(exChild, "shop-api", "Worker prompt", "")
	legacy, saved := filepath.Join(dir, exPricing+".pb"), filepath.Join(dir, exPricing+".trajectory.json")
	testfixture.LegacySource(t, legacy, raw)
	writeFileT(t, saved, raw)
	if _, err := cache.StampParentCascadeID(saved, exHealth); err != nil {
		t.Fatal(err)
	}
	setDay(t, legacy, 2)
	setDay(t, saved, 2)
	list, msg, err := show("--root", root, "--list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "row", rowOf(list, exPricing), "original+copy [subagent] Worker prompt")
	lacks(t, "message", msg, "holds another conversation")
	for _, command := range []string{"show", "brief"} {
		var out, msg bytes.Buffer
		if err := Run([]string{command, "--root", root, "latest"}, &out, &msg); err != nil {
			t.Fatal(err)
		}
		contains(t, command, out.String(), "My conversation")
	}
}

// The warning stays when the session file also turns out to be older.
func TestShowLatestNamesARestoredWorkerItSkips(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), timed(exChild, "Old user copy", 1, 1), 1)
	worker := bytes.Replace(timed(exChild, "Worker prompt", 1, 2), []byte(`"metadata":{},"steps"`), []byte(`"metadata":{"parentConversationId":"`+exHealth+`"},"steps"`), 1)
	saveDatabase(t, filepath.Join(dir, exChild+".db"), worker, 9)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), timed(exHealth, "My conversation", 3, 3), 3)
	out, msg, err := show("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest", out, "My conversation")
	contains(t, "warnings", msg, "skipping "+exChild)
}

// Restoring a session file dates it later than the last step in it.
func TestShowLatestGoesByTheLastStepOfARestoredFile(t *testing.T) {
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), timed(exHealth, "old prompt", 1, 1), 1)
	saveDatabase(t, filepath.Join(dir, exHealth+".db"), timed(exHealth, "old prompt", 1, 1), 9)
	saveAt(t, filepath.Join(dir, exPricing+".trajectory.json"), timed(exPricing, "newer prompt", 2, 2), 2)
	out, _, err := show("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest", out, "newer prompt")
}

// In made-up stores of parents, workers, restored and renamed files, latest
// opens the newest conversation of the user, or says that it is not sure.
func TestShowLatestInRandomStores(t *testing.T) {
	type talk struct {
		id, text   string
		worker     bool
		began, day int // of the last step
		older, now []byte
	}
	opened, unsure := 0, 0
	for seed := range uint64(150) {
		rng := rand.New(rand.NewPCG(seed, 78))
		root, dir := showStore(t)
		talks := make([]talk, 3+rng.IntN(4))
		for i := range talks {
			c := &talks[i]
			c.id, c.text = fmt.Sprintf("%08x-1111-4111-8111-111111111111", rng.Uint32()), fmt.Sprintf("prompt number %d.", i)
			c.began = 1 + rng.IntN(20)
			c.day = c.began + rng.IntN(3)
			c.older = timed(c.id, c.text, c.began, c.began)
		}
		for i := range talks { // the first one is the user's
			if parent := &talks[rng.IntN(i+1)]; parent != &talks[i] && rng.IntN(2) == 0 {
				talks[i].worker = true
				parent.day = max(parent.day, talks[i].began, parent.began+1)
				parent.now = append(parent.now, talks[i].id...)
			}
		}
		for i := range talks {
			c := &talks[i]
			var workers []string
			for ids := string(c.now); ids != ""; ids = ids[36:] {
				workers = append(workers, ids[:36])
			}
			c.now = timed(c.id, c.text, c.began, c.day, workers...)
		}
		best, story := talk{}, ""
		for i := range talks {
			c, opens := talks[i], talks[i]
			database, saved := filepath.Join(dir, c.id+".db"), filepath.Join(dir, c.id+".trajectory.json")
			kind := rng.IntN(7)
			switch kind {
			case 0:
				saveDatabase(t, database, c.now, c.day)
			case 1:
				saveAt(t, saved, c.now, c.day)
			case 2: // the copy is from before the last steps
				saveAt(t, saved, c.older, c.began)
				saveDatabase(t, database, c.now, c.day)
			case 3: // restored later
				saveAt(t, saved, c.older, c.began)
				saveDatabase(t, database, c.now, 25)
			case 4: // damaged
				saveAt(t, saved, c.older, c.began)
				saveAt(t, database, []byte("not a database"), c.day)
			case 5: // another conversation, renamed, beside the copy of this one
				opens = talks[rng.IntN(len(talks))]
				saveAt(t, saved, c.now, c.day)
				saveDatabase(t, database, opens.now, 1+rng.IntN(25))
			case 6:
				saveDatabase(t, database, c.now, c.day)
				saveAt(t, saved, c.now, 25)
			}
			story += fmt.Sprintf("%s kind %d, opens %q, worker %v, day %d\n", c.id, kind, opens.text, opens.worker, opens.day)
			if !opens.worker && opens.day > best.day {
				best = opens
			} else if !opens.worker && opens.day == best.day {
				best.text += " " + opens.text // a tie: either will do
			}
		}
		out, msg, err := show("--root", root, "latest")
		if strings.Contains(msg, "cannot tell for certain") || best.text == "" && err != nil && strings.Contains(err.Error(), "no readable conversation") {
			unsure++
			continue
		}
		if err != nil {
			t.Fatalf("seed %d: %v\n%s%s", seed, err, msg, story)
		}
		_, got, _ := strings.Cut(out, "prompt number")
		if got, _, _ = strings.Cut(got, "."); !strings.Contains(best.text, "prompt number"+got+".") {
			t.Errorf("seed %d: opened number%s, want %q\n%s%s", seed, got, best.text, msg, story)
		}
		opened++
	}
	if opened < 75 {
		t.Errorf("only %d stores opened one and %d were unsure", opened, unsure)
	}
}

// When the saved data does not tell, latest names the conversation and stops.
func TestShowLatestAsksWhenItCannotTell(t *testing.T) {
	for name, data := range map[string]string{
		"nothing in it":       `{}`,
		"damaged metadata":    `{"cascadeId":"` + exChild + `","metadata":"lost","steps":[]}`,
		"damaged parent":      `{"cascadeId":"` + exChild + `","metadata":{"parentConversationId":7},"steps":[]}`,
		"damaged agent":       `{"cascadeId":"` + exChild + `","executorMetadatas":[{"cascadeConfig":[]}],"steps":[]}`,
		"left-out agents":     `{"cascadeId":"` + exChild + `","agyReader":{"completeness":{"omittedExecutorMetadata":3}},"steps":[]}`,
		"left out by offline": `{"cascadeId":"` + exChild + `","agyReader":{"offline":{"omittedExecutorRecords":3}},"steps":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "My conversation", ""), 1)
			saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte(data), 2)
			out, msg, err := show("--root", root, "latest")
			if err == nil || !strings.Contains(err.Error(), "cannot tell whether") || out != "" {
				t.Errorf("error %v, output %q", err, out)
			}
			contains(t, "message", msg, exChild)
			list, _, _ := show("--root", root, "--list")
			contains(t, "row", rowOf(list, exChild), "[subagent?] ")
			if out, _, err := show("--root", root, exChild); err != nil || out == "" {
				t.Errorf("its id does not open it: %v", err)
			}
		})
	}

	// Left-out executor records are no obstacle while the generator records,
	// which name the same agent, are there.
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"),
		append([]byte(`{"generatorMetadata":[{}],"agyReader":{"completeness":{"omittedExecutorMetadata":3}},`), exportSession(exHealth, "shop-api", "A large one", "")[1:]...))
	out, _, err := show("--root", root, "latest")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "latest", out, "A large one")
}

// "Verified" needs the record that sync leaves, over the contents it checked.
func TestShowClaimsVerificationOnlyWithEvidence(t *testing.T) {
	root, dir := showStore(t)
	raw := exportSession(exHealth, "shop-api", "Verified text", "")
	digest, err := completeness.PayloadDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	stamped := func(raw []byte, record string) []byte {
		return append([]byte(`{"agyReader":{"completeness":{`+record+`}},`), raw[1:]...)
	}
	source := strings.Repeat("0123456789abcdef", 4)
	// fields is the record sync leaves, with some of it replaced; "" leaves one out.
	fields := func(profile, source, representation string) string {
		out := `"payloadDigest":"` + digest + `"`
		for name, value := range map[string]string{"profile": profile, "sourceDigest": source, "representation": representation} {
			if value != "" {
				out += fmt.Sprintf(",%q:%q", name, value)
			}
		}
		return out
	}
	const projection = "supported-daemon-projection"
	const executors = `{"rules":"r","bytes":1,"digest":"d","records":["d"]}`
	record := fields("p", source, projection)
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"recorded":        {stamped(raw, record), "saved copy, verified against the session file when it was saved"},
		"no record":       {raw, "saved copy, not verified"},
		"changed since":   {bytes.Replace(stamped(raw, record), []byte("Verified text"), []byte("Another text"), 1), "saved copy, not verified"},
		"first capture":   {stamped(raw, record+`,"state":"unverified"`), "saved copy, not verified"},
		"no source named": {stamped(raw, fields("p", "", projection)), "saved copy, not verified"},
		"transcript": {stamped(raw, fields("p", source, completeness.TranscriptRepresentation)),
			"saved copy, verified against the session file when it was saved"},
		"transcript, check failed": {stamped(raw, fields("p", source, completeness.TranscriptRepresentation)+`,"executorCheck":{"rules":"r","reason":"x"}`),
			"saved copy, verified against the session file when it was saved"},
		"transcript, checked before": {stamped(raw, fields("p", source, completeness.TranscriptRepresentation)+`,"comparedExecutors":`+executors),
			"saved copy, verified against the session file when it was saved"},
		"executors checked": {stamped(raw, fields("p", source, completeness.ExecutorsRepresentation)+`,"executors":`+executors),
			"saved copy, verified against the session file when it was saved"},
		"executors not recorded":       {stamped(raw, fields("p", source, completeness.ExecutorsRepresentation)), "saved copy, not verified"},
		"source and no representation": {stamped(raw, fields("p", "s", "")), "saved copy, not verified"},
		"no representation":            {stamped(raw, fields("p", source, "")), "saved copy, not verified"},
		"unknown representation":       {stamped(raw, fields("p", source, "something-else")), "saved copy, not verified"},
		"no profile":                   {stamped(raw, fields("", source, projection)), "saved copy, not verified"},
		"short source digest":          {stamped(raw, fields("p", "s", projection)), "saved copy, not verified"},
		"upper case source digest":     {stamped(raw, fields("p", strings.ToUpper(source), projection)), "saved copy, not verified"},
		"source digest not hex":        {stamped(raw, fields("p", strings.Repeat("z", 64), projection)), "saved copy, not verified"},
	} {
		writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), tc.data)
		out, _, err := show("--root", root, "latest")
		if err != nil {
			t.Fatal(err)
		}
		contains(t, name, out, "- Source: "+tc.want+"\n")
		// brief and history read the copy the same way.
		var brief, warnings bytes.Buffer
		if err := Run([]string{"brief", "--root", root, "latest"}, &brief, &warnings); err != nil {
			t.Fatal(err)
		}
		contains(t, name+" brief", brief.String(), tc.want)
	}
}

// closedLink puts in dir a link to a saved conversation that sits in a folder
// which, when closed, cannot be entered.
func closedLink(t *testing.T, dir, id, suffix, message string, closed bool) {
	t.Helper()
	vault := t.TempDir()
	target := filepath.Join(vault, id+suffix)
	if suffix == ".db" || suffix == ".pb" {
		saveDatabase(t, target, exportSession(id, "shop-api", message, ""), 3)
	} else {
		saveAt(t, target, exportSession(id, "shop-api", message, ""), 3)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, id+suffix)); err != nil {
		t.Skip("cannot make links:", err)
	}
	if closed {
		testperm.DenyRead(t, vault)
		if _, err := os.Stat(target); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("stat %s: want permission denied, got %v", target, err)
		}
	}
}

// A file that cannot be opened still counts as a match for its id.
func TestShowCountsAConversationItCannotOpen(t *testing.T) {
	for _, suffix := range []string{".db", ".pb", ".trajectory.json"} {
		t.Run("two stores"+suffix, func(t *testing.T) {
			first, firstDir := showStore(t)
			second, secondDir := showStore(t)
			saveAt(t, filepath.Join(firstDir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "First store", ""), 1)
			closedLink(t, secondDir, exHealth, suffix, "Second store", true)
			for _, command := range []string{"show", "brief"} {
				var out, msg bytes.Buffer
				err := Run([]string{command, "--root", first, "--root", second, exHealth}, &out, &msg)
				if err == nil || !strings.Contains(err.Error(), "2 saved conversations") || out.Len() != 0 {
					t.Errorf("%s: error %v, output %q", command, err, out.String())
				}
				contains(t, command, msg.String(), first, second, "unreadable  (could not be read)")
			}
			out, _, err := show("--root", first, exHealth)
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "narrowed", out, "First store")
			// A listing of all keeps its rows, and latest its choice.
			list, _, _ := show("--root", first, "--root", second, "--list")
			if strings.Contains(list, second) {
				t.Errorf("list has a row for the closed file:\n%s", list)
			}
			out, _, err = show("--root", first, "--root", second, "latest")
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "latest", out, "First store")
		})
		t.Run("one store, short id"+suffix, func(t *testing.T) {
			root, dir := showStore(t)
			saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "Health", ""), 1)
			closedLink(t, dir, exPricing, suffix, "Pricing", true)
			out, msg, err := show("--root", root, "aaaa")
			if err == nil || !strings.Contains(err.Error(), "2 saved conversations") || out != "" {
				t.Errorf("error %v, output %q", err, out)
			}
			contains(t, "rows", msg, exHealth, exPricing, "unreadable")
			out, _, err = show("--root", root, exHealth)
			if err != nil {
				t.Fatal(err)
			}
			contains(t, "full id", out, "Health")
		})
		t.Run("only match"+suffix, func(t *testing.T) {
			root, dir := showStore(t)
			closedLink(t, dir, exPricing, suffix, "Pricing", true)
			for _, name := range []string{exPricing, "aaaa"} {
				for _, command := range []string{"show", "brief"} {
					var out, msg bytes.Buffer
					err := Run([]string{command, "--root", root, name}, &out, &msg)
					if err == nil || !strings.Contains(err.Error(), exPricing+suffix) || out.Len() != 0 {
						t.Errorf("%s %s: error %v, output %q", command, name, err, out.String())
					}
				}
			}
		})
	}
}

// Such a file is not counted where the same id can be read beside it: neither
// the id nor its start finds two.
func TestShowOpensAReadableFileBesideAClosedOne(t *testing.T) {
	for name, files := range map[string]struct{ readable, closed string }{
		"copy beside a database":   {".trajectory.json", ".db"},
		"database beside a copy":   {".db", ".trajectory.json"},
		"legacy beside a database": {".pb", ".db"},
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			raw := exportSession(exHealth, "shop-api", "Health", "")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			switch path := filepath.Join(dir, exHealth+files.readable); files.readable {
			case ".trajectory.json":
				saveAt(t, path, raw, 1)
			case ".pb":
				testfixture.LegacySource(t, path, raw)
			default:
				saveDatabase(t, path, raw, 1)
			}
			closedLink(t, dir, exHealth, files.closed, "Closed", true)
			for _, query := range []string{exHealth, "aaaa", "latest"} {
				out, msg, err := show("--root", root, query)
				if err != nil {
					t.Fatalf("%s: %v\n%s", query, err, msg)
				}
				contains(t, query, out, "Health")
			}
		})
	}
}

func TestShowNamesACopyItCannotOpen(t *testing.T) {
	root, dir := showStore(t)
	name := exHealth + ".trajectory.json"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := show("--root", root, "--list"); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("list error = %v, want one that names the copy", err)
	}
	if _, msg, err := show("--root", root, exHealth); err == nil || !strings.Contains(msg, name) {
		t.Errorf("error %v, messages %q, want one that names the copy", err, msg)
	}
}

func TestShowWarnsOfSkippedRecords(t *testing.T) {
	root, dir := showStore(t)
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), []byte(`{"cascadeId":"`+exPricing+`","agyReader":{"completeness":{"omittedExecutorMetadata":4}},
		"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"Readable"}},{"type":7},"text"]}`))
	out, msg, err := show("--root", root, exHealth)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "transcript", out, "Readable", "## Step 2: (this step could not be decoded)")
	contains(t, "warnings", msg, "2 step(s) could not be decoded", "4 executor metadata record(s)",
		"named for conversation "+exHealth+" but holds conversation "+exPricing)
	if _, msg, _ = show("--root", root, exHealth, "--around=1", "--context=0"); strings.Contains(msg, "decoded") {
		t.Errorf("warned of steps outside the range: %s", msg)
	}
}

// The commands contact no daemon, change nothing in the store and hide secrets,
// whichever file a conversation is read from.
func TestShowIsOfflineReadOnlyAndMasked(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", server.URL)
	scratch := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, scratch)
	}

	root, dir := showStore(t)
	testfixture.AdvertiseCLIDaemon(t, root, server.URL)
	secret := "ghp_" + strings.Repeat("Ab3dEf6h", 5)[:36]
	message := "Deploy with " + secret + " and password: hunter2-walrus"
	saveAt(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", message, ""), 1)
	// Opening a closed database in WAL format in place would leave files beside it.
	path := filepath.Join(dir, exPricing+".db")
	db := testfixture.Source(t, path, exportSession(exPricing, "website", message, ""))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setDay(t, path, 2)
	// One more, damaged, whose error must stay masked too.
	writeFileT(t, filepath.Join(dir, exChild+".trajectory.json"), []byte(`{"steps":"`+secret+`"}`))

	// Finish the fixture with a known directory timestamp. On NTFS the
	// last setup write can otherwise appear during the first read.
	setDay(t, dir, 1)
	before := testfixture.SnapshotTree(t, root)
	for _, args := range [][]string{{"--list"}, {"latest"}, {exHealth}, {exPricing, "--around=1"}, {exChild}, {"aaaa"}} {
		out, msg, err := show(append(args, "--root", root)...)
		all := out + msg + fmt.Sprint(err)
		lacks(t, fmt.Sprint(args), all, secret, secret[4:20], "hunter2")
		if args[0] != exChild {
			contains(t, fmt.Sprint(args), all, "[REDACTED]")
		}
	}
	if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
		t.Errorf("store changed:\n%v\nwas:\n%v", after, before)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("%d daemon calls", n)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Errorf("private copies left behind: %v", left)
	}
}

// A file or folder name can hold a token. It is masked wherever it is printed,
// and the conversation still opens.
func TestShowMasksNames(t *testing.T) {
	token := "ghp_" + strings.Repeat("Ab3dEf6h", 4)
	root, dir := showStore(t)
	saveAt(t, filepath.Join(dir, token+".trajectory.json"), exportSession(exHealth, "shop-api", "Named for a token", ""), 2)
	saveAt(t, filepath.Join(dir, exPricing+".trajectory.json"), exportSession(exPricing, "website", "Ordinary", ""), 1)
	saveAt(t, filepath.Join(dir, token+"9.trajectory.json"), []byte("{"), 3)
	secretRoot := filepath.Join(t.TempDir(), token)
	testfixture.MarkCLIRoot(t, secretRoot)
	saveAt(t, filepath.Join(secretRoot, "conversations", exPricing+".trajectory.json"), exportSession(exPricing, "website", "Second store", ""), 1)

	for _, tc := range []struct {
		args []string
		want string // in the output, the messages or the error
	}{
		{[]string{"--list"}, "Named for a token"},
		{[]string{"--list", "--root", secretRoot}, "Second store"},
		{[]string{"latest"}, "Named for a token"},
		{[]string{token}, "Named for a token"},
		{[]string{strings.ToLower(token)}, "Named for a token"},
		{[]string{token[:len(token)-1]}, "2 saved conversations match"},
		{[]string{token, "--around=7"}, "there is no step 7"},
		{[]string{token + "9"}, "[REDACTED]"},
		{[]string{token + "x"}, "no saved conversation"},
		{[]string{"[REDACTED]"}, "2 saved conversations match"},
		{[]string{"--root", secretRoot, exPricing}, "2 saved conversations match"},
	} {
		out, msg, err := show(append(tc.args, "--root", root)...)
		all := out + msg
		if err != nil {
			all += err.Error()
		}
		contains(t, fmt.Sprint(tc.args), all, tc.want)
		lacks(t, fmt.Sprint(tc.args), all, token[4:12], strings.ToLower(token)[4:12])
	}
	if out, _, err := show("--root", secretRoot, "latest"); err != nil || !strings.Contains(out, "Second store") || strings.Contains(out, token) {
		t.Errorf("store named for a token: %v\n%s", err, out)
	}

	// The masked id opens the only conversation it fits.
	if err := os.Remove(filepath.Join(dir, token+"9.trajectory.json")); err != nil {
		t.Fatal(err)
	}
	if out, _, err := show("--root", root, "[REDACTED]"); err != nil || !strings.Contains(out, "Named for a token") {
		t.Errorf("masked id: %v\n%s", err, out)
	}
}

// Masking must leave ordinary ids, and the help, as they are.
func TestShowKeepsOrdinaryNames(t *testing.T) {
	for i := range 2000 {
		sum := sha256.Sum256(fmt.Append(nil, i))
		id := fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
		if got := mcp.Redact(id); got != id {
			t.Fatalf("%s became %s", id, got)
		}
	}
	_, msg, err := show("--help")
	if err != nil || strings.Count(msg, "[REDACTED]") != 1 { // the help names the mark once
		t.Errorf("help = %v\n%s", err, msg)
	}
}

// No form of the command may change a store, whatever state agy left it in.
func TestShowNeverWritesToAStore(t *testing.T) {
	raw := exportSession(exHealth, "shop-api", "Unchanged", "")
	// logged makes a database whose last change is only in its log, and keeps
	// it open.
	logged := func(t *testing.T, path string) {
		db := testfixture.Source(t, path, raw)
		testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
		testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
		testfixture.Exec(t, db, "CREATE TABLE extra(x)")
		testfixture.Exec(t, db, "DROP TABLE extra")
		if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
			t.Fatalf("no log: %v", err)
		}
	}
	leftBehind := func(suffixes ...string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			live := filepath.Join(t.TempDir(), "live.db")
			logged(t, live)
			for _, suffix := range suffixes {
				data, err := os.ReadFile(live + suffix)
				if err != nil {
					t.Fatal(err)
				}
				writeFileT(t, path+suffix, data)
			}
		}
	}
	readOnly := func(state func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores permissions")
			}
			state(t, path)
			files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*"))
			for _, f := range files {
				if err := os.Chmod(f, 0o444); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Dir(path)
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}
	}
	copyBeside := func(data []byte, state func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			state(t, path)
			saveAt(t, strings.TrimSuffix(path, ".db")+".trajectory.json", data, 1)
		}
	}
	broken := func(t *testing.T, path string) { writeFileT(t, path, []byte("not a database")) }

	for name, state := range map[string]func(*testing.T, string){
		"closed":                          func(t *testing.T, path string) { saveDatabase(t, path, raw, 2) },
		"open in another program":         logged,
		"log left":                        leftBehind("", "-wal"),
		"log and shared memory left":      leftBehind("", "-wal", "-shm"),
		"log, read-only":                  readOnly(leftBehind("", "-wal")),
		"log and shared memory, readonly": readOnly(leftBehind("", "-wal", "-shm")),
		"unfinished transaction": func(t *testing.T, path string) {
			saveDatabase(t, path, raw, 2)
			writeFileT(t, path+"-journal", bytes.Repeat([]byte("x"), 512))
		},
		"legacy": func(t *testing.T, path string) {
			testfixture.LegacySource(t, strings.TrimSuffix(path, ".db")+".pb", raw)
		},
		"copy only":              copyBeside(raw, func(*testing.T, string) {}),
		"older copy":             copyBeside(raw, leftBehind("", "-wal")),
		"older copy, unreadable": copyBeside(raw, broken),
		"damaged copy":           copyBeside([]byte("{"), leftBehind("", "-wal")),
		"nothing readable":       copyBeside([]byte("{"), broken),
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := showStore(t)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			state(t, filepath.Join(dir, exHealth+".db"))
			opens := name != "nothing readable" && name != "unfinished transaction"
			other, otherDir := showStore(t)
			writeFileT(t, filepath.Join(otherDir, exHealth+".trajectory.json"), raw)
			setDay(t, dir, 1)
			before := testfixture.SnapshotTree(t, root)
			for _, form := range []struct {
				args  []string
				fails bool
			}{
				{args: []string{"--list"}},
				{args: []string{"latest"}},
				{args: []string{"last"}},
				{args: []string{exHealth}},
				{args: []string{"aaaa"}},
				{args: []string{"latest", "--around=1"}},
				{args: []string{exHealth, "--around=9"}, fails: true},
				{args: []string{"ffff"}, fails: true},
				{args: []string{"--root", other, "latest"}, fails: true}, // two stores hold it
				{args: []string{"--root", other, "aaaa"}, fails: true},
			} {
				args := append(form.args, "--root", root)
				out, msg, err := show(args...)
				if opens && ((err != nil) != form.fails || !form.fails && !strings.Contains(out, "Unchanged")) {
					t.Errorf("%v: %v\n%s%s", args, err, out, msg)
				}
				if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
					t.Fatalf("%v changed the store:\n%v\nwas:\n%v", args, after, before)
				}
			}
		})
	}
}
