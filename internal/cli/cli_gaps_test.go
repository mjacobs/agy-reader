package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/doctor"
	"github.com/mjacobs/agy-reader/internal/shapefp"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func isolateCLIEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	tempCLIHome(t)
}

func tempCLIHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func seedParentChildSQLite(t *testing.T, root, parentID, childID string, childHasMetaParent bool) (parentJSON, childJSON []byte) {
	t.Helper()
	parentJSON = []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"parent prompt"}},{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":%q}]}}]}`,
		parentID, childID,
	))
	meta := "{}"
	if childHasMetaParent {
		meta = fmt.Sprintf(`{"parentConversationId":%q}`, parentID)
	}
	childJSON = []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":%s,"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"child prompt"}}]}`,
		childID, meta,
	))
	for id, raw := range map[string][]byte{parentID: parentJSON, childID: childJSON} {
		db := testfixture.Source(t, filepath.Join(root, "conversations", id+".db"), raw)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return parentJSON, childJSON
}

func TestCLISyncAndMemoryOnlyRefusal(t *testing.T) {
	isolateCLIEnv(t)
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
		memID    = "33333333-3333-4333-8333-333333333333"
	)
	root := t.TempDir()
	testfixture.MarkCLIRoot(t, root)
	parentJSON, childJSON := seedParentChildSQLite(t, root, parentID, childID, true)
	memJSON := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"in memory"}}]}`,
		memID,
	))
	d := testfixture.NewReplayDaemon(t,
		testfixture.ReplayEntry{CascadeID: parentID, FullJSON: parentJSON, DefaultJSON: parentJSON},
		testfixture.ReplayEntry{CascadeID: childID, FullJSON: childJSON, DefaultJSON: childJSON},
		testfixture.ReplayEntry{CascadeID: memID, FullJSON: memJSON, DefaultJSON: memJSON},
	)
	testfixture.AdvertiseCLIDaemon(t, root, d.BaseURL)

	var stdout, stderr bytes.Buffer
	if err := Run([]string{"--root", root, "--sync", parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("sync parent: %v\nstderr: %s", err, stderr.String())
	}
	parentSidecar := filepath.Join(root, "conversations", parentID+".trajectory.json")
	if stdout.Len() != 0 {
		t.Errorf("--sync wrote to stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "wrote "+parentSidecar) {
		t.Errorf("stderr missing wrote line: %q", stderr.String())
	}
	parentRaw, err := os.ReadFile(parentSidecar)
	if err != nil {
		t.Fatal(err)
	}
	if att := completeness.ReadAttestation(parentRaw); att == nil || att.State != "" {
		t.Fatalf("parent sidecar not verified: %+v", att)
	}

	stderr.Reset()
	if err := Run([]string{"--root", root, "--sync", childID}, &stdout, &stderr); err != nil {
		t.Fatalf("sync child: %v\nstderr: %s", err, stderr.String())
	}
	childSidecar := filepath.Join(root, "conversations", childID+".trajectory.json")
	if !strings.Contains(stderr.String(), "wrote "+childSidecar) {
		t.Errorf("stderr missing child wrote line: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "stamped 1 parent link(s)") {
		t.Errorf("stderr missing parent link stamp message: %q", stderr.String())
	}
	childTraj, err := cache.Read(childSidecar)
	if err != nil {
		t.Fatal(err)
	}
	if got := childTraj.StampedParentCascadeID(); got != parentID {
		t.Fatalf("child stamped parent = %q, want %q", got, parentID)
	}

	stdout.Reset()
	stderr.Reset()
	err = Run([]string{"--root", root, "--sync", memID}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "cannot --sync: no on-disk .pb found") {
		t.Fatalf("expected memory-only --sync refusal, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "conversations", memID+".trajectory.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("memory-only --sync created a sidecar: %v", statErr)
	}
}

func TestCLILiveFetchFormatsAndOut(t *testing.T) {
	isolateCLIEnv(t)
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
	)
	root := t.TempDir()
	testfixture.MarkCLIRoot(t, root)
	// Omit metadata.parentConversationId on child so only parent's invokeSubagent
	// establishes lineage; fetching parent then stamps child during ReconcileParentLinks.
	parentJSON, childJSON := seedParentChildSQLite(t, root, parentID, childID, false)
	d := testfixture.NewReplayDaemon(t,
		testfixture.ReplayEntry{CascadeID: parentID, FullJSON: parentJSON, DefaultJSON: parentJSON},
		testfixture.ReplayEntry{CascadeID: childID, FullJSON: childJSON, DefaultJSON: childJSON},
	)
	testfixture.AdvertiseCLIDaemon(t, root, d.BaseURL)

	// Pre-sync child without parent sidecar so fetching parent exercises the full
	// chain: fetch -> cache.Write -> ReconcileParentLinks -> re-read -> MarkdownTree.
	var stdout, stderr bytes.Buffer
	if err := Run([]string{"--root", root, "--sync", childID}, &stdout, &stderr); err != nil {
		t.Fatalf("sync child: %v\nstderr: %s", err, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--format=md", parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("live fetch md: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "parent prompt") {
		t.Errorf("md output missing parent prompt:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "child prompt") {
		t.Errorf("md output missing nested child prompt:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "stamped 1 parent link(s)") {
		t.Errorf("stderr missing parent link stamp notice: %q", stderr.String())
	}
	parentSidecar := filepath.Join(root, "conversations", parentID+".trajectory.json")
	parentRaw, err := os.ReadFile(parentSidecar)
	if err != nil {
		t.Fatal(err)
	}
	if att := completeness.ReadAttestation(parentRaw); att == nil || att.State != "" {
		t.Fatalf("parent sidecar written by live fetch is not verified: %+v", att)
	}
	childTraj, err := cache.Read(filepath.Join(root, "conversations", childID+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := childTraj.StampedParentCascadeID(); got != parentID {
		t.Fatalf("child stamped parent = %q, want %q", got, parentID)
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--format=json", parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("live fetch json: %v\nstderr: %s", err, stderr.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdout.String())
	}
	if parsed["cascadeId"] != parentID {
		t.Fatalf("json cascadeId = %v, want %s", parsed["cascadeId"], parentID)
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--format=both", parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("live fetch both: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "parent prompt") || !strings.Contains(stdout.String(), "child prompt") {
		t.Errorf("both output missing markdown tree:\n%s", stdout.String())
	}

	outMD := filepath.Join(t.TempDir(), "transcript.md")
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--format=md", "--out", outMD, parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("live fetch --out md: %v\nstderr: %s", err, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("--out wrote to stdout: %q", stdout.String())
	}
	fileMD, err := os.ReadFile(outMD)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fileMD), "parent prompt") || !strings.Contains(string(fileMD), "child prompt") {
		t.Errorf("--out markdown missing expected content:\n%s", fileMD)
	}

	outJSON := filepath.Join(t.TempDir(), "transcript.json")
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--format=json", "--out", outJSON, parentID}, &stdout, &stderr); err != nil {
		t.Fatalf("live fetch --out json: %v\nstderr: %s", err, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("--out json wrote to stdout: %q", stdout.String())
	}
	fileJSON, err := os.ReadFile(outJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fileJSON, &parsed); err != nil || parsed["cascadeId"] != parentID {
		t.Fatalf("bad --out json: err=%v body=%s", err, fileJSON)
	}

	stdout.Reset()
	stderr.Reset()
	err = Run([]string{"--root", root, "--format=xml", parentID}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "invalid --format") {
		t.Fatalf("expected invalid --format error, got: %v", err)
	}
}

func TestCLIShapeFingerprintSubcommand(t *testing.T) {
	dir := t.TempDir()
	doc := []byte(`{"cascadeId":"11111111-1111-4111-8111-111111111111","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hi"}}]}`)
	writeFileT(t, filepath.Join(dir, "one.trajectory.json"), doc)

	wantFP, wantLines, err := shapefp.FingerprintDocs([][]byte{doc})
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := Run([]string{"shape-fingerprint", dir}, &stdout, &stderr); err != nil {
		t.Fatalf("shape-fingerprint default: %v\nstderr: %s", err, stderr.String())
	}
	gotFP := strings.TrimSpace(stdout.String())
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(gotFP) {
		t.Fatalf("unexpected digest format: %q", gotFP)
	}
	if gotFP != wantFP {
		t.Fatalf("digest = %q, want %q", gotFP, wantFP)
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"shape-fingerprint", "--paths", dir}, &stdout, &stderr); err != nil {
		t.Fatalf("shape-fingerprint --paths: %v\nstderr: %s", err, stderr.String())
	}
	gotPaths := strings.TrimSuffix(stdout.String(), "\n")
	if gotPaths != strings.Join(wantLines, "\n") {
		t.Fatalf("paths mismatch:\ngot:\n%s\nwant:\n%s", gotPaths, strings.Join(wantLines, "\n"))
	}

	stdout.Reset()
	stderr.Reset()
	err = Run([]string{"shape-fingerprint"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "no sidecar files or directories given") {
		t.Fatalf("expected missing args error, got: %v", err)
	}

	emptyDir := t.TempDir()
	stdout.Reset()
	stderr.Reset()
	err = Run([]string{"shape-fingerprint", emptyDir}, &stdout, &stderr)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 3 {
		t.Fatalf("expected *ExitError{Code: 3} for empty dir, got: %v", err)
	}

	badDir := t.TempDir()
	writeFileT(t, filepath.Join(badDir, "bad.trajectory.json"), []byte(`{not valid json`))
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"shape-fingerprint", badDir}, &stdout, &stderr); err == nil {
		t.Fatal("expected invalid JSON error, got nil")
	}
}

func writeDoctorAgy(t *testing.T, bin, version string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		testfixture.WriteFakeAgy(t, bin, version, "")
		return
	}
	// Windows cannot launch the shell script directly. TestMain handles
	// --version when doctor finds the copy of this executable on PATH.
	t.Setenv("AGY_READER_TEST_AGY_VERSION", version)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(bin, "agy.exe"), data)
}

func TestCLIDoctorHealthAndVersionSkew(t *testing.T) {
	isolateCLIEnv(t)
	const id = "44444444-4444-4444-8444-444444444444"
	root := t.TempDir()
	testfixture.MarkCLIRoot(t, root)
	payload := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"doctor fixture"}}]}`,
		id,
	))
	db := testfixture.Source(t, filepath.Join(root, "conversations", id+".db"), payload)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	d := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID: id, FullJSON: payload, DefaultJSON: payload,
	})
	testfixture.AdvertiseCLIDaemon(t, root, d.BaseURL)

	okBin := filepath.Join(t.TempDir(), "bin-ok")
	writeDoctorAgy(t, okBin, doctor.RecordedAgyVersion())
	t.Setenv("PATH", okBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Unhealthy: missing sidecar.
	var stdout, stderr bytes.Buffer
	err := Run([]string{"doctor", "--root", root}, &stdout, &stderr)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected exit 1 for missing sidecar, got err=%v\nstdout:\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "missing/stale") || !strings.Contains(stdout.String(), "exit 1") {
		t.Errorf("unexpected unhealthy doctor output:\n%s", stdout.String())
	}

	// Sync to produce a verified sidecar -> healthy.
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "--sync", id}, &stdout, &stderr); err != nil {
		t.Fatalf("sync before healthy doctor: %v\nstderr: %s", err, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"doctor", "--root", root}, &stdout, &stderr); err != nil {
		t.Fatalf("expected healthy doctor exit 0, got err=%v\nstdout:\n%s", err, stdout.String())
	}
	for _, want := range []string{"reachable", "(compatible)", "exit 0 — healthy"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("healthy doctor output missing %q:\n%s", want, stdout.String())
		}
	}

	// Also verify positional doctor dispatch (`agy-reader --root <r> doctor`).
	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"--root", root, "doctor"}, &stdout, &stderr); err != nil {
		t.Fatalf("positional doctor failed: %v\nstdout:\n%s", err, stdout.String())
	}

	// Version skew via fake agy 9.9.9 on PATH.
	skewBin := filepath.Join(t.TempDir(), "bin-skew")
	writeDoctorAgy(t, skewBin, "9.9.9")
	t.Setenv("PATH", skewBin)

	stdout.Reset()
	stderr.Reset()
	err = Run([]string{"doctor", "--root", root}, &stdout, &stderr)
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected exit 1 on version skew, got err=%v\nstdout:\n%s", err, stdout.String())
	}
	for _, want := range []string{"9.9.9", "re-run agy-format-audit", "exit 1"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("skew doctor output missing %q:\n%s", want, stdout.String())
		}
	}
}

// agy-reader#4r35: the documented IDE-only check passes with another agy on PATH.
func TestDoctorIDEStoreWithOtherCLIVersion(t *testing.T) {
	home := tempCLIHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	for _, name := range []string{"ANTIGRAVITY_CLI_ROOT", "ANTIGRAVITY_DAEMON_URL", "ANTIGRAVITY_CSRF_TOKEN"} {
		t.Setenv(name, "")
	}
	root := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "bin")
	writeDoctorAgy(t, bin, "9.9.9")
	t.Setenv("PATH", bin)

	var stdout, stderr bytes.Buffer
	if err := Run([]string{"--root", root, "doctor"}, &stdout, &stderr); err != nil {
		t.Fatalf("IDE check failed: %v\n%s", err, stdout.String())
	}
	for _, want := range []string{"surface:     ide", "agy version: 9.9.9", "exit 0"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestCLIUsageDedupeRetryInfosAndTopZero(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	baseTime := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)

	// 16 distinct sessions so --top=0 must list all of them without "(1 more)".
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("55555555-5555-4555-8555-%012d", i+1)
		ts := baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		respID := fmt.Sprintf("resp-%02d", i+1)
		retryBlock := ""
		if i == 0 {
			// retryInfos repeats the attempt's counts and must NOT be double-counted.
			retryBlock = fmt.Sprintf(`,"retryInfos":[{"usage":{"responseId":%q,"inputTokens":"1000","cacheReadTokens":"500","outputTokens":"100"}}]`, respID)
		}
		doc := fmt.Sprintf(`{
			"cascadeId": %q,
			"generatorMetadata": [{
				"stepIndices": [0],
				"chatModel": {
					"modelDisplayName": "Test Model",
					"usage": {"responseId": %q, "inputTokens": "1000", "cacheReadTokens": "500", "outputTokens": "100"}%s
				}
			}],
			"steps": [{"metadata": {"createdAt": %q}}]
		}`, id, respID, retryBlock, ts)
		writeFileT(t, filepath.Join(root1, "conversations", id+".trajectory.json"), []byte(doc))
		if i == 0 {
			// Copy session 0 into root2 with the same responseId to exercise dedupe.
			writeFileT(t, filepath.Join(root2, "conversations", id+".trajectory.json"), []byte(doc))
		}
	}

	var stdout, stderr bytes.Buffer
	if err := Run([]string{"usage", "--root", root1, "--root", root2, "--since=365d", "--format=json"}, &stdout, &stderr); err != nil {
		t.Fatalf("usage json: %v\nstderr: %s", err, stderr.String())
	}
	var got struct {
		Total struct {
			Calls    int   `json:"calls"`
			Uncached int64 `json:"uncachedInput"`
			Cached   int64 `json:"cachedInput"`
			Output   int64 `json:"output"`
		} `json:"total"`
		Sidecars   int `json:"sidecars"`
		Duplicates int `json:"duplicateRecords"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("parse usage json: %v\n%s", err, stdout.String())
	}
	if got.Sidecars != 17 || got.Duplicates != 1 {
		t.Fatalf("sidecars=%d duplicateRecords=%d, want 17 and 1", got.Sidecars, got.Duplicates)
	}
	if got.Total.Calls != 16 || got.Total.Uncached != 16000 || got.Total.Cached != 8000 || got.Total.Output != 1600 {
		t.Fatalf("unexpected totals (retryInfos or duplicate double-counted?): %+v", got.Total)
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run([]string{"usage", "--root", root1, "--root", root2, "--since=365d", "--format=text", "--top=0"}, &stdout, &stderr); err != nil {
		t.Fatalf("usage text --top=0: %v\nstderr: %s", err, stderr.String())
	}
	text := stdout.String()
	if !strings.Contains(text, "16 calls") || !strings.Contains(text, "1 repeated call records counted once") {
		t.Errorf("usage text missing summary or dedupe note:\n%s", text)
	}
	if strings.Contains(text, "more)") {
		t.Errorf("--top=0 truncated sessions:\n%s", text)
	}
	for i := 0; i < 16; i++ {
		wantID := fmt.Sprintf("55555555-5555-4555-8555-%012d", i+1)
		if !strings.Contains(text, wantID) {
			t.Errorf("--top=0 output missing session %s:\n%s", wantID, text)
		}
	}
}

func TestCLIBackfillParentLinksAndRepair(t *testing.T) {
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
		wrongID  = "33333333-3333-4333-8333-333333333333"
		cycleA   = "44444444-4444-4444-8444-444444444444"
		cycleB   = "55555555-5555-4555-8555-555555555555"
	)

	t.Run("stamps missing parent link", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "conversations")
		writeFileT(t, filepath.Join(dir, parentID+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":%q}]}}]}`,
			parentID, childID,
		)))
		writeFileT(t, filepath.Join(dir, childID+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"steps":[]}`, childID,
		)))

		var stdout, stderr bytes.Buffer
		if err := Run([]string{"backfill-parent-links", "--root", root}, &stdout, &stderr); err != nil {
			t.Fatalf("backfill-parent-links: %v\nstderr: %s", err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "stamped=1") {
			t.Fatalf("expected stamped=1, got stderr:\n%s", stderr.String())
		}
		childTraj, err := cache.Read(filepath.Join(dir, childID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := childTraj.StampedParentCascadeID(); got != parentID {
			t.Fatalf("child parent = %q, want %q", got, parentID)
		}
	})

	t.Run("repair fixes stale wrong parent and breaks cycle", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "conversations")
		writeFileT(t, filepath.Join(dir, parentID+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":%q}]}}]}`,
			parentID, childID,
		)))
		writeFileT(t, filepath.Join(dir, childID+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"metadata":{"parentConversationId":%q},"agyReader":{"parentCascadeId":%q},"steps":[]}`,
			childID, parentID, wrongID,
		)))
		writeFileT(t, filepath.Join(dir, wrongID+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"steps":[]}`, wrongID,
		)))
		// Mutual stamps with no directional evidence form a cycle.
		writeFileT(t, filepath.Join(dir, cycleA+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"agyReader":{"parentCascadeId":%q},"steps":[]}`, cycleA, cycleB,
		)))
		writeFileT(t, filepath.Join(dir, cycleB+".trajectory.json"), []byte(fmt.Sprintf(
			`{"cascadeId":%q,"agyReader":{"parentCascadeId":%q},"steps":[]}`, cycleB, cycleA,
		)))

		var stdout, stderr bytes.Buffer
		if err := Run([]string{"backfill-parent-links", "--repair", "--root", root}, &stdout, &stderr); err != nil {
			t.Fatalf("backfill-parent-links --repair: %v\nstderr: %s", err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "stamped=1") || !strings.Contains(stderr.String(), "cleared=2") {
			t.Fatalf("expected stamped=1 cleared=2, got stderr:\n%s", stderr.String())
		}
		childTraj, err := cache.Read(filepath.Join(dir, childID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := childTraj.StampedParentCascadeID(); got != parentID {
			t.Fatalf("child parent = %q, want %q", got, parentID)
		}
		for _, id := range []string{cycleA, cycleB} {
			tr, err := cache.Read(filepath.Join(dir, id+".trajectory.json"))
			if err != nil {
				t.Fatal(err)
			}
			if got := tr.StampedParentCascadeID(); got != "" {
				t.Fatalf("cycle node %s still has parent %q", id, got)
			}
		}
	})
}
