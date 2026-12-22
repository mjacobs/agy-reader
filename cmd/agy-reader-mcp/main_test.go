package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/cli"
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
