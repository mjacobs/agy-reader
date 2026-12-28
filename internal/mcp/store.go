package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

const sidecarSuffix = ".trajectory.json"

var errNotObject = errors.New("not a JSON object")

// Store reads sessions from disk. It opens files for reading only, never
// contacts a daemon, and never lets SQLite open a database in a session
// directory: SQLite may create -wal and -shm files there even for a read-only
// connection.
type Store struct {
	roots []string

	mu        sync.Mutex
	summaries map[string]cachedSummary // by entry key
	valid     map[string]fileStamp     // sidecars known to decode
}

// entry is one conversation found on disk: a sidecar, a session file, or both.
type entry struct {
	id      string
	root    string
	surface discovery.Surface

	sidecar      string // "" when there is none
	sidecarStamp fileStamp
	older        string // the sidecar to read when a newer unverified one cannot be
	source       string // .db or .pb, "" once agy has removed it
	sourceStamp  fileStamp
	// blocked marks an entry with a session file that exists but cannot be
	// opened, so that source is "" or an older file.
	blocked bool
	// closed is why none of a conversation's files can be opened. Such an entry
	// names no file and is only for Find to count, never to be read.
	closed error
}

type fileStamp struct {
	mod  time.Time
	size int64
}

// modTime is the latest the conversation can have changed.
func (e entry) modTime() time.Time {
	if e.sourceStamp.mod.After(e.sidecarStamp.mod) {
		return e.sourceStamp.mod
	}
	return e.sidecarStamp.mod
}

func (e entry) key() string {
	if e.sidecar != "" {
		return e.sidecar
	}
	return e.source
}

// stale reports a sidecar older than its session file. The watcher stamps a
// sidecar with the time of the session file it was checked against.
func (e entry) stale() bool {
	return e.sidecar != "" && e.source != "" && e.sourceStamp.mod.After(e.sidecarStamp.mod)
}

// Summary describes one session without its steps.
type Summary struct {
	ID         string   `json:"id" jsonschema:"session id to pass to the other tools"`
	Title      string   `json:"title,omitempty" jsonschema:"start of the first user message, or of the prompt that started a subagent"`
	Created    string   `json:"created,omitempty"`
	Updated    string   `json:"updated,omitempty" jsonschema:"time of the last step"`
	Workspaces []string `json:"workspaces,omitempty"`
	Models     []string `json:"models,omitempty" jsonschema:"models that answered, in order of first use"`
	Steps      int      `json:"steps"`
	ParentID   string   `json:"parent_id,omitempty" jsonschema:"set on a subagent session: the session that started it"`
	Surface    string   `json:"surface,omitempty" jsonschema:"cli or ide"`
	Source     string   `json:"source" jsonschema:"sidecar, offline (read from the session file) or stale-sidecar (older than the session file; get_session reads the newer steps when it can)"`
}

type cachedSummary struct {
	sidecar, source  fileStamp
	summary          Summary
	created, updated time.Time
	omitted          int // executor records left out by the writer
	// latest is when the session may last have changed: updated, unless the
	// copy read is known to miss newer steps.
	latest   time.Time
	subagent bool
	unsure   bool // subagent is false, but the evidence is damaged or missing
	skipped  int  // steps the renderer cannot decode
	// recorded is the id the conversation gives itself, which after a restore
	// can differ from the file name, or that name if it gives none. named are
	// those it says it started, as canonical ids.
	recorded string
	named    []string
	err      error
}

// others are the conversations it says it started, without itself: naming that
// says nothing.
func (c cachedSummary) others() []string {
	return slices.DeleteFunc(slices.Clone(c.named), func(id string) bool { return strings.EqualFold(id, c.recorded) })
}

// NewStore serves the given session roots, searched in order.
func NewStore(roots []string) *Store {
	return &Store{roots: roots, summaries: map[string]cachedSummary{}, valid: map[string]fileStamp{}}
}

// entries lists every conversation, newest first. When several stores hold one
// session id, the first store with its session file wins, as in the CLI, and
// without any session file the first store: an id must name the same copy in
// every tool. Problems name what could not be listed; they never hide the
// rest.
func (s *Store) entries() (out []entry, problems []string) {
	out, problems = s.copies()
	out = firstCopies(out)
	slices.SortStableFunc(out, func(a, b entry) int { return b.modTime().Compare(a.modTime()) })
	return out, problems
}

// copies lists every conversation in every store, in store order. An id that
// several stores hold is listed once for each.
func (s *Store) copies() (out []entry, problems []string) {
	out, _, problems = s.scan()
	return out, problems
}

// scan is copies, and beside them the ids that a store names only by files that
// cannot be opened.
func (s *Store) scan() (out, closed []entry, problems []string) {
	for _, root := range s.roots {
		surface := discovery.DetectSurface(root)
		byID := map[string]int{}
		// ListConversationFiles stats files and does not open databases.
		files, err := discovery.ListConversationFiles(root)
		if err = discovery.ListProblem(err); err != nil {
			problems = append(problems, err.Error())
		}
		blocked := map[string]bool{}
		unopened := map[string]error{}
		if p := discovery.AsPartialList(err); p != nil {
			for _, u := range p.Entries {
				blocked[u.ID] = true
				if u.ID != "" {
					unopened[u.ID] = u
				}
			}
		}
		for _, f := range files {
			e := entry{id: f.CascadeID, root: root, surface: surface, source: f.PBPath, sourceStamp: stampSource(f.PBPath, f.ModTime), blocked: blocked[f.CascadeID]}
			byID[e.id] = len(out)
			out = append(out, e)
		}
		dir := filepath.Join(root, "conversations")
		names, _ := os.ReadDir(dir) // a failure was reported above, unless the store is absent
		var newer []string
		for _, d := range names {
			if id, ok := strings.CutSuffix(d.Name(), cache.NewerSuffix); ok {
				newer = append(newer, id)
				continue
			}
			id, ok := strings.CutSuffix(d.Name(), sidecarSuffix)
			if !ok {
				continue
			}
			path := filepath.Join(dir, d.Name())
			info, err := os.Stat(path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				problems = append(problems, fmt.Sprintf("read %s: %v", path, err))
				unopened[id] = fmt.Errorf("read %s: %w", path, err)
			}
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			i, found := byID[id]
			if !found {
				// agy removes old session files; their sidecars remain.
				i = len(out)
				out = append(out, entry{id: id, root: root, surface: surface, blocked: blocked[id]})
			}
			out[i].sidecar = path
			out[i].sidecarStamp = fileStamp{mod: info.ModTime(), size: info.Size()}
		}
		// An unverified transcript saved beside a sidecar holds later steps. The
		// session file is still preferred over either where a tool reads it. Watch
		// removes this file once the sidecar holds the same steps, so it is the
		// newer one whatever their times say: a sync of a fork's original file
		// stamps the sidecar with the time of the sync.
		for _, id := range newer {
			i, found := byID[id]
			if !found {
				i = slices.IndexFunc(out, func(e entry) bool { return e.root == root && e.id == id })
			}
			path := filepath.Join(dir, id+cache.NewerSuffix)
			info, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
				continue
			}
			// Keep a newer copy we cannot stat in the normal fallback order.
			// Otherwise its older neighbor would look current. It has no time
			// of its own, so date the conversation by that neighbor.
			var stamp fileStamp
			if err != nil {
				problems = append(problems, fmt.Sprintf("read %s: %v", path, err))
				if i >= 0 {
					stamp = out[i].sidecarStamp
				}
			} else {
				stamp = fileStamp{mod: info.ModTime(), size: info.Size()}
			}
			if i < 0 {
				i = len(out)
				out = append(out, entry{id: id, root: root, surface: surface, blocked: blocked[id]})
			}
			out[i].older, out[i].sidecar = out[i].sidecar, path
			out[i].sidecarStamp = stamp
		}
		for _, e := range out {
			if e.root == root {
				delete(unopened, e.id)
			}
		}
		for _, id := range slices.Sorted(maps.Keys(unopened)) {
			closed = append(closed, entry{id: id, root: root, surface: surface, blocked: true, closed: unopened[id]})
		}
	}
	return out, closed, problems
}

// firstCopies keeps one entry for each id, given entries in store order.
func firstCopies(entries []entry) []entry {
	chosen := map[string]int{}
	for i, e := range entries {
		id := strings.ToLower(e.id)
		if at, ok := chosen[id]; !ok || (entries[at].source == "" && e.source != "") {
			chosen[id] = i
		}
	}
	out := make([]entry, 0, len(chosen))
	for i, e := range entries {
		if chosen[strings.ToLower(e.id)] == i {
			out = append(out, e)
		}
	}
	return out
}

// stampSource returns the size of a session file and the time it last changed.
// Discovery reads the times beside the listed name; for a link, the file and its
// write-ahead log are elsewhere.
func stampSource(path string, listed time.Time) fileStamp {
	stamp := fileStamp{mod: listed}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	if info, err := os.Stat(path); err == nil {
		stamp.size = info.Size()
		if info.ModTime().After(stamp.mod) {
			stamp.mod = info.ModTime()
		}
	}
	if info, err := os.Stat(path + "-wal"); err == nil && info.Size() > 0 && info.ModTime().After(stamp.mod) {
		stamp.mod = info.ModTime()
	}
	return stamp
}

// find returns the entry for id. The id is only compared with listed names, never joined into a path.
func (s *Store) find(id string) (entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return entry{}, errors.New("session_id is required; use list_sessions to find one")
	}
	entries, problems := s.entries()
	for _, e := range entries {
		if strings.EqualFold(e.id, id) {
			return e, nil
		}
	}
	if len(problems) > 0 {
		return entry{}, fmt.Errorf("no session %s was found, and some stores could not be read: %s", id, strings.Join(problems, "; "))
	}
	return entry{}, fmt.Errorf("no session %s; use list_sessions or search_sessions to find one", id)
}

// load passes a session's trajectory JSON to parse and reports where it came
// from. The sidecar is preferred; a missing or undecodable one is replaced by
// an offline read of the session file.
//
// With latest, so is a stale one, and it is used only when the offline read
// fails. Without latest a stale sidecar is used as it is: decoding a session
// file takes seconds, too long to repeat for every stale session in a listing.
func (s *Store) load(ctx context.Context, e entry, latest bool, parse func([]byte) error) (from string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sidecar := func() error {
		data, err := os.ReadFile(e.sidecar)
		if err == nil {
			// Checked before parse, which may stop at the first missing word.
			err = s.checkSidecar(e, data)
		}
		if err == nil {
			err = parse(data)
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", filepath.Base(e.sidecar), err)
		}
		return nil
	}
	label := "sidecar"
	if e.stale() {
		label = "stale-sidecar"
	}
	var errs []error
	if e.sidecar != "" && (!latest || !e.stale()) {
		if err = sidecar(); err == nil {
			return label, nil
		}
		errs = append(errs, err)
	}
	if e.source != "" {
		data, err := readOffline(ctx, e.source)
		if err == nil {
			err = parse(data)
		}
		if err == nil {
			return "offline", nil
		}
		errs = append(errs, err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if latest && e.stale() {
		if err = sidecar(); err == nil {
			return label, nil
		}
		errs = append(errs, err)
	}
	if e.older != "" {
		if info, err := os.Stat(e.older); err == nil {
			e.sidecar, e.sidecarStamp = e.older, fileStamp{mod: info.ModTime(), size: info.Size()}
			if err = sidecar(); err == nil {
				return "stale-sidecar", nil
			}
			errs = append(errs, err)
		}
	}
	return "", errors.Join(errs...)
}

// readOffline reconstructs a trajectory as export-offline does, from a private
// copy of the database.
func readOffline(ctx context.Context, path string) ([]byte, error) {
	var snapshot *completeness.Snapshot
	var err error
	if filepath.Ext(path) == ".pb" {
		snapshot, err = completeness.ReadOfflineSnapshot(ctx, path)
	} else {
		snapshot, err = readDatabase(ctx, path)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s offline: %w", filepath.Base(path), err)
	}
	return snapshot.OfflineJSON()
}

func readDatabase(ctx context.Context, path string) (*completeness.Snapshot, error) {
	image, outcome := vcache.QuietImage(path, time.Now(), vcache.PrivateSnapshotMax)
	if outcome == vcache.Private {
		snapshot, err := completeness.ReadPrivateSyncSnapshot(ctx, image)
		if !errors.Is(err, completeness.ErrPrivateOpen) {
			return snapshot, err
		}
	}
	// The database is in use, large, or not in WAL format.
	dir, err := privatefs.MkdirTemp("", "agy-reader-mcp-") // mode 0700
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// SQLite keeps the log beside the real file, not beside a link to it.
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return nil, err
	}
	copied := filepath.Join(dir, "session.db")
	for range 3 {
		before, ok := vcache.SourceFingerprint(path)
		if !ok {
			return nil, errors.New("cannot read the session file")
		}
		if before.Journal.Size > 0 {
			return nil, errors.New("the session file has an unfinished transaction; try again later")
		}
		for _, suffix := range []string{"", "-wal"} {
			if err := copyFile(ctx, path+suffix, copied+suffix); err != nil && (suffix == "" || !errors.Is(err, fs.ErrNotExist)) {
				return nil, err
			}
		}
		if after, ok := vcache.SourceFingerprint(path); ok && after == before {
			return completeness.ReadOfflineSnapshot(ctx, copied)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("the session file kept changing while it was copied; try again later")
}

func copyFile(ctx context.Context, from, to string) error {
	_ = os.Remove(to)
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close(), ctx.Err())
}

// summarize returns e's summary, reading the session only when its files
// changed since the last call. Nothing is kept on disk.
func (s *Store) summarize(ctx context.Context, e entry) cachedSummary {
	s.mu.Lock()
	c, ok := s.summaries[e.key()]
	s.mu.Unlock()
	if ok && c.sidecar == e.sidecarStamp && c.source == e.sourceStamp {
		return c
	}
	c = cachedSummary{}
	from, err := s.load(ctx, e, false, func(data []byte) (err error) {
		c, err = parseSummary(data)
		return err
	})
	c.err = err
	c.complete(e, from)
	// Repairing a file's permissions does not change its stamp.
	// Nor does it when an older copy was read in the meantime.
	fellBack := false
	if e.older != "" {
		f, openErr := os.Open(e.sidecar)
		if fellBack = openErr != nil; !fellBack {
			_ = f.Close()
		}
	}
	if ctx.Err() == nil && !errors.Is(err, fs.ErrPermission) && !fellBack {
		s.mu.Lock()
		s.summaries[e.key()] = c
		s.mu.Unlock()
	}
	return c
}

// complete adds what a summary takes from e's files rather than from the steps.
// from is where load read them.
func (c *cachedSummary) complete(e entry, from string) {
	c.sidecar, c.source = e.sidecarStamp, e.sourceStamp
	c.latest = c.updated
	if from == "stale-sidecar" || c.latest.IsZero() {
		c.latest = e.modTime()
	}
	c.recorded = cmp.Or(c.recorded, e.id)
	c.summary.ID, c.summary.Surface, c.summary.Source = e.id, string(e.surface), from
	if c.updated.IsZero() {
		c.updated = e.modTime()
		c.summary.Updated = formatTime(c.updated)
	}
}

// isObject rejects JSON such as null, which decodes as an empty session.
func isObject(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{"))
}

// checkSidecar reports whether e's sidecar, already read as data, decodes as a
// session. Each version of a file is checked once.
func (s *Store) checkSidecar(e entry, data []byte) error {
	s.mu.Lock()
	known := s.valid[e.sidecar] == e.sidecarStamp
	s.mu.Unlock()
	if known {
		return nil
	}
	if !isObject(data) {
		return errNotObject
	}
	var doc struct {
		Steps stepList[struct{}] `json:"steps"` // checked without copying them
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	s.mu.Lock()
	s.valid[e.sidecar] = e.sidecarStamp
	s.mu.Unlock()
	return nil
}

type summaryDoc struct {
	CascadeID string `json:"cascadeId"`
	Metadata  struct {
		CreatedAt            string `json:"createdAt"`
		ParentConversationID any    `json:"parentConversationId"`
		Workspaces           []struct {
			Folder string `json:"workspaceFolderAbsoluteUri"`
		} `json:"workspaces"`
		WorkspaceURIs []string `json:"workspaceUris"`
		SubagentSpec  *struct {
			InitialPrompt string `json:"initialPrompt"`
		} `json:"subagentSpec"`
	} `json:"metadata"`
	AgyReader struct {
		Parent       string `json:"parentCascadeId"`
		Completeness struct {
			Omitted int `json:"omittedExecutorMetadata"`
		} `json:"completeness"`
		Offline struct {
			Omitted int `json:"omittedExecutorRecords"`
		} `json:"offline"`
	} `json:"agyReader"`
	ExecutorMetadatas []struct {
		CascadeConfig struct {
			PlannerConfig plannerConfig `json:"plannerConfig"`
		} `json:"cascadeConfig"`
	} `json:"executorMetadatas"`
	GeneratorMetadata []struct {
		PlannerConfig plannerConfig `json:"plannerConfig"`
		ChatModel     struct {
			Model            any `json:"model"`
			ModelDisplayName any `json:"modelDisplayName"`
			ResponseModel    any `json:"responseModel"`
			Usage            struct {
				Model any `json:"model"`
			} `json:"usage"`
		} `json:"chatModel"`
	} `json:"generatorMetadata"`
	Steps stepList[summaryStep] `json:"steps"`
}

// plannerConfig names the agent definition a conversation ran with.
type plannerConfig struct {
	CustomizationConfig struct {
		AgentPath string `json:"agentPath"`
	} `json:"customizationConfig"`
}

// subagent reports whether another conversation started this one. Older
// subagents name their parent only in the agent definition they ran.
func (doc *summaryDoc) subagent() bool {
	if parent, _ := doc.Metadata.ParentConversationID.(string); parent != "" || doc.AgyReader.Parent != "" || doc.Metadata.SubagentSpec != nil {
		return true
	}
	for _, e := range doc.ExecutorMetadatas {
		if daemon.AgentPathParent(e.CascadeConfig.PlannerConfig.CustomizationConfig.AgentPath) != "" {
			return true
		}
	}
	for _, g := range doc.GeneratorMetadata {
		if daemon.AgentPathParent(g.PlannerConfig.CustomizationConfig.AgentPath) != "" {
			return true
		}
	}
	return false
}

// unclear reports whether a copy that names no parent may have lost the name:
// it says nothing of which conversation it is, holds a parent that is no text,
// or leaves out the records that name an older subagent's parent.
func (doc *summaryDoc) unclear(omitted int) bool {
	parent := doc.Metadata.ParentConversationID
	_, isText := parent.(string)
	return doc.CascadeID == "" || parent != nil && !isText || omitted > 0 && len(doc.GeneratorMetadata) == 0
}

type summaryStep struct {
	createdAt, message string
	unreadable         bool
	invoke             *invocation // nil unless the step started subagents
}

// invocation is what a summary keeps of a step that started subagents. A
// listing holds every step's summaryStep at once, so it must stay small.
type invocation struct {
	step    daemon.Step // only its source, to tell whether it was inherited
	started []string
}

// Check the same shape the renderer reads before search can skip a step
// based on the query. A warning must not reveal which words a bad step held.
func (s *summaryStep) UnmarshalJSON(data []byte) error {
	var step daemon.Step
	s.unreadable = !isObject(data) || json.Unmarshal(data, &step) != nil
	s.createdAt = step.Metadata.CreatedAt
	if step.UserInput != nil {
		s.message = step.UserInput.UserResponse
	}
	if step.Type == "CORTEX_STEP_TYPE_INVOKE_SUBAGENT" {
		// The step names one worker itself or lists them as results. One at
		// a time: a damaged one costs only its own link.
		var invoked struct {
			ConversationID any               `json:"conversationId"`
			Results        []json.RawMessage `json:"results"`
		}
		_ = json.Unmarshal(step.InvokeSubagent, &invoked)
		single, _ := invoked.ConversationID.(string)
		ids := []string{single}
		for _, raw := range invoked.Results {
			var result daemon.SubagentResult
			_ = json.Unmarshal(raw, &result)
			ids = append(ids, result.ConversationID)
		}
		for _, raw := range ids {
			if id := daemon.CanonicalCascadeID(raw); id != "" {
				if s.invoke == nil {
					s.invoke = &invocation{}
					s.invoke.step.Metadata.SourceTrajectoryStepInfo = step.Metadata.SourceTrajectoryStepInfo
				}
				s.invoke.started = append(s.invoke.started, id)
			}
		}
	}
	return nil
}

// stepList decodes a list of steps. A field of an unexpected type costs only
// that field, but steps that are no list at all mean a damaged copy, which must
// not pass for an empty session.
type stepList[T any] []T

func (l *stepList[T]) UnmarshalJSON(data []byte) error {
	var typeErr *json.UnmarshalTypeError
	if data[0] != '[' {
		return errors.New("steps is not a list")
	}
	if err := json.Unmarshal(data, (*[]T)(l)); err != nil && !errors.As(err, &typeErr) {
		return err
	}
	return nil
}

func parseSummary(data []byte) (cachedSummary, error) {
	var doc summaryDoc
	var c cachedSummary
	if !isObject(data) {
		return c, errNotObject
	}
	// A field of an unexpected type costs that field, not the session.
	var typeErr *json.UnmarshalTypeError
	err := json.Unmarshal(data, &doc)
	if err != nil && !errors.As(err, &typeErr) {
		return c, err
	}
	c.recorded = doc.CascadeID
	sum := &c.summary
	sum.Steps = len(doc.Steps)
	c.subagent = doc.subagent()
	c.omitted = doc.AgyReader.Completeness.Omitted + doc.AgyReader.Offline.Omitted
	c.unsure = !c.subagent && (err != nil || doc.unclear(c.omitted))
	sum.ParentID = doc.AgyReader.Parent
	if id, ok := doc.Metadata.ParentConversationID.(string); ok && sum.ParentID == "" {
		sum.ParentID = id
	}
	for _, w := range doc.Metadata.Workspaces {
		addUnique(&sum.Workspaces, redactText(filePath(w.Folder)))
	}
	for _, uri := range doc.Metadata.WorkspaceURIs {
		addUnique(&sum.Workspaces, redactText(filePath(uri)))
	}
	for _, g := range doc.GeneratorMetadata {
		for _, name := range []any{g.ChatModel.ModelDisplayName, g.ChatModel.ResponseModel, g.ChatModel.Model, g.ChatModel.Usage.Model} {
			if text, ok := name.(string); ok && text != "" {
				addUnique(&sum.Models, redactText(text))
				break
			}
		}
	}
	c.created, _ = time.Parse(time.RFC3339Nano, doc.Metadata.CreatedAt)
	for _, step := range doc.Steps {
		if step.unreadable {
			c.skipped++
		}
		if inv := step.invoke; inv != nil && !inv.step.IsInheritedFromAnotherCascade(doc.CascadeID) {
			for _, id := range inv.started {
				addUnique(&c.named, id)
			}
		}
		if sum.Title == "" {
			sum.Title = title(step.message)
		}
		at, err := time.Parse(time.RFC3339Nano, step.createdAt)
		if err != nil {
			continue
		}
		if c.created.IsZero() || at.Before(c.created) {
			c.created = at
		}
		if at.After(c.updated) {
			c.updated = at
		}
	}
	if spec := doc.Metadata.SubagentSpec; sum.Title == "" && spec != nil {
		sum.Title = title(spec.InitialPrompt)
	}
	sum.Created, sum.Updated = formatTime(c.created), formatTime(c.updated)
	return c, nil
}

// title is the start of a message on one line. The whole message is redacted
// before it is cut, since a cut can hide the quote that ends a secret.
func title(message string) string {
	masked := redactText(message)
	// Removing invisible characters for display can join the pieces of a
	// secret. Check that form too, before a title or excerpt cuts it in half.
	line := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, masked)
	line = strings.Join(strings.Fields(line), " ")
	if line != masked {
		line = redactText(line)
	}
	return cut(line, 160)
}

func filePath(uri string) string {
	// agy prefixes local paths verbatim. Parsing those as URLs would drop
	// everything after a # or ? and turn a literal %20 into a space.
	if strings.HasPrefix(uri, "file:///") {
		return strings.TrimPrefix(uri, "file://")
	}
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" && u.Path != "" {
		return u.Path
	}
	return uri
}

func addUnique(list *[]string, v string) {
	if v != "" && !slices.Contains(*list, v) {
		*list = append(*list, v)
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// cut shortens s to at most n runes.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// filter selects sessions. Zero fields match everything.
type filter struct {
	since, until     time.Time
	workspace, model string
}

func (f filter) match(c cachedSummary) bool {
	if !f.since.IsZero() && c.latest.Before(f.since) {
		return false
	}
	created := c.created
	if created.IsZero() {
		created = c.updated
	}
	if !f.until.IsZero() && !created.Before(f.until) {
		return false
	}
	return containsFold(c.summary.Workspaces, f.workspace) && containsFold(c.summary.Models, f.model)
}

func containsFold(values []string, want string) bool {
	if want == "" {
		return true
	}
	want = strings.ToLower(want)
	return slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), want) })
}

// candidates drops entries whose files are older than the range, which needs no
// reading: a session's last step is never newer than its files.
func (f filter) candidates(entries []entry) []entry {
	if f.since.IsZero() {
		return entries
	}
	return slices.DeleteFunc(entries, func(e entry) bool { return e.modTime().Before(f.since) })
}

// forEach runs fn over n items on every core, stopping early when ctx ends.
func forEach(ctx context.Context, n int, fn func(int)) error {
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, runtime.GOMAXPROCS(0)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				fn(i)
			}
		}()
	}
	for i := range n {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	return ctx.Err()
}
