package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// The test binary doubles as the server, so the test covers the real process.
func TestMain(m *testing.M) {
	if os.Getenv("AGY_READER_MCP_SERVE") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestServesOverStdio(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-1111-4111-8111-111111111111"
	sidecar := `{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"Feed the walrus"}}]}`
	if err := os.WriteFile(filepath.Join(dir, id+".trajectory.json"), []byte(sidecar), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "--root", root)
	cmd.Env = append(os.Environ(), "AGY_READER_MCP_SERVE=1")
	ctx := context.Background()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("server did not exit cleanly: %v", err)
		}
	}()
	if got, want := session.InitializeResult().ServerInfo.Version, cli.Version(); got != want {
		t.Errorf("server reports version %q, want agy-reader's %q", got, want)
	}
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "get_session", Arguments: map[string]any{"session_id": id}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*sdk.TextContent).Text; res.IsError || !strings.Contains(text, "Feed the walrus") {
		t.Errorf("get_session returned %s", text)
	}
}

// The protocol's SDK belongs to this program only.
func TestReaderDoesNotLinkTheSDK(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../agy-reader").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "modelcontextprotocol") {
		t.Error("agy-reader links the MCP SDK")
	}
}

func isolatedSubprocessEnv(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	tmp := t.TempDir()
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + tmp,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"AGY_READER_MCP_SERVE=1",
	}
}

func runSubprocess(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = isolatedSubprocessEnv(t)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %v: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	return outBuf.String(), errBuf.String(), exitCode
}

func TestCLIHelpVersionAndBadArgs(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		stdout, stderr, code := runSubprocess(t, "--version")
		if code != 0 {
			t.Fatalf("--version exit code = %d, stderr = %q", code, stderr)
		}
		want := "agy-reader-mcp " + cli.Version() + "\n"
		if stdout != want {
			t.Errorf("--version stdout = %q, want %q", stdout, want)
		}
		if stderr != "" {
			t.Errorf("--version stderr = %q, want empty", stderr)
		}
	})

	t.Run("help", func(t *testing.T) {
		stdout, stderr, code := runSubprocess(t, "--help")
		if code != 0 {
			t.Fatalf("--help exit code = %d, stderr = %q", code, stderr)
		}
		if stdout != "" {
			t.Errorf("--help wrote to stdout (reserved for MCP protocol): %q", stdout)
		}
		if !strings.Contains(stderr, "Usage: agy-reader-mcp") || !strings.Contains(stderr, "-root") || !strings.Contains(stderr, "-version") {
			t.Errorf("--help stderr missing usage details: %q", stderr)
		}
	})

	t.Run("unexpected positional argument", func(t *testing.T) {
		stdout, stderr, code := runSubprocess(t, "unexpected-arg")
		if code == 0 {
			t.Fatalf("expected non-zero exit code for unexpected arg, stdout=%q stderr=%q", stdout, stderr)
		}
		if stdout != "" {
			t.Errorf("unexpected stdout on error: %q", stdout)
		}
		if !strings.Contains(stderr, `unexpected argument "unexpected-arg"`) {
			t.Errorf("stderr = %q, want unexpected argument message", stderr)
		}
	})
}

func TestMultipleRootsOverStdio(t *testing.T) {
	cliRoot := t.TempDir()
	ideRoot := t.TempDir()
	testfixture.MarkCLIRoot(t, cliRoot)
	testfixture.MarkIDERoot(t, ideRoot)

	const (
		cliID = "11111111-1111-4111-8111-aaaaaaaaaaaa"
		ideID = "22222222-2222-4222-8222-bbbbbbbbbbbb"
	)

	writeSidecar := func(root, id, workspace, prompt, cmdLine, cmdOut string) {
		t.Helper()
		dir := filepath.Join(root, "conversations")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		argsBytes, err := json.Marshal(`{"CommandLine":"` + cmdLine + `"}`)
		if err != nil {
			t.Fatal(err)
		}
		sidecar := `{"cascadeId":"` + id + `","metadata":{"createdAt":"2026-03-10T12:00:00Z","workspaces":[{"workspaceFolderAbsoluteUri":"file://` + workspace + `"}]},` +
			`"steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-03-10T12:00:00Z"},"userInput":{"userResponse":"` + prompt + `"}},` +
			`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-03-10T12:00:05Z","toolCall":{"id":"tc-` + id[:8] + `","name":"run_command","argumentsJson":` + string(argsBytes) + `}},"runCommand":{"commandLine":"` + cmdLine + `","cwd":"` + workspace + `","exitCode":0,"combinedOutput":{"full":"` + cmdOut + `"}}}` +
			`]}`
		if err := os.WriteFile(filepath.Join(dir, id+".trajectory.json"), []byte(sidecar), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeSidecar(cliRoot, cliID, "/workspace/fixture/cli", "CLI harbor beacon", "echo cli-ok", "cli-result-token")
	writeSidecar(ideRoot, ideID, "/workspace/fixture/ide", "IDE harbor beacon", "echo ide-ok", "ide-result-token")

	cmd := exec.Command(os.Args[0], "--root", cliRoot, "--root", ideRoot)
	cmd.Env = isolatedSubprocessEnv(t)
	ctx := context.Background()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("server did not exit cleanly: %v", err)
		}
	}()

	callJSON := func(name string, args map[string]any, out any) {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s error: %v", name, err)
		}
		text := res.Content[0].(*sdk.TextContent).Text
		if res.IsError {
			t.Fatalf("%s returned error: %s", name, text)
		}
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("decode %s: %v\nbody: %s", name, err, text)
		}
	}

	var list struct {
		Sessions []struct {
			ID      string `json:"id"`
			Surface string `json:"surface"`
			Source  string `json:"source"`
		} `json:"sessions"`
		Total int `json:"total"`
	}
	callJSON("list_sessions", nil, &list)
	if list.Total != 2 || len(list.Sessions) != 2 {
		t.Fatalf("list_sessions got total=%d sessions=%+v, want 2 across both roots", list.Total, list.Sessions)
	}
	surfaces := map[string]string{}
	for _, s := range list.Sessions {
		surfaces[s.ID] = s.Surface
		if s.Source != "sidecar" {
			t.Errorf("session %s source = %q, want sidecar", s.ID, s.Source)
		}
	}
	if surfaces[cliID] != "cli" || surfaces[ideID] != "ide" {
		t.Errorf("surfaces = %+v, want cli=%q ide=%q", surfaces, "cli", "ide")
	}

	var search struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	callJSON("search_sessions", map[string]any{"query": "harbor beacon"}, &search)
	var foundIDs []string
	for _, s := range search.Sessions {
		foundIDs = append(foundIDs, s.ID)
	}
	slices.Sort(foundIDs)
	if want := []string{cliID, ideID}; !slices.Equal(foundIDs, want) {
		t.Errorf("search_sessions found %v, want %v", foundIDs, want)
	}

	for id, wantText := range map[string]string{
		cliID: "cli-result-token",
		ideID: "ide-result-token",
	} {
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "get_session", Arguments: map[string]any{"session_id": id}})
		if err != nil {
			t.Fatalf("get_session(%s): %v", id, err)
		}
		text := res.Content[0].(*sdk.TextContent).Text
		if res.IsError || !strings.Contains(text, wantText) {
			t.Errorf("get_session(%s) = %q, want %q", id, text, wantText)
		}

		var calls struct {
			Calls []struct {
				Name   string `json:"name"`
				Result string `json:"result"`
			} `json:"calls"`
			Total int `json:"total"`
		}
		callJSON("get_tool_calls", map[string]any{"session_id": id, "include_results": true}, &calls)
		if calls.Total != 1 || len(calls.Calls) != 1 || !strings.Contains(calls.Calls[0].Result, wantText) {
			t.Errorf("get_tool_calls(%s) = %+v, want result containing %q", id, calls, wantText)
		}
	}
}
