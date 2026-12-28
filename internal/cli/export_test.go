package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const (
	exHealth  = "aaaa1111-1111-4111-8111-111111111111"
	exPricing = "aaaa2222-2222-4222-8222-222222222222"
	exHealth2 = "bbbb3333-3333-4333-8333-333333333333"
	exChild   = "cccc4444-4444-4444-8444-444444444444"
)

func exportSession(id, project, message, extra string) []byte {
	text, _ := json.Marshal(message)
	return fmt.Appendf(nil, `{"trajectoryId":%q,"cascadeId":%q,"metadata":{"workspaces":[{"workspaceFolderAbsoluteUri":"file:///work/%s"}]%s},
		"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{},"userInput":{"userResponse":%s}}]}`, id, id, project, extra, text)
}

// exportStore holds four conversations, oldest first in this order: health,
// pricing, a second health one, and the subagent it started.
func exportStore(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	markCLIRoot(t, root)
	for i, s := range []struct{ id, project, message, extra string }{
		{exHealth, "shop-api", "The health check\nreturns 200", ""},
		{exPricing, "website", "Make the pricing page readable", ""},
		{exHealth2, "website", "Add a Health badge", ""},
		{exChild, "website", "Check the badge colours", `,"parentConversationId":"` + exHealth2 + `","subagentSpec":{"role":"reviewer"}`},
	} {
		path := filepath.Join(root, "conversations", s.id+".db")
		db := testfixture.Source(t, path, exportSession(s.id, s.project, s.message, s.extra))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 1, 1+i, 12, 0, 0, 0, time.Local)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestExportByName(t *testing.T) {
	root := exportStore(t)
	for _, tc := range []struct {
		name string
		args []string
		want string // text in the transcript
		err  string
	}{
		{"last skips the newer subagent", []string{"last"}, "Add a Health badge", ""},
		{"full id", []string{exPricing}, "Make the pricing page", ""},
		{"full id in capitals", []string{strings.ToUpper(exPricing)}, "Make the pricing page", ""},
		{"start of an id", []string{"BBBB"}, "Add a Health badge", ""},
		{"start of a subagent's id", []string{"cccc"}, "Check the badge colours", ""},
		{"start of two ids", []string{"aaaa"}, "", "2 conversations match"},
		{"words in any order and case", []string{"RETURNS", "health"}, "returns 200", ""},
		{"words across a line break", []string{"check returns"}, "returns 200", ""},
		{"project", []string{"shop-api"}, "returns 200", ""},
		{"word in two messages", []string{"health"}, "", "2 conversations match"},
		{"other conversations before subagents", []string{"badge"}, "Add a Health badge", ""},
		{"subagent when nothing else matches", []string{"colours"}, "Check the badge colours", ""},
		{"nothing", []string{"walrus"}, "", "no conversation matches"},
		{"no name", nil, "", "export needs"},
		{"bad format", []string{"last", "--format=xml"}, "", "md or json"},
		{"children as json", []string{"last", "--with-children", "--format=json"}, "", "only supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, msg bytes.Buffer
			err := Run(append([]string{"export", "--root", root}, tc.args...), &out, &msg)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || out.Len() != 0 {
					t.Fatalf("error = %v, want %q; output:\n%s", err, tc.err, &out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, &msg)
			}
			if !strings.Contains(out.String(), tc.want) || !strings.HasPrefix(out.String(), offlineMarkdownNotice) {
				t.Errorf("transcript lacks %q:\n%s", tc.want, &out)
			}
		})
	}
}

func TestExportAmbiguousNameListsChoices(t *testing.T) {
	root := exportStore(t)
	var out, msg bytes.Buffer
	if err := Run([]string{"export", "--root", root, "health"}, &out, &msg); err == nil {
		t.Fatal("exported one of two matches")
	}
	first, second := strings.Index(msg.String(), exHealth2), strings.Index(msg.String(), exHealth)
	if first < 0 || second < first || strings.Contains(msg.String(), exPricing) {
		t.Errorf("want the two matches, newest first:\n%s", &msg)
	}
}

func TestExportFlagsAfterName(t *testing.T) {
	root := exportStore(t)
	target := filepath.Join(t.TempDir(), "chat.json")
	args := []string{"export", "pricing", "--format=json", "page", "--out", target, "--root", root}
	var out, msg bytes.Buffer
	if err := Run(args, &out, &msg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Contains(data, []byte(`"cascadeId": "`+exPricing+`"`)) || out.Len() != 0 {
		t.Errorf("err %v, stdout %q, file:\n%s", err, &out, data)
	}
	if err := Run(args, &out, &msg); err == nil {
		t.Error("replaced an existing file")
	}
}

// An id or words pick the copy in the first store, as a fetch by id does, even
// when another store's copy is newer.
func TestExportSameConversationInTwoStores(t *testing.T) {
	first := exportStore(t)
	second := t.TempDir()
	markCLIRoot(t, second)
	db := testfixture.Source(t, filepath.Join(second, "conversations", exPricing+".db"), exportSession(exPricing, "website", "Pricing page, second store", ""))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{exPricing, "aaaa2", "pricing"} {
		var out, msg bytes.Buffer
		if err := Run([]string{"export", "--root", first, "--root", second, name}, &out, &msg); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, &msg)
		}
		if !strings.Contains(out.String(), "Make the pricing page readable") {
			t.Errorf("%s exported the second store's copy", name)
		}
	}
}

func TestListTitles(t *testing.T) {
	root := exportStore(t)
	dir := filepath.Join(root, "conversations")
	// An unsynced legacy conversation, a file that is no database, and a
	// sidecar, which is preferred to its database.
	legacy, broken := "dddd5555-5555-4555-8555-555555555555", "eeee6666-6666-4666-8666-666666666666"
	testfixture.LegacySource(t, filepath.Join(dir, legacy+".pb"), exportSession(legacy, "old", "From\x1b[31m an \tolder agy "+strings.Repeat("x", 200), ""))
	writeFileT(t, filepath.Join(dir, broken+".db"), []byte("not a database"))
	writeFileT(t, filepath.Join(dir, exHealth+".trajectory.json"), exportSession(exHealth, "shop-api", "From the sidecar", ""))

	var out, msg bytes.Buffer
	if err := Run([]string{"--list", "--titles", "--root", root}, &out, &msg); err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		for _, id := range []string{exHealth, exPricing, exHealth2, exChild, legacy, broken} {
			if strings.Contains(line, id) {
				rows[id] = line
			}
		}
	}
	for id, want := range map[string]string{
		exHealth:  "* " + exHealth + "  2026-01-01 12:00  shop-api            From the sidecar",
		exPricing: "  " + exPricing + "  2026-01-02 12:00  website             Make the pricing page readable",
		exChild:   "website             [subagent] Check the badge colours",
		legacy:    "old                 From[31m an older agy xxx",
		broken:    "(could not be read)",
	} {
		if !strings.Contains(rows[id], want) {
			t.Errorf("row = %q, want %q", rows[id], want)
		}
	}
	if strings.Contains(out.String(), "\x1b") || !strings.HasSuffix(rows[legacy], "x…") {
		t.Errorf("title not made safe and short: %q", rows[legacy])
	}

	// A pipe gets the plain rows unless it asks for titles.
	out.Reset()
	if err := Run([]string{"--list", "--root", root}, &out, &msg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "pricing") || !strings.Contains(out.String(), "(conversations)") {
		t.Errorf("piped list changed:\n%s", &out)
	}
}

// Titles serve the list even for a conversation the reader refuses to export.
func TestListTitleOfUnsupportedConversation(t *testing.T) {
	root := exportStore(t)
	path := filepath.Join(root, "conversations", exPricing+".db")
	db := testfixture.Source(t, filepath.Join(t.TempDir(), "x.db"), exportSession(exPricing, "website", "From a newer agy", ""))
	testfixture.Exec(t, db, "PRAGMA user_version=99")
	testfixture.Exec(t, db, "VACUUM INTO '"+path+".new'")
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	var out, msg bytes.Buffer
	if err := Run([]string{"--list", "--titles", "--root", root}, &out, &msg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "From a newer agy") {
		t.Errorf("no title:\n%s", &out)
	}
	if err := Run([]string{"export", "--root", root, "newer agy"}, &out, &msg); !completeness.IsUnsupported(err) {
		t.Errorf("export error = %v, want a refusal", err)
	}
}

// A listing leaves a store as it was, also when the database is a closed one in
// WAL format, beside which SQLite would create files.
func TestTitlesLeaveStoreUntouched(t *testing.T) {
	root := t.TempDir()
	markCLIRoot(t, root)
	path := filepath.Join(root, "conversations", exHealth+".db")
	db := testfixture.Source(t, path, exportSession(exHealth, "shop-api", "Closed in WAL format", ""))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	files := func() (list string) {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			list += fmt.Sprintln(p, info.Size(), info.ModTime().UnixNano())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if err := os.Chtimes(filepath.Dir(path), old, old); err != nil {
		t.Fatal(err)
	}
	before := files()
	var out, msg bytes.Buffer
	if err := RunListTitles(context.Background(), &out, &msg, []string{root}, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Closed in WAL format") {
		t.Errorf("no title:\n%s", &out)
	}
	if after := files(); after != before {
		t.Errorf("store changed:\n%s\nwas:\n%s", after, before)
	}
}

// The first message of a conversation in progress may still be only in the
// write-ahead log.
func TestTitleFromWriteAheadLog(t *testing.T) {
	root := t.TempDir()
	markCLIRoot(t, root)
	db := testfixture.Source(t, filepath.Join(root, "conversations", exHealth+".db"), []byte(`{"cascadeId":"`+exHealth+`","metadata":{},"steps":[]}`))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;")
	step := testfixture.Message(t, "gemini_coder.Step", []byte(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","metadata":{},"userInput":{"userResponse":"Only in the log"}}`))
	testfixture.InsertStep(t, db, 0, step.ProtoReflect())
	var out, msg bytes.Buffer
	if err := Run([]string{"--list", "--titles", "--root", root}, &out, &msg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Only in the log") {
		t.Errorf("no title:\n%s", &out)
	}
}

// Older subagents name their parent only in the agent definition they ran.
func TestExportLastSkipsOlderSubagents(t *testing.T) {
	config := `"plannerConfig":{"customizationConfig":{"agentPath":"file:///home/u/.gemini/antigravity-cli/brain/` + exHealth2 + `/.agents/agents/worker"}}`
	for name, metadata := range map[string]string{
		"executor":  `"executorMetadatas":[{"cascadeConfig":{` + config + `}}]`,
		"generator": `"generatorMetadata":[{` + config + `}]`,
	} {
		for _, suffix := range []string{".db", ".trajectory.json"} {
			t.Run(name+suffix, func(t *testing.T) {
				root := exportStore(t)
				id := "ffff7777-7777-4777-8777-777777777777"
				raw := append([]byte(`{`+metadata+`,`), exportSession(id, "website", "Older worker", "")[1:]...)
				path := filepath.Join(root, "conversations", id)
				if err := testfixture.Source(t, path+".db", raw).Close(); err != nil {
					t.Fatal(err)
				}
				if suffix != ".db" {
					writeFileT(t, path+suffix, raw)
				}
				var out, msg bytes.Buffer
				if err := Run([]string{"export", "--root", root, "last"}, &out, &msg); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), "Add a Health badge") {
					t.Errorf("exported the subagent:\n%s", &msg)
				}
			})
		}
	}
}

func TestExportImplicitIDInCapitals(t *testing.T) {
	root := exportStore(t)
	id := "abcd8888-8888-4888-8888-888888888888"
	testfixture.LegacySource(t, filepath.Join(root, "implicit", id+".pb"), exportSession(id, "website", "Background work", ""))
	// Whether this fixture is a valid background record does not matter here:
	// the file must be found.
	err := Run([]string{"export", "--root", root, strings.ToUpper(id)}, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil && strings.Contains(err.Error(), "no conversation matches") {
		t.Fatal(err)
	}
}
