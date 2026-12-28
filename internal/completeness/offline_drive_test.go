package completeness

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
)

// These are offline reconstructions, not evidence for a live RPC mapping.
func requireDriveProjection(t *testing.T, step map[string]any, want string) {
	t.Helper()
	src := trajectory1216(t, desktopTrajectory236(t, step))
	if _, err := projectTrajectory(src, false); err == nil {
		t.Fatal("unexpected strict projection")
	}
	out, err := projectOfflineTrajectory(src, true)
	if want == "" {
		if err == nil {
			t.Fatal("accepted inconsistent source")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := (protojson.MarshalOptions{Resolver: schemaTypes}).Marshal(out)
	if err != nil || !strings.Contains(string(data), want) {
		t.Fatalf("missing %q: %v: %s", want, err, data)
	}
}

func TestOfflineDriveFailedFiles(t *testing.T) {
	for _, tool := range []string{"read_file", "edit_file", "write_file"} {
		args := map[string]any{"Path": `D:\a b\literal%20#1.txt`}
		switch tool {
		case "edit_file":
			args["Target"] = "before"
			args["Replacement"] = "after"
		case "write_file":
			args["Content"] = "new"
		}
		step, g := desktopTool236(t, tool, "ERROR", args, "PENDING", "RUNNING", "ERROR")
		step["error"] = map[string]string{"shortError": missingFileError, "fullError": missingFileError}
		g["result"] = map[string]any{"stepRenderInfo": map[string]string{"title": "failed"}}
		requireDriveProjection(t, step, "file:///D:/a b/literal%20#1.txt")
		step["error"].(map[string]string)["fullError"] = "mismatch"
		requireDriveProjection(t, step, "")
	}
}

func TestOfflineDriveMCP(t *testing.T) {
	step, g := desktopTool236(t, "call_mcp_tool", "DONE", map[string]any{"ServerName": "fixture", "ToolName": "find", "Arguments": map[string]string{"q": "one"}}, "PENDING", "RUNNING", "DONE")
	step["metadata"].(map[string]any)["sourceTrajectoryStepInfo"] = map[string]any{"cascadeId": "one", "stepIndex": 3}
	const uri = "file:///C:/fixture/brain/one/.system_generated/steps/3/output.txt"
	p := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.McpTool", "serverName": "fixture", "toolCall": map[string]string{"id": "fixture", "name": "find", "argumentsJson": `{"q":"one"}`}, "resultUri": uri}
	result := map[string]any{"payload": p, "result": "text", "fullOutputUri": uri}
	g["result"] = result
	requireDriveProjection(t, step, `"mcpTool"`)
	p["resultUri"] = strings.Replace(uri, "/3/", "/4/", 1)
	requireDriveProjection(t, step, "")
	result["fullOutputUri"] = p["resultUri"]
	requireDriveProjection(t, step, "")
}

func TestOfflineDriveCanceled(t *testing.T) {
	step, g := desktopTool236(t, "run_command", "CANCELED", map[string]any{"CommandLine": "echo fixture", "WaitMsBeforeAsync": 5000, "toolSummary": "fixture"}, "PENDING", "RUNNING", "CANCELED")
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": "echo fixture", "shellName": "pwsh", "cwd": `D:\fixture`, "exitCode": 1}
	g["result"] = map[string]any{"payload": payload, "result": "stopped"}
	requireDriveProjection(t, step, "")
	step["taskDetails"] = map[string]any{"id": "task-1", "movedToBackgroundAt": "2026-01-01T00:00:00Z"}
	requireDriveProjection(t, step, `"exitCode":1`)
	payload["exitCode"] = 2
	requireDriveProjection(t, step, "")
	payload["exitCode"] = 1
	payload["cwd"] = "/fixture"
	requireDriveProjection(t, step, "")
}

func TestOfflineDriveFiles(t *testing.T) {
	const path = `C:\a b\100%#1.txt`
	const uri = "file:///C:/a b/100%#1.txt"
	step, g := desktopTool236(t, "read_file", "DONE", map[string]any{"Path": path}, "PENDING", "RUNNING", "DONE")
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ReadFile", "path": path, "startLine": 1, "endLine": 2}
	g["result"] = map[string]any{"payload": payload, "result": "lines"}
	requireDriveProjection(t, step, uri)
	payload["path"] = `D:\mismatch.txt`
	requireDriveProjection(t, step, "")
	for _, bad := range []string{`C:relative`, `C:\a\..\b`, `C:\a:stream`, `\\host\share\a`, `C:\a\\b`, `C:\x.`} {
		s, gen := desktopTool236(t, "read_file", "DONE", map[string]any{"Path": bad}, "PENDING", "RUNNING", "DONE")
		payload["path"] = bad
		gen["result"] = g["result"]
		requireDriveProjection(t, s, "")
	}
	edits := []map[string]string{{"Target": "x", "Replacement": "y"}}
	step, g = desktopTool236(t, "edit_file", "DONE", map[string]any{"Path": path, "Edits": edits}, "PENDING", "RUNNING", "DONE")
	edit := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.FileEdit", "path": "C:/a b/100%#1.txt", "kind": "EDIT"}
	g["result"] = map[string]any{"payload": edit}
	requireDriveProjection(t, step, uri)
	edit["path"] = "C:/other"
	requireDriveProjection(t, step, "")
}
