package completeness

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func requireOfflineMatchesRPC(t *testing.T, s *Snapshot, raw, shown string) {
	t.Helper()
	require1216(t, s, raw, shown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatalf("OfflineJSON: %v", err)
	}
	require1216(t, s, raw, string(offline), Verified)
}

func runCommandSourceStep(t *testing.T, status string, args map[string]any, transitions []string, hooks []map[string]string, taskDetails map[string]any, payload map[string]any) map[string]any {
	t.Helper()
	call, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	text := make(map[string]string, len(args))
	for k, v := range args {
		if str, ok := v.(string); ok {
			text[k] = str
		} else {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			text[k] = string(b)
		}
	}
	history := make([]map[string]string, len(transitions))
	for i, s := range transitions {
		history[i] = map[string]string{"updatedStatus": "CORTEX_STEP_STATUS_" + s}
	}
	meta := map[string]any{
		"completedAt":      "2026-01-01T00:00:02Z",
		"toolSource":       "CORTEX_COMPONENT_SOURCE_BUILTIN",
		"toolCall":         map[string]string{"id": "call-fixture", "name": "run_command", "argumentsJson": string(call)},
		"internalMetadata": map[string]any{"statusTransitions": history},
	}
	if len(hooks) > 0 {
		meta["preToolHookResults"] = hooks
	}
	step := map[string]any{
		"type":     "CORTEX_STEP_TYPE_GENERIC",
		"status":   "CORTEX_STEP_STATUS_" + status,
		"metadata": meta,
		"generic": map[string]any{
			"args": text,
			"result": map[string]any{
				"result":        "fixture output",
				"fullOutputUri": "file:///fixture/output.txt",
				"payload":       payload,
			},
		},
	}
	if taskDetails != nil {
		step["taskDetails"] = taskDetails
	}
	return step
}

func runCommandShownStep(source map[string]any, runBody map[string]any) map[string]any {
	shown := maps.Clone(source)
	delete(shown, "generic")
	shown["type"] = "CORTEX_STEP_TYPE_RUN_COMMAND"
	shown["runCommand"] = runBody
	return shown
}

func TestMediaIntrinsicMetadata1524(t *testing.T) {
	raw, shown := convertedImage1410(t)
	intrinsic := `,"intrinsicMetadata":{"sizeBytes":"5","widthPx":400,"heightPx":2000}`
	addPromptMedia := func(doc, media string) string {
		prompt := `"generatorMetadata":[{"chatModel":{"messagePrompts":[{"prompt":"fixture","media":[` + media + `]}]}}],`
		return replace1216(t, doc, `"steps":[`, prompt+`"steps":[`)
	}
	imgMedia := `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U="` + intrinsic + `}`
	rawIntrinsic := addPromptMedia(replace1216(t, raw, `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U="}`, imgMedia), imgMedia)
	shownIntrinsic := addPromptMedia(replace1216(t, shown, `{"mimeType":"image/jpeg","inlineData":"aW1hZ2U="}`, imgMedia), imgMedia)

	s := snapshot1216(t, rawIntrinsic)
	requireOfflineMatchesRPC(t, s, rawIntrinsic, shownIntrinsic)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{`"intrinsicMetadata"`, `"sizeBytes": "5"`, `"widthPx": 400`, `"heightPx": 2000`} {
		if !strings.Contains(string(offline), needle) {
			t.Fatalf("offline JSON missing %s: %s", needle, offline)
		}
	}

	// Changing or dropping intrinsicMetadata on either viewFile or chatModel fails strict sync.
	for name, mutation := range map[string][2]string{
		"altered width":  {`"widthPx":400`, `"widthPx":401`},
		"altered height": {`"heightPx":2000`, `"heightPx":1999`},
		"altered size":   {`"sizeBytes":"5"`, `"sizeBytes":"6"`},
		"dropped":        {intrinsic, ""},
	} {
		t.Run("rpc/"+name, func(t *testing.T) {
			require1216(t, s, rawIntrinsic, replace1216(t, shownIntrinsic, mutation[0], mutation[1]), Incomplete)
			require1216(t, s, replace1216(t, rawIntrinsic, mutation[0], mutation[1]), shownIntrinsic, Incomplete)
		})
	}

	// Altering chatModel prompt media alone also fails comparison.
	changedPrompt := strings.Replace(shownIntrinsic, `"widthPx":400`, `"widthPx":401`, 1)
	require1216(t, s, rawIntrinsic, changedPrompt, Incomplete)

	// Unqualified source combinations fail with Unknown.
	for name, change := range map[string][2]string{
		"size mismatch": {`"sizeBytes":"5"`, `"sizeBytes":"6"`},
		"zero width":    {`"widthPx":400`, `"widthPx":0`},
		"negative dim":  {`"heightPx":2000`, `"heightPx":-1`},
		"sha256 field":  {`"heightPx":2000`, `"sha256":"abcd","heightPx":2000`},
		"pageCount":     {`"heightPx":2000`, `"pageCount":1,"heightPx":2000`},
		"duration":      {`"heightPx":2000`, `"duration":"1s","heightPx":2000`},
	} {
		t.Run("refuse/"+name, func(t *testing.T) {
			badRaw := strings.ReplaceAll(rawIntrinsic, change[0], change[1])
			require1216(t, snapshot1216(t, badRaw), badRaw, shownIntrinsic, Unknown)
		})
	}

	// PDF reads carrying intrinsicMetadata must also fail closed.
	pdfRaw, pdfShown := schedule1510Pair(t, "pdf")
	badPDF := replace1216(t, pdfRaw, `"mimeType": "application/pdf"`, `"mimeType":"application/pdf","intrinsicMetadata":{"sizeBytes":"9","widthPx":100,"heightPx":100}`)
	require1216(t, snapshot1216(t, badPDF), badPDF, pdfShown, Unknown)

	// Unknown wire field inside MediaIntrinsicMetadata must not pass snapshot normalization.
	m := trajectory1216(t, rawIntrinsic).ProtoReflect()
	step := tool143Get(m, "steps").List().Get(0).Message()
	mediaItem := tool143Get(tool143Get(tool143Get(step, "generic").Message(), "result").Message(), "media").List().Get(0).Message()
	im := tool143Get(mediaItem, "intrinsic_metadata").Message()
	unknown := protowire.AppendTag(nil, 99, protowire.VarintType)
	unknown = protowire.AppendVarint(unknown, 1)
	im.SetUnknown(unknown)
	if _, err := finishSnapshot(m.Interface()); err == nil {
		t.Fatal("accepted unknown wire field inside MediaIntrinsicMetadata")
	}

	// Attestation minted under a prior profile before media1524 reads as Unknown.
	att, res := s.VerifyResponses([]byte(rawIntrinsic), []byte(shownIntrinsic))
	if res.State != Verified {
		t.Fatal(res)
	}
	beforeMedia1524, _, ok := strings.Cut(Profile, "-media1524")
	if !ok {
		t.Fatal("Profile missing -media1524 suffix")
	}
	att.Profile = beforeMedia1524
	if r := s.CheckAttestation([]byte(shownIntrinsic), att); r.State != Unknown {
		t.Fatalf("expected Unknown for prior profile %q, got %+v", beforeMedia1524, r)
	}
}

func TestCanceledRunCommandPayload1523(t *testing.T) {
	const cmd = "echo fixture"
	basePayload := map[string]any{
		"@type":       "type.googleapis.com/exa.cortex.core.tools.RunCommand",
		"commandLine": cmd,
		"cwd":         "/fixture",
		"shellName":   "bash",
		"exitCode":    -1,
	}
	baseTask := map[string]any{
		"id":                  "fixture/task-1",
		"logUri":              "file:///fixture/task.log",
		"description":         cmd,
		"title":               "Fixture",
		"movedToBackgroundAt": "2026-01-01T00:00:01Z",
	}

	cases := []struct {
		name      string
		args      map[string]any
		task      map[string]any
		sandboxed bool
		blocking  bool
	}{
		{
			name:     "foreground bypass",
			args:     map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 10000, "BypassSandbox": true, "toolSummary": "Fixture"},
			blocking: true,
		},
		{
			name: "background daemon progress",
			args: map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 4000, "BypassSandbox": true, "IsDaemon": true, "toolSummary": "Fixture"},
			task: map[string]any{"progress": "listening on 3100", "isDaemon": true},
		},
		{
			name:      "sandboxed daemon",
			args:      map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 3000, "IsDaemon": true, "toolSummary": "Fixture"},
			task:      map[string]any{"progress": "running", "isDaemon": true},
			sandboxed: true,
		},
		{
			name: "timed non-daemon background",
			args: map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 500, "NotificationTimeoutSeconds": 900, "toolSummary": "Fixture"},
			task: map[string]any{"progress": "step 1"},
		},
		{
			name: "timed bypass background",
			args: map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 10000, "BypassSandbox": true, "NotificationTimeoutSeconds": 60, "toolSummary": "Fixture"},
			task: map[string]any{"progress": "working"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := maps.Clone(basePayload)
			if tc.sandboxed {
				payload["sandboxDetails"] = map[string]any{"ranInSandbox": true}
			}
			var task map[string]any
			if tc.task != nil {
				task = maps.Clone(baseTask)
				maps.Copy(task, tc.task)
			}
			src := runCommandSourceStep(t, "CANCELED", tc.args, []string{"PENDING", "RUNNING", "CANCELED"}, nil, task, payload)
			runBody := map[string]any{
				"commandLine":         cmd,
				"proposedCommandLine": cmd,
				"cwd":                 "/fixture",
				"shellName":           "bash",
				"waitMsBeforeAsync":   strconv.Itoa(tc.args["WaitMsBeforeAsync"].(int)),
				"exitCode":            -1,
				"combinedOutput":      map[string]string{"full": "fixture output"},
			}
			if tc.blocking {
				runBody["blocking"] = true
			}
			if tc.sandboxed {
				runBody["ranInSandbox"] = true
			}
			raw := desktopTrajectory236(t, src)
			shown := desktopTrajectory236(t, runCommandShownStep(src, runBody))
			s := snapshot1216(t, raw)
			requireOfflineMatchesRPC(t, s, raw, shown)

			// RPC mismatches fail Incomplete.
			require1216(t, s, raw, replace1216(t, shown, `"exitCode":-1`, `"exitCode":0`), Incomplete)
			require1216(t, s, raw, replace1216(t, shown, `"waitMsBeforeAsync":"`+strconv.Itoa(tc.args["WaitMsBeforeAsync"].(int))+`"`, `"waitMsBeforeAsync":"1"`), Incomplete)
			if tc.blocking {
				require1216(t, s, raw, replace1216(t, shown, `"blocking":true,`, ``), Incomplete)
			} else {
				require1216(t, s, raw, replace1216(t, shown, `"exitCode":-1`, `"blocking":true,"exitCode":-1`), Incomplete)
			}
		})
	}

	// Refusal boundary cases on canceled RunCommand payload.
	daemonTask := maps.Clone(baseTask)
	daemonTask["isDaemon"] = true
	daemonArgs := map[string]any{"CommandLine": cmd, "WaitMsBeforeAsync": 4000, "BypassSandbox": true, "IsDaemon": true, "toolSummary": "Fixture"}
	daemonSrc := runCommandSourceStep(t, "CANCELED", daemonArgs, []string{"PENDING", "RUNNING", "CANCELED"}, nil, daemonTask, basePayload)
	daemonRaw := desktopTrajectory236(t, daemonSrc)
	daemonShown := desktopTrajectory236(t, runCommandShownStep(daemonSrc, map[string]any{
		"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": "4000", "exitCode": -1, "combinedOutput": map[string]string{"full": "fixture output"},
	}))

	for name, change := range map[string][2]string{
		"exitCode zero":          {`"exitCode":-1`, `"exitCode":0`},
		"missing completedAt":    {`"completedAt":"2026-01-01T00:00:02Z",`, ``},
		"string wait":            {`\"WaitMsBeforeAsync\":4000`, `\"WaitMsBeforeAsync\":\"4000\"`},
		"zero wait":              {`4000`, `0`},
		"bypass false":           {`BypassSandbox\":true`, `BypassSandbox\":false`},
		"daemon false":           {`IsDaemon\":true`, `IsDaemon\":false`},
		"missing task isDaemon":  {`"isDaemon":true,`, ``},
		"missing task movedAt":   {`,"movedToBackgroundAt":"2026-01-01T00:00:01Z"`, ``},
		"empty task id":          {`"id":"fixture/task-1"`, `"id":""`},
		"extra preToolHook":      {`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
		"wrong transitions":      {`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
		"mismatched commandLine": {`"commandLine":"echo fixture"`, `"commandLine":"echo other"`},
		"empty toolSummary":      {`"toolSummary":"Fixture"`, `"toolSummary":""`},
		"extra Cwd arg":          {`"CommandLine":"echo fixture",`, `"CommandLine":"echo fixture","Cwd":"/fixture",`},
		"empty shellName":        {`"shellName":"bash"`, `"shellName":""`},
	} {
		t.Run("refuse/"+name, func(t *testing.T) {
			bad := strings.ReplaceAll(daemonRaw, change[0], change[1])
			if bad == daemonRaw {
				t.Fatalf("mutation %q did not match fixture", name)
			}
			require1216(t, snapshot1216(t, bad), bad, daemonShown, Unknown)
		})
	}
	// BypassSandbox=true combined with ranInSandbox=true is refused.
	sandboxedBypass := replace1216(t, daemonRaw, `"exitCode":-1`, `"exitCode":-1,"sandboxDetails":{"ranInSandbox":true}`)
	require1216(t, snapshot1216(t, sandboxedBypass), sandboxedBypass, daemonShown, Unknown)
	// IsDaemon=true without taskDetails on canceled command is refused.
	fgDaemon := runCommandSourceStep(t, "CANCELED", daemonArgs, []string{"PENDING", "RUNNING", "CANCELED"}, nil, nil, basePayload)
	fgDaemonRaw := desktopTrajectory236(t, fgDaemon)
	require1216(t, snapshot1216(t, fgDaemonRaw), fgDaemonRaw, daemonShown, Unknown)

	// Foreground canceled timed command with explicit empty toolSummary (agy-reader#6ksp).
	timedEmptySummaryArgs := map[string]any{
		"CommandLine":                cmd,
		"WaitMsBeforeAsync":          10000,
		"NotificationTimeoutSeconds": 600,
		"toolSummary":                "",
	}
	timedEmptyStep, timedEmptyGeneric := desktopTool236(t, "run_command", "CANCELED", timedEmptySummaryArgs, "PENDING", "RUNNING", "CANCELED")
	timedEmptyGeneric["result"] = map[string]any{
		"result": "fixture output",
		"payload": map[string]any{
			"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash", "exitCode": -1,
		},
	}
	timedEmptyRaw := desktopTrajectory236(t, timedEmptyStep)
	timedEmptyShown := desktopPresentation236(t, timedEmptyStep, "RUN_COMMAND", "runCommand", map[string]any{
		"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
		"waitMsBeforeAsync": "10000", "blocking": true, "exitCode": -1, "combinedOutput": map[string]string{"full": "fixture output"},
	})
	requireOfflineMatchesRPC(t, snapshot1216(t, timedEmptyRaw), timedEmptyRaw, timedEmptyShown)
	badNullSummary := replace1216(t, timedEmptyRaw, `\"toolSummary\":\"\"`, `\"toolSummary\":null`)
	require1216(t, snapshot1216(t, badNullSummary), badNullSummary, timedEmptyShown, Unknown)
}

func TestDoneDaemonAndBypassCommands1523(t *testing.T) {
	const cmd = "echo fixture"
	baseTask := map[string]any{
		"id":                  "fixture/task-1",
		"logUri":              "file:///fixture/task.log",
		"description":         cmd,
		"title":               "Fixture",
		"isDaemon":            true,
		"movedToBackgroundAt": "2026-01-01T00:00:01Z",
	}

	// 1. DONE daemon 1.5.23 with and without taskDetails (wait 5000).
	for _, withTask := range []bool{false, true} {
		args := map[string]any{"CommandLine": cmd, "BypassSandbox": true, "IsDaemon": true, "WaitMsBeforeAsync": 5000, "toolSummary": "Fixture"}
		payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash", "exitCode": 143}
		var task map[string]any
		runBody := map[string]any{"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash", "waitMsBeforeAsync": "5000", "exitCode": 143, "combinedOutput": map[string]string{"full": "fixture output"}}
		if withTask {
			task = maps.Clone(baseTask)
			task["progress"] = "started"
		} else {
			payload["exitCode"] = 1
			runBody["exitCode"] = 1
			runBody["blocking"] = true
		}
		src := runCommandSourceStep(t, "DONE", args, []string{"PENDING", "RUNNING", "DONE"}, nil, task, payload)
		raw := desktopTrajectory236(t, src)
		shown := desktopTrajectory236(t, runCommandShownStep(src, runBody))
		requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)

		for _, mut := range [][2]string{
			{`5000`, `3000`},
			{`"BypassSandbox":"true",`, ``},
			{`"completedAt":"2026-01-01T00:00:02Z",`, ``},
		} {
			bad := strings.ReplaceAll(raw, mut[0], mut[1])
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		}
		sandboxed := replace1216(t, raw, `"shellName":"bash"`, `"shellName":"bash","sandboxDetails":{"ranInSandbox":true}`)
		require1216(t, snapshot1216(t, sandboxed), sandboxed, shown, Unknown)
		mismatched := replace1216(t, raw, `"commandLine":"echo fixture"`, `"commandLine":"echo other"`)
		require1216(t, snapshot1216(t, mismatched), mismatched, shown, Unknown)
	}

	// 2. DONE BypassSandbox + NotificationTimeoutSeconds (foreground & background, wait 10000).
	for _, bg := range []bool{false, true} {
		args := map[string]any{"CommandLine": cmd, "BypassSandbox": true, "NotificationTimeoutSeconds": 90, "WaitMsBeforeAsync": 10000, "toolSummary": "Fixture"}
		payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash"}
		runBody := map[string]any{"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash", "waitMsBeforeAsync": "10000", "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"}}
		var task map[string]any
		if bg {
			task = map[string]any{"id": "fixture/task-2", "logUri": "file:///fixture/t.log", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
		} else {
			runBody["blocking"] = true
		}
		src := runCommandSourceStep(t, "DONE", args, []string{"PENDING", "RUNNING", "DONE"}, nil, task, payload)
		raw := desktopTrajectory236(t, src)
		shown := desktopTrajectory236(t, runCommandShownStep(src, runBody))
		requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)

		// 500 and 5000 ms waits are presented as asked; the response must agree.
		for _, wait := range []string{"500", "5000"} {
			other := strings.ReplaceAll(raw, "10000", wait)
			require1216(t, snapshot1216(t, other), other, strings.ReplaceAll(shown, "10000", wait), Verified)
			require1216(t, snapshot1216(t, other), other, replace1216(t, strings.ReplaceAll(shown, "10000", wait), `"waitMsBeforeAsync":"`+wait+`"`, `"waitMsBeforeAsync":"10000"`), Incomplete)
		}
		badWait := strings.ReplaceAll(raw, "10000", "7000")
		require1216(t, snapshot1216(t, badWait), badWait, shown, Unknown)
	}

	// 3. Foreground DONE command with explicit IsDaemon=false, BypassSandbox=true, 5000 ms,
	// and ordinary response omitting waitMsBeforeAsync (agy-reader#454m).
	fgNonDaemonArgs := map[string]any{"CommandLine": cmd, "BypassSandbox": true, "IsDaemon": false, "WaitMsBeforeAsync": 5000, "toolSummary": "Fixture"}
	fgNonDaemonPayload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash"}
	fgNonDaemonSrc := runCommandSourceStep(t, "DONE", fgNonDaemonArgs, []string{"PENDING", "RUNNING", "DONE"}, nil, nil, fgNonDaemonPayload)
	fgNonDaemonBody := map[string]any{
		"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash",
		"blocking": true, "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"},
	}
	fgNonDaemonRaw := desktopTrajectory236(t, fgNonDaemonSrc)
	fgNonDaemonShown := desktopTrajectory236(t, runCommandShownStep(fgNonDaemonSrc, fgNonDaemonBody))
	fgNonDaemonSnap := snapshot1216(t, fgNonDaemonRaw)
	require1216(t, fgNonDaemonSnap, fgNonDaemonRaw, fgNonDaemonShown, Verified)
	fgWithWrongWaitBody := maps.Clone(fgNonDaemonBody)
	fgWithWrongWaitBody["waitMsBeforeAsync"] = "3000"
	require1216(t, fgNonDaemonSnap, fgNonDaemonRaw, desktopTrajectory236(t, runCommandShownStep(fgNonDaemonSrc, fgWithWrongWaitBody)), Incomplete)
	// Changing IsDaemon to true requires waitMsBeforeAsync on the ordinary response.
	fgDaemonRaw := replace1216(t, fgNonDaemonRaw, `"IsDaemon":"false"`, `"IsDaemon":"true"`)
	fgDaemonRaw = replace1216(t, fgDaemonRaw, `\"IsDaemon\":false`, `\"IsDaemon\":true`)
	fgDaemonShown := replace1216(t, fgNonDaemonShown, `\"IsDaemon\":false`, `\"IsDaemon\":true`)
	require1216(t, snapshot1216(t, fgDaemonRaw), fgDaemonRaw, fgDaemonShown, Incomplete)
	offline, err := fgNonDaemonSnap.OfflineJSON()
	if err != nil {
		t.Fatalf("OfflineJSON (IsDaemon=false): %v", err)
	}
	require1216(t, fgNonDaemonSnap, fgNonDaemonRaw, string(offline), Verified)
}

func TestInvalidRunCommandMissingSummary1523(t *testing.T) {
	step := map[string]any{
		"type":   "CORTEX_STEP_TYPE_GENERIC",
		"status": "CORTEX_STEP_STATUS_INVALID",
		"metadata": map[string]any{
			"completedAt": "2026-01-01T00:00:01Z",
			"toolSource":  "CORTEX_COMPONENT_SOURCE_BUILTIN",
			"toolCall": map[string]string{
				"name":          "run_command",
				"argumentsJson": `{"CommandLine":"echo fixture","WaitMsBeforeAsync":5000}`,
			},
			"internalMetadata": map[string]any{
				"statusTransitions": []map[string]string{
					{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
					{"updatedStatus": "CORTEX_STEP_STATUS_INVALID"},
				},
			},
		},
		"error": map[string]string{
			"shortError": "invalid arguments:\n- missing property 'toolSummary'",
			"fullError":  "invalid arguments:\n- missing property 'toolSummary'",
		},
		"generic": map[string]any{
			"args": map[string]string{
				"CommandLine":       "echo fixture",
				"WaitMsBeforeAsync": "5000",
			},
		},
	}
	raw := desktopTrajectory236(t, step)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, raw)

	for name, change := range map[string][2]string{
		"missing completedAt": {`"completedAt":"2026-01-01T00:00:01Z",`, ``},
		"empty CommandLine":   {`echo fixture`, ``},
		"string wait":         {`\"WaitMsBeforeAsync\":5000`, `\"WaitMsBeforeAsync\":\"5000\"`},
		"zero wait":           {`5000`, `0`},
		"extra IsDaemon":      {`"CommandLine":"echo fixture",`, `"CommandLine":"echo fixture","IsDaemon":"false",`},
		"wrong transition":    {`CORTEX_STEP_STATUS_PENDING`, `CORTEX_STEP_STATUS_RUNNING`},
		"wrong error":         {`missing property 'toolSummary'`, `missing property 'CommandLine'`},
	} {
		t.Run("refuse/"+name, func(t *testing.T) {
			bad := strings.ReplaceAll(raw, change[0], change[1])
			if bad == raw {
				t.Fatalf("mutation %q did not match", name)
			}
			require1216(t, snapshot1216(t, bad), bad, raw, Unknown)
		})
	}
	require1216(t, s, raw, replace1216(t, raw, "echo fixture", "echo changed"), Incomplete)
}

func TestCanceledReadAutoApprove238(t *testing.T) {
	raw, shown := runtime157Pair(t, "canceled-read")
	addHook := func(s string) string {
		return replace1216(t, s, `"toolSource":`, `"preToolHookResults":[{"decision":"auto_approve"}],"toolSource":`)
	}
	raw, shown = addHook(raw), addHook(shown)
	s := snapshot1216(t, raw)
	requireOfflineMatchesRPC(t, s, raw, shown)

	for name, change := range map[string][2]string{
		"allow decision":      {`"decision":"auto_approve"`, `"decision":"allow"`},
		"with reason":         {`"decision":"auto_approve"`, `"decision":"auto_approve","reason":"rule"`},
		"two hooks":           {`[{"decision":"auto_approve"}]`, `[{"decision":"auto_approve"},{"decision":"auto_approve"}]`},
		"missing completedAt": {`"completedAt": "2026-01-01T00:00:01Z",`, ``},
		"short transitions":   {`{` + "\n" + `              "updatedStatus": "CORTEX_STEP_STATUS_WAITING"` + "\n" + `            },`, ``},
		"skill file":          {`/fixture/hello.txt`, `/fixture/SKILL.md`},
	} {
		t.Run("refuse/"+name, func(t *testing.T) {
			bad := strings.ReplaceAll(raw, change[0], change[1])
			if bad == raw {
				t.Fatalf("mutation %q did not apply", name)
			}
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
	require1216(t, s, raw, replace1216(t, shown, `file:///fixture/hello.txt`, `file:///fixture/other.txt`), Incomplete)
}

func TestFailedMCPAndSendMessage1523(t *testing.T) {
	t.Run("call_mcp_tool ERROR", func(t *testing.T) {
		const errText = "NeonDbError: relation \"missing\" does not exist"
		callArgs := map[string]any{"sql": "select 1"}
		outerArgs, _ := json.Marshal(map[string]any{"ServerName": "Neon", "ToolName": "run_sql", "Arguments": callArgs})
		innerArgs, _ := json.Marshal(callArgs)
		meta := map[string]any{
			"completedAt": "2026-01-01T00:00:02Z",
			"toolSource":  "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION",
			"toolCall":    map[string]string{"id": "call-1", "name": "call_mcp_tool", "argumentsJson": string(outerArgs)},
			"internalMetadata": map[string]any{
				"statusTransitions": []map[string]string{
					{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
					{"updatedStatus": "CORTEX_STEP_STATUS_RUNNING"},
					{"updatedStatus": "CORTEX_STEP_STATUS_ERROR"},
				},
			},
		}
		mcpBody := map[string]any{
			"serverName":   "Neon",
			"toolCall":     map[string]string{"id": "call-1", "name": "run_sql", "argumentsJson": string(innerArgs)},
			"resultString": errText,
		}
		rawStep := map[string]any{
			"type":     "CORTEX_STEP_TYPE_GENERIC",
			"status":   "CORTEX_STEP_STATUS_ERROR",
			"metadata": meta,
			"error":    map[string]string{"shortError": errText, "fullError": errText},
			"generic": map[string]any{
				"args":   map[string]string{"ServerName": "Neon", "ToolName": "run_sql", "Arguments": string(innerArgs)},
				"result": map[string]any{"payload": mergeMap(map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.McpTool"}, mcpBody)},
			},
		}
		shownStep := map[string]any{
			"type":     "CORTEX_STEP_TYPE_MCP_TOOL",
			"status":   "CORTEX_STEP_STATUS_ERROR",
			"metadata": meta,
			"error":    map[string]string{"shortError": errText, "fullError": errText},
			"mcpTool":  mcpBody,
		}
		raw, shown := desktopTrajectory236(t, rawStep), desktopTrajectory236(t, shownStep)
		s := snapshot1216(t, raw)
		requireOfflineMatchesRPC(t, s, raw, shown)

		for name, change := range map[string][2]string{
			"mismatched shortError": {`"shortError":` + strconv.Quote(errText), `"shortError":"different"`},
			"mismatched fullError":  {`"fullError":` + strconv.Quote(errText), `"fullError":"different"`},
			"empty resultString":    {`"resultString":` + strconv.Quote(errText), `"resultString":""`},
			"extra result text":     {`"payload":{`, `"result":"extra","payload":{`},
			"extra hook":            {`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
			"missing completedAt":   {`"completedAt":"2026-01-01T00:00:02Z",`, ``},
			"wrong transitions":     {`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
			"permissions present":   {`"generic":`, `"permissions":{"permissionGrants":[{"allow":true}]},"generic":`},
		} {
			t.Run("refuse/"+name, func(t *testing.T) {
				bad := replace1216(t, raw, change[0], change[1])
				require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
			})
		}
		require1216(t, s, raw, replace1216(t, shown, `does not exist`, `changed`), Incomplete)
	})

	t.Run("send_message ERROR", func(t *testing.T) {
		const recipient = "missing-child"
		const errText = `recipient "missing-child" not found`
		callArgs, _ := json.Marshal(map[string]string{"Recipient": recipient, "Message": "hello"})
		step := map[string]any{
			"type":   "CORTEX_STEP_TYPE_GENERIC",
			"status": "CORTEX_STEP_STATUS_ERROR",
			"metadata": map[string]any{
				"completedAt": "2026-01-01T00:00:02Z",
				"toolSource":  "CORTEX_COMPONENT_SOURCE_BUILTIN",
				"toolCall":    map[string]string{"name": "send_message", "argumentsJson": string(callArgs)},
				"internalMetadata": map[string]any{
					"statusTransitions": []map[string]string{
						{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
						{"updatedStatus": "CORTEX_STEP_STATUS_RUNNING"},
						{"updatedStatus": "CORTEX_STEP_STATUS_ERROR"},
					},
				},
			},
			"error": map[string]string{"shortError": errText, "fullError": errText},
			"generic": map[string]any{
				"args":   map[string]string{"Recipient": recipient, "Message": "hello"},
				"result": map[string]any{},
			},
		}
		raw := desktopTrajectory236(t, step)
		s := snapshot1216(t, raw)
		requireOfflineMatchesRPC(t, s, raw, raw)

		for name, change := range map[string][2]string{
			"wrong recipient error": {`missing-child\" not found`, `other\" not found`},
			"non-empty result":      {`"result":{}`, `"result":{"result":"sent"}`},
			"Priority arg":          {`"Recipient":"missing-child"`, `"Priority":"high","Recipient":"missing-child"`},
			"extra hook":            {`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
			"wrong source":          {`CORTEX_COMPONENT_SOURCE_BUILTIN`, `CORTEX_COMPONENT_SOURCE_CUSTOMIZATION`},
			"missing completedAt":   {`"completedAt":"2026-01-01T00:00:02Z",`, ``},
			"wrong transitions":     {`{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},`, ``},
		} {
			t.Run("refuse/"+name, func(t *testing.T) {
				bad := strings.ReplaceAll(raw, change[0], change[1])
				if bad == raw {
					t.Fatalf("mutation %q did not apply", name)
				}
				require1216(t, snapshot1216(t, bad), bad, raw, Unknown)
			})
		}
		require1216(t, s, raw, replace1216(t, raw, `hello`, `changed`), Incomplete)

		// agy 1.5.31 saves the same failure without a result.
		delete(step["generic"].(map[string]any), "result")
		raw = desktopTrajectory236(t, step)
		s = snapshot1216(t, raw)
		requireOfflineMatchesRPC(t, s, raw, raw)
		for name, change := range map[string][2]string{
			"another error":  {`missing-child\" not found`, `missing-child\" is busy`},
			"Priority arg":   {`"Recipient":"missing-child"`, `"Priority":"high","Recipient":"missing-child"`},
			"extra hook":     {`"toolSource":`, `"preToolHookResults":[{"decision":"allow"}],"toolSource":`},
			"invalid status": {`"status":"CORTEX_STEP_STATUS_ERROR"`, `"status":"CORTEX_STEP_STATUS_INVALID"`},
			"extra field":    {`"generic":`, `"taskDetails":{"id":"fixture/task-1"},"generic":`},
		} {
			t.Run("refuse without result/"+name, func(t *testing.T) {
				bad := strings.ReplaceAll(raw, change[0], change[1])
				if bad == raw {
					t.Fatalf("mutation %q did not apply", name)
				}
				require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
			})
		}
		require1216(t, s, raw, replace1216(t, raw, `hello`, `changed`), Incomplete)
		require1216(t, s, raw, replace1216(t, raw, `"shortError":"recipient \"missing-child\" not found"`, `"shortError":"changed"`), Incomplete)
	})
}

func TestDesktop238SecondaryShapesAndScheduleFired(t *testing.T) {
	// 1. Prompted timed background approval (ddc3a975 pattern).
	step, body := desktopSavedCommandApproval(t, 10000, true)
	step["metadata"].(map[string]any)["toolCall"].(map[string]string)["argumentsJson"] = `{"BypassSandbox":true,"CommandLine":"echo fixture","NotificationTimeoutSeconds":600,"WaitMsBeforeAsync":10000,"toolSummary":"Print fixture"}`
	step["generic"].(map[string]any)["args"].(map[string]string)["NotificationTimeoutSeconds"] = "600"
	step["taskDetails"] = map[string]any{"id": "fixture/task-1", "movedToBackgroundAt": "2026-01-01T00:00:01Z", "progress": "running"}
	delete(body, "blocking")
	raw, shown := desktopTrajectory236(t, step), desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body)
	requireOfflineMatchesRPC(t, snapshot1216(t, raw), raw, shown)
	badNoTask := replace1216(t, raw, `,"taskDetails":{"id":"fixture/task-1","movedToBackgroundAt":"2026-01-01T00:00:01Z","progress":"running"}`, ``)
	require1216(t, snapshot1216(t, badNoTask), badNoTask, shown, Unknown)

	// 2. PERMISSION_SCOPE_ONCE approval (69432755 / d3a2b9df pattern, foreground and background).
	for _, bg := range []bool{false, true} {
		step, body := desktopSavedCommandApproval(t, 10000, true)
		step["permissions"] = map[string]any{
			"permissionGrants": []map[string]any{{
				"allow": true, "scope": "PERMISSION_SCOPE_ONCE", "action": "command", "target": "echo fixture",
				"resource": map[string]string{"action": "command", "target": "echo fixture"},
			}},
		}
		ci := step["completedInteractions"].([]map[string]any)[0]
		ci["response"].(map[string]any)["permission"] = map[string]any{"allow": true, "scope": "PERMISSION_SCOPE_ONCE"}
		if bg {
			step["taskDetails"] = map[string]any{"id": "fixture/task-2", "movedToBackgroundAt": "2026-01-01T00:00:01Z"}
			delete(body, "blocking")
		}
		onceRaw, onceShown := desktopTrajectory236(t, step), desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body)
		requireOfflineMatchesRPC(t, snapshot1216(t, onceRaw), onceRaw, onceShown)
		badTarget := replace1216(t, onceRaw, `"target":"echo fixture"`, `"target":"echo"`)
		require1216(t, snapshot1216(t, badTarget), badTarget, onceShown, Unknown)
	}

	// Foreground PERMISSION_SCOPE_ONCE without BypassSandbox:true retains offline export
	// while staying refused in strict verification (agy-reader#z206).
	for _, explicitFalse := range []bool{false, true} {
		step, body := desktopSavedCommandApproval(t, 10000, false)
		if explicitFalse {
			step["metadata"].(map[string]any)["toolCall"].(map[string]string)["argumentsJson"] = `{"BypassSandbox":false,"CommandLine":"echo fixture","WaitMsBeforeAsync":10000,"toolSummary":"Print fixture"}`
			step["generic"].(map[string]any)["args"].(map[string]string)["BypassSandbox"] = "false"
		}
		step["permissions"] = map[string]any{
			"permissionGrants": []map[string]any{{
				"allow": true, "scope": "PERMISSION_SCOPE_ONCE", "action": "command", "target": "echo fixture",
				"resource": map[string]string{"action": "command", "target": "echo fixture"},
			}},
		}
		ci := step["completedInteractions"].([]map[string]any)[0]
		ci["response"].(map[string]any)["permission"] = map[string]any{"allow": true, "scope": "PERMISSION_SCOPE_ONCE"}
		onceRaw := desktopTrajectory236(t, step)
		onceShown := desktopPresentation236(t, step, "RUN_COMMAND", "runCommand", body)
		onceSnap := snapshot1216(t, onceRaw)
		require1216(t, onceSnap, onceRaw, onceShown, Unknown)
		offline, err := onceSnap.OfflineJSON()
		if err != nil {
			t.Fatalf("OfflineJSON (explicitFalse=%v): %v", explicitFalse, err)
		}
		if !strings.Contains(string(offline), `"CORTEX_STEP_TYPE_RUN_COMMAND"`) {
			t.Fatalf("OfflineJSON missing RUN_COMMAND step: %s", offline)
		}
	}

	// PERMISSION_SCOPE_ONCE remains refused for FileEdit.
	fileEditOnceRaw := `{"cascadeId":"fixture","metadata":{},"steps":[{"status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolSource":"CORTEX_COMPONENT_SOURCE_BUILTIN","sourceTrajectoryStepInfo":{"trajectoryId":"fixture","stepIndex":4},"toolCall":{"name":"edit_file","argumentsJson":"{\"Path\":\"/fixture/note.txt\",\"Target\":\"old\",\"Replacement\":\"new\"}"},"internalMetadata":{"statusTransitions":[{"updatedStatus":"CORTEX_STEP_STATUS_PENDING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_WAITING"},{"updatedStatus":"CORTEX_STEP_STATUS_RUNNING"},{"updatedStatus":"CORTEX_STEP_STATUS_DONE"}]}},"permissions":{"permissionGrants":[{"allow":true,"action":"write_file","target":"/fixture/note.txt","scope":"PERMISSION_SCOPE_ONCE","resource":{"action":"write_file","target":"/fixture/note.txt"}}]},"completedInteractions":[{"request":{"permission":{"resource":{"action":"write_file","target":"/fixture/note.txt"},"actionDescription":"Edit the note","triggerSource":{"type":"TYPE_DEFAULT_FALLBACK"}}},"response":{"trajectoryId":"fixture","stepIndex":4,"permission":{"allow":true,"scope":"PERMISSION_SCOPE_ONCE"}}}],"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"args":{"Path":"/fixture/note.txt","Target":"old","Replacement":"new"},"result":{"payload":{"@type":"type.googleapis.com/exa.cortex.core.tools.FileEdit","kind":"EDIT","path":"/fixture/note.txt","diff":{"unifiedDiff":{"lines":[{"text":"new","type":"UNIFIED_DIFF_LINE_TYPE_INSERT"}]}}}}}}]}`
	badEditSnap := options145Snapshot(t, fileEditOnceRaw)
	if err := badEditSnap.Refusal(); err == nil {
		t.Fatal("accepted PERMISSION_SCOPE_ONCE on FileEdit")
	}

	// 3. Auto-approved 1000 ms timed background command (d3a2b9df 11-step pattern).
	const cmd = "echo fixture"
	fastArgs := map[string]any{"BypassSandbox": true, "CommandLine": cmd, "WaitMsBeforeAsync": 1000, "NotificationTimeoutSeconds": 900, "toolSummary": "Fixture"}
	fastSrc := runCommandSourceStep(t, "DONE", fastArgs, []string{"PENDING", "RUNNING", "DONE"},
		[]map[string]string{{"decision": "auto_approve", "reason": "Fixture rule"}},
		map[string]any{"id": "fixture/task-3", "logUri": "file:///fixture/t.log", "movedToBackgroundAt": "2026-01-01T00:00:01Z", "progress": "line"},
		map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.RunCommand", "commandLine": cmd, "cwd": "/fixture", "shellName": "bash"})
	fastShown := runCommandShownStep(fastSrc, map[string]any{"commandLine": cmd, "proposedCommandLine": cmd, "cwd": "/fixture", "shellName": "bash", "waitMsBeforeAsync": "1000", "exitCode": 0, "combinedOutput": map[string]string{"full": "fixture output"}})
	fastRaw, fastPres := desktopTrajectory236(t, fastSrc), desktopTrajectory236(t, fastShown)
	requireOfflineMatchesRPC(t, snapshot1216(t, fastRaw), fastRaw, fastPres)
	badFastFG := replace1216(t, fastRaw, `,"taskDetails":{"id":"fixture/task-3","logUri":"file:///fixture/t.log","movedToBackgroundAt":"2026-01-01T00:00:01Z","progress":"line"}`, ``)
	require1216(t, snapshot1216(t, badFastFG), badFastFG, fastPres, Unknown)

	// 4. Desktop builtin 3-child manage_subagents kill (d3a2b9df[183] pattern).
	ids := []string{"child-1", "child-2", "child-3"}
	idsJSON, _ := json.Marshal(ids)
	killCall, _ := json.Marshal(map[string]any{"Action": "kill", "ConversationIds": ids})
	states := make([]map[string]string, len(ids))
	for i, id := range ids {
		states[i] = map[string]string{"conversationId": id}
	}
	killResult := map[string]any{"result": "Killed 3", "payload": map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.ManageSubagents", "action": "kill", "conversationIds": ids, "subagents": states}}
	killStep := map[string]any{
		"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_DONE",
		"metadata": map[string]any{"toolSource": "CORTEX_COMPONENT_SOURCE_BUILTIN", "toolCall": map[string]string{"name": "manage_subagents", "argumentsJson": string(killCall)}},
		"generic":  map[string]any{"args": map[string]string{"Action": "kill", "ConversationIds": string(idsJSON)}, "result": killResult},
	}
	killRaw := desktopTrajectory236(t, killStep)
	killResult["metadata"] = map[string]string{"action": "kill", "conversation_ids": strings.Join(ids, ","), "killed_conversation_ids": string(idsJSON)}
	killShown := desktopTrajectory236(t, killStep)
	requireOfflineMatchesRPC(t, snapshot1216(t, killRaw), killRaw, killShown)
	badKill := replace1216(t, killRaw, `CORTEX_COMPONENT_SOURCE_BUILTIN`, `CORTEX_COMPONENT_SOURCE_CUSTOMIZATION`)
	require1216(t, snapshot1216(t, badKill), badKill, killShown, Unknown)

	// 5. Fired schedule timer omitting TimerCondition (8244b773[321] pattern).
	dropTimerCondition := func(doc string) string {
		doc = replace1216(t, doc, `,\"TimerCondition\":\"never\"`, "")
		return replace1216(t, doc, ",\n          \"TimerCondition\": \"never\"", "")
	}
	firedRaw, firedShown := schedule1510Pair(t, "fired")
	firedNoCondRaw, firedNoCondShown := dropTimerCondition(firedRaw), dropTimerCondition(firedShown)
	requireOfflineMatchesRPC(t, snapshot1216(t, firedNoCondRaw), firedNoCondRaw, firedNoCondShown)
	cancelRaw, cancelShown := schedule1510Pair(t, "cancelled")
	badCancel := dropTimerCondition(cancelRaw)
	require1216(t, snapshot1216(t, badCancel), badCancel, cancelShown, Unknown)
}

func mergeMap(dst, src map[string]any) map[string]any {
	maps.Copy(dst, src)
	return dst
}
