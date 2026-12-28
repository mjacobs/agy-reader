package cli

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/mcpserver"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func handoff(args ...string) (string, string, error) {
	var out, msg bytes.Buffer
	err := Run(append([]string{"handoff"}, args...), &out, &msg)
	return out.String(), msg.String(), err
}

// handoffFromServer asks the MCP server for the same handoff.
func handoffFromServer(t *testing.T, root, id string) string {
	t.Helper()
	near, far := sdk.NewInMemoryTransports()
	server, err := mcpserver.NewServer(mcp.NewStore([]string{root}), "test").Connect(t.Context(), near, nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), far, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(); _ = server.Wait() }()
	res, err := client.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_handoff", Arguments: map[string]any{"session_id": id}})
	if err != nil || res.IsError {
		t.Fatalf("get_handoff: %v %+v", err, res)
	}
	return res.Content[0].(*sdk.TextContent).Text
}

func TestHandoffSamples(t *testing.T) {
	const canceled = `,"executorMetadatas":[{"lastStepIdx":2,"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED"}]`
	for name, tc := range map[string]struct {
		steps       int
		extra       string
		want, never []string
	}{
		"finished": {5, "", []string{"Checked: `go test ./internal/health` in `[workspace]` ended with exit 0 (step 4)", "> The health check now returns 503"},
			[]string{"canceled", "0.012s"}},
		"interrupted": {3, canceled, []string{"Not checked: no check with a recorded exit code was found", "Open: The turn ending at step 3 was canceled"},
			[]string{"go test", "exit 0", "tests pass"}},
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := briefStore(t, briefSample(t)[:tc.steps], tc.extra)
			before := testfixture.SnapshotTree(t, root)
			file := filepath.Join(t.TempDir(), "handoff.md")
			out, msg, err := handoff("latest", "--root", root, "--out", file)
			if err != nil || out != "" {
				t.Fatalf("%v: %s", err, out)
			}
			contains(t, "stderr", msg, "can miss secrets")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			contains(t, name, text, append(tc.want, "> The health check returns 200 even when the database is down. Fix it.", "`internal/health/handler.go`: step 3", shSample, "not verified", "Left out", "can miss secrets")...)
			lacks(t, name, text, append(tc.never, "/workspace", "file:", "PingContext", root)...)
			if again, _, err := handoff("--root", root, shSample); err != nil || again != text {
				t.Errorf("stdout differs from the file: %v\n%s", err, again)
			}
			if served := handoffFromServer(t, root, shSample); served != text {
				t.Errorf("the MCP text differs:\n%s", served)
			}
			if excerpts, _, err := handoff("--root", root, "--excerpts", shSample); err != nil {
				t.Error(err)
			} else {
				contains(t, "excerpts", excerpts, "PingContext", "## Excerpts")
				lacks(t, "excerpts", excerpts, "/workspace", "file:")
			}
			if after := testfixture.SnapshotTree(t, root); !maps.Equal(before, after) {
				t.Errorf("handoff changed the store:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// onWrite runs a function at the first message, which comes after the
// arguments are checked and before the handoff is written.
type onWrite struct{ do func() }

func (w *onWrite) Write(p []byte) (int, error) {
	if w.do != nil {
		w.do()
		w.do = nil
	}
	return len(p), nil
}

func TestHandoffNeverReplacesAFile(t *testing.T) {
	root, dir := briefStore(t, briefSample(t), "")
	there := t.TempDir()
	file, link, late := filepath.Join(there, "old.md"), filepath.Join(there, "link.md"), filepath.Join(there, "late.md")
	saveAt(t, file, []byte("mine"), 1)
	if err := os.Symlink(filepath.Join(there, "absent.md"), link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, link} {
		if _, _, err := handoff("latest", "--root", root, "--out", path); err == nil {
			t.Errorf("%s was accepted", path)
		}
	}
	// Another program takes the name while the conversation is being read.
	saveAt(t, filepath.Join(dir, exChild+".trajectory.json"), []byte("damaged"), 9)
	msg := &onWrite{do: func() { saveAt(t, late, []byte("mine"), 1) }}
	if err := Run([]string{"handoff", "latest", "--root", root, "--out", late}, &bytes.Buffer{}, msg); err == nil || msg.do != nil {
		t.Errorf("a file created in between was accepted: %v", err)
	}
	for _, path := range []string{file, late} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "mine" {
			t.Errorf("%s was changed: %v %s", path, err, data)
		}
	}
	if _, err := os.Lstat(filepath.Join(there, "absent.md")); !os.IsNotExist(err) {
		t.Errorf("the link was followed: %v", err)
	}
}

func TestHandoffRefusesTheStoreAndBadArguments(t *testing.T) {
	root, dir := briefStore(t, briefSample(t), "")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	before := testfixture.SnapshotTree(t, root)
	inside := []string{filepath.Join(dir, "h.md"), filepath.Join(root, "h.md"), filepath.Join(alias, "h.md")}
	if runtime.GOOS != "windows" { // which removes alias/.. before it follows the link
		inside = append(inside, alias+"/../h.md")
	}
	for _, out := range inside {
		_, _, err := handoff("latest", "--root", root, "--out", out)
		if err == nil {
			t.Fatalf("%s was accepted", out)
		}
		contains(t, "error", err.Error(), "inside a session store")
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"none", "--root", root}, {"latest", "--root", root, "--out", filepath.Join(alias, "no", "h.md")}} {
		if _, _, err := handoff(args...); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if !maps.Equal(before, testfixture.SnapshotTree(t, root)) {
		t.Error("handoff changed the store")
	}
}
