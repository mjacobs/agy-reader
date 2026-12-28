package usage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	idParent  = "00000000-0000-4000-8000-000000000001"
	idChild   = "00000000-0000-4000-8000-000000000002"
	idGrand   = "00000000-0000-4000-8000-000000000003"
	idNoStamp = "00000000-0000-4000-8000-000000000004"
	idGone    = "00000000-0000-4000-8000-000000000005"
	idLoopA   = "00000000-0000-4000-8000-000000000006"
	idLoopB   = "00000000-0000-4000-8000-000000000007"
	idOrphan  = "00000000-0000-4000-8000-000000000008"
	idNoSave  = "00000000-0000-4000-8000-000000000009"
)

// taskCall is one call at minute m, generating step m.
type taskCall struct {
	id               string
	m                int
	uncached, cached int
}

// taskDoc builds a sidecar with ten steps, one a minute, and the given
// calls, parent stamp and extra steps (appended from step 11).
func taskDoc(id, parent string, calls []taskCall, extra ...string) string {
	var meta, steps []string
	for _, c := range calls {
		meta = append(meta, fmt.Sprintf(`{"stepIndices":[%d],"chatModel":{"usage":{"model":"M","responseId":%q,"inputTokens":"%d","cacheReadTokens":"%d","outputTokens":"1"}}}`, c.m, c.id, c.uncached, c.cached))
	}
	for i := range 10 {
		steps = append(steps, fmt.Sprintf(`{"metadata":{"createdAt":"2026-12-05T10:%02d:00Z"}}`, i))
	}
	steps = append(steps, extra...)
	stamp := ""
	if parent != "" {
		stamp = fmt.Sprintf(`"agyReader":{"parentCascadeId":%q},`, parent)
	}
	return fmt.Sprintf(`{"cascadeId":%q,%s"generatorMetadata":[%s],"steps":[%s]}`, id, stamp, strings.Join(meta, ","), strings.Join(steps, ","))
}

func launchStep(ids ...string) string {
	var results []string
	for _, id := range ids {
		results = append(results, fmt.Sprintf(`{"conversationId":%q}`, id))
	}
	return `{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","metadata":{"createdAt":"2026-12-05T10:20:00Z"},"invokeSubagent":{"results":[` + strings.Join(results, ",") + `]}}`
}

func readStep(path, status, at string) string {
	return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_%s","metadata":{"createdAt":%q},"viewFile":{"absolutePathUri":%q}}`, status, at, path)
}

func buildTasks(t *testing.T, files map[string]string, task string, since, until time.Time) (TaskReport, TaskScan) {
	t.Helper()
	named := map[string]string{}
	for name, body := range files {
		named[name+".trajectory.json"] = body
	}
	root := writeRoot(t, named)
	scan, err := ScanTasks([]string{root}, false)
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildTasks(scan, task, since, until, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	return r, scan
}

func taskNamed(t *testing.T, r TaskReport, id string) Task {
	t.Helper()
	for _, task := range r.Tasks {
		if task.Session == id {
			return task
		}
	}
	t.Fatalf("no task %s in %+v", id, r.Tasks)
	return Task{}
}

func TestTaskViewCountsRetriedCallOnce(t *testing.T) {
	r, _ := buildTasks(t, map[string]string{"aaaa": retrySidecar}, "session-a", time.Time{}, time.Time{})
	task := r.Tasks[0]
	if len(task.LargeCalls) != 1 {
		t.Fatalf("large calls = %+v", task.LargeCalls)
	}
	c := task.LargeCalls[0]
	if c.Session != "session-a" || c.Uncached != 150000 || !reflect.DeepEqual(c.Steps, []int{2, 3}) {
		t.Errorf("large call = %+v, want session-a, 150000, steps 2 and 3", c)
	}
	if task.Total.Calls != 2 || task.Total.Uncached != 150200 || r.Undated != 1 {
		t.Errorf("total = %+v, undated %d", task.Total, r.Undated)
	}
	if len(task.Retries) != 1 || task.Retries[0].Attempts != 2 || task.Retries[0].Failed != 1 || !reflect.DeepEqual(task.Retries[0].Steps, []int{2, 3}) {
		t.Errorf("retries = %+v", task.Retries)
	}
}

func TestTaskViewSeparatesDuplicateAndUndated(t *testing.T) {
	since := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	r, _ := buildTasks(t, map[string]string{"aaaa": retrySidecar, "bbbb": copySidecar}, AllTasks, since, until)
	if r.Total.Calls != 3 || r.Duplicates != 1 || r.Undated != 1 {
		t.Errorf("calls %d, duplicates %d, undated %d, want 3, 1, 1", r.Total.Calls, r.Duplicates, r.Undated)
	}
	b := taskNamed(t, r, "session-b").Sessions[0]
	if b.Total.Calls != 1 || b.Duplicates != 1 || !reflect.DeepEqual(b.DuplicatesCountedIn, []string{"session-a"}) {
		t.Errorf("session-b = %+v", b)
	}
	if a := taskNamed(t, r, "session-a").Sessions[0]; a.Total.Calls != 2 || a.Undated != 1 {
		t.Errorf("session-a = %+v", a)
	}
}

func taskTree() map[string]string {
	return map[string]string{
		"parent": taskDoc(idParent, "", []taskCall{{"p1", 1, 100, 0}, {"shared", 2, 10, 0}},
			launchStep(idChild, idNoStamp, idNoSave)),
		// The child repeats the parent's response "shared".
		"child":   taskDoc(idChild, idParent, []taskCall{{"shared", 2, 10, 0}, {"c1", 3, 20, 0}}),
		"grand":   taskDoc(idGrand, idChild, []taskCall{{"g1", 4, 30, 0}}),
		"nostamp": taskDoc(idNoStamp, "", []taskCall{{"n1", 5, 40, 0}}),
		"loopa":   taskDoc(idLoopA, idLoopB, []taskCall{{"a1", 6, 50, 0}}),
		"loopb":   taskDoc(idLoopB, idLoopA, []taskCall{{"b1", 7, 60, 0}}),
		"orphan":  taskDoc(idOrphan, idGone, []taskCall{{"o1", 8, 70, 0}}),
	}
}

func TestTaskViewCountsATreeOnce(t *testing.T) {
	r, _ := buildTasks(t, taskTree(), idParent, time.Time{}, time.Time{})
	task := r.Tasks[0]
	if task.Total.Calls != 4 || task.Total.Uncached != 160 || r.Total.Calls != 4 {
		t.Errorf("task total = %+v, want p1, shared, c1 and g1 once", task.Total)
	}
	var rows []string
	for _, s := range task.Sessions {
		rows = append(rows, fmt.Sprintf("%s %d %d %d", s.Session[35:], s.Depth, s.Total.Calls, s.Duplicates))
	}
	// Session ids end 1, 2, 3; "shared" is counted in the child, read first.
	if want := []string{"1 0 1 1", "2 1 2 0", "3 2 1 0"}; !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
	if r.Duplicates != 1 {
		t.Errorf("duplicates = %d", r.Duplicates)
	}
	got := map[string]string{}
	for _, u := range task.Unlinked {
		got[u.Session] = u.Reason
	}
	want := map[string]string{idNoStamp: "its saved copy has no parent link", idNoSave: "no readable saved copy"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unlinked = %v", got)
	}
	if task.Unassigned.Calls != 1 || task.Unassigned.Uncached != 40 {
		t.Errorf("unassigned = %+v", task.Unassigned)
	}
	if len(r.Cycles) != 0 {
		t.Errorf("cycles outside the task = %v", r.Cycles)
	}
}

func TestTaskViewShowsCyclesAndMissingParents(t *testing.T) {
	r, _ := buildTasks(t, taskTree(), AllTasks, time.Time{}, time.Time{})
	if want := [][]string{{idLoopA, idLoopB}}; !reflect.DeepEqual(r.Cycles, want) {
		t.Errorf("cycles = %v", r.Cycles)
	}
	for _, id := range []string{idLoopA, idLoopB} {
		if task := taskNamed(t, r, id); len(task.Sessions) != 1 || task.Parent == "" {
			t.Errorf("cycle member %s = %+v", id, task)
		}
	}
	gone := taskNamed(t, r, idGone)
	if gone.Sessions[0].Saved || gone.Total.Calls != 1 || len(gone.Sessions) != 2 {
		t.Errorf("missing parent = %+v", gone)
	}
	// Each response once over all tasks: p1 shared c1 g1 n1 a1 b1 o1.
	sum := 0
	for _, task := range r.Tasks {
		sum += task.Total.Calls
	}
	if r.Total.Calls != 8 || sum != 8 {
		t.Errorf("total = %d, sum of tasks = %d, want 8", r.Total.Calls, sum)
	}

	// A selected cycle member ends and names the loop.
	one, _ := buildTasks(t, taskTree(), strings.ToUpper(idLoopA), time.Time{}, time.Time{})
	if one.Total.Calls != 1 || len(one.Cycles) != 1 || one.Tasks[0].Parent != idLoopB {
		t.Errorf("cycle member view = %+v", one)
	}
	self, _ := buildTasks(t, map[string]string{"self": taskDoc(idParent, idParent, []taskCall{{"s", 1, 1, 0}})}, idParent, time.Time{}, time.Time{})
	if self.Total.Calls != 1 || len(self.Cycles) != 1 {
		t.Errorf("self link = %+v", self)
	}
}

func TestTaskViewUsesOnlySavedParentLinks(t *testing.T) {
	native := strings.Replace(taskDoc(idChild, "", []taskCall{{"c", 1, 1, 0}}), `"steps"`,
		fmt.Sprintf(`"metadata":{"parentConversationId":%q},"steps"`, idParent), 1)
	bad := taskDoc(idGrand, "not-an-id", []taskCall{{"g", 1, 1, 0}})
	files := map[string]string{"p": taskDoc(idParent, "", []taskCall{{"p", 1, 1, 0}}), "c": native, "g": bad}
	r, _ := buildTasks(t, files, AllTasks, time.Time{}, time.Time{})
	p := taskNamed(t, r, idParent)
	if p.Total.Calls != 1 || len(p.Unlinked) != 1 || p.Unlinked[0].Session != idChild {
		t.Errorf("parent = %+v", p)
	}
	if !taskNamed(t, r, idGrand).Sessions[0].InvalidLink {
		t.Error("invalid parent link not shown")
	}
	scan := TaskScan{}
	if _, err := BuildTasks(scan, idParent, time.Time{}, time.Time{}, 0); err == nil {
		t.Error("unknown session accepted")
	}
}

// agy-reader#k2c8: every call of a conversation is in the task total or in the
// unassigned total, also when an unlinked subagent has subagents of its own.
func TestTaskViewTotalsAddUp(t *testing.T) {
	files := map[string]string{
		"parent": taskDoc(idParent, "", []taskCall{{"p", 1, 1, 0}}, launchStep(idChild, idNoStamp, idGone)),
		"child":  taskDoc(idChild, idParent, []taskCall{{"c", 2, 10, 0}}),
		// Unlinked, with one linked and one unlinked subagent, which launches
		// the first again and its own launcher.
		"nostamp": taskDoc(idNoStamp, "", []taskCall{{"n", 3, 100, 0}}, launchStep(idGrand, idOrphan)),
		"grand":   taskDoc(idGrand, idNoStamp, []taskCall{{"g", 4, 1000, 0}}),
		"orphan":  taskDoc(idOrphan, "", []taskCall{{"o", 5, 10000, 0}}, launchStep(idGrand, idNoStamp, idParent)),
		// Linked below a subagent that has no saved copy.
		"below": taskDoc(idLoopA, idGone, []taskCall{{"b", 6, 100000, 0}}),
	}
	r, scan := buildTasks(t, files, idParent, time.Time{}, time.Time{})
	task := r.Tasks[0]
	var all, rows, unlinked Totals
	for _, c := range scan.Calls {
		all.Add(c)
	}
	add := func(sum *Totals, u Usage) {
		sum.Calls += u.Calls
		sum.Uncached += u.Uncached
		sum.Cached += u.Cached
		sum.Output += u.Output
	}
	for _, s := range task.Sessions {
		add(&rows, s.Total)
	}
	var got []string
	for _, u := range task.Unlinked {
		got = append(got, fmt.Sprintf("%s by %s: %s", u.Session[35:], u.LaunchedBy[35:], u.Reason))
		if u.Total != nil {
			add(&unlinked, *u.Total)
		}
	}
	// Session ids end as in the constants above.
	want := []string{
		"4 by 1: its saved copy has no parent link",
		"3 by 4: its parent is not linked to this task",
		"8 by 4: its saved copy has no parent link",
		"5 by 1: no readable saved copy",
		"6 by 5: its parent is not linked to this task",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unlinked = %q, want %q", got, want)
	}
	if rows != task.Total.Totals || rows.Uncached != 11 {
		t.Errorf("rows add up to %+v, task total %+v, want 11 uncached", rows, task.Total)
	}
	if unlinked != task.Unassigned.Totals {
		t.Errorf("unlinked sessions add up to %+v, unassigned %+v", unlinked, task.Unassigned)
	}
	add(&rows, task.Unassigned)
	if rows != all || all.Uncached != 111111 {
		t.Errorf("task and unassigned add up to %+v, the conversation has %+v", rows, all)
	}
}

func TestTaskViewReadsAndCacheChange(t *testing.T) {
	const day = "2026-12-05T10:"
	inherited := fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"%s14:00Z","sourceTrajectoryStepInfo":{"cascadeId":%q}},"viewFile":{"absolutePathUri":"file:///fixture/private-name.txt"}}`, day, idGone)
	doc := taskDoc(idParent, "", []taskCall{{"one", 1, 100, 900}, {"two", 2, 200000, 0}, {"three", 3, 100, 100}},
		readStep("file:///fixture/private-name.txt", "DONE", day+"11:00Z"), // step 11
		readStep("file:///fixture/other.txt", "DONE", day+"12:00Z"),
		readStep("file:///fixture/private-name.txt", "DONE", day+"13:00Z"), // step 13
		inherited,
		readStep("file:///fixture/private-name.txt", "ERROR", day+"15:00Z"),
		readStep("file:///fixture/other.txt", "DONE", ""))
	// The range starts after the first call, which stays the neighbor.
	r, _ := buildTasks(t, map[string]string{"p": doc}, idParent, time.Date(2026, 12, 5, 10, 2, 0, 0, time.UTC), time.Time{})
	task := r.Tasks[0]
	if want := []RepeatedRead{{Session: idParent, File: 1, Reads: 2, Steps: []int{11, 13}}}; !reflect.DeepEqual(task.Reads, want) || task.UndatedRead != 1 {
		t.Errorf("reads = %+v, undated %d", task.Reads, task.UndatedRead)
	}
	c := task.LargeCalls[0]
	if *c.Rate != 0 || c.Previous == nil || *c.Previous.Rate != 0.9 || c.Next == nil || *c.Next.Rate != 0.5 || !reflect.DeepEqual(c.Previous.Steps, []int{2}) {
		t.Errorf("large call = %+v", c)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "private-name") {
		t.Errorf("a read file's name is in the view: %s", out)
	}
}

func TestTaskViewLeavesSavedCopiesUnchanged(t *testing.T) {
	root := writeRoot(t, map[string]string{"a.trajectory.json": taskDoc(idChild, idParent, []taskCall{{"c", 1, 1, 0}})})
	path := filepath.Join(root, "conversations", "a.trajectory.json")
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := ScanTasks([]string{root}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BuildTasks(scan, AllTasks, time.Time{}, time.Time{}, 1); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) || !info.ModTime().Equal(old) || len(entries) != 1 {
		t.Errorf("saved copy changed: %v, %d files", info.ModTime(), len(entries))
	}
}
