package completeness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func workflow1526Pair(t *testing.T) (string, string) {
	t.Helper()
	read := func(kind string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "workflow1526", "background."+kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return read("full"), read("default")
}

func TestWorkflow1526BackgroundWorkflow(t *testing.T) {
	raw, shown := workflow1526Pair(t)
	path := filepath.Join(t.TempDir(), "source.db")
	db := testfixture.Source(t, path, []byte(raw))
	testfixture.Exec(t, db, "UPDATE steps SET render_info=NULL,permissions=NULL")
	s, err := ReadSnapshot(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, shown, Verified)
	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(offline), Verified)
	require1216(t, s, replace1216(t, raw, "call-fixture", "call-changed"), shown, Incomplete)
	require1216(t, s, raw, replace1216(t, shown, "/task-14", "/task-15"), Incomplete)
	require1216(t, s, raw, replace1216(t, shown, "Duration: 12s", "Duration: 13s"), Incomplete)
}

// taskID1526 sets the task ID and a log link that matches it.
func taskID1526(s map[string]any, conversation, index string) {
	task := s["taskDetails"].(map[string]any)
	task["id"] = conversation + "/task-" + index
	task["logUri"] = "file:///fixture/brain/" + conversation + "/.system_generated/tasks/task-" + index + ".log"
}

// A different well-formed ID with its matching log passes, so the refusals
// below come from the ID itself.
func TestWorkflow1526AcceptsAnotherConsistentTask(t *testing.T) {
	raw, shown := workflow1526Pair(t)
	change := func(s map[string]any) { taskID1526(s, "00000000-0000-4000-8000-0000000000aa", "7") }
	raw, shown = mutateJSON158(t, raw, change), mutateJSON158(t, shown, change)
	require1216(t, snapshot1216(t, raw), raw, shown, Verified)
}

func TestWorkflow1526RejectsUnqualifiedShapes(t *testing.T) {
	task := func(s map[string]any) map[string]any { return s["taskDetails"].(map[string]any) }
	for _, tc := range []struct {
		name   string
		change func(map[string]any)
	}{
		{"no task", func(s map[string]any) { delete(s, "taskDetails") }},
		{"timestamps with task", func(s map[string]any) {
			r := result159(s)
			r["result"] = "Created At: 2026-12-07T23:12:00-08:00\nCompleted At: 2026-12-07T23:12:12-08:00\n" +
				r["result"].(string)[len("Duration: 12s\n"):]
		}},
		{"no duration", func(s map[string]any) { r := result159(s); r["result"] = r["result"].(string)[len("Duration: 12s\n"):] }},
		{"bad duration", func(s map[string]any) {
			r := result159(s)
			r["result"] = "Duration: soon" + r["result"].(string)[len("Duration: 12s"):]
		}},
		{"negative duration", func(s map[string]any) {
			r := result159(s)
			r["result"] = "Duration: -12s" + r["result"].(string)[len("Duration: 12s"):]
		}},
		{"empty duration", func(s map[string]any) {
			r := result159(s)
			r["result"] = "Duration: " + r["result"].(string)[len("Duration: 12s"):]
		}},
		{"daemon task", func(s map[string]any) { task(s)["isDaemon"] = true }},
		{"task progress", func(s map[string]any) { task(s)["progress"] = "half" }},
		{"other title", func(s map[string]any) { task(s)["title"] = "Other" }},
		{"other description", func(s map[string]any) { task(s)["description"] = "Other" }},
		{"no background time", func(s map[string]any) { delete(task(s), "movedToBackgroundAt") }},
		{"plain task ID", func(s map[string]any) { task(s)["id"] = "task-14" }},
		// These keep the log link consistent with the ID, so only the ID check refuses them.
		{"task ID without a conversation", func(s map[string]any) { taskID1526(s, "not-a-conversation", "14") }},
		{"task ID with a short conversation", func(s map[string]any) { taskID1526(s, "00000000-0000-4000-8000-00000000001", "14") }},
		{"padded task index", func(s map[string]any) { taskID1526(s, "00000000-0000-4000-8000-000000000001", "014") }},
		{"relative log", func(s map[string]any) { task(s)["logUri"] = "task-14.log" }},
		{"log with NUL", func(s map[string]any) {
			task(s)["logUri"] = "file:///fixture/brain/00000000-0000-4000-8000-000000000001/.system_generated/tasks/task-14\x00.log"
		}},
		{"log of another task", func(s map[string]any) {
			task(s)["logUri"] = "file:///fixture/brain/00000000-0000-4000-8000-000000000001/.system_generated/tasks/task-15.log"
		}},
		{"log of another conversation", func(s map[string]any) {
			task(s)["logUri"] = "file:///fixture/brain/00000000-0000-4000-8000-000000000002/.system_generated/tasks/task-14.log"
		}},
		{"log with dot segment", func(s map[string]any) {
			task(s)["logUri"] = "file:///fixture/../brain/00000000-0000-4000-8000-000000000001/.system_generated/tasks/task-14.log"
		}},
		{"no output URI", func(s map[string]any) { delete(result159(s), "fullOutputUri") }},
		{"outer permission", func(s map[string]any) { s["permissions"] = map[string]any{} }},
		{"canceled", func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_CANCELED" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, shown := workflow1526Pair(t)
			bad := mutateJSON158(t, raw, tc.change)
			require1216(t, snapshot1216(t, bad), bad, shown, Unknown)
		})
	}
}
