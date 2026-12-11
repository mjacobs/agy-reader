package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// writeUnsupportedVersionSession writes a session database of a SQLite version
// the reader does not support.
func writeUnsupportedVersionSession(t *testing.T, path string, raw []byte) {
	t.Helper()
	db := testfixture.Source(t, path, raw)
	testfixture.Exec(t, db, "PRAGMA user_version=999")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// exportOfflineChildren runs the export of root with its children into a new
// file and returns what was written, "" when nothing was.
func exportOfflineChildren(t *testing.T, dir, root string) (written string, stderr string, err error) {
	t.Helper()
	outPath := filepath.Join(dir, "transcript.md")
	var warnings bytes.Buffer
	err = Run([]string{"export-offline", "--with-children", "--out=" + outPath, filepath.Join(dir, root+".db")}, io.Discard, &warnings)
	data, readErr := os.ReadFile(outPath)
	if err == nil && readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), warnings.String(), err
}

// The copy named <child-id>.db is the only one used for that child, even when
// the reader cannot read it: its database version is not supported, or it is
// not a database at all. The export fails, naming the file, and no renamed
// backup of the same conversation takes its place (agy-reader#z3dm).
func TestExportOfflineWithChildrenUnreadableNamedCopyNotReplacedByBackup(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	for _, backup := range []string{"00-child-backup.db", "zz-child-backup.db"} {
		for _, current := range []string{"unsupported version", "not a database"} {
			t.Run(current+" "+backup, func(t *testing.T) {
				dir := t.TempDir()
				writeOfflineSessions(t, dir, map[string][]byte{
					root + ".db": offlineRootSession(root, child),
					backup:       offlineChildSession(t, child, "BACKUP_COPY", "", ""),
				})
				if current == "unsupported version" {
					writeUnsupportedVersionSession(t, filepath.Join(dir, child+".db"), offlineChildSession(t, child, "CURRENT_COPY", "", ""))
				} else if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("not sqlite"), 0o600); err != nil {
					t.Fatal(err)
				}
				written, warnings, err := exportOfflineChildren(t, dir, root)
				if err == nil || !strings.Contains(err.Error(), child+".db") {
					t.Fatalf("export-offline = %v; want a failure naming %s.db", err, child)
				}
				if written != "" {
					t.Fatalf("output written despite the refused current copy:\n%s", written)
				}
				if strings.Contains(err.Error(), "BACKUP_COPY") || strings.Contains(warnings, "using "+filepath.Join(dir, backup)) {
					t.Fatalf("the backup was used in place of the named copy: %v\n%s", err, warnings)
				}
			})
		}
	}
}

// The same holds when the unreadable named database has a legacy archive with
// the same name: the SQLite file supersedes it, readable or not.
func TestExportOfflineWithChildrenUnreadableNamedDatabaseNotReplacedByArchive(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{root + ".db": offlineRootSession(root, child)})
	writeUnsupportedVersionSession(t, filepath.Join(dir, child+".db"), offlineChildSession(t, child, "CURRENT_COPY", "", ""))
	testfixture.LegacySource(t, filepath.Join(dir, child+".pb"), offlineChildSession(t, child, "ARCHIVE_COPY", "", ""))
	written, _, err := exportOfflineChildren(t, dir, root)
	if err == nil || !strings.Contains(err.Error(), child+".db") || written != "" {
		t.Fatalf("export-offline = %v, wrote %q; want a failure naming %s.db", err, written, child)
	}
}

// An unreadable file named for a conversation outside the selected
// conversation's child tree, and one whose name is no conversation ID, only
// warn: the readable child is still exported, and the stranger's backup is not
// used in place of its unreadable named copy (agy-reader#z3dm, agy-reader#wbhp).
func TestExportOfflineWithChildrenUnreadableCopyOutsideTreeOnlyWarns(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	const stranger = "33333333-3333-4333-8333-333333333333"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{
		root + ".db":         offlineRootSession(root, child),
		child + ".db":        offlineChildSession(t, child, "CURRENT_COPY", "", ""),
		"stranger-backup.db": offlineChildSession(t, stranger, "STRANGER_BACKUP", "", ""),
	})
	writeUnsupportedVersionSession(t, filepath.Join(dir, stranger+".db"), offlineChildSession(t, stranger, "STRANGER_CURRENT", "", ""))
	if err := os.WriteFile(filepath.Join(dir, "corrupt.db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err != nil {
		t.Fatalf("export-offline = %v; want the readable child exported", err)
	}
	if !strings.Contains(written, "CURRENT_COPY") || strings.Contains(written, "STRANGER") {
		t.Fatalf("want the current child and nothing of the stranger:\n%s", written)
	}
	for _, name := range []string{stranger + ".db", "corrupt.db"} {
		if !strings.Contains(warnings, name) {
			t.Errorf("no warning for %s:\n%s", name, warnings)
		}
	}
}

// withAgentPathParent returns the session with the agent path that names parent
// as the conversation that started it, the only link some children keep.
func withAgentPathParent(t *testing.T, raw []byte, parent string) []byte {
	t.Helper()
	var session map[string]any
	if err := json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	session["executorMetadatas"] = []any{map[string]any{
		"cascadeConfig": map[string]any{"plannerConfig": map[string]any{"customizationConfig": map[string]any{
			"agentPath": "file:///fixture/brain/" + parent + "/.agents/agents/worker",
		}}},
	}}
	out, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A child the selected conversation's own records do not name is placed in its
// tree by the links of its other copies. When the named copy cannot be read,
// those links still decide whether the export fails: the child is in the tree,
// and its refused named copy must not be dropped with a warning. Here the only
// link is the backup's agent path, and the backup also has a terminal record
// that contradicts it (agy-reader#z3dm).
func TestExportOfflineWithChildrenUnreadableNamedCopyKeepsBackupLinks(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	for _, current := range []string{"unsupported version", "not a database"} {
		t.Run(current, func(t *testing.T) {
			dir := t.TempDir()
			writeOfflineSessions(t, dir, map[string][]byte{
				root + ".db": []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"root"}}]}`),
				"zz-child-backup.db": withAgentPathParent(t,
					offlineChildSession(t, child, "BACKUP_COPY", `"exitCode": 0,`, `"exitCode": 7,`), root),
			})
			if current == "unsupported version" {
				writeUnsupportedVersionSession(t, filepath.Join(dir, child+".db"), offlineChildSession(t, child, "CURRENT_COPY", "", ""))
			} else if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("not sqlite"), 0o600); err != nil {
				t.Fatal(err)
			}
			written, warnings, err := exportOfflineChildren(t, dir, root)
			if err == nil || !strings.Contains(err.Error(), child+".db") {
				t.Fatalf("export-offline = %v, wrote %q (warnings: %s); want a failure naming %s.db", err, written, warnings, child)
			}
			if written != "" {
				t.Fatalf("output written despite the refused named copy:\n%s", written)
			}
		})
	}
}

// An intermediate conversation that names its child only in text (a spawn
// prompt, a payload-free invoke step, a reply with the child's ID) places the
// child by the child's first user prompt. When the child's named database is
// unreadable and a renamed copy holds that prompt, the export still fails: the
// export must never succeed without a child it knows is in the tree
// (agy-reader#z3dm).
func TestExportOfflineWithChildrenUnreadableNamedCopyKeepsTextOnlyLink(t *testing.T) {
	const (
		root         = "11111111-1111-4111-8111-111111111111"
		subagent     = "22222222-2222-4222-8222-222222222222"
		grandchildID = "55555555-5555-4555-8555-555555555555"
	)
	dir := t.TempDir()
	writeOfflineTestDB(t, filepath.Join(dir, root+".db"), map[string]any{
		"cascadeId": root,
		"metadata":  map[string]any{},
		"steps": []any{map[string]any{
			"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
			"status":   "CORTEX_STEP_STATUS_DONE",
			"metadata": map[string]any{"createdAt": "2026-11-16T00:00:00Z"},
			"invokeSubagent": map[string]any{
				"results": []any{map[string]any{"conversationId": subagent}},
			},
		}},
	})
	writeOfflineTestDB(t, filepath.Join(dir, subagent+".db"), map[string]any{
		"cascadeId": subagent,
		"metadata":  map[string]any{},
		"steps": []any{
			offlineUserStep("Inspect child", "2026-11-16T00:00:01Z"),
			offlinePlannerStep("Delegating grandchild", "2026-11-16T00:00:02Z", map[string]any{
				"name":          "spawn_agents",
				"argumentsJson": `{"subagents":[{"prompt":"Run grandchild check"}]}`,
			}),
			map[string]any{
				"type":     "CORTEX_STEP_TYPE_INVOKE_SUBAGENT",
				"status":   "CORTEX_STEP_STATUS_DONE",
				"metadata": map[string]any{"createdAt": "2026-11-16T00:00:02.5Z"},
			},
			offlinePlannerStep("Grandchild finished: "+grandchildID, "2026-11-16T00:00:04Z"),
		},
	})
	grandchild := map[string]any{
		"cascadeId": grandchildID,
		"metadata":  map[string]any{},
		"steps": []any{
			offlineUserStep("Run grandchild check", "2026-11-16T00:00:03Z"),
			offlinePlannerStep("GRANDCHILD_OK", "2026-11-16T00:00:03.5Z"),
		},
	}
	writeOfflineTestDB(t, filepath.Join(dir, grandchildID+".db"), grandchild)
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err != nil || !strings.Contains(written, "GRANDCHILD_OK") {
		t.Fatalf("control: export-offline = %v (warnings: %s); want the grandchild nested:\n%s", err, warnings, written)
	}

	// The same grandchild as a renamed copy, with junk at its own name.
	if err := os.Remove(filepath.Join(dir, grandchildID+".db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "transcript.md")); err != nil {
		t.Fatal(err)
	}
	writeOfflineTestDB(t, filepath.Join(dir, "grandchild-backup.db"), grandchild)
	if err := os.WriteFile(filepath.Join(dir, grandchildID+".db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	written, warnings, err = exportOfflineChildren(t, dir, root)
	if err == nil || !strings.Contains(err.Error(), grandchildID+".db") {
		t.Fatalf("export-offline = %v, wrote %q (warnings: %s); want a failure naming %s.db", err, written, warnings, grandchildID)
	}
	if written != "" {
		t.Fatalf("output written without the grandchild:\n%s", written)
	}
}

// An unreadable file that is not the exact <child-id>.db never turns a
// readable exact copy into a failure: a legacy archive of the same ID spelled
// in another letter case, or a database with the ID in upper case. Neither is
// the copy the daemon names, and each is only reported (agy-reader#z3dm,
// agy-reader#wbhp).
func TestExportOfflineWithChildrenUnreadableNonExactSiblingOnlyWarns(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "abcdefab-abcd-4abc-8abc-abcdefabcdef"
	setup := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		writeOfflineSessions(t, dir, map[string][]byte{
			root + ".db":  offlineRootSession(root, child),
			child + ".db": offlineChildSession(t, child, "CURRENT_COPY", "", ""),
		})
		return dir
	}
	check := func(t *testing.T, dir, unreadable string) {
		t.Helper()
		written, warnings, err := exportOfflineChildren(t, dir, root)
		if err != nil {
			t.Fatalf("export-offline = %v (warnings: %s); want the readable child exported", err, warnings)
		}
		if !strings.Contains(written, "CURRENT_COPY") {
			t.Fatalf("the readable child is missing:\n%s", written)
		}
		if !strings.Contains(warnings, unreadable) {
			t.Errorf("no warning for %s:\n%s", unreadable, warnings)
		}
	}
	t.Run("lower-case legacy archive beside an upper-case database", func(t *testing.T) {
		dir := setup(t)
		if err := os.Rename(filepath.Join(dir, child+".db"), filepath.Join(dir, strings.ToUpper(child)+".db")); err != nil {
			t.Fatal(err)
		}
		// A zero-byte archive named in the other letter case than the database.
		if err := os.WriteFile(filepath.Join(dir, child+".pb"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		check(t, dir, child+".pb")
	})
	t.Run("upper-case database beside the exact one", func(t *testing.T) {
		dir := setup(t)
		upper := filepath.Join(dir, strings.ToUpper(child)+".db")
		if err := os.WriteFile(upper, []byte("not sqlite"), 0o600); err != nil {
			t.Skipf("cannot write %s: %v", upper, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, child+".db")); err != nil || bytes.Equal(got, []byte("not sqlite")) {
			t.Skip("the file system ignores letter case in names")
		}
		check(t, dir, strings.ToUpper(child)+".db")
	})
}

func TestExportOfflineWithChildrenUnreadableDatabaseKeepsArchiveLinks(t *testing.T) {
	const root = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	writeOfflineSessions(t, dir, map[string][]byte{
		root + ".db": []byte(`{"cascadeId":"` + root + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"root"}}]}`),
	})
	if err := os.WriteFile(filepath.Join(dir, child+".db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := withAgentPathParent(t, offlineChildSession(t, child, "ARCHIVED_CHILD", "", ""), root)
	testfixture.LegacySource(t, filepath.Join(dir, child+".pb"), archive)
	written, warnings, err := exportOfflineChildren(t, dir, root)
	if err == nil || !strings.Contains(err.Error(), child+".db") {
		t.Fatalf("export = %v, wrote %q, warnings %q; want refusal naming the unreadable database", err, written, warnings)
	}
	if _, err := os.Stat(filepath.Join(dir, "transcript.md")); !os.IsNotExist(err) {
		t.Fatalf("expected no published output, stat returned %v", err)
	}
}
