package usage

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// AllTasks selects every task in BuildTasks.
const AllTasks = "all"

// TaskScan is a Scan with what the task view needs from each session.
type TaskScan struct {
	Scan
	// sessions holds every session with a readable sidecar, by session key.
	sessions map[string]*sessionInfo
}

type sessionInfo struct {
	id   string // as the sidecar writes it
	root string
	// The link, reads and launches come from the first sidecar read for the
	// session.
	parent      string // agyReader.parentCascadeId, as a session key
	invalidLink bool   // the stamp is set but is not a session id
	native      string // metadata.parentConversationId, never used as a link
	launched    []launch
	reads       []fileRead

	undated  int
	repeated []string // response ids of records skipped as repeats
}

// launch is one subagent an invoke_subagent step's results name.
type launch struct {
	child string    // session key
	at    time.Time // the step's recorded time, zero if it has none
}

type fileRead struct {
	path string
	step int
	at   time.Time
}

// sessionKey makes two spellings of one session id equal.
func sessionKey(id string) string {
	if c := daemon.CanonicalCascadeID(id); c != "" {
		return c
	}
	return id
}

// ScanTasks reads the sidecars as ScanRoots does, and keeps each session's
// saved parent link, completed file reads and launched subagents.
func ScanTasks(roots []string, skipUnreadable bool) (TaskScan, error) {
	sessions := map[string]*sessionInfo{}
	scan, err := scanRoots(roots, skipUnreadable, func(f sidecarFile, data []byte, undated int, repeated []string) {
		info := readSession(data)
		if info.id == "" {
			info.id = strings.TrimSuffix(filepath.Base(f.path), ".trajectory.json")
		}
		info.root = f.root
		key := sessionKey(info.id)
		if first := sessions[key]; first != nil {
			info = first
		} else {
			sessions[key] = info
		}
		info.undated += undated
		info.repeated = append(info.repeated, repeated...)
	})
	return TaskScan{Scan: scan, sessions: sessions}, err
}

// readSession takes what it can from a sidecar ParseSidecar has accepted. A
// part with an unexpected shape reads as absent.
func readSession(data []byte) *sessionInfo {
	var doc struct {
		CascadeID label           `json:"cascadeId"`
		AgyReader json.RawMessage `json:"agyReader"`
		Metadata  json.RawMessage `json:"metadata"`
		Steps     []struct {
			Type     string `json:"type"`
			Status   string `json:"status"`
			Metadata struct {
				CreatedAt string          `json:"createdAt"`
				Source    json.RawMessage `json:"sourceTrajectoryStepInfo"`
			} `json:"metadata"`
			ViewFile       json.RawMessage `json:"viewFile"`
			InvokeSubagent json.RawMessage `json:"invokeSubagent"`
		} `json:"steps"`
	}
	info := &sessionInfo{}
	// A field of the wrong type leaves the rest decoded.
	_ = json.Unmarshal(data, &doc)
	info.id = string(doc.CascadeID)

	var reader struct {
		Parent string `json:"parentCascadeId"`
	}
	_ = json.Unmarshal(doc.AgyReader, &reader)
	info.parent = daemon.CanonicalCascadeID(reader.Parent)
	info.invalidLink = reader.Parent != "" && info.parent == ""
	var meta struct {
		Parent string `json:"parentConversationId"`
	}
	_ = json.Unmarshal(doc.Metadata, &meta)
	info.native = daemon.CanonicalCascadeID(meta.Parent)

	for i, s := range doc.Steps {
		// A step copied from another session is that session's activity.
		step := daemon.Step{Metadata: daemon.StepMetadata{SourceTrajectoryStepInfo: s.Metadata.Source}}
		if step.IsInheritedFromAnotherCascade(info.id) {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, s.Metadata.CreatedAt)
		switch s.Type {
		case "CORTEX_STEP_TYPE_VIEW_FILE":
			var view struct {
				Path string `json:"absolutePathUri"`
			}
			if s.Status != "CORTEX_STEP_STATUS_DONE" || json.Unmarshal(s.ViewFile, &view) != nil || view.Path == "" {
				continue
			}
			info.reads = append(info.reads, fileRead{path: view.Path, step: i + 1, at: at})
		case "CORTEX_STEP_TYPE_INVOKE_SUBAGENT":
			var invocation struct {
				Results []struct {
					ConversationID string `json:"conversationId"`
				} `json:"results"`
			}
			if json.Unmarshal(s.InvokeSubagent, &invocation) != nil {
				continue
			}
			for _, r := range invocation.Results {
				if child := daemon.CanonicalCascadeID(r.ConversationID); child != "" {
					info.launched = append(info.launched, launch{child: child, at: at})
				}
			}
		}
	}
	return info
}

// Usage is a set of totals with its cache-hit rate.
type Usage struct {
	Totals
	// Rate is nil when there was no input.
	Rate *float64 `json:"cacheHitRate"`
}

func usageOf(t Totals) Usage { return Usage{Totals: t, Rate: rate(t.Uncached, t.Cached)} }

func rate(uncached, cached int64) *float64 {
	if uncached+cached == 0 {
		return nil
	}
	r := Totals{Uncached: uncached, Cached: cached}.CacheHitRate()
	return &r
}

// TaskReport is the task view of the calls in a time range.
type TaskReport struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	// Task is the session asked for, or AllTasks.
	Task  string `json:"task"`
	Total Usage  `json:"total"`
	// Duplicates and Undated cover every sidecar read for AllTasks, and the
	// task's own sessions otherwise. Neither is part of Total.
	Duplicates int    `json:"duplicateRecords"`
	Undated    int    `json:"undatedCalls"`
	Tasks      []Task `json:"tasks"`
	// Cycles lists the parent links that form a loop, within what is shown
	// (all of them for AllTasks). Their links are not followed.
	Cycles              [][]string `json:"parentCycles"`
	LargeInputThreshold int64      `json:"largeUncachedInputThreshold"`
}

// Task is one session and the sessions linked below it.
type Task struct {
	Session string `json:"session"`
	// Parent is set when the session has a saved parent outside this view,
	// whose usage is not counted here.
	Parent string `json:"parent,omitempty"`
	Total  Usage  `json:"total"`
	// Sessions holds the task's own session first, then each descendant
	// after its parent.
	Sessions    []TaskSession  `json:"sessions"`
	ByModel     []ModelUsage   `json:"byModel"`
	LargeCalls  []LargeCall    `json:"largeCalls"`
	Retries     []Retry        `json:"retries"`
	Reads       []RepeatedRead `json:"repeatedReads"`
	UndatedRead int            `json:"undatedReads"`
	// Unlinked lists sessions this task's sidecars name as subagents but that
	// no saved parent link puts in the task, each followed by the sessions
	// below it.
	Unlinked []Unlinked `json:"unlinked"`
	// Unassigned totals the saved calls of the Unlinked sessions. It is not
	// part of Total.
	Unassigned Usage `json:"unassigned"`
}

// ModelUsage is one model's part of a task.
type ModelUsage struct {
	Model string `json:"model"`
	Usage
}

// TaskSession is one session's own calls.
type TaskSession struct {
	Session string `json:"session"`
	Parent  string `json:"parent,omitempty"`
	Depth   int    `json:"depth"`
	// Saved is false for a parent that children name and no readable sidecar
	// holds.
	Saved               bool     `json:"savedCopy"`
	InvalidLink         bool     `json:"invalidParentLink,omitempty"`
	Total               Usage    `json:"total"`
	Duplicates          int      `json:"duplicateRecords"`
	DuplicatesCountedIn []string `json:"duplicatesCountedIn,omitempty"`
	Undated             int      `json:"undatedCalls"`
}

// LargeCall is a call with at least the threshold of uncached input, and the
// calls before and after it in the same session.
type LargeCall struct {
	CallRef
	Model    string    `json:"model"`
	Uncached int64     `json:"uncachedInput"`
	Cached   int64     `json:"cachedInput"`
	Output   int64     `json:"output"`
	Rate     *float64  `json:"cacheHitRate"`
	Previous *Neighbor `json:"previousCall"`
	Next     *Neighbor `json:"nextCall"`
}

// Neighbor is the call before or after a large call.
type Neighbor struct {
	CallRef
	Rate *float64 `json:"cacheHitRate"`
}

// CallRef points at one call's evidence.
type CallRef struct {
	Session string    `json:"session"`
	Root    string    `json:"root"`
	Time    time.Time `json:"time"`
	Steps   []int     `json:"steps"`
}

// Retry is a call whose sidecar records more than one attempt, or an error.
type Retry struct {
	CallRef
	Attempts int `json:"attempts"`
	Failed   int `json:"attemptsWithError"`
}

// RepeatedRead is one file a session read more than once. The file is
// numbered, not named: paths can be private.
type RepeatedRead struct {
	Session string `json:"session"`
	File    int    `json:"file"`
	Reads   int    `json:"reads"`
	Steps   []int  `json:"steps"`
}

// Unlinked is a launched session outside the task, or a session below one.
type Unlinked struct {
	Session string `json:"session"`
	// LaunchedBy is the session that names it, or its saved parent.
	LaunchedBy string `json:"launchedBy"`
	Reason     string `json:"reason"`
	// Total is that session's own calls, when it has a readable sidecar.
	Total *Usage `json:"total"`
}

type taskGraph struct {
	scan     TaskScan
	parents  map[string]string // child key to parent key, cycles removed
	stamped  map[string]string // child key to parent key, as saved
	children map[string][]string
	cycle    map[string]bool
	named    map[string][]string // parent key to sessions that name it natively
	all      map[string][]Call   // session key to its calls, in time order
	calls    map[string][]Call   // the same, within the range
	since    time.Time
	until    time.Time
}

func (g *taskGraph) inRange(t time.Time) bool {
	return (g.since.IsZero() || !t.Before(g.since)) && (g.until.IsZero() || t.Before(g.until))
}

func (g *taskGraph) name(key string) string {
	if s := g.scan.sessions[key]; s != nil {
		return s.id
	}
	return key
}

func (g *taskGraph) total(key string) Totals {
	var t Totals
	for _, c := range g.calls[key] {
		t.Add(c)
	}
	return t
}

// BuildTasks groups the calls in [since, until) by task. A session's parent
// is the one its sidecar's agyReader.parentCascadeId names; nothing else
// links sessions. task is a session id, which selects that session and its
// descendants, or AllTasks: every session with no parent link starts a task.
func BuildTasks(scan TaskScan, task string, since, until time.Time, largeInput int64) (TaskReport, error) {
	g := &taskGraph{scan: scan, since: since, until: until,
		stamped: map[string]string{}, parents: map[string]string{}, children: map[string][]string{},
		cycle: map[string]bool{}, named: map[string][]string{}, all: map[string][]Call{}, calls: map[string][]Call{}}
	nodes := map[string]bool{}
	for key, s := range scan.sessions {
		nodes[key] = true
		if s.native != "" {
			g.named[s.native] = append(g.named[s.native], key)
		}
		if s.parent != "" {
			g.stamped[key] = s.parent
			nodes[s.parent] = true
		}
	}
	cycles := g.findCycles()
	for child, parent := range g.stamped {
		// A link on a loop is not followed, as in the rendered tree.
		if !g.cycle[child] {
			g.parents[child] = parent
			g.children[parent] = append(g.children[parent], child)
		}
	}
	for _, c := range scan.Calls {
		key := sessionKey(c.Session)
		g.all[key] = append(g.all[key], c)
	}
	for key, calls := range g.all {
		sort.SliceStable(calls, func(i, j int) bool {
			a, b := calls[i], calls[j]
			if !a.Time.Equal(b.Time) {
				return a.Time.Before(b.Time)
			}
			return slices.Compare(a.Steps, b.Steps) < 0
		})
		for _, c := range calls {
			if g.inRange(c.Time) {
				g.calls[key] = append(g.calls[key], c)
			}
		}
	}

	r := TaskReport{Since: since, Until: until, Task: task, Tasks: []Task{}, Cycles: [][]string{}, LargeInputThreshold: largeInput}
	var roots []string
	if task == AllTasks {
		for key := range nodes {
			if g.parents[key] == "" {
				roots = append(roots, key)
			}
		}
		r.Duplicates, r.Undated = scan.Duplicates, scan.Undated
		r.Cycles = append(r.Cycles, cycles...)
	} else {
		key := sessionKey(task)
		if !nodes[key] {
			return TaskReport{}, fmt.Errorf("no saved session %q, and no saved session names it as parent", task)
		}
		roots = []string{key}
	}

	countedIn := map[string]string{}
	for _, c := range scan.Calls {
		countedIn[c.ResponseID] = c.Session
	}
	var total Totals
	for _, root := range roots {
		t, members, unlinkedInRange := g.task(root, countedIn, largeInput)
		// For all tasks, leave out those with nothing to report in range.
		if task == AllTasks && !unlinkedInRange && !t.hasOwnData() {
			continue
		}
		if task != AllTasks {
			for _, s := range t.Sessions {
				r.Duplicates += s.Duplicates
				r.Undated += s.Undated
			}
			for _, loop := range cycles {
				if slices.ContainsFunc(loop, func(id string) bool { return members[sessionKey(id)] }) {
					r.Cycles = append(r.Cycles, loop)
				}
			}
		}
		for _, key := range sortedKeys(members) {
			for _, c := range g.calls[key] {
				total.Add(c)
			}
		}
		r.Tasks = append(r.Tasks, t)
	}
	r.Total = usageOf(total)
	sort.Slice(r.Tasks, func(i, j int) bool {
		if a, b := r.Tasks[i].Total.Tokens(), r.Tasks[j].Total.Tokens(); a != b {
			return a > b
		}
		return r.Tasks[i].Session < r.Tasks[j].Session
	})
	return r, nil
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// findCycles marks the sessions whose parent links lead back to themselves,
// and returns each loop, child before parent, starting at its lowest id.
func (g *taskGraph) findCycles() [][]string {
	var loops [][]string
	done := map[string]bool{}
	starts := make([]string, 0, len(g.stamped))
	for k := range g.stamped {
		starts = append(starts, k)
	}
	sort.Strings(starts)
	for _, start := range starts {
		var path []string
		at := map[string]int{}
		for id := start; id != "" && !done[id]; id = g.stamped[id] {
			if i, ok := at[id]; ok {
				loop := path[i:]
				low := slices.Index(loop, slices.Min(loop))
				var names []string
				for _, member := range append(append([]string(nil), loop[low:]...), loop[:low]...) {
					g.cycle[member] = true
					names = append(names, g.name(member))
				}
				loops = append(loops, names)
				break
			}
			at[id] = len(path)
			path = append(path, id)
		}
		for _, id := range path {
			done[id] = true
		}
	}
	return loops
}

// hasOwnData reports whether the task's own sessions have anything to show for
// the range. Repeats and data without a time belong to every range.
func (t Task) hasOwnData() bool {
	if t.Total.Calls > 0 || len(t.Reads) > 0 || t.UndatedRead > 0 {
		return true
	}
	return slices.ContainsFunc(t.Sessions, func(s TaskSession) bool { return s.Undated > 0 || s.Duplicates > 0 })
}

// unlinkedInRange reports whether the unlinked sessions of a task have something
// to show for the range: saved calls in the range, or no readable saved copy and
// a launch in the range or without a time.
func (g *taskGraph) unlinkedInRange(members, unlinked map[string]bool) bool {
	for key := range unlinked {
		if len(g.calls[key]) > 0 {
			return true
		}
	}
	for _, launchers := range []map[string]bool{members, unlinked} {
		for key := range launchers {
			s := g.scan.sessions[key]
			if s == nil {
				continue
			}
			for _, l := range s.launched {
				if unlinked[l.child] && g.scan.sessions[l.child] == nil && (l.at.IsZero() || g.inRange(l.at)) {
					return true
				}
			}
		}
	}
	return false
}

// task builds the task that starts at root, and returns its session keys and
// whether an unlinked subagent gives it something to show for the range.
func (g *taskGraph) task(root string, countedIn map[string]string, largeInput int64) (Task, map[string]bool, bool) {
	t := Task{Session: g.name(root), Sessions: []TaskSession{}, ByModel: []ModelUsage{}, LargeCalls: []LargeCall{},
		Retries: []Retry{}, Reads: []RepeatedRead{}, Unlinked: []Unlinked{}}
	if p := g.stamped[root]; p != "" {
		t.Parent = g.name(p)
	}
	members := map[string]bool{}
	models := map[string]*Totals{}
	var total Totals
	var order []string
	var walk func(key string, depth int)
	walk = func(key string, depth int) {
		if members[key] {
			return
		}
		members[key] = true
		order = append(order, key)
		own := g.total(key)
		row := TaskSession{Session: g.name(key), Depth: depth, Total: usageOf(own)}
		if depth > 0 {
			row.Parent = g.name(g.parents[key])
		}
		if s := g.scan.sessions[key]; s != nil {
			row.Saved, row.InvalidLink, row.Undated, row.Duplicates = true, s.invalidLink, s.undated, len(s.repeated)
			in := map[string]bool{}
			for _, id := range s.repeated {
				// A repeat whose first record has no time is counted nowhere.
				if session, ok := countedIn[id]; ok {
					in[session] = true
				}
			}
			row.DuplicatesCountedIn = sortedKeys(in)
		}
		t.Sessions = append(t.Sessions, row)
		kids := g.children[key]
		sort.Strings(kids)
		for _, kid := range kids {
			walk(kid, depth+1)
		}
	}
	walk(root, 0)

	var unassigned Totals
	unlinked := map[string]bool{}
	// addUnlinked lists the sessions that key names or, for a session that is
	// itself unlinked, that are linked below it, and then those below each.
	var addUnlinked func(key string)
	addUnlinked = func(key string) {
		below := append([]string(nil), g.named[key]...)
		if s := g.scan.sessions[key]; s != nil {
			for _, l := range s.launched {
				below = append(below, l.child)
			}
		}
		below = append(below, g.children[key]...)
		sort.Strings(below)
		for _, child := range below {
			if members[child] || unlinked[child] {
				continue
			}
			unlinked[child] = true
			u := Unlinked{Session: g.name(child), LaunchedBy: g.name(key)}
			switch info := g.scan.sessions[child]; {
			case info == nil:
				u.Reason = "no readable saved copy"
			case g.parents[child] == key:
				u.Reason = "its parent is not linked to this task"
			case g.cycle[child]:
				u.Reason = "its parent links form a cycle"
			case info.invalidLink:
				u.Reason = "its saved parent link is not a session id"
			case info.parent == "":
				u.Reason = "its saved copy has no parent link"
			default:
				u.Reason = "its saved copy links to another parent"
			}
			if g.scan.sessions[child] != nil {
				own := usageOf(g.total(child))
				u.Total = &own
				for _, c := range g.calls[child] {
					unassigned.Add(c)
				}
			}
			t.Unlinked = append(t.Unlinked, u)
			addUnlinked(child)
		}
	}
	for _, key := range order {
		for _, c := range g.calls[key] {
			total.Add(c)
			if models[c.Model] == nil {
				models[c.Model] = &Totals{}
			}
			models[c.Model].Add(c)
		}
		g.addEvidence(&t, key, largeInput)

		addUnlinked(key)
	}
	t.Total, t.Unassigned = usageOf(total), usageOf(unassigned)
	byModel := make([]Group, 0, len(models))
	for m, sum := range models {
		byModel = append(byModel, Group{Key: m, Totals: *sum})
	}
	for _, group := range byTokens(byModel) {
		t.ByModel = append(t.ByModel, ModelUsage{Model: group.Key, Usage: usageOf(group.Totals)})
	}
	return t, members, g.unlinkedInRange(members, unlinked)
}

// addEvidence adds one session's large calls, retries and repeated reads.
func (g *taskGraph) addEvidence(t *Task, key string, largeInput int64) {
	ref := func(c Call) CallRef {
		return CallRef{Session: c.Session, Root: c.Root, Time: c.Time, Steps: c.Steps}
	}
	neighbor := func(c Call) *Neighbor {
		return &Neighbor{CallRef: ref(c), Rate: rate(c.Uncached, c.Cached)}
	}
	all := g.all[key]
	for i, c := range all {
		if !g.inRange(c.Time) {
			continue
		}
		if largeInput > 0 && c.Uncached >= largeInput {
			large := LargeCall{CallRef: ref(c), Model: c.Model, Uncached: c.Uncached, Cached: c.Cached, Output: c.Output, Rate: rate(c.Uncached, c.Cached)}
			// The neighbors may fall outside the range.
			if i > 0 {
				large.Previous = neighbor(all[i-1])
			}
			if i+1 < len(all) {
				large.Next = neighbor(all[i+1])
			}
			t.LargeCalls = append(t.LargeCalls, large)
		}
		if c.Attempts > 1 || c.FailedAttempts > 0 {
			t.Retries = append(t.Retries, Retry{CallRef: ref(c), Attempts: c.Attempts, Failed: c.FailedAttempts})
		}
	}

	s := g.scan.sessions[key]
	if s == nil {
		return
	}
	steps := map[string][]int{}
	var paths []string // in the order first read
	for _, read := range s.reads {
		if read.at.IsZero() {
			t.UndatedRead++
			continue
		}
		if !g.inRange(read.at) {
			continue
		}
		if steps[read.path] == nil {
			paths = append(paths, read.path)
		}
		steps[read.path] = append(steps[read.path], read.step)
	}
	file := 0
	for _, path := range paths {
		if n := len(steps[path]); n > 1 {
			file++
			t.Reads = append(t.Reads, RepeatedRead{Session: s.id, File: file, Reads: n, Steps: steps[path]})
		}
	}
}
