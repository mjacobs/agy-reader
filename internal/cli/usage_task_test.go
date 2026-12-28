package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

// --task=all leaves a task out only when it has nothing to report for the range.
func TestRunUsageTaskAllKeepsWhatIsMissingOrUnassigned(t *testing.T) {
	const (
		parent = "00000000-0000-4000-8000-00000000000a"
		child  = "00000000-0000-4000-8000-00000000000b"
		nested = "00000000-0000-4000-8000-00000000000c"
	)
	// A sidecar with one call at the given time, and extra steps.
	doc := func(id, response, at string, extra ...string) string {
		steps := append([]string{fmt.Sprintf(`{"metadata":{"createdAt":%q}}`, at)}, extra...)
		return fmt.Sprintf(`{"cascadeId":%q,"generatorMetadata":[{"stepIndices":[0],"chatModel":{"usage":{"responseId":%q,"inputTokens":"200000"}}}],"steps":[%s]}`, id, response, strings.Join(steps, ","))
	}
	launched := func(at string) string {
		return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","metadata":{"createdAt":%q},"invokeSubagent":{"results":[{"conversationId":%q}]}}`, at, child)
	}
	const before, inside = "2026-12-01T10:00:00Z", "2026-12-06T10:00:00Z"
	idle := func(step string) string { return doc(parent, "p", before, step) }

	native := func(doc string) string {
		return strings.Replace(doc, `"steps"`, fmt.Sprintf(`"metadata":{"parentConversationId":%q},"steps"`, parent), 1)
	}
	linked := func(doc string) string {
		return strings.Replace(doc, `"steps"`, fmt.Sprintf(`"agyReader":{"parentCascadeId":%q},"steps"`, child), 1)
	}

	for _, tc := range []struct {
		name   string
		files  []string
		listed string // the one task's session, "" for none
		// beside is set when the calls in range are also unassigned in the task
		// of parent, which has none of its own.
		beside  bool
		unlink  string // its unlinked reason
		dups    int
		undated int
	}{
		{name: "saved unlinked child", files: []string{idle(launched(before)), doc(child, "c", inside)}, listed: child, beside: true},
		{name: "child not saved", files: []string{idle(launched(inside))}, listed: parent, unlink: "no readable saved copy"},
		{name: "launch without a time", files: []string{idle(launched(""))}, listed: parent, unlink: "no readable saved copy"},
		{name: "launch before the range", files: []string{idle(launched(before))}},
		{name: "idle unlinked child", files: []string{idle(launched(before)), doc(child, "c", before)}},
		{name: "only a native parent link", files: []string{doc(parent, "p", before), native(doc(child, "c", inside))}, listed: child, beside: true},
		{name: "calls below an idle unlinked child", files: []string{idle(launched(before)), doc(child, "c", before), linked(doc(nested, "n", inside))}, listed: child, beside: true},
		{name: "only a call without a time", files: []string{doc(parent, "p", "")}, listed: parent, undated: 1},
		{name: "only repeats", files: []string{doc(parent, "p", before), doc(child, "p", before)}, listed: child, dups: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "conversations")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for i, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.trajectory.json", i)), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			run := func(format string) string {
				var out, errOut bytes.Buffer
				args := []string{"--root", root, "--since", "2026-12-05", "--until", "2026-12-08", "--task", "all", "--format", format}
				if err := runUsageAt(args, &out, &errOut, time.Now(), time.UTC); err != nil {
					t.Fatalf("%v\n%s", err, errOut.String())
				}
				return out.String()
			}
			var got struct {
				Tasks []struct {
					Session  string `json:"session"`
					Unlinked []struct {
						Reason string `json:"reason"`
					} `json:"unlinked"`
				} `json:"tasks"`
				Duplicates int `json:"duplicateRecords"`
				Undated    int `json:"undatedCalls"`
			}
			if err := json.Unmarshal([]byte(run("json")), &got); err != nil {
				t.Fatal(err)
			}
			text := run("text")
			// A saved child with calls in range is a task itself, beside its
			// idle launcher.
			if tc.beside {
				if len(got.Tasks) != 2 || got.Tasks[0].Session != tc.listed || got.Tasks[1].Session != parent || len(got.Tasks[1].Unlinked) == 0 {
					t.Fatalf("tasks = %+v", got.Tasks)
				}
				for _, want := range []string{"Task " + parent, "launched by " + parent + ": its saved copy has no parent link", "Unassigned, not in the task total: 1 calls  200K uncached input"} {
					if !strings.Contains(text, want) {
						t.Errorf("text lacks %q:\n%s", want, text)
					}
				}
				return
			}
			if tc.listed == "" {
				if len(got.Tasks) != 0 || strings.Contains(text, "\nTask ") {
					t.Fatalf("tasks = %+v\n%s", got.Tasks, text)
				}
				return
			}
			if len(got.Tasks) != 1 || got.Tasks[0].Session != tc.listed || got.Duplicates != tc.dups || got.Undated != tc.undated {
				t.Fatalf("json = %+v", got)
			}
			if !strings.Contains(text, "\nTask "+tc.listed+"\n") {
				t.Errorf("text lacks the task:\n%s", text)
			}
			if tc.unlink != "" && (len(got.Tasks[0].Unlinked) != 1 || got.Tasks[0].Unlinked[0].Reason != tc.unlink || !strings.Contains(text, tc.unlink)) {
				t.Errorf("unlinked = %+v\n%s", got.Tasks[0].Unlinked, text)
			}
			if tc.dups > 0 && !strings.Contains(text, "repeats counted in "+parent) {
				t.Errorf("text lacks where the repeat is counted:\n%s", text)
			}
		})
	}
}

// The line for the tasks that --top leaves out says when they have unassigned
// calls (agy-reader#k2c8).
func TestRunUsageTaskTopNamesFoldedUnassigned(t *testing.T) {
	const (
		parent = "00000000-0000-4000-8000-00000000000a"
		child  = "00000000-0000-4000-8000-00000000000b"
	)
	const call = `"generatorMetadata":[{"stepIndices":[0],"chatModel":{"usage":{"responseId":"c","inputTokens":"20"}}}],`
	doc := func(id, calls, launch string) string {
		return fmt.Sprintf(`{"cascadeId":%q,%s"steps":[{"metadata":{"createdAt":"2026-12-06T10:00:00Z"}}%s]}`, id, calls, launch)
	}
	launch := fmt.Sprintf(`,{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":%q}]}}`, child)
	for _, tc := range []struct{ name, launch, top, want string }{
		{"unassigned", launch, "1", "(1 more tasks, 1 with unassigned calls; --top=0 lists all)"},
		{"no unassigned", `,{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"00000000-0000-4000-8000-00000000000d"}]}}`, "1", "(1 more tasks)"},
		{"all listed", launch, "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "conversations")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{"p": doc(parent, "", tc.launch), "c": doc(child, call, "")} {
				if err := os.WriteFile(filepath.Join(dir, name+".trajectory.json"), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var out, errOut bytes.Buffer
			if err := runUsageAt([]string{"--root", root, "--since", "2026-12-05", "--until", "2026-12-08", "--task=all", "--top", tc.top}, &out, &errOut, time.Now(), time.UTC); err != nil {
				t.Fatalf("%v\n%s", err, errOut.String())
			}
			text := out.String()
			if tc.want == "" {
				if strings.Contains(text, "more tasks") || !strings.Contains(text, "Task "+parent) {
					t.Errorf("not every task is listed:\n%s", text)
				}
			} else if !strings.Contains(text, "\n"+tc.want+"\n") {
				t.Errorf("text lacks %q:\n%s", tc.want, text)
			}
		})
	}
}
