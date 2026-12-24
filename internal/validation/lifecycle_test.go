package validation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/doctor"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/watcher"
)

func isolateValidationEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGY_READER_PAIR_VERIFIER", "")
}

func usagePayload(id, source, userText, respID, createdAt string, extraStep, metaJSON string, inTok, cacheTok, outTok int, withRetry bool) []byte {
	retry := ""
	if withRetry {
		retry = fmt.Sprintf(`,"retryInfos":[{"usage":{"responseId":%q,"inputTokens":"%d","cacheReadTokens":"%d","outputTokens":"%d"}}]`,
			respID, inTok, cacheTok, outTok)
	}
	steps := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":%q}}`, createdAt, userText)
	if extraStep != "" {
		steps += "," + extraStep
	}
	if metaJSON == "" {
		metaJSON = "{}"
	}
	return []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":%q,"metadata":%s,"generatorMetadata":[{"stepIndices":[0],"chatModel":{"modelDisplayName":"Fixture Model","usage":{"responseId":%q,"inputTokens":"%d","cacheReadTokens":"%d","outputTokens":"%d"}%s}}],"steps":[%s]}`,
		id, source, metaJSON, respID, inTok, cacheTok, outTok, retry, steps,
	))
}

func writeFakePairVerifier(t *testing.T, isolatedURL, markerFile, expectedDBName string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(isolatedURL, "http://"))
	if err != nil {
		t.Fatalf("parse isolated url %q: %v", isolatedURL, err)
	}
	dir := t.TempDir()
	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(dir, "pair-verifier.sh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
backup_dir="$1"
if [ -f "$backup_dir/.gemini/antigravity-cli/conversations/%s" ]; then
  printf '%%s\n' "$backup_dir" > %q
fi
printf '{"Port":%s,"Token":"FAKE_TEST_ISOLATED_TOKEN"}\n'
cat >/dev/null
`, expectedDBName, markerFile, port)
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(struct {
		Command   []string
		Directory string
	}{
		Command:   []string{scriptPath},
		Directory: workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(cfg)
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLifecycleMultiSurfaceEndToEnd(t *testing.T) {
	isolateValidationEnv(t)

	// Fake agy matching recorded compatibility version so doctor health is deterministic.
	okBin := filepath.Join(t.TempDir(), "bin")
	testfixture.WriteFakeAgy(t, okBin, doctor.RecordedAgyVersion(), "")
	t.Setenv("PATH", okBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	base := t.TempDir()
	cliRoot := filepath.Join(base, "cli")
	ideRoot := filepath.Join(base, "ide")
	acpRoot := filepath.Join(base, "acp")
	xdgConfig := filepath.Join(base, "xdg-config")
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)

	testfixture.MarkCLIRoot(t, cliRoot)
	testfixture.MarkIDERoot(t, ideRoot)
	if err := os.MkdirAll(filepath.Join(acpRoot, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	const (
		cliParentID    = "10000000-0000-4000-8000-000000000001"
		cliChildID     = "10000000-0000-4000-8000-000000000002"
		cliLegacyID    = "10000000-0000-4000-8000-000000000003"
		cliPlanner50ID = "10000000-0000-4000-8000-000000000004"
		cliUnknownID   = "10000000-0000-4000-8000-000000000005"
		cliStaleID     = "10000000-0000-4000-8000-000000000006"
		ideConvID      = "20000000-0000-4000-8000-000000000001"
		acpConvID      = "30000000-0000-4000-8000-000000000001"
	)

	now := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	ts := func(offsetMin int) string {
		return now.Add(time.Duration(offsetMin) * time.Minute).Format(time.RFC3339)
	}

	parentPayload := usagePayload(
		cliParentID, "CORTEX_TRAJECTORY_SOURCE_CLI", "cli parent prompt", "resp-cli-parent", ts(0),
		fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_MODEL"},"invokeSubagent":{"results":[{"conversationId":%q}]}}`, ts(0), cliChildID),
		"{}", 1200, 300, 150, true,
	)
	childPayload := usagePayload(
		cliChildID, "CORTEX_TRAJECTORY_SOURCE_CLI", "cli child prompt", "resp-cli-child", ts(1),
		"", fmt.Sprintf(`{"parentConversationId":%q}`, cliParentID), 800, 200, 90, false,
	)
	legacyPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"cli legacy prompt"}}]}`,
		cliLegacyID, ts(4),
	))
	planner50Payload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":1024}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"cli planner50 prompt"}}]}`,
		cliPlanner50ID, ts(5),
	))
	unknownPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"cli unknown prompt"}}]}`,
		cliUnknownID, ts(6),
	))
	staleCurrentPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"fresh stale-recovered reply"}}]}`,
		cliStaleID, ts(7),
	))
	staleEarlyPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"early stale reply"}}]}`,
		cliStaleID, ts(7),
	))
	idePayload := usagePayload(
		ideConvID, "CORTEX_TRAJECTORY_SOURCE_CASCADE_CLIENT", "ide prompt", "resp-ide", ts(2), "", "{}", 500, 100, 50, false,
	)
	acpPayload := usagePayload(
		acpConvID, "CORTEX_TRAJECTORY_SOURCE_CLI", "acp prompt", "resp-acp", ts(3), "", "{}", 400, 100, 40, false,
	)

	// Populate CLI root sources.
	walDB := testfixture.SourceWAL(t, filepath.Join(cliRoot, "conversations", cliParentID+".db"), parentPayload)
	t.Cleanup(func() { _ = walDB.Close() })
	if walInfo, err := os.Stat(filepath.Join(cliRoot, "conversations", cliParentID+".db-wal")); err != nil || walInfo.Size() == 0 {
		t.Fatalf("expected non-empty WAL for parent db, got %v err=%v", walInfo, err)
	}
	for id, raw := range map[string][]byte{
		cliChildID: childPayload,
	} {
		db := testfixture.Source(t, filepath.Join(cliRoot, "conversations", id+".db"), raw)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	testfixture.LegacySourceDeterministic(t, filepath.Join(cliRoot, "conversations", cliLegacyID+".pb"), legacyPayload, testfixture.FixedTestNonce)
	plannerDB := testfixture.SourceWithPlanner50(t, filepath.Join(cliRoot, "conversations", cliPlanner50ID+".db"), planner50Payload)
	if err := plannerDB.Close(); err != nil {
		t.Fatal(err)
	}
	unknownDB := testfixture.SourceWithUnknownField(t, filepath.Join(cliRoot, "conversations", cliUnknownID+".db"), unknownPayload)
	if err := unknownDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Populate IDE root (source=1) and ACP root.
	ideDB := testfixture.Source(t, filepath.Join(ideRoot, "conversations", ideConvID+".db"), idePayload)
	if err := ideDB.Close(); err != nil {
		t.Fatal(err)
	}
	acpDB := testfixture.Source(t, filepath.Join(acpRoot, "conversations", acpConvID+".db"), acpPayload)
	if err := acpDB.Close(); err != nil {
		t.Fatal(err)
	}

	cliEntries := []testfixture.ReplayEntry{
		{CascadeID: cliParentID, FullJSON: parentPayload, DefaultJSON: parentPayload},
		{CascadeID: cliChildID, FullJSON: childPayload, DefaultJSON: childPayload},
		{CascadeID: cliLegacyID, FullJSON: legacyPayload, DefaultJSON: legacyPayload},
		{CascadeID: cliPlanner50ID, FullJSON: planner50Payload, DefaultJSON: planner50Payload},
		{CascadeID: cliUnknownID, FullJSON: unknownPayload, DefaultJSON: unknownPayload},
	}

	expectedSidecars := []string{
		filepath.Join(cliRoot, "conversations", cliParentID+".trajectory.json"),
		filepath.Join(cliRoot, "conversations", cliChildID+".trajectory.json"),
		filepath.Join(cliRoot, "conversations", cliLegacyID+".trajectory.json"),
		filepath.Join(cliRoot, "conversations", cliPlanner50ID+".trajectory.json"),
		filepath.Join(ideRoot, "conversations", ideConvID+".trajectory.json"),
		filepath.Join(acpRoot, "conversations", acpConvID+".trajectory.json"),
	}
	expectedCalls := 4
	expectedUncached := int64(1200 + 800 + 500 + 400)
	expectedCached := int64(300 + 200 + 100 + 100)
	expectedOutput := int64(150 + 90 + 50 + 40)

	var verifierMarker string
	var isolatedDaemon *testfixture.ReplayDaemon
	if runtime.GOOS != "windows" {
		staleDB := testfixture.Source(t, filepath.Join(cliRoot, "conversations", cliStaleID+".db"), staleCurrentPayload)
		if err := staleDB.Close(); err != nil {
			t.Fatal(err)
		}
		cliEntries = append(cliEntries, testfixture.ReplayEntry{
			CascadeID:        cliStaleID,
			FullJSON:         staleCurrentPayload,
			DefaultJSON:      staleCurrentPayload,
			StaleFullJSON:    staleEarlyPayload,
			StaleDefaultJSON: staleEarlyPayload,
		})
		isolatedDaemon = testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
			CascadeID:   cliStaleID,
			FullJSON:    staleCurrentPayload,
			DefaultJSON: staleCurrentPayload,
		})
		isolatedDaemon.CSRFToken = "FAKE_TEST_ISOLATED_TOKEN"
		verifierMarker = filepath.Join(t.TempDir(), "verifier-ran")
		expectedSidecars = append(expectedSidecars, filepath.Join(cliRoot, "conversations", cliStaleID+".trajectory.json"))
	}

	cliDaemon := testfixture.NewReplayDaemon(t, cliEntries...)
	if runtime.GOOS != "windows" {
		cliDaemon.SetStale(cliStaleID, true)
	}
	ideDaemon := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID: ideConvID, FullJSON: idePayload, DefaultJSON: idePayload,
	})
	ideDaemon.CSRFToken = "FAKE_TEST_IDE_CSRF"
	acpDaemon := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID: acpConvID, FullJSON: acpPayload, DefaultJSON: acpPayload,
	})

	ideConfigDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("resolve UserConfigDir: %v", err)
	}
	testfixture.AdvertiseCLIDaemon(t, cliRoot, cliDaemon.BaseURL)
	testfixture.AdvertiseIDEDaemon(t, ideConfigDir, ideDaemon.BaseURL, "FAKE_TEST_IDE_CSRF")
	testfixture.AdvertiseACPDaemon(t, acpRoot, acpDaemon.BaseURL)

	roots := []string{cliRoot, ideRoot, acpRoot}

	// Step 1: --list across all 3 surfaces (auto-discovery, no pinned daemon URL).
	var stdout, stderr bytes.Buffer
	listArgs := []string{"--root", cliRoot, "--root", ideRoot, "--root", acpRoot, "--list"}
	if err := cli.Run(listArgs, &stdout, &stderr); err != nil {
		t.Fatalf("--list failed: %v\nstderr: %s", err, stderr.String())
	}
	listOut := stdout.String()
	for _, wantID := range []string{cliParentID, cliChildID, cliLegacyID, cliPlanner50ID, cliUnknownID, ideConvID, acpConvID} {
		if !strings.Contains(listOut, wantID) {
			t.Errorf("--list missing %s:\n%s", wantID, listOut)
		}
	}
	if !strings.Contains(listOut, " ide") || !strings.Contains(listOut, " cli") {
		t.Errorf("--list missing surface labels:\n%s", listOut)
	}

	// Step 2a: --watch via watcher.RunLoop across all 3 auto-discovered surfaces.
	watchCtx, watchCancel := context.WithCancel(t.Context())
	watchErr := make(chan error, 1)
	go func() {
		watchErr <- watcher.RunLoop(watchCtx, roots, 50*time.Millisecond, 0)
	}()

	childSidecar := filepath.Join(cliRoot, "conversations", cliChildID+".trajectory.json")
	unknownSidecar := filepath.Join(cliRoot, "conversations", cliUnknownID+".trajectory.json")
	initialSidecars := expectedSidecars[:6]
	waitForCondition(t, 15*time.Second, "auto-discovered sidecars, unverified transcript, and parent link", func() bool {
		for _, p := range initialSidecars {
			if _, err := os.Stat(p); err != nil {
				return false
			}
		}
		if _, err := os.Stat(unknownSidecar); err != nil {
			return false
		}
		traj, err := cache.Read(childSidecar)
		return err == nil && traj.StampedParentCascadeID() == cliParentID
	})
	watchCancel()
	if err := <-watchErr; err != nil {
		t.Fatalf("watcher.RunLoop (multi-surface) failed: %v", err)
	}

	// Step 2b: AGY_READER_PAIR_VERIFIER activates only when ANTIGRAVITY_DAEMON_URL is pinned
	// (matching agy-pair). Recover the stale-early-copy CLI session through the fake verifier.
	if runtime.GOOS != "windows" {
		t.Setenv("ANTIGRAVITY_DAEMON_URL", cliDaemon.BaseURL)
		t.Setenv("AGY_READER_PAIR_VERIFIER", writeFakePairVerifier(t, isolatedDaemon.BaseURL, verifierMarker, cliStaleID+".db"))
		staleSidecar := filepath.Join(cliRoot, "conversations", cliStaleID+".trajectory.json")

		pairCtx, pairCancel := context.WithCancel(t.Context())
		pairErr := make(chan error, 1)
		go func() {
			pairErr <- watcher.RunLoop(pairCtx, []string{cliRoot}, 50*time.Millisecond, 0)
		}()
		waitForCondition(t, 15*time.Second, "stale copy recovered by fake AGY_READER_PAIR_VERIFIER", func() bool {
			_, err := os.Stat(staleSidecar)
			return err == nil
		})
		pairCancel()
		if err := <-pairErr; err != nil {
			t.Fatalf("watcher.RunLoop (pair verifier) failed: %v", err)
		}
		t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
		t.Setenv("AGY_READER_PAIR_VERIFIER", "")
	}

	// Assert unsupported session was saved as unverified (never falsely marked verified).
	unknownRaw, err := os.ReadFile(unknownSidecar)
	if err != nil {
		t.Fatalf("expected unverified sidecar for unsupported session %s: %v", cliUnknownID, err)
	}
	if att := completeness.ReadAttestation(unknownRaw); att == nil || att.State != "unverified" {
		t.Fatalf("unsupported session %s attestation = %+v, want state=unverified", cliUnknownID, att)
	}

	// Assert every written sidecar is verified (with planner50 marked source-only).
	for _, p := range expectedSidecars {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read sidecar %s: %v", p, err)
		}
		att := completeness.ReadAttestation(raw)
		if att == nil || att.State != "" {
			t.Fatalf("sidecar %s is not verified: %+v", p, att)
		}
		if strings.HasSuffix(p, cliPlanner50ID+".trajectory.json") && att.Reason != completeness.SourceOnlyReason {
			t.Fatalf("planner50 sidecar reason = %q, want %q", att.Reason, completeness.SourceOnlyReason)
		}
	}

	// Assert fake AGY_READER_PAIR_VERIFIER ran and recovered the fresh reply.
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(verifierMarker); err != nil {
			t.Fatalf("expected fake AGY_READER_PAIR_VERIFIER marker to exist: %v", err)
		}
		if isolatedDaemon.Count("id:"+cliStaleID) == 0 {
			t.Fatalf("isolated daemon received no requests for %s", cliStaleID)
		}
		staleTraj, err := cache.Read(filepath.Join(cliRoot, "conversations", cliStaleID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(staleTraj.Steps) != 1 || staleTraj.Steps[0].UserInput == nil || staleTraj.Steps[0].UserInput.UserResponse != "fresh stale-recovered reply" {
			t.Fatalf("stale recovery sidecar has wrong payload: %+v", staleTraj.Steps)
		}
	}

	// Step 3: verify-contract on all written verified sidecars (plus check saved unverified sidecar).
	stdout.Reset()
	stderr.Reset()
	verifyArgs := append([]string{"verify-contract"}, expectedSidecars...)
	if err := cli.Run(verifyArgs, &stdout, &stderr); err != nil {
		t.Fatalf("verify-contract failed: %v\nstderr: %s", err, stderr.String())
	}
	wantContract := fmt.Sprintf("contract valid: %d sidecar(s) verified", len(expectedSidecars))
	if !strings.Contains(stdout.String(), wantContract) {
		t.Errorf("verify-contract stdout = %q, want %q", stdout.String(), wantContract)
	}

	// Step 4: doctor across all 3 roots reports the 1 unsupported CLI session,
	// while doctor across IDE + ACP alone is completely healthy.
	stdout.Reset()
	stderr.Reset()
	docErr := cli.Run([]string{"doctor", "--root", cliRoot, "--root", ideRoot, "--root", acpRoot}, &stdout, &stderr)
	var exitErr *cli.ExitError
	if !errors.As(docErr, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected doctor exit 1 with unsupported CLI session, got %v\nstdout:\n%s", docErr, stdout.String())
	}
	for _, want := range []string{
		"surface:     cli",
		"surface:     ide",
		"1 verified with source-only fields",
		"1 unsupported",
		cliUnknownID,
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("doctor output missing %q:\n%s", want, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "missing/stale") {
		t.Errorf("doctor unexpectedly reported missing/stale sidecars:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := cli.Run([]string{"doctor", "--root", ideRoot, "--root", acpRoot}, &stdout, &stderr); err != nil {
		t.Fatalf("expected IDE+ACP doctor exit 0, got %v\nstdout:\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "exit 0 — healthy") {
		t.Errorf("IDE+ACP doctor output missing healthy marker:\n%s", stdout.String())
	}

	// Step 5: usage --format=json across all 3 roots.
	stdout.Reset()
	stderr.Reset()
	if err := cli.Run([]string{"usage", "--root", cliRoot, "--root", ideRoot, "--root", acpRoot, "--since=7d", "--format=json"}, &stdout, &stderr); err != nil {
		t.Fatalf("usage --format=json failed: %v\nstderr: %s", err, stderr.String())
	}
	var usageOut struct {
		Total struct {
			Calls    int   `json:"calls"`
			Uncached int64 `json:"uncachedInput"`
			Cached   int64 `json:"cachedInput"`
			Output   int64 `json:"output"`
		} `json:"total"`
		Sidecars int `json:"sidecars"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &usageOut); err != nil {
		t.Fatalf("parse usage json: %v\n%s", err, stdout.String())
	}
	if usageOut.Sidecars != len(expectedSidecars)+1 {
		t.Errorf("usage sidecars = %d, want %d (verified + saved unverified)", usageOut.Sidecars, len(expectedSidecars)+1)
	}
	if usageOut.Total.Calls != expectedCalls || usageOut.Total.Uncached != expectedUncached ||
		usageOut.Total.Cached != expectedCached || usageOut.Total.Output != expectedOutput {
		t.Errorf("usage totals = %+v, want calls=%d uncached=%d cached=%d output=%d",
			usageOut.Total, expectedCalls, expectedUncached, expectedCached, expectedOutput)
	}

	// Step 6: export-offline --with-children on parent WAL DB.
	stdout.Reset()
	stderr.Reset()
	parentDBPath := filepath.Join(cliRoot, "conversations", cliParentID+".db")
	if err := cli.Run([]string{"export-offline", "--with-children", parentDBPath}, &stdout, &stderr); err != nil {
		t.Fatalf("export-offline --with-children failed: %v\nstderr: %s", err, stderr.String())
	}
	for _, want := range []string{"Offline SQLite reconstruction", "cli parent prompt", "cli child prompt"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("export-offline output missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestLifecycleMidPollArchiveMove(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX AGY_READER_PAIR_VERIFIER script not supported on Windows")
	}
	isolateValidationEnv(t)

	root := t.TempDir()
	testfixture.MarkCLIRoot(t, root)
	archiveDir := filepath.Join(root, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	const (
		archiveID = "40000000-0000-4000-8000-000000000001"
		triggerID = "40000000-0000-4000-8000-000000000002"
	)
	currentPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"archived wal reply"}}]}`,
		archiveID,
	))
	stalePayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"stale wal reply"}}]}`,
		archiveID,
	))
	triggerPayload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"trigger"}}]}`,
		triggerID,
	))

	archiveDBPath := filepath.Join(root, "conversations", archiveID+".db")
	db := testfixture.SourceWAL(t, archiveDBPath, currentPayload)
	t.Cleanup(func() { _ = db.Close() })
	testfixture.Exec(t, db, "PRAGMA application_id=123")
	if info, err := os.Stat(archiveDBPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty WAL before poll, got %v err=%v", info, err)
	}
	triggerDBPath := filepath.Join(root, "conversations", triggerID+".db")
	triggerDB := testfixture.Source(t, triggerDBPath, triggerPayload)
	if err := triggerDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Ensure archiveID sorts ahead of triggerID (newest first) so watch backs up
	// archiveID before requesting triggerID.
	now := time.Now().Truncate(time.Second)
	for p, mtime := range map[string]time.Time{
		archiveDBPath:          now.Add(-2 * time.Minute),
		archiveDBPath + "-wal": now.Add(-1 * time.Minute),
		triggerDBPath:          now.Add(-10 * time.Minute),
	} {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	isolatedDaemon := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID: archiveID, FullJSON: currentPayload, DefaultJSON: currentPayload,
	})
	isolatedDaemon.CSRFToken = "FAKE_TEST_ISOLATED_TOKEN"
	markerFile := filepath.Join(t.TempDir(), "archive-verifier-ran")
	t.Setenv("AGY_READER_PAIR_VERIFIER", writeFakePairVerifier(t, isolatedDaemon.BaseURL, markerFile, archiveID+".db"))

	cliDaemon := testfixture.NewReplayDaemon(t,
		testfixture.ReplayEntry{
			CascadeID:        archiveID,
			FullJSON:         currentPayload,
			DefaultJSON:      currentPayload,
			StaleFullJSON:    stalePayload,
			StaleDefaultJSON: stalePayload,
		},
		testfixture.ReplayEntry{
			CascadeID: triggerID, FullJSON: triggerPayload, DefaultJSON: triggerPayload,
		},
	)
	cliDaemon.SetStale(archiveID, true)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", cliDaemon.BaseURL)

	var moved atomic.Bool
	moveErrCh := make(chan error, 1)
	cliDaemon.SetHook(func(_ http.ResponseWriter, _ *http.Request, _ string, cascadeID string) bool {
		if cascadeID == triggerID && moved.CompareAndSwap(false, true) {
			if _, err := db.Exec("PRAGMA wal_checkpoint(FULL)"); err != nil {
				moveErrCh <- fmt.Errorf("checkpoint: %w", err)
				return false
			}
			for _, suffix := range []string{"", "-wal", "-shm"} {
				src := archiveDBPath + suffix
				dst := filepath.Join(archiveDir, archiveID+".db"+suffix)
				if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
					moveErrCh <- fmt.Errorf("rename %s: %w", suffix, err)
					return false
				}
			}
			moveErrCh <- nil
		}
		return false
	})
	testfixture.AdvertiseCLIDaemon(t, root, cliDaemon.BaseURL)

	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() {
		errCh <- watcher.RunLoop(ctx, []string{root}, 50*time.Millisecond, 0)
	}()

	archiveSidecar := filepath.Join(root, "conversations", archiveID+".trajectory.json")
	waitForCondition(t, 15*time.Second, "archived WAL sidecar published", func() bool {
		if !moved.Load() {
			return false
		}
		_, err := os.Stat(archiveSidecar)
		return err == nil
	})
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("watcher.RunLoop failed: %v", err)
	}
	if err := <-moveErrCh; err != nil {
		t.Fatalf("archive move failed: %v", err)
	}
	if _, err := os.Stat(markerFile); err != nil {
		t.Fatalf("expected pair verifier to run: %v", err)
	}
	if _, err := os.Stat(archiveDBPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected original DB moved to archive/, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(archiveDir, archiveID+".db")); err != nil {
		t.Fatalf("expected archived DB at archive/: %v", err)
	}
	raw, err := os.ReadFile(archiveSidecar)
	if err != nil {
		t.Fatal(err)
	}
	if att := completeness.ReadAttestation(raw); att == nil || att.State != "" {
		t.Fatalf("archived WAL sidecar is not verified: %+v", att)
	}
	traj, err := cache.Read(archiveSidecar)
	if err != nil {
		t.Fatal(err)
	}
	if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "archived wal reply" {
		t.Fatalf("unexpected archived sidecar payload: %+v", traj.Steps)
	}
}
