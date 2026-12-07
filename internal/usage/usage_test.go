package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// retrySidecar records three model calls. The first was retried: its
// chatModel.usage is the sum of its two attempts, and retryInfos repeats
// each attempt's usage, one of them under the same response id. The third
// call has no generated step with a time.
const retrySidecar = `{
  "cascadeId": "session-a",
  "generatorMetadata": [
    {"stepIndices": [1, 2], "chatModel": {
      "modelDisplayName": "Model X (High)",
      "usage": {"model": "M1", "responseId": "resp-1", "inputTokens": "150000", "cacheReadTokens": "1000", "outputTokens": "30"},
      "retryInfos": [
        {"error": "overloaded", "usage": {"model": "M1", "responseId": "resp-1", "inputTokens": "50000", "cacheReadTokens": "400", "outputTokens": "10"}},
        {"usage": {"model": "M1", "responseId": "resp-1b", "inputTokens": "100000", "cacheReadTokens": "600", "outputTokens": "20"}}
      ]}},
    {"stepIndices": [3], "chatModel": {
      "model": "M2",
      "usage": {"model": "M2", "responseId": "resp-2", "inputTokens": 200, "cacheReadTokens": 9800, "outputTokens": 5}}},
    {"stepIndices": [9], "chatModel": {
      "usage": {"model": "M2", "responseId": "resp-3", "inputTokens": "1"}}},
    {"stepIndices": [3], "chatModel": {"usage": {"model": "M2"}}}
  ],
  "steps": [
    {"metadata": {"createdAt": "2026-12-05T21:00:00Z"}},
    {"metadata": {"createdAt": "2026-12-05T22:10:00.5Z"}},
    {"metadata": {"createdAt": "2026-12-05T22:09:00Z"}},
    {"metadata": {"createdAt": "2026-12-06T09:00:00Z"}}
  ]
}`

// copySidecar is a restored copy of session-a holding resp-2 again, plus one
// call of its own.
const copySidecar = `{
  "cascadeId": "session-b",
  "generatorMetadata": [
    {"stepIndices": [0], "chatModel": {"usage": {"model": "M2", "responseId": "resp-2", "inputTokens": "200", "cacheReadTokens": "9800", "outputTokens": "5"}}},
    {"stepIndices": [1], "chatModel": {"usage": {"model": "M2", "responseId": "resp-4", "inputTokens": "10", "cacheReadTokens": "90", "outputTokens": "1"}}}
  ],
  "steps": [
    {"metadata": {"createdAt": "2026-12-06T09:00:00Z"}},
    {"metadata": {"createdAt": "2026-12-07T01:00:00Z"}}
  ]
}`

func writeRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestParseSidecarCountsRetriedCallOnce(t *testing.T) {
	calls, undated, err := ParseSidecar([]byte(retrySidecar))
	if err != nil {
		t.Fatal(err)
	}
	if undated != 1 {
		t.Errorf("undated = %d, want 1", undated)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2 (retry attempts must not count as calls): %+v", len(calls), calls)
	}
	c := calls[0]
	if c.ResponseID != "resp-1" || c.Uncached != 150000 || c.Cached != 1000 || c.Output != 30 {
		t.Errorf("retried call = %+v, want the summed chatModel.usage only", c)
	}
	if want := time.Date(2026, 12, 5, 22, 9, 0, 0, time.UTC); !c.Time.Equal(want) {
		t.Errorf("time = %v, want earliest generated step %v", c.Time, want)
	}
	if c.Model != "Model X (High)" || c.Session != "session-a" {
		t.Errorf("model/session = %q/%q", c.Model, c.Session)
	}
	if calls[1].Model != "M2" || calls[1].Uncached != 200 {
		t.Errorf("numeric counts or model fallback wrong: %+v", calls[1])
	}
}

func TestScanRootsDedupesAcrossSidecars(t *testing.T) {
	root := writeRoot(t, map[string]string{
		"aaaa.trajectory.json": retrySidecar,
		"bbbb.trajectory.json": copySidecar,
		"cccc.trajectory.json": "{not json",
		"aaaa.db":              "ignored",
	})
	missing := filepath.Join(t.TempDir(), "absent")
	scan, err := ScanRoots([]string{root, missing}, false)
	if err != nil {
		t.Fatal(err)
	}
	if scan.Sidecars != 2 || len(scan.Unreadable) != 1 {
		t.Errorf("sidecars = %d, unreadable = %v", scan.Sidecars, scan.Unreadable)
	}
	if scan.Duplicates != 1 || scan.Undated != 1 {
		t.Errorf("duplicates = %d, undated = %d, want 1, 1", scan.Duplicates, scan.Undated)
	}
	var ids []string
	for _, c := range scan.Calls {
		ids = append(ids, c.ResponseID)
	}
	if got := len(ids); got != 3 {
		t.Fatalf("calls = %v, want resp-1, resp-2, resp-4", ids)
	}
	if scan.Calls[1].ResponseID != "resp-2" || scan.Calls[1].Session != "session-a" {
		t.Errorf("duplicate kept from %q, want the first sidecar in path order", scan.Calls[1].Session)
	}
}

func TestBuildGroupsWithinRange(t *testing.T) {
	root := writeRoot(t, map[string]string{
		"aaaa.trajectory.json": retrySidecar,
		"bbbb.trajectory.json": copySidecar,
	})
	scan, err := ScanRoots([]string{root}, false)
	if err != nil {
		t.Fatal(err)
	}
	pst := time.FixedZone("PST", -8*3600)
	since := time.Date(2026, 12, 5, 14, 0, 0, 0, pst)
	until := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC) // drops resp-4
	r := Build(scan.Calls, since, until, pst, 100_000)

	want := Totals{Calls: 2, Uncached: 150200, Cached: 10800, Output: 35}
	if r.Total != want {
		t.Errorf("total = %+v, want %+v", r.Total, want)
	}
	// 22:09Z is 14:09 PST on the 5th; 09:00Z on the 6th is 01:00 PST.
	if len(r.ByDay) != 2 || r.ByDay[0].Key != "2026-12-05" || r.ByDay[1].Key != "2026-12-06" {
		t.Errorf("by day = %+v", r.ByDay)
	}
	if len(r.ByModel) != 2 || r.ByModel[0].Key != "Model X (High)" {
		t.Errorf("by model = %+v, want largest first", r.ByModel)
	}
	if len(r.BySession) != 1 || r.BySession[0].Calls != 2 {
		t.Errorf("by session = %+v", r.BySession)
	}
	if len(r.LargeInput) != 1 || r.LargeInput[0].ResponseID != "resp-1" {
		t.Errorf("large input = %+v", r.LargeInput)
	}
	if got := r.Total.CacheHitRate(); got < 0.0670 || got > 0.0672 {
		t.Errorf("cache hit = %v", got)
	}

	open := Build(scan.Calls, time.Time{}, time.Time{}, time.UTC, 0)
	if open.Total.Calls != 3 || open.LargeInput != nil {
		t.Errorf("open range = %+v", open.Total)
	}
}

func TestParseSidecarKeepsCallsWithNumericModel(t *testing.T) {
	doc := strings.Replace(retrySidecar, `"modelDisplayName": "Model X (High)",`, `"modelDisplayName": "Model X (High)", "model": 312,`, 1)
	doc = strings.Replace(doc, `"model": "M2",
      "usage"`, `"model": 7,
      "usage"`, 1)
	calls, _, err := ParseSidecar([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0].Model != "Model X (High)" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestScanRootsSkipsUnreadableStoreWhenAsked(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-000 directories")
	}
	good := writeRoot(t, map[string]string{"aaaa.trajectory.json": retrySidecar})
	bad := writeRoot(t, nil)
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o755) })

	if _, err := ScanRoots([]string{good, bad}, false); err == nil {
		t.Error("unreadable root accepted without skipUnreadable")
	}
	scan, err := ScanRoots([]string{good, bad}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Calls) != 2 || len(scan.SkippedRoots) != 2 {
		t.Errorf("calls = %d, skipped = %v", len(scan.Calls), scan.SkippedRoots)
	}
}

func TestScanRootsFailsWhenNoStoreIsReadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-000 directories")
	}
	bad := writeRoot(t, map[string]string{"aaaa.trajectory.json": retrySidecar})
	dir := filepath.Join(bad, "conversations")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := ScanRoots([]string{bad}, true); err == nil {
		t.Error("a scan that read no store reported success")
	}
}

func TestScanRootsRefusesNonStringResponseID(t *testing.T) {
	good := `{"cascadeId":"s","generatorMetadata":[{"stepIndices":[0],"chatModel":{"usage":{"responseId":"{\"id\":7}","inputTokens":"80"}}}],"steps":[{"metadata":{"createdAt":"2026-12-06T09:00:00Z"}}]}`
	odd := strings.Replace(good, `"{\"id\":7}"`, `{ "id": 7 }`, 1)
	root := writeRoot(t, map[string]string{"a.trajectory.json": good, "b.trajectory.json": odd})
	scan, err := ScanRoots([]string{root}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Calls) != 1 || scan.Calls[0].Uncached != 80 || len(scan.Unreadable) != 1 || scan.Duplicates != 0 {
		t.Errorf("calls = %+v, unreadable = %v, duplicates = %d", scan.Calls, scan.Unreadable, scan.Duplicates)
	}
}

func TestScanRootsFailsOnlyWhenNothingWasRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-000 directories")
	}
	lock := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	// A readable sidecar beside an unreadable implicit/: report with a warning.
	good := writeRoot(t, map[string]string{"a.trajectory.json": retrySidecar})
	lock(filepath.Join(good, "implicit"))
	scan, err := ScanRoots([]string{good}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Calls) != 2 || len(scan.SkippedRoots) != 1 {
		t.Errorf("calls = %d, skipped = %v", len(scan.Calls), scan.SkippedRoots)
	}
	// An empty store beside an unreadable one: nothing was read, so fail.
	empty := t.TempDir()
	bad := writeRoot(t, nil)
	lock(filepath.Join(bad, "conversations"))
	if _, err := ScanRoots([]string{empty, bad}, true); err == nil {
		t.Error("a scan that read no sidecar past an unreadable store reported success")
	}
	// No problems and no sidecars: an honest empty report.
	if _, err := ScanRoots([]string{t.TempDir()}, true); err != nil {
		t.Errorf("empty install: %v", err)
	}
}

func TestParseSidecarRefusesTokensWithoutResponseID(t *testing.T) {
	doc := `{"generatorMetadata":[{"stepIndices":[0],"chatModel":{"usage":{"responseId":null,"inputTokens":"80"}}}],"steps":[{"metadata":{"createdAt":"2026-12-06T09:00:00Z"}}]}`
	if _, _, err := ParseSidecar([]byte(doc)); err == nil {
		t.Error("token counts without a response id accepted")
	}
}

func TestParseSidecarIgnoresObjectModelLabel(t *testing.T) {
	doc := `{"generatorMetadata":[{"stepIndices":[0],"chatModel":{"model":{"name":"X"},"usage":{"responseId":"r","inputTokens":"80"}}}],"steps":[{"metadata":{"createdAt":"2026-12-06T09:00:00Z"}}]}`
	calls, _, err := ParseSidecar([]byte(doc))
	if err != nil || len(calls) != 1 || calls[0].Model != "unknown" {
		t.Errorf("calls = %+v, err = %v", calls, err)
	}
}

func TestScanRootsFailsWhenNoSidecarOpens(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-000 files")
	}
	root := writeRoot(t, map[string]string{"a.trajectory.json": retrySidecar})
	file := filepath.Join(root, "conversations", "a.trajectory.json")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanRoots([]string{root}, true); err == nil {
		t.Error("a scan that opened no sidecar reported success")
	}
}
