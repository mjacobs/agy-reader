package completeness

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
)

// withCallID1523 returns a copy of a generic command step whose retained tool
// call has the given id, so two fixture steps can share one trajectory.
func withCallID1523(step map[string]any, id string) map[string]any {
	meta := maps.Clone(step["metadata"].(map[string]any))
	call := maps.Clone(meta["toolCall"].(map[string]string))
	call["id"] = id
	meta["toolCall"] = call
	out := maps.Clone(step)
	out["metadata"] = meta
	return out
}

func trajectorySteps1523(t *testing.T, steps ...map[string]any) string {
	t.Helper()
	list := make([]any, len(steps))
	for i, step := range steps {
		list[i] = step
	}
	b, err := json.Marshal(map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": list})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A conversation mixing a command whose ordinary response shows its qualified
// wait with a command whose response omits it verifies as a whole, as each
// does alone (agy-reader#z8q0). Waits the projection does not carry still
// select the whole-trajectory rule.
func TestMixedCommandWaits1523(t *testing.T) {
	const cmd = "echo fixture"
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{
			"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
			"combinedOutput": map[string]string{"full": "fixture output"},
		}
		maps.Copy(b, extra)
		return b
	}
	payload := func(extra map[string]any) map[string]any {
		p := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash"}
		maps.Copy(p, extra)
		return p
	}

	// Foreground IsDaemon=false command: the ordinary response omits its wait.
	plainSrc := withCallID1523(runCommandSourceStep(t, "DONE",
		map[string]any{"CommandLine": cmd, "BypassSandbox": true, "IsDaemon": false, "WaitMsBeforeAsync": 5000, "toolSummary": "Fixture"},
		[]string{"PENDING", "RUNNING", "DONE"}, nil, nil, payload(nil)), "call-plain")
	plainShown := func(wait string) map[string]any {
		extra := map[string]any{"blocking": true, "exitCode": 0}
		if wait != "" {
			extra["waitMsBeforeAsync"] = wait
		}
		return runCommandShownStep(plainSrc, body(extra))
	}

	// Foreground IsDaemon=true command: the ordinary response shows 5000 ms.
	daemonSrc := withCallID1523(runCommandSourceStep(t, "DONE",
		map[string]any{"CommandLine": cmd, "BypassSandbox": true, "IsDaemon": true, "WaitMsBeforeAsync": 5000, "toolSummary": "Fixture"},
		[]string{"PENDING", "RUNNING", "DONE"}, nil, nil, payload(map[string]any{"exitCode": 1})), "call-daemon")
	daemonShown := runCommandShownStep(daemonSrc, body(map[string]any{"blocking": true, "exitCode": 1, "waitMsBeforeAsync": "5000"}))

	// Canceled timed foreground command: the ordinary response shows 10000 ms.
	timedSrc, timedGeneric := desktopTool236(t, "run_command", "CANCELED",
		map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 10000, "NotificationTimeoutSeconds": 600, "toolSummary": ""},
		"PENDING", "RUNNING", "CANCELED")
	timedGeneric["result"] = map[string]any{"result": "fixture output", "payload": payload(map[string]any{"exitCode": -1})}
	timedSrc = withCallID1523(timedSrc, "call-timed")
	timedShown := runCommandShownStep(timedSrc, body(map[string]any{"blocking": true, "exitCode": -1, "waitMsBeforeAsync": "10000"}))

	for _, tc := range []struct {
		name          string
		source, shown map[string]any
	}{
		{"daemon wait shown", daemonSrc, daemonShown},
		{"canceled timed wait shown", timedSrc, timedShown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each step verifies alone.
			alone := trajectorySteps1523(t, tc.source)
			require1216(t, snapshot1216(t, alone), alone, trajectorySteps1523(t, tc.shown), Verified)
			plainAlone := trajectorySteps1523(t, plainSrc)
			require1216(t, snapshot1216(t, plainAlone), plainAlone, trajectorySteps1523(t, plainShown("")), Verified)

			for _, order := range []string{"plain first", "plain last"} {
				t.Run(order, func(t *testing.T) {
					sources := []map[string]any{plainSrc, tc.source}
					shown := func(plain map[string]any) []map[string]any { return []map[string]any{plain, tc.shown} }
					if order == "plain last" {
						sources = []map[string]any{tc.source, plainSrc}
						shown = func(plain map[string]any) []map[string]any { return []map[string]any{tc.shown, plain} }
					}
					raw := trajectorySteps1523(t, sources...)
					s := snapshot1216(t, raw)
					require1216(t, s, raw, trajectorySteps1523(t, shown(plainShown(""))...), Verified)
					// The whole-trajectory rule still applies when the plain
					// command shows its stored wait as well.
					require1216(t, s, raw, trajectorySteps1523(t, shown(plainShown("5000"))...), Verified)
					// An explicit zero or another value on the plain command is
					// a wait the projection does not carry: refused.
					require1216(t, s, raw, trajectorySteps1523(t, shown(plainShown("0"))...), Incomplete)
					require1216(t, s, raw, trajectorySteps1523(t, shown(plainShown("3000"))...), Incomplete)
					// Omitting the qualified wait is still refused.
					withoutWait := maps.Clone(tc.shown)
					run := maps.Clone(withoutWait["runCommand"].(map[string]any))
					delete(run, "waitMsBeforeAsync")
					withoutWait["runCommand"] = run
					bad := []map[string]any{plainShown(""), withoutWait}
					if order == "plain last" {
						bad = []map[string]any{withoutWait, plainShown("")}
					}
					require1216(t, s, raw, trajectorySteps1523(t, bad...), Incomplete)
				})
			}
		})
	}
}

// A canceled timed foreground command saved without a working directory or
// shell qualifies as it did before agy 1.5.23 (agy-reader#fp3n). Other
// canceled command forms still require both.
func TestCanceledTimedCommandWithoutCwd(t *testing.T) {
	const cmd = "echo fixture"
	build := func(t *testing.T, args map[string]any, task map[string]any, drop string) (string, string) {
		t.Helper()
		payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash", "exitCode": -1}
		delete(payload, drop)
		src := runCommandSourceStep(t, "CANCELED", args, []string{"PENDING", "RUNNING", "CANCELED"}, nil, task, payload)
		run := map[string]any{
			"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
			"waitMsBeforeAsync": "10000", "exitCode": -1, "combinedOutput": map[string]string{"full": "fixture output"},
		}
		if task == nil {
			run["blocking"] = true
		}
		delete(run, drop)
		return desktopTrajectory236(t, src), desktopTrajectory236(t, runCommandShownStep(src, run))
	}
	timed := map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 10000, "NotificationTimeoutSeconds": 600, "toolSummary": "Fixture"}
	for _, drop := range []string{"cwd", "shellName"} {
		t.Run("timed foreground without "+drop, func(t *testing.T) {
			raw, shown := build(t, timed, nil, drop)
			requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
		})
		t.Run("bypass foreground without "+drop, func(t *testing.T) {
			raw, shown := build(t, map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 10000, "BypassSandbox": true, "toolSummary": "Fixture"}, nil, drop)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
		t.Run("timed bypass foreground without "+drop, func(t *testing.T) {
			args := maps.Clone(timed)
			args["BypassSandbox"] = true
			raw, shown := build(t, args, nil, drop)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
		t.Run("timed background without "+drop, func(t *testing.T) {
			task := map[string]any{"id": "fixture/task-1", "logUri": "file:///fixture/task.log", "description": cmd, "title": "Fixture", "progress": "step 1", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
			raw, shown := build(t, timed, task, drop)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
	}
}

// Offline export replaces a saved command wrapper with the presented command
// and drops its render info. A saved terminal record whose exit code differs
// from the exported one is refused instead of hidden (agy-reader#tjfh), on
// each saved approval shape that keeps a terminal record.
func TestOfflineTerminalExitCode(t *testing.T) {
	read := func(t *testing.T, dir, name string) string {
		t.Helper()
		switch dir {
		case "acp1516":
			raw, _ := acp1516Pair(t, name)
			return raw
		case "runtime157":
			raw, _ := runtime157Pair(t, name)
			return raw
		default:
			raw, _ := prompts1525Pair(t, name)
			return raw
		}
	}
	for _, tc := range []struct {
		dir, name     string
		before, after string // the terminal record's exit code
	}{
		{"prompts1525", "approved-command", "\"exitCode\": 0,\n         \"output\"", "\"exitCode\": 7,\n         \"output\""},
		{"runtime157", "strict-command", `"exitCode": 0,`, `"exitCode": 7,`},
		{"acp1516", "command", `"exitCode": 0,`, `"exitCode": 7,`},
		{"acp1516", "background-command", "\"exitCode\": 2,\n                  \"output\"", "\"exitCode\": 0,\n                  \"output\""},
	} {
		t.Run(tc.dir+"/"+tc.name, func(t *testing.T) {
			raw := read(t, tc.dir, tc.name)
			if _, err := snapshot1216(t, raw).OfflineJSON(); err != nil {
				t.Fatalf("unchanged fixture: %v", err)
			}
			// Normalize checkout line endings only for the text mutation below.
			raw = strings.ReplaceAll(raw, "\r\n", "\n")
			if strings.Count(raw, tc.before) != 1 {
				t.Fatalf("terminal exit code %q must occur once", tc.before)
			}
			bad := replace1216(t, raw, tc.before, tc.after)
			out, err := snapshot1216(t, bad).OfflineJSON()
			// Matched by text so the test also builds, and fails, on the
			// code before the fix.
			if err == nil || !strings.Contains(err.Error(), "saved terminal exit code differs") {
				t.Fatalf("OfflineJSON = %s, %v; want the terminal exit code refusal", out, err)
			}
		})
	}
}

// A terminal record nested inside a step block of a command's render info is
// discarded by offline reconstruction too, so its exit code must agree with
// the exported one (agy-reader#rpsk).
func TestOfflineNestedTerminalExitCode(t *testing.T) {
	raw, _ := acp1516Pair(t, "command")
	nest := func(exit float64) string {
		t.Helper()
		var copied map[string]any
		if err := json.Unmarshal([]byte(raw), &copied); err != nil {
			t.Fatal(err)
		}
		wrapped := 0
		for _, step := range copied["steps"].([]any) {
			generic, _ := step.(map[string]any)["generic"].(map[string]any)
			result, _ := generic["result"].(map[string]any)
			render, _ := result["stepRenderInfo"].(map[string]any)
			blocks, _ := render["contentBlocks"].([]any)
			for i, block := range blocks {
				terminal, ok := block.(map[string]any)["terminal"].(map[string]any)
				if !ok {
					continue
				}
				terminal = maps.Clone(terminal)
				terminal["exitCode"] = exit
				blocks[i] = map[string]any{"step": map[string]any{"renderInfo": map[string]any{
					"contentBlocks": []any{map[string]any{"terminal": terminal}},
				}}}
				wrapped++
			}
		}
		if wrapped != 1 {
			t.Fatalf("wrapped %d terminal records, want 1", wrapped)
		}
		b, err := json.Marshal(copied)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if _, err := snapshot1216(t, nest(0)).OfflineJSON(); err != nil {
		t.Fatalf("agreeing nested terminal: %v", err)
	}
	out, err := snapshot1216(t, nest(7)).OfflineJSON()
	if err == nil || !strings.Contains(err.Error(), "saved terminal exit code differs") {
		t.Fatalf("OfflineJSON = %s, %v; want the terminal exit code refusal", out, err)
	}
}

// A background task status keeps its render info in the offline export, so a
// terminal record there is exported intact, whatever its exit code
// (agy-reader#yg99).
func TestOfflineTaskStatusTerminalKept(t *testing.T) {
	var fixture *tool143Fixture
	for i := range tool143Fixtures {
		if tool143Fixtures[i].name == "manage status" {
			fixture = &tool143Fixtures[i]
		}
	}
	if fixture == nil {
		t.Fatal("manage status fixture missing")
	}
	base, _ := fixture.pair()
	for _, exit := range []string{"0", "7"} {
		t.Run("exit "+exit, func(t *testing.T) {
			raw := replace1216(t, base, `"stepRenderInfo":{"title":"fixture title"}`,
				`"stepRenderInfo":{"title":"fixture title","contentBlocks":[{"terminal":{"command":"echo fixture","exitCode":`+exit+`}}]}`)
			out, err := snapshot1216(t, raw).OfflineJSON()
			if err != nil {
				t.Fatalf("OfflineJSON: %v", err)
			}
			var doc struct {
				Steps []struct {
					Generic struct {
						Result struct {
							Metadata       map[string]string `json:"metadata"`
							StepRenderInfo struct {
								ContentBlocks []struct {
									Terminal struct {
										Command  string `json:"command"`
										ExitCode *int   `json:"exitCode"`
									} `json:"terminal"`
								} `json:"contentBlocks"`
							} `json:"stepRenderInfo"`
						} `json:"result"`
					} `json:"generic"`
				} `json:"steps"`
			}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			if len(doc.Steps) != 1 || len(doc.Steps[0].Generic.Result.StepRenderInfo.ContentBlocks) != 1 {
				t.Fatalf("terminal record not kept: %s", out)
			}
			term := doc.Steps[0].Generic.Result.StepRenderInfo.ContentBlocks[0].Terminal
			if term.Command != "echo fixture" || term.ExitCode == nil || strconv.Itoa(*term.ExitCode) != exit ||
				doc.Steps[0].Generic.Result.Metadata["action"] != "status" {
				t.Fatalf("unexpected export: %s", out)
			}
		})
	}
}

// A saved terminal record whose command line or working directory differs from
// the command the offline export shows is refused too, not dropped with the
// render info (agy-reader#tf3m). Each saved approval shape that keeps a
// terminal record is checked, for each field, with the record at its saved
// place.
func TestOfflineTerminalCommandAndCwd(t *testing.T) {
	read := func(t *testing.T, dir, name string) string {
		t.Helper()
		switch dir {
		case "acp1516":
			raw, _ := acp1516Pair(t, name)
			return raw
		case "runtime157":
			raw, _ := runtime157Pair(t, name)
			return raw
		default:
			raw, _ := prompts1525Pair(t, name)
			return raw
		}
	}
	// mutate sets field of the one terminal record in raw to value.
	mutate := func(t *testing.T, raw, field, value string) string {
		t.Helper()
		var doc any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		found := 0
		var walk func(v any)
		walk = func(v any) {
			switch v := v.(type) {
			case map[string]any:
				if term, ok := v["terminal"].(map[string]any); ok {
					if term[field] == nil || term[field] == "" {
						t.Fatalf("terminal record has no %s", field)
					}
					term[field] = value
					found++
				}
				for _, e := range v {
					walk(e)
				}
			case []any:
				for _, e := range v {
					walk(e)
				}
			}
		}
		walk(doc)
		if found != 1 {
			t.Fatalf("found %d terminal records, want 1", found)
		}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, fixture := range [][2]string{
		{"prompts1525", "approved-command"},
		{"runtime157", "strict-command"},
		{"acp1516", "command"},
		{"acp1516", "background-command"},
	} {
		for _, tc := range []struct{ field, value, want string }{
			{"command", "rm -rf /fixture/other", "saved terminal command line differs"},
			{"cwd", "/fixture/elsewhere", "saved terminal working directory differs"},
		} {
			t.Run(fixture[0]+"/"+fixture[1]+"/"+tc.field, func(t *testing.T) {
				raw := read(t, fixture[0], fixture[1])
				if _, err := snapshot1216(t, raw).OfflineJSON(); err != nil {
					t.Fatalf("unchanged fixture: %v", err)
				}
				out, err := snapshot1216(t, mutate(t, raw, tc.field, tc.value)).OfflineJSON()
				// Matched by text so the test also builds, and fails, on the
				// code before the fix.
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("OfflineJSON = %s, %v; want %q", out, err, tc.want)
				}
			})
		}
	}
}
