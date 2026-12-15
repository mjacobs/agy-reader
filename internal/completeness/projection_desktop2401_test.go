package completeness

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// The fixtures hold steps from synthetic conversations run with Antigravity
// desktop 2.40.1 and agy 1.5.31: "full" is the stored step, "ordinary" its
// presentation. Identifiers, paths, addresses and media bytes are replaced.
var steps2401 = []string{"answered", "skipped", "cancelled", "waiting", "visit", "script", "noWindow", "bmp", "mp4", "timer", "retry"}

func desktop2401(t *testing.T, response, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/desktop2401/" + response + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var trajectory struct{ Steps []json.RawMessage }
	if err = json.Unmarshal(b, &trajectory); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(steps2401, name)
	if i < 0 || len(trajectory.Steps) != len(steps2401) {
		t.Fatalf("no fixture %q", name)
	}
	return `{"cascadeId":"fixture","metadata":{},"steps":[` + string(trajectory.Steps[i]) + `]}`
}

func edit2401(t *testing.T, raw string, change func(map[string]any)) string {
	t.Helper()
	return (denied1412Case{}).editStep(t, raw, change)
}

type object2401 = map[string]any

func item2401(v any, index int) object2401 { return v.([]any)[index].(object2401) }

func TestDesktop2401Verified(t *testing.T) {
	for _, name := range steps2401 {
		t.Run(name, func(t *testing.T) {
			full, shown := desktop2401(t, "full", name), desktop2401(t, "ordinary", name)
			s := snapshot1216(t, full)
			require1216(t, s, full, shown, Verified)
			export, err := s.OfflineJSON()
			if err != nil {
				t.Fatal(err)
			}
			require1216(t, s, full, string(export), Verified)
			changed := func(x object2401) { x["status"] = "CORTEX_STEP_STATUS_INVALID" }
			require1216(t, s, full, edit2401(t, shown, changed), Incomplete)
			require1216(t, s, edit2401(t, full, changed), shown, Incomplete)
		})
	}
}

// Each change leaves something the presentation drops or repeats in
// disagreement with the rest of the stored step, so nothing may be exported.
func TestDesktop2401Refused(t *testing.T) {
	result := func(x object2401) object2401 { return obj(x, "generic", "result") }
	question := func(x object2401) object2401 { return item2401(obj(x, "generic", "result", "payload")["questions"], 0) }
	done := func(x object2401) object2401 { return item2401(x["completedInteractions"], 0) }
	argument := func(name, value string) func(object2401) {
		return func(x object2401) {
			raw, _ := json.Marshal(value)
			setArgument(x, name, value, raw)
		}
	}
	asked := func(old, new string) func(object2401) {
		return func(x object2401) {
			text := strings.Replace(obj(x, "generic", "args")["questions"].(string), old, new, 1)
			setArgument(x, "questions", text, json.RawMessage(text))
		}
	}
	tests := map[string]map[string]func(object2401){
		"answered": {
			"asked question": asked("Which fruit", "What fruit"),
			"asked option":   asked(`"pears"`, `"plums"`),
			"null option": func(x object2401) {
				asked(`"apples"`, "null")(x)
				for _, q := range []object2401{question(x), item2401(obj(done(x), "request", "askQuestion")["questions"], 0),
					item2401(obj(done(x), "response", "askQuestion")["responses"], 0)} {
					delete(item2401(q["options"], 0), "text")
				}
			},
			"asked select": asked(`"is_multi_select":true`, `"is_multi_select":false`),
			"answer text":  func(x object2401) { result(x)["result"] = "Duration: 23s\nA1: pears\nA2: label, total, keep it short" },
			"answer duration": func(x object2401) {
				result(x)["result"] = strings.Replace(result(x)["result"].(string), "23s", "43s", 1)
			},
			"payload answer":  func(x object2401) { question(x)["selectedOptionIds"] = []any{"2"} },
			"unknown option":  func(x object2401) { question(x)["selectedOptionIds"] = []any{"3"} },
			"payload skipped": func(x object2401) { question(x)["skipped"] = true },
			"request": func(x object2401) {
				item2401(obj(done(x), "request", "askQuestion")["questions"], 0)["question"] = "Other?"
			},
			"response step": func(x object2401) { obj(done(x), "response")["stepIndex"] = 99 },
			"media": func(x object2401) {
				result(x)["media"] = []any{object2401{"mimeType": "image/png", "inlineData": "AAAA"}}
			},
			"grant": func(x object2401) {
				x["permissions"] = object2401{"permissionGrants": []any{object2401{"allow": true}}}
			},
			"source": func(x object2401) { delete(obj(x, "metadata"), "toolSource") },
		},
		"skipped": {
			"answer text": func(x object2401) { result(x)["result"] = "A1: yes" },
		},
		"cancelled": {
			"error":     func(x object2401) { x["error"] = object2401{"shortError": "other", "fullError": "other"} },
			"cancelled": func(x object2401) { obj(done(x), "response")["askQuestion"] = object2401{} },
			"answered":  func(x object2401) { question(x)["selectedOptionIds"] = []any{"1"} },
		},
		"waiting": {
			"answered": func(x object2401) { question(x)["selectedOptionIds"] = []any{"1"} },
			"request": func(x object2401) {
				item2401(obj(x, "requestedInteraction", "askQuestion")["questions"], 0)["question"] = "Other?"
			},
		},
		"visit": {
			"target": func(x object2401) { obj(done(x), "request", "permission", "resource")["target"] = "other.test" },
			"grant":  func(x object2401) { item2401(obj(x, "permissions")["permissionGrants"], 0)["target"] = "other.test" },
			"denied": func(x object2401) { delete(obj(done(x), "response", "permission"), "allow") },
			"persist": func(x object2401) {
				obj(done(x), "response", "permission", "persistGrants")["allow"] = []any{"execute_url(*)"}
			},
			"scope":   func(x object2401) { obj(done(x), "response", "permission")["scope"] = "PERMISSION_SCOPE_GLOBAL" },
			"records": func(x object2401) { delete(x, "completedInteractions") },
		},
		"script": {
			"argument": argument("extra", "1"),
			"payload":  func(x object2401) { obj(x, "generic", "result", "payload")["blockedUrl"] = "http://example.test/" },
			"media":    func(x object2401) { item2401(result(x)["media"], 0)["mimeType"] = "image/gif" },
			"call":     func(x object2401) { obj(x, "metadata", "toolCall")["argumentsJson"] = "{}" },
		},
		"noWindow": {
			"error":  func(x object2401) { x["error"] = object2401{"shortError": "other", "fullError": "other"} },
			"result": func(x object2401) { result(x)["result"] = "opened" },
		},
		"bmp": {
			"size": func(x object2401) { obj(x, "generic", "result", "payload")["fileNumBytes"] = 5 },
			"type": func(x object2401) { item2401(result(x)["media"], 0)["mimeType"] = "image/tiff" },
			"intrinsic": func(x object2401) {
				item2401(result(x)["media"], 0)["intrinsicMetadata"] = object2401{"sizeBytes": "4"}
			},
		},
		"mp4": {
			"type": func(x object2401) { item2401(result(x)["media"], 0)["mimeType"] = "image/bmp" },
		},
		"timer": {
			"text":      func(x object2401) { result(x)["result"] = "Wait cancelled." },
			"condition": argument("TimerCondition", "never"),
		},
	}
	for _, name := range slices.Sorted(maps.Keys(tests)) {
		for label, change := range tests[name] {
			t.Run(name+"/"+label, func(t *testing.T) {
				full := edit2401(t, desktop2401(t, "full", name), change)
				s := snapshot1216(t, full)
				if _, err := s.OfflineJSON(); err == nil {
					t.Fatal("export accepted an unsupported step")
				}
				if _, r := s.VerifyResponses([]byte(full), []byte(desktop2401(t, "ordinary", name))); r.State == Verified {
					t.Fatal("verified an unsupported step")
				}
			})
		}
	}
}

// Desktop 2.38 saved timestamps before the answers (agy-reader#dmpx). A reply
// that took over a minute gives its duration in minutes and seconds.
func TestQuestion2401ResultOpenings(t *testing.T) {
	for name, tt := range map[string]struct {
		opening, completed string
		want               bool
	}{
		"timestamps":      {"Created At: 2026-12-06T03:01:15-08:00\nCompleted At: 2026-12-06T03:02:21-08:00\n", "", true},
		"minutes":         {"Duration: 2m14s\n", "2026-12-15T09:02:14.2Z", true},
		"none":            {"", "", true},
		"uncanonical":     {"Duration: 134s\n", "2026-12-15T09:02:14.2Z", false},
		"wrong duration":  {"Duration: 2m30s\n", "2026-12-15T09:02:14.2Z", false},
		"short duration":  {"Duration: 2s\n", "2026-12-15T09:00:01.97Z", true},
		"zero duration":   {"Duration: 0s\n", "2026-12-15T09:00:00.2Z", false},
		"other text":      {"Note\n", "", false},
		"broken timeline": {"Created At: yesterday\nCompleted At: today\n", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			change := func(x object2401) {
				if tt.completed != "" {
					obj(x, "metadata")["startedAt"], obj(x, "metadata")["completedAt"] = "2026-12-15T09:00:00Z", tt.completed
				}
				if x["generic"] != nil {
					obj(x, "generic", "result")["result"] = tt.opening + "A1: apples\nA2: label, total, keep it short"
				}
			}
			full, shown := edit2401(t, desktop2401(t, "full", "answered"), change), edit2401(t, desktop2401(t, "ordinary", "answered"), change)
			_, r := snapshot1216(t, full).VerifyResponses([]byte(full), []byte(shown))
			if (r.State == Verified) != tt.want {
				t.Fatalf("got %+v, want verified %v", r, tt.want)
			}
		})
	}
}

// A download approved once keeps its request and answer but no grant.
func TestWebview2401DownloadOnce(t *testing.T) {
	once := func(x object2401) {
		delete(x, "permissions")
		done := item2401(x["completedInteractions"], 0)
		obj(done, "request", "permission")["approvalScopeFilter"] = []any{"PERMISSION_SCOPE_ONCE"}
		obj(done, "request", "permission", "resource")["action"] = "download_url"
		obj(done, "response")["permission"] = object2401{"allow": true, "scope": "PERMISSION_SCOPE_ONCE"}
	}
	full, shown := edit2401(t, desktop2401(t, "full", "visit"), once), edit2401(t, desktop2401(t, "ordinary", "visit"), once)
	require1216(t, snapshot1216(t, full), full, shown, Verified)

	otherScope := func(x object2401) {
		obj(item2401(x["completedInteractions"], 0), "request", "permission")["approvalScopeFilter"] = []any{"PERMISSION_SCOPE_CONVERSATION"}
	}
	if _, err := snapshot1216(t, edit2401(t, full, otherScope)).OfflineJSON(); err == nil {
		t.Fatal("accepted a scope the prompt did not offer")
	}

	granted := func(x object2401) {
		x["permissions"] = object2401{"permissionGrants": []any{object2401{"allow": true, "action": "download_url", "target": "example.test"}}}
	}
	full = edit2401(t, full, granted)
	if _, err := snapshot1216(t, full).OfflineJSON(); err == nil {
		t.Fatal("accepted a grant beside a one-time approval")
	}
}

func TestDesktop2401RecordsCompared(t *testing.T) {
	effect := `"effect": "ERROR_EFFECT_RETRY_TRANSIENT"`
	full, shown := desktop2401(t, "full", "retry"), desktop2401(t, "ordinary", "retry")
	if !strings.Contains(full, effect) {
		t.Fatal("fixture has no error effect")
	}
	s := snapshot1216(t, full)
	require1216(t, s, full, replace1216(t, shown, effect, `"effect": "ERROR_EFFECT_TERMINAL"`), Incomplete)
	require1216(t, s, replace1216(t, full, effect, `"effect": "ERROR_EFFECT_TERMINAL"`), shown, Incomplete)

	config := `{"cascadeId":"fixture","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"fixture"}}],` +
		`"executorMetadatas":[{"cascadeConfig":{"checkpointConfig":{"stepCompactionConfig":{"toolName":"webview_browser","maxInlineFrames":16}}}}]}`
	s = snapshot1216(t, config)
	require1216(t, s, config, config, Verified)
	options145RequireBoth(t, s, config, strings.Replace(config, "16", "8", 1))
}

func TestDesktop2401Profile(t *testing.T) {
	if !strings.HasSuffix(Profile, "-rejected1530-desktop2401-sendrunning1531") {
		t.Fatal("missing desktop 2.40.1 or agy 1.5.31 profile change")
	}
}

// A wait canceled at once by messages already waiting may also carry a duration.
func TestWaitingMessages2401Duration(t *testing.T) {
	measured := func(text string) func(object2401) {
		return func(x object2401) {
			obj(x, "metadata")["startedAt"], obj(x, "metadata")["completedAt"] = "2026-12-15T09:00:00Z", "2026-12-15T09:00:02Z"
			obj(x, "generic", "result")["result"] = text + "Wait cancelled (agent already has undelivered messages)."
		}
	}
	for text, want := range map[string]State{"Duration: 2s\n": Verified, "Duration: 9s\n": Unknown} {
		full, shown := edit2401(t, desktop2401(t, "full", "timer"), measured(text)), edit2401(t, desktop2401(t, "ordinary", "timer"), measured(text))
		require1216(t, snapshot1216(t, full), full, shown, want)
	}
}

// Timers saved since December 2026 open their result with the time they ran.
func TestTimer2401Duration(t *testing.T) {
	const sender = "00000000-0000-4000-8000-000000000001/task-1"
	build := func(outcome, text, condition string) (full, shown string) {
		change := func(ordinary bool) func(object2401) {
			return func(x object2401) {
				metadata := obj(x, "metadata")
				metadata["startedAt"], metadata["completedAt"] = "2026-12-15T09:00:00Z", "2026-12-15T09:05:32.3Z"
				x["taskDetails"] = object2401{"id": "task-2", "logUri": "file:///fixture/log", "movedToBackgroundAt": "2026-12-15T09:00:00Z"}
				raw, _ := json.Marshal(condition)
				setArgument(x, "TimerCondition", condition, raw)
				result := obj(x, "generic", "result")
				result["result"] = text
				obj(result, "payload")["outcome"] = outcome
				shown := object2401{"mode": "timer", "outcome": outcome}
				if outcome == "cancelled_early" {
					obj(result, "payload")["cancelledBy"] = sender
					shown["cancelled_by"] = sender
				}
				if ordinary {
					result["metadata"] = shown
				}
			}
		}
		return edit2401(t, desktop2401(t, "full", "timer"), change(false)), edit2401(t, desktop2401(t, "ordinary", "timer"), change(true))
	}
	const early = "Timer cancelled early: its early-termination condition (" + sender + ") was met by a message from " + sender + "."
	for name, tt := range map[string]struct {
		outcome, text, condition string
		want                     bool
	}{
		"fired":               {"fired", "Duration: 5m32s", "any", true},
		"early":               {"cancelled_early", "Duration: 5m32s\n" + early, sender, true},
		"early unmeasured":    {"cancelled_early", early, sender, true},
		"fired wrong time":    {"fired", "Duration: 5m40s", "any", false},
		"fired with text":     {"fired", "Duration: 5m32s\nDone.", "any", false},
		"fired without value": {"fired", "Fired.", "any", false},
		"early other sender":  {"cancelled_early", "Duration: 5m32s\n" + strings.Replace(early, "message from ", "message from x", 1), sender, false},
	} {
		t.Run(name, func(t *testing.T) {
			full, shown := build(tt.outcome, tt.text, tt.condition)
			_, r := snapshot1216(t, full).VerifyResponses([]byte(full), []byte(shown))
			if (r.State == Verified) != tt.want {
				t.Fatalf("got %+v, want verified %v", r, tt.want)
			}
		})
	}
}

// A desktop conversation appended to an artifact it had written earlier. The
// daemon presents the append as an overwrite, without the appended text.
func TestArtifactAppend2401(t *testing.T) {
	const path = "/fixture/brain/report.md"
	args := func() map[string]any {
		return map[string]any{"Append": true, "Content": "More\n", "Path": path,
			"ArtifactMetadata": map[string]any{"RequestFeedback": false, "Summary": "Updated report", "UserFacing": true}}
	}
	metadata := map[string]any{"summary": "Updated report", "updatedAt": "2026-01-01T00:00:01Z", "userFacing": true}
	diff := map[string]any{"unifiedDiff": map[string]any{"lines": []any{map[string]any{"text": "More", "type": "UNIFIED_DIFF_LINE_TYPE_INSERT"}}}}
	build := func(args map[string]any) (raw, shown string) {
		step, generic := desktopTool236(t, "write_file", "DONE", args, "PENDING", "RUNNING", "DONE")
		generic["result"] = map[string]any{"result": "Created file.", "payload": map[string]any{
			"@type": "type.googleapis.com/exa.cortex.core.tools.FileEdit", "kind": "OVERWRITE", "path": path, "diff": diff,
			"diffStats": map[string]any{"additions": 1}, "artifactMetadata": metadata, "isArtifactFile": true}}
		raw = desktopTrajectory236(t, step)
		return raw, desktopPresentation236(t, step, "CODE_ACTION", "codeAction", map[string]any{
			"actionSpec":   map[string]any{"createFile": map[string]any{"path": map[string]any{"absoluteUri": "file://" + path}, "overwrite": true}},
			"actionResult": map[string]any{"edit": map[string]any{"diff": diff, "absoluteUri": "file://" + path}},
			"diffStats":    map[string]any{"additions": 1}, "artifactMetadata": metadata, "isArtifactFile": true})
	}
	raw, shown := build(args())
	require1216(t, snapshot1216(t, raw), raw, shown, Verified)
	for name, change := range map[string]func(map[string]any){
		"not appended":  func(a map[string]any) { a["Append"] = false },
		"extra":         func(a map[string]any) { a["Overwrite"] = true },
		"other path":    func(a map[string]any) { a["Path"] = "/fixture/other.md" },
		"other summary": func(a map[string]any) { a["ArtifactMetadata"].(map[string]any)["Summary"] = "Other" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := args()
			change(changed)
			raw, shown := build(changed)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
	}
}

// Antigravity desktop saved hook-denied reads that named only a path.
func TestDeniedReadWithoutLines2401(t *testing.T) {
	const path, reason = "/fixture/downloads/image.png", "outside the allowed folder"
	build := func(args map[string]any, decision string) (raw, shown string) {
		step, _ := desktopTool236(t, "read_file", "ERROR", args, "PENDING", "RUNNING", "ERROR")
		step["metadata"].(map[string]any)["preToolHookResults"] = []any{map[string]any{"decision": decision, "reason": reason}}
		failure := "tool call denied by pre-tool hook: " + reason
		step["error"] = map[string]any{"shortError": failure, "fullError": failure}
		raw = desktopTrajectory236(t, step)
		return raw, desktopPresentation236(t, step, "VIEW_FILE", "viewFile", map[string]any{"absolutePathUri": "file://" + path})
	}
	raw, shown := build(map[string]any{"Path": path}, "deny")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)
	require1216(t, s, raw, replace1216(t, shown, "image.png", "other.png"), Incomplete)
	for _, bad := range []struct {
		args     map[string]any
		decision string
	}{{map[string]any{"Path": path}, "allow"}, {map[string]any{"Path": path, "StartLine": 2}, "deny"}} {
		raw, shown := build(bad.args, bad.decision)
		require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
	}
}

// agy marks a background command canceled when it reopens a conversation that
// stopped while the command ran. No completion time or later status is saved.
func TestReopenedBypassCommand2401(t *testing.T) {
	const command = "echo fixture"
	build := func(args map[string]any) (raw, shown string) {
		args["CommandLine"], args["NotificationTimeoutSeconds"] = command, 900
		args["WaitMsBeforeAsync"], args["toolSummary"] = 500, "Fixture"
		step, generic := desktopTool236(t, "run_command", "CANCELED", args, "PENDING", "RUNNING")
		delete(step["metadata"].(map[string]any), "completedAt")
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Ran"}}
		step["taskDetails"] = map[string]any{"id": "fixture/task-1", "logUri": "file:///fixture/t.log", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
		raw = desktopTrajectory236(t, step)
		return raw, desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{
			"commandLine": command, "proposedCommandLine": command, "combinedOutput": map[string]any{}})
	}
	for _, args := range []map[string]any{{"BypassSandbox": true, "IsDaemon": false}, {"BypassSandbox": true}} {
		raw, shown := build(args)
		s := snapshot1216(t, raw)
		requireOfflineMatchesRPC(t, s, raw, shown)
		require1216(t, s, raw, replace1216(t, shown, `"proposedCommandLine":"echo fixture"`, `"proposedCommandLine":"changed"`), Incomplete)
	}
	for name, args := range map[string]map[string]any{
		"daemon":    {"BypassSandbox": true, "IsDaemon": true},
		"flag only": {"IsDaemon": false},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := build(args)
			require1216(t, snapshot1216(t, raw), raw, shown, Unknown)
		})
	}
}

// A timed bypass command stays in its generic wrapper while it runs.
func TestRunningBypassCommand1531(t *testing.T) {
	build := func(extra map[string]any, edit func(step map[string]any)) string {
		args := map[string]any{"CommandLine": "echo fixture", "NotificationTimeoutSeconds": 600, "WaitMsBeforeAsync": 10000, "toolSummary": "Fixture"}
		for k, v := range extra {
			args[k] = v
		}
		step, generic := desktopTool236(t, "run_command", "RUNNING", args, "PENDING", "RUNNING")
		delete(step["metadata"].(map[string]any), "completedAt")
		generic["result"] = map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Running"}}
		step["taskDetails"] = map[string]any{"id": "fixture/task-1", "logUri": "file:///fixture/t.log", "progress": "one", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
		if edit != nil {
			edit(step)
		}
		return desktopTrajectory236(t, step)
	}
	bypass := map[string]any{"BypassSandbox": true}
	raw := build(bypass, nil)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)
	require1216(t, s, raw, replace1216(t, raw, `"progress":"one"`, `"progress":"two"`), Incomplete)
	for name, bad := range map[string]string{
		"flag only": build(map[string]any{"IsDaemon": false}, nil),
		"daemon":    build(map[string]any{"BypassSandbox": true, "IsDaemon": true}, nil),
		"unknown":   build(map[string]any{"BypassSandbox": true, "Future": "value"}, nil),
		"completed": build(bypass, func(s map[string]any) { s["metadata"].(map[string]any)["completedAt"] = "2026-01-01T00:00:02Z" }),
		"no task":   build(bypass, func(s map[string]any) { delete(s, "taskDetails") }),
		"has output": build(bypass, func(s map[string]any) {
			s["generic"].(map[string]any)["result"].(map[string]any)["result"] = "early"
		}),
		"hook": build(bypass, func(s map[string]any) {
			s["metadata"].(map[string]any)["preToolHookResults"] = []any{map[string]any{"decision": "allow"}}
		}),
	} {
		t.Run(name, func(t *testing.T) { require1216(t, snapshot1216(t, bad), bad, bad, Unknown) })
	}
}

// The same command must keep syncing once it finishes (review rv-sm6c.2).
func TestFinishedBypassCommand2401(t *testing.T) {
	const command = "echo fixture"
	for flag, want := range map[string]State{"false": Verified, "true": Unknown} {
		t.Run("IsDaemon "+flag, func(t *testing.T) {
			step, generic := desktopTool236(t, "run_command", "DONE", map[string]any{"CommandLine": command, "BypassSandbox": true,
				"IsDaemon": flag == "true", "NotificationTimeoutSeconds": 900, "WaitMsBeforeAsync": 500, "toolSummary": "Fixture"}, "PENDING", "RUNNING", "DONE")
			generic["result"] = map[string]any{"result": "fixture", "payload": map[string]any{
				"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": command, "cwd": "/fixture", "shellName": "bash"}}
			step["taskDetails"] = map[string]any{"id": "fixture/task-1", "logUri": "file:///fixture/t.log", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
			raw := desktopTrajectory236(t, step)
			shown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", map[string]any{"commandLine": command, "proposedCommandLine": command,
				"cwd": "/fixture", "shellName": "bash", "exitCode": 0, "waitMsBeforeAsync": "500", "combinedOutput": map[string]any{"full": "fixture"}})
			require1216(t, snapshot1216(t, raw), raw, shown, want)
		})
	}
}
