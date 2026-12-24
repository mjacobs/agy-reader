package validation_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	_ "modernc.org/sqlite"
)

type auditCase struct {
	id         string
	storage    string
	sourceOnly bool
	isLegacy   bool
	fullJSON   []byte
	defJSON    []byte
	sourcePath string
}

func loadAuditCases(t *testing.T, corpusDir, root string) (cases []auditCase, agyVer string, usedCorpus bool) {
	t.Helper()
	m := testfixture.LoadCorpus(t, corpusDir)
	agyVer = m.AgyVersion
	if agyVer == "" {
		agyVer = "1.6.4"
	}

	seen := map[string]bool{}
	for _, c := range m.Cases {
		if seen[c.ID] {
			continue
		}
		if c.Storage == "implicit-pb" || c.Storage == "binary" {
			continue
		}
		if c.ExpectedVerdict != "verified" && c.ExpectedVerdict != "verified-source-only" {
			continue
		}
		mc := testfixture.MaterializeCase(t, corpusDir, root, c)
		if len(mc.FullJSON) == 0 && len(mc.DefaultJSON) == 0 {
			continue
		}
		full := mc.FullJSON
		def := mc.DefaultJSON
		if len(full) == 0 {
			full = def
		}
		if len(def) == 0 {
			def = full
		}
		seen[c.ID] = true
		cases = append(cases, auditCase{
			id:         c.ID,
			storage:    c.Storage,
			sourceOnly: c.ExpectedVerdict == "verified-source-only" || len(c.ExpectedSourceOnly) > 0 || c.Storage == "sqlite-planner50",
			isLegacy:   c.Storage == "legacy-pb",
			fullJSON:   full,
			defJSON:    def,
			sourcePath: mc.SourcePath,
		})
	}
	if len(cases) > 0 {
		return cases, agyVer, true
	}

	// Self-contained inline fallback when testdata/validation/manifest.json has no cases.
	const (
		plainID     = "50000000-0000-4000-8000-000000000001"
		walID       = "50000000-0000-4000-8000-000000000002"
		planner50ID = "50000000-0000-4000-8000-000000000003"
		legacyID    = "50000000-0000-4000-8000-000000000004"
	)
	plainFull := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"audit plain"}}]}`,
		plainID,
	))
	plainDef := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"audit plain"}}],"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{}}`,
		plainID,
	))
	walFull := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"audit wal"}}]}`,
		walID,
	))
	plannerFull := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":1024}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"audit planner50"}}]}`,
		planner50ID,
	))
	legacyFull := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"source":"CORTEX_TRAJECTORY_SOURCE_CLI","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"audit legacy"}}]}`,
		legacyID,
	))

	convDir := filepath.Join(root, "conversations")
	plainPath := filepath.Join(convDir, plainID+".db")
	plainDB := testfixture.Source(t, plainPath, plainFull)
	if err := plainDB.Close(); err != nil {
		t.Fatal(err)
	}
	walPath := filepath.Join(convDir, walID+".db")
	walDB := testfixture.SourceWAL(t, walPath, walFull)
	t.Cleanup(func() { _ = walDB.Close() })
	plannerPath := filepath.Join(convDir, planner50ID+".db")
	plannerDB := testfixture.SourceWithPlanner50(t, plannerPath, plannerFull)
	if err := plannerDB.Close(); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(convDir, legacyID+".pb")
	testfixture.LegacySourceDeterministic(t, legacyPath, legacyFull, testfixture.FixedTestNonce)

	// Give SQLite fixtures newer timestamps than legacy .pb so newest_file always finds a .db.
	now := time.Now().Truncate(time.Second)
	for p, mtime := range map[string]time.Time{
		plainPath:   now.Add(-1 * time.Minute),
		walPath:     now.Add(-2 * time.Minute),
		plannerPath: now.Add(-3 * time.Minute),
		legacyPath:  now.Add(-10 * time.Minute),
	} {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	return []auditCase{
		{id: plainID, storage: "sqlite", fullJSON: plainFull, defJSON: plainDef, sourcePath: plainPath},
		{id: walID, storage: "sqlite-wal", fullJSON: walFull, defJSON: walFull, sourcePath: walPath},
		{id: planner50ID, storage: "sqlite-planner50", sourceOnly: true, fullJSON: plannerFull, defJSON: plannerFull, sourcePath: plannerPath},
		{id: legacyID, storage: "legacy-pb", isLegacy: true, fullJSON: legacyFull, defJSON: legacyFull, sourcePath: legacyPath},
	}, agyVer, false
}

func captureGoEnv(t *testing.T) []string {
	t.Helper()
	keys := []string{"GOPATH", "GOMODCACHE", "GOCACHE"}
	args := append([]string{"env"}, keys...)
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != len(keys) {
		t.Fatalf("go env returned %d lines, want %d", len(lines), len(keys))
	}
	var env []string
	for i, k := range keys {
		if lines[i] != "" {
			env = append(env, k+"="+lines[i])
		}
	}
	return env
}

func TestAuditPipelineSweepQualifyAndScriptReplay(t *testing.T) {
	origPath := os.Getenv("PATH")
	var hostGoEnv []string
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("go"); err == nil {
			hostGoEnv = captureGoEnv(t)
		}
	}
	isolateValidationEnv(t)

	root := t.TempDir()
	testfixture.MarkCLIRoot(t, root)
	corpusDir := filepath.Join("..", "..", "testdata", "validation")
	cases, agyVer, usedCorpus := loadAuditCases(t, corpusDir, root)
	t.Logf("audit pipeline using %d case(s) (corpus=%v, agyVersion=%s)", len(cases), usedCorpus, agyVer)

	binDir := filepath.Join(t.TempDir(), "bin")
	testfixture.WriteFakeAgy(t, binDir, agyVer, "")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+origPath)

	var (
		entries            []testfixture.ReplayEntry
		ids                []string
		wantSQLite         int
		wantProtobuf       int
		wantVerified       int
		wantSourceOnly     int
		newestSQLitePath   string
		newestSQLiteMtime  time.Time
		mutatablePlainCase *auditCase
	)
	for i := range cases {
		c := &cases[i]
		entries = append(entries, testfixture.ReplayEntry{
			CascadeID:   c.id,
			FullJSON:    c.fullJSON,
			DefaultJSON: c.defJSON,
		})
		ids = append(ids, c.id)
		if c.isLegacy {
			wantProtobuf++
		} else {
			wantSQLite++
			if info, err := os.Stat(c.sourcePath); err == nil {
				if newestSQLitePath == "" || info.ModTime().After(newestSQLiteMtime) {
					newestSQLitePath = c.sourcePath
					newestSQLiteMtime = info.ModTime()
				}
			}
			if c.storage == "sqlite" && mutatablePlainCase == nil {
				mutatablePlainCase = c
			}
		}
		if c.sourceOnly {
			wantSourceOnly++
		} else {
			wantVerified++
		}
	}

	d := testfixture.NewReplayDaemon(t, entries...)
	testfixture.AdvertiseCLIDaemon(t, root, d.BaseURL)

	// 1. audit-sweep --save-full.
	sweepDir := filepath.Join(t.TempDir(), "sweep")
	var stdout, stderr bytes.Buffer
	if err := cli.Run([]string{"audit-sweep", "--root", root, "--out", sweepDir, "--save-full"}, &stdout, &stderr); err != nil {
		t.Fatalf("audit-sweep failed: %v\nstderr:\n%s", err, stderr.String())
	}

	manifestPath := filepath.Join(sweepDir, "manifest.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m cli.SweepManifest
	if err := json.Unmarshal(manifestBytes, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != cli.SweepManifestVersion || !m.Complete || m.Selected != len(cases) || len(m.Sessions) != len(cases) {
		t.Fatalf("unexpected manifest header: version=%d complete=%v selected=%d sessions=%d",
			m.Version, m.Complete, m.Selected, len(m.Sessions))
	}
	wantSummary := cli.SweepReaderSummary{
		SQLite:             wantSQLite,
		Protobuf:           wantProtobuf,
		Verified:           wantVerified,
		VerifiedSourceOnly: wantSourceOnly,
	}
	if m.ReaderSync != wantSummary {
		t.Fatalf("readerSync = %+v, want %+v", m.ReaderSync, wantSummary)
	}
	sweepCorpus := filepath.Join(sweepDir, "corpus")
	for _, c := range cases {
		gotCorpus, err := os.ReadFile(filepath.Join(sweepCorpus, c.id+".trajectory.json"))
		if err != nil {
			t.Fatalf("missing corpus payload for %s: %v", c.id, err)
		}
		if !bytes.Equal(bytes.TrimSpace(gotCorpus), bytes.TrimSpace(c.defJSON)) {
			t.Fatalf("corpus payload mismatch for %s", c.id)
		}
		gotFull, err := os.ReadFile(filepath.Join(sweepDir, "full", c.id+".full.json"))
		if err != nil {
			t.Fatalf("missing full payload for %s: %v", c.id, err)
		}
		if !bytes.Equal(bytes.TrimSpace(gotFull), bytes.TrimSpace(c.fullJSON)) {
			t.Fatalf("full payload mismatch for %s", c.id)
		}
	}

	// 2. audit-qualify --manifest -> PASS.
	stdout.Reset()
	stderr.Reset()
	qualifyArgs := append([]string{"audit-qualify", "--root", root, "--manifest", manifestPath}, ids...)
	if err := cli.Run(qualifyArgs, &stdout, &stderr); err != nil {
		t.Fatalf("audit-qualify --manifest failed: %v\nstdout:\n%s", err, stdout.String())
	}
	for _, c := range cases {
		if c.sourceOnly {
			want := c.id + " VERIFIED WITH SOURCE-ONLY FIELDS (audit-sweep manifest): " + completeness.SourceOnlyReason
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("qualify output missing %q:\n%s", want, stdout.String())
			}
		} else {
			want := c.id + " VERIFIED (audit-sweep manifest)"
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("qualify output missing %q:\n%s", want, stdout.String())
			}
		}
	}

	// 3. Read-only audit_format.sh --corpus-swept replay on Linux when bash and sqlite3 exist.
	t.Run("audit_format.sh read-only replay", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("audit_format.sh replay test runs on Linux")
		}
		if _, err := exec.LookPath("bash"); err != nil {
			t.Skip("bash not on PATH")
		}
		sqlite3Path, err := exec.LookPath("sqlite3")
		if err != nil {
			t.Skip("sqlite3 not on PATH")
		}
		if newestSQLitePath == "" {
			t.Skip("no SQLite case available for audit_format.sh replay")
		}
		runAuditFormatReplay(t, hostGoEnv, origPath, sqlite3Path, agyVer, root, sweepCorpus, newestSQLitePath, ids)
	})

	// 4. Live-sidecar audit-qualify mode after writing verified sidecars via --sync.
	for _, c := range cases {
		stdout.Reset()
		stderr.Reset()
		if err := cli.Run([]string{"--root", root, "--sync", c.id}, &stdout, &stderr); err != nil {
			t.Fatalf("--sync %s failed: %v\nstderr:\n%s", c.id, err, stderr.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	liveArgs := append([]string{"audit-qualify", "--root", root}, ids...)
	if err := cli.Run(liveArgs, &stdout, &stderr); err != nil {
		t.Fatalf("audit-qualify live mode failed: %v\nstdout:\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "live sidecar attestation") {
		t.Errorf("live qualify output missing attestation label:\n%s", stdout.String())
	}

	// 5. Mutate one source DB post-sweep -> audit-qualify --manifest refuses with "rerun audit-sweep".
	if mutatablePlainCase == nil {
		t.Fatal("expected at least one plain SQLite case to mutate")
	}
	mutateDB, err := sql.Open("sqlite", mutatablePlainCase.sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	mutRaw := []byte(fmt.Sprintf(
		`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"post-sweep edit"}}]}`,
		mutatablePlainCase.id,
	))
	msg := testfixture.Message(t, "gemini_coder.Trajectory", mutRaw).ProtoReflect()
	step := msg.Get(msg.Descriptor().Fields().ByName("steps")).List().Get(0).Message()
	var maxIdx int
	if err := mutateDB.QueryRow("SELECT COALESCE(MAX(idx), -1) FROM steps").Scan(&maxIdx); err != nil {
		_ = mutateDB.Close()
		t.Fatal(err)
	}
	testfixture.InsertStep(t, mutateDB, maxIdx+1, step)
	if err := mutateDB.Close(); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	err = cli.Run([]string{"audit-qualify", "--root", root, "--manifest", manifestPath, mutatablePlainCase.id}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("audit-qualify accepted mutated source DB:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "rerun audit-sweep") {
		t.Fatalf("expected 'rerun audit-sweep' diagnostic, got err=%v stdout:\n%s", err, stdout.String())
	}
}

func runAuditFormatReplay(t *testing.T, hostGoEnv []string, origPath, sqlite3Path, agyVer, root, sweepCorpus, newestDB string, ids []string) {
	t.Helper()
	fakeRepo := t.TempDir()
	scriptSrc := filepath.Join("..", "..", "skills", "agy-format-audit", "scripts", "audit_format.sh")
	scriptData, err := os.ReadFile(scriptSrc)
	if err != nil {
		t.Fatal(err)
	}
	scriptDst := filepath.Join(fakeRepo, "skills", "agy-format-audit", "scripts", "audit_format.sh")
	if err := os.MkdirAll(filepath.Dir(scriptDst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptDst, scriptData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "go.mod"), []byte("module auditreplay\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInit := exec.Command("git", "init", "-q")
	gitInit.Dir = fakeRepo
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	// Build the real agy-reader binary once so the go PATH shim copies it instead
	// of rebuilding or recursively running `go test ./...`. Pass the host Go cache
	// settings captured before isolateValidationEnv replaced HOME so go does not
	// populate read-only module files inside t.TempDir().
	prebuilt := filepath.Join(t.TempDir(), "agy-reader")
	buildCmd := exec.Command("go", "build", "-o", prebuilt, filepath.Join("..", ".."))
	buildEnv := make([]string, 0, len(os.Environ())+len(hostGoEnv)+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PATH=") || strings.HasPrefix(kv, "GOPATH=") ||
			strings.HasPrefix(kv, "GOMODCACHE=") || strings.HasPrefix(kv, "GOCACHE=") {
			continue
		}
		buildEnv = append(buildEnv, kv)
	}
	buildEnv = append(buildEnv, "PATH="+origPath)
	buildEnv = append(buildEnv, hostGoEnv...)
	buildCmd.Env = buildEnv
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build prebuilt agy-reader: %v\n%s", err, out)
	}

	// Compute the baseline schema fingerprint using real sqlite3 and the baseline
	// shape fingerprint using cli.Run so COMPATIBILITY.md reflects the fixture.
	sqlOut, err := exec.Command(sqlite3Path, newestDB, "SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name;").Output()
	if err != nil {
		t.Fatalf("sqlite3 schema query: %v", err)
	}
	verOut, err := exec.Command(sqlite3Path, newestDB, "PRAGMA user_version;").Output()
	if err != nil {
		t.Fatalf("sqlite3 user_version query: %v", err)
	}
	sum := sha256.Sum256(append(sqlOut, verOut...))
	schemaFP := "sha256:" + hex.EncodeToString(sum[:])

	var fpOut, fpErr bytes.Buffer
	if err := cli.Run([]string{"shape-fingerprint", sweepCorpus}, &fpOut, &fpErr); err != nil {
		t.Fatalf("shape-fingerprint: %v\nstderr: %s", err, fpErr.String())
	}
	shapeFP := strings.TrimSpace(fpOut.String())

	compatContent := fmt.Sprintf(`# Compatibility

- **agy version:** %s
- **Schema fingerprint:** `+"`%s`"+`
- **Sidecar shape fingerprint:** `+"`%s`"+`
- **Sidecar corpus scope:** `+"`explicit-version-scoped`"+`
`, agyVer, schemaFP, shapeFP)
	compatFile := filepath.Join(fakeRepo, "COMPATIBILITY.md")
	if err := os.WriteFile(compatFile, []byte(compatContent), 0o644); err != nil {
		t.Fatal(err)
	}

	shimBin := filepath.Join(fakeRepo, "bin")
	testfixture.WriteFakeAgy(t, shimBin, agyVer, "")
	goShim := fmt.Sprintf(`#!/usr/bin/env bash
set -eu
case "${1:-}" in
build)
    shift
    output=""
    while [ "$#" -gt 0 ]; do
        if [ "$1" = "-o" ]; then
            output="$2"
            break
        fi
        shift
    done
    test -n "$output"
    cp %q "$output"
    chmod +x "$output"
    ;;
test)
    exit 0
    ;;
*)
    echo "unexpected go shim command: $*" >&2
    exit 1
    ;;
esac
`, prebuilt)
	if err := os.WriteFile(filepath.Join(shimBin, "go"), []byte(goShim), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", scriptDst, "--corpus-swept")
	cmd.Dir = fakeRepo
	overrides := map[string]string{
		"ANTIGRAVITY_CLI_ROOT":     root,
		"AGY_SIDECAR_CORPUS":       sweepCorpus,
		"AGY_QUALIFY_SESSIONS":     strings.Join(ids, ","),
		"AGY_SIDECAR_WAIT_SECONDS": "0",
		"HOME":                     filepath.Join(fakeRepo, "home"),
		"PATH":                     shimBin + string(os.PathListSeparator) + origPath,
		"TMPDIR":                   fakeRepo,
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(key, "AGY_") || strings.HasPrefix(key, "AUDIT_TEST_") ||
			key == "AGENTSVIEW_DIR" || key == "ANTIGRAVITY_DAEMON_URL" || key == "ANTIGRAVITY_CSRF_TOKEN" {
			continue
		}
		if _, replaced := overrides[key]; !replaced {
			env = append(env, item)
		}
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	output := string(out)
	if err != nil {
		t.Fatalf("audit_format.sh --corpus-swept failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"Status: UNCHANGED",
		"Sidecar shape: UNCHANGED",
		"Reader sync: PASS (",
		"Read-only run.",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("audit_format.sh output missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "Recorded to:") {
		t.Errorf("read-only run unexpectedly wrote record:\n%s", output)
	}
	afterCompat, err := os.ReadFile(compatFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterCompat) != compatContent {
		t.Fatalf("read-only audit_format.sh modified COMPATIBILITY.md:\ngot:\n%s\nwant:\n%s", afterCompat, compatContent)
	}
}
