package validation_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/mcpserver"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// A space and the three characters "%20" name distinct files. Keep both in
// one SQLite session so a lookup that returns the other edit also fails.
func TestHistoryOfflineDrivePaths(t *testing.T) {
	isolateValidationEnv(t)
	const id = "10000000-0000-4000-8000-000000000642"
	files := []struct{ path, link string }{
		{`C:\plain\control.txt`, "file:///C:/plain/control.txt"},
		{`C:\a b\100%#1.txt`, "file:///C:/a%20b/100%25%231.txt"},
		{`C:\plain\a b.txt`, "file:///C:/plain/a%20b.txt"},
		{`C:\plain\a%20b.txt`, "file:///C:/plain/a%2520b.txt"},
	}
	var steps []any
	var wantLinks []string
	add := func(tool string, args map[string]string, payload map[string]any) {
		call := map[string]string{"id": fmt.Sprintf("call-%d", len(steps)+1), "name": tool, "argumentsJson": mustCompactJSON(args)}
		steps = append(steps, map[string]any{
			"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_DONE",
			"metadata": map[string]any{"toolCall": call},
			"generic":  map[string]any{"args": args, "result": map[string]any{"payload": payload}},
		})
	}
	for _, file := range files {
		// Compare in step order. A doubly escaped link for a space could
		// otherwise satisfy a check for the file named with a literal %20.
		wantLinks = append(wantLinks, file.link, file.link)
		add("read_file", map[string]string{"Path": file.path}, map[string]any{
			"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": file.path, "startLine": 1, "endLine": 1,
		})
		add("edit_file", map[string]string{"Path": file.path, "Target": "before", "Replacement": "after"}, map[string]any{
			"@type": "type.googleapis.com/exa.cortex.core.tools.FileEdit", "path": strings.ReplaceAll(file.path, `\`, "/"), "kind": "EDIT",
		})
	}
	root := t.TempDir()
	raw := mustCompactJSON(map[string]any{"trajectoryId": id, "cascadeId": id, "metadata": map[string]any{}, "steps": steps})
	db := materializeInlineCase(t, root, id, "drive-paths", "sqlite", []byte(raw)).SourcePath
	// Set the directory timestamp after SQLite closes its journal. Windows
	// can otherwise report the last fixture write during the first read.
	if err := os.Chtimes(filepath.Dir(db), fixtureDay(1), fixtureDay(1)); err != nil {
		t.Fatal(err)
	}
	before := testfixture.SnapshotTree(t, root)
	run := func(args ...string) []byte {
		t.Helper()
		var out, msg bytes.Buffer
		if err := cli.Run(args, &out, &msg); err != nil {
			t.Fatalf("%q: %v\n%s", args, err, &msg)
		}
		return out.Bytes()
	}
	var export struct {
		Steps []struct {
			ViewFile   daemon.ViewFile
			CodeAction struct {
				ActionSpec struct {
					Command struct{ File daemon.CodeActionFile }
				}
				ActionResult struct{ Edit daemon.CodeActionFile }
			}
		}
	}
	if err := json.Unmarshal(run("export-offline", "--format=json", db), &export); err != nil || len(export.Steps) != len(steps) {
		t.Fatalf("exported %d steps, want %d: %v", len(export.Steps), len(steps), err)
	}
	md := string(run("export-offline", "--format=md", db))
	transcript := driveSession(t, root, id)
	link := regexp.MustCompile(`\]\((file:///[^)]+)\)`)
	for label, text := range map[string]string{"Markdown": md, "get_session": transcript} {
		var got []string
		for _, match := range link.FindAllStringSubmatch(text, -1) {
			got = append(got, match[1])
		}
		if !slices.Equal(got, wantLinks) {
			t.Errorf("%s links: got %q, want %q", label, got, wantLinks)
		}
	}
	for i, file := range files {
		uri := "file:///" + strings.ReplaceAll(file.path, `\`, "/")
		read, edit := export.Steps[2*i].ViewFile, export.Steps[2*i+1].CodeAction
		if read.AbsolutePathURI != uri || edit.ActionSpec.Command.File.AbsoluteURI != uri || edit.ActionResult.Edit.AbsoluteURI != uri {
			t.Errorf("want literal %q in read, edit request and result, got %q, %q, %q", uri, read.AbsolutePathURI, edit.ActionSpec.Command.File.AbsoluteURI, edit.ActionResult.Edit.AbsoluteURI)
		}
		queries := []string{uri}
		wantPath := strings.TrimPrefix(uri, "file://")
		if runtime.GOOS == "windows" {
			queries = append(queries, file.path)
			wantPath = file.path
		}
		for _, query := range queries {
			var report struct {
				Changes []struct {
					Step int
					Path string
				}
			}
			if err := json.Unmarshal(run("history", "--root", root, "--format=json", query), &report); err != nil {
				t.Fatal(err)
			}
			if got := report.Changes; len(got) != 1 || got[0].Step != 2*i+2 || got[0].Path != wantPath {
				t.Errorf("history %q: got %+v, want only edit %d at %q", query, got, 2*i+2, wantPath)
			}
		}
	}
	assertSnapshotsEqual(t, "offline reads", before, testfixture.SnapshotTree(t, root))
}

func driveSession(t *testing.T, root, id string) string {
	t.Helper()
	near, far := sdk.NewInMemoryTransports()
	server, err := mcpserver.NewServer(mcp.NewStore([]string{root}), "test").Connect(t.Context(), near, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), far, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client := mcpE2EClient{t: t, session: session}
	text, failed := client.call("drive-paths", "get_session", map[string]any{"session_id": id})
	if failed {
		t.Fatalf("get_session: %s", text)
	}
	return text
}
