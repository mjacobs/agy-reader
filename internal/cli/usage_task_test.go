package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRunUsageTaskView(t *testing.T) {
	root := usageRoot(t)
	const id = "11111111-2222-3333-4444-555555555555"
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	run := func(args ...string) string {
		var out, errOut bytes.Buffer
		args = append([]string{"--root", root, "--since", "2026-12-05", "--utc"}, args...)
		if err := runUsageAt(args, &out, &errOut, now, time.UTC); err != nil {
			t.Fatalf("%v\n%s", err, errOut.String())
		}
		return out.String()
	}
	text := run("--task", id)
	for _, want := range []string{
		"Task " + id,
		"Task total: 2 calls  121K uncached input  119K cached input  30 output  49.6% cache hit",
		"Repeated call records (counted once): 0",
		"Calls without a time (not counted): 0",
		"By model, Model X: 2 calls",
		"session " + id,
		"steps 1, Model X",
		"cache hit 0.0%; previous call: none saved; next call: 2026-12-06 23:00:00",
		"steps 2, cache hit 99.2%",
		"Recorded retries: 0",
		"Files read more than once in a session: 0",
		"Unlinked subagent sessions: 0",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	var got struct {
		Task  string `json:"task"`
		Total struct {
			Calls int     `json:"calls"`
			Rate  float64 `json:"cacheHitRate"`
		} `json:"total"`
		Tasks []struct {
			LargeCalls []struct {
				Session string `json:"session"`
				Steps   []int  `json:"steps"`
			} `json:"largeCalls"`
		} `json:"tasks"`
		Sidecars int `json:"sidecars"`
	}
	if err := json.Unmarshal([]byte(run("--task", "all", "--format", "json")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Task != "all" || got.Total.Calls != 2 || got.Sidecars != 1 || len(got.Tasks) != 1 || len(got.Tasks[0].LargeCalls) != 1 || got.Tasks[0].LargeCalls[0].Steps[0] != 1 {
		t.Errorf("json = %+v", got)
	}
	// Without the option the report has none of the view's fields.
	if plain := run("--format", "json"); strings.Contains(plain, `"tasks"`) || strings.Contains(plain, `"steps"`) || strings.Contains(plain, `"Attempts"`) {
		t.Errorf("report changed:\n%s", plain)
	}
	for _, bad := range []string{"--task=", "--task=nowhere"} {
		var out, errOut bytes.Buffer
		if err := runUsageAt([]string{"--root", root, bad}, &out, &errOut, now, time.UTC); err == nil || out.Len() != 0 {
			t.Errorf("%s: err = %v, out = %s", bad, err, out.String())
		}
	}
}
