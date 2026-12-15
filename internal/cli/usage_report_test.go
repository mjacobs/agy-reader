package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const usageFixture = `{
  "cascadeId": "11111111-2222-3333-4444-555555555555",
  "generatorMetadata": [
    {"stepIndices": [0], "chatModel": {"modelDisplayName": "Model X",
      "usage": {"responseId": "r1", "inputTokens": "120000", "cacheReadTokens": "0", "outputTokens": "10"},
      "retryInfos": [{"usage": {"responseId": "r1", "inputTokens": "120000", "outputTokens": "10"}}]}},
    {"stepIndices": [1], "chatModel": {"modelDisplayName": "Model X",
      "usage": {"responseId": "r2", "inputTokens": "1000", "cacheReadTokens": "119000", "outputTokens": "20"}}}
  ],
  "steps": [
    {"metadata": {"createdAt": "2026-12-05T23:00:00Z"}},
    {"metadata": {"createdAt": "2026-12-06T23:00:00Z"}}
  ]
}`

func usageRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "11111111-2222-3333-4444-555555555555.trajectory.json"), []byte(usageFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRunUsageText(t *testing.T) {
	root := usageRoot(t)
	var out, errOut bytes.Buffer
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if err := runUsageAt([]string{"--root", root, "--since", "2026-12-05", "--utc"}, &out, &errOut, now, time.Local); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"2 calls  121K uncached input  119K cached input  30 output  49.6% cache hit",
		"By day (UTC)",
		"2026-12-05      1",
		"Calls with at least 100K uncached input: 1",
		"11111111-2222-3333-4444-555555555555",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestRunUsageJSONRange(t *testing.T) {
	root := usageRoot(t)
	var out, errOut bytes.Buffer
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if err := runUsageAt([]string{"--root", root, "--since", "36h", "--format", "json"}, &out, &errOut, now, time.UTC); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	var got struct {
		Total struct {
			Calls    int   `json:"calls"`
			Uncached int64 `json:"uncachedInput"`
		} `json:"total"`
		Sidecars int `json:"sidecars"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// 36h before now is 2026-12-05T12:00Z, so both calls are in range.
	if got.Total.Calls != 2 || got.Total.Uncached != 121000 || got.Sidecars != 1 {
		t.Errorf("total = %+v sidecars = %d", got.Total, got.Sidecars)
	}

	out.Reset()
	if err := runUsageAt([]string{"--root", root, "--since", "2026-12-06T00:00Z", "--format", "json"}, &out, &errOut, now, time.UTC); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total.Calls != 1 || got.Total.Uncached != 1000 {
		t.Errorf("since the 6th: total = %+v", got.Total)
	}
}

func TestParseUsageTime(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	pst := time.FixedZone("PST", -8*3600)
	cases := map[string]time.Time{
		"":                       {},
		"7d":                     now.AddDate(0, 0, -7),
		"90m":                    now.Add(-90 * time.Minute),
		"2026-12-05":             time.Date(2026, 12, 5, 0, 0, 0, 0, pst),
		"2026-12-05T14:00":       time.Date(2026, 12, 5, 14, 0, 0, 0, pst),
		"2026-12-05T14:00-08:00": time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC),
		"2026-12-06T18:53:45.1Z": time.Date(2026, 12, 6, 18, 53, 45, 100_000_000, time.UTC),
	}
	for in, want := range cases {
		got, err := parseUsageTime(in, now, pst)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseUsageTime(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"yesterday", "-3d", "-1h"} {
		if _, err := parseUsageTime(bad, now, pst); err == nil {
			t.Errorf("parseUsageTime(%q) accepted", bad)
		}
	}
}

func TestRunUsageRejectsEmptyRange(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runUsageAt([]string{"--root", t.TempDir(), "--since", "2026-12-06", "--until", "2026-12-05"}, &out, &errOut, time.Now(), time.UTC)
	if err == nil || !strings.Contains(err.Error(), "not before") {
		t.Errorf("err = %v", err)
	}
}

func TestRunUsageEndsNowAndReportsUTC(t *testing.T) {
	root := usageRoot(t)
	var out, errOut bytes.Buffer
	// The second fixture call (23:00Z on the 6th) is after now.
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	args := []string{"--root", root, "--since", "2026-12-05T14:00-08:00", "--utc", "--format", "json"}
	if err := runUsageAt(args, &out, &errOut, now, time.Local); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Since string `json:"since"`
		Until string `json:"until"`
		Total struct {
			Calls int `json:"calls"`
		} `json:"total"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total.Calls != 1 || got.Since != "2026-12-05T22:00:00Z" || got.Until != "2026-12-06T12:00:00Z" {
		t.Errorf("got %+v", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestRunUsageReportsWriteFailure(t *testing.T) {
	var errOut bytes.Buffer
	err := runUsageAt([]string{"--root", t.TempDir()}, failingWriter{}, &errOut, time.Now(), time.UTC)
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Errorf("err = %v", err)
	}
}

func TestRunUsageRejectsMissingNamedRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	var out, errOut bytes.Buffer
	if err := runUsageAt([]string{"--root", missing}, &out, &errOut, time.Now(), time.UTC); err == nil {
		t.Error("missing --root accepted")
	}
	t.Setenv("ANTIGRAVITY_CLI_ROOT", missing)
	if err := runUsageAt(nil, &out, &errOut, time.Now(), time.UTC); err == nil {
		t.Error("missing ANTIGRAVITY_CLI_ROOT accepted")
	}
}

// The check of a named root and the scan read the same folder, the one the
// operating system opens (agy-reader#cysh).
func TestRunUsageReadsTheFolderTheRootOpens(t *testing.T) {
	base := t.TempDir()
	store := usageRoot(t)
	releases := filepath.Join(base, "deploy", "releases")
	if err := os.MkdirAll(releases, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(store, filepath.Join(base, "deploy", "store")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(releases, filepath.Join(base, "current")); err != nil {
		t.Fatal(err)
	}
	// current/.. opens base/deploy, which has the store; as text it is base,
	// which has none.
	t.Setenv("ANTIGRAVITY_CLI_ROOT", filepath.Join(base, "current")+"/../store")
	var out, errOut bytes.Buffer
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if err := runUsageAt([]string{"--since", "2026-12-05", "--format", "json"}, &out, &errOut, now, time.UTC); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), `"calls": 2`) {
		t.Errorf("output:\n%s", out.String())
	}
}

// agy-reader#7ypn: on a T3 Code-only home whose providers directory cannot be
// listed, usage must not report zero calls as a success.
func TestRunUsageFailsWhenProvidersDirHidesOnlyStore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists mode-000 directories")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	providers := filepath.Join(home, ".t3", "userdata", "providers", "antigravity")
	store := filepath.Join(providers, "abcd", "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(store, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "conversations", "11111111-2222-3333-4444-555555555555.trajectory.json"), []byte(usageFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(providers, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(providers, 0o755) })

	var out, errOut bytes.Buffer
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	err := runUsageAt([]string{"--since", "2026-12-05", "--format", "json"}, &out, &errOut, now, time.UTC)
	if err == nil || !strings.Contains(err.Error(), providers) {
		t.Fatalf("err = %v, want a failure naming %s; stdout:\n%s", err, providers, out.String())
	}
	if !strings.Contains(errOut.String(), "cannot search for stores in "+providers) {
		t.Errorf("stderr lacks the warning:\n%s", errOut.String())
	}

	// With a readable CLI store beside it, the report succeeds and warns.
	cliConv := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(cliConv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliConv, "11111111-2222-3333-4444-555555555555.trajectory.json"), []byte(usageFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if err := runUsageAt([]string{"--since", "2026-12-05", "--format", "json"}, &out, &errOut, now, time.UTC); err != nil {
		t.Fatalf("with a readable CLI store: %v", err)
	}
	if !strings.Contains(errOut.String(), "cannot search for stores in "+providers) {
		t.Errorf("stderr lacks the warning:\n%s", errOut.String())
	}
}

func TestListWarnsWhenProvidersDirCannotBeSearched(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists mode-000 directories")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli", "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	providers := filepath.Join(home, ".t3", "userdata", "providers", "antigravity")
	if err := os.MkdirAll(providers, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(providers, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(providers, 0o755) })
	var out, errOut bytes.Buffer
	if err := Run([]string{"--list"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "cannot search for stores in "+providers) {
		t.Errorf("stderr lacks the warning:\n%s", errOut.String())
	}
}

func TestDoctorReportsProvidersDirThatCannotBeSearched(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists mode-000 directories")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	providers := filepath.Join(home, ".t3", "userdata", "providers", "antigravity")
	if err := os.MkdirAll(providers, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(providers, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(providers, 0o755) })
	cliConv := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(cliConv, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // no agy, no daemon probes
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	roots, problems, err := ResolveRootsWithProblems(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 {
		t.Fatalf("problems = %v", problems)
	}
	var out bytes.Buffer
	if code := runDoctor(&out, roots, problems, false); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	got := out.String()
	if !strings.Contains(got, "Stores that could not be searched") || !strings.Contains(got, providers) {
		t.Errorf("doctor output lacks the providers problem:\n%s", got)
	}
	if strings.Contains(got, "healthy") || strings.Index(got, providers) > strings.LastIndex(got, "exit 1") {
		t.Errorf("exit line must say exit 1 and follow the problem:\n%s", got)
	}
}
