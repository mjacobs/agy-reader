// Package usage totals model token usage recorded in trajectory sidecars.
//
// Every model call a conversation makes leaves one generatorMetadata entry in
// its sidecar. The entry's chatModel.usage holds the call's response id, the
// model, and its token counts: inputTokens (input not served from the prompt
// cache), cacheReadTokens (input served from the cache) and outputTokens.
// When the daemon retried the call, chatModel.retryInfos repeats the usage of
// each attempt; chatModel.usage already holds their sum, so retry entries are
// never counted on their own.
//
// The same call can appear in more than one sidecar (a restored or copied
// conversation), so calls are counted once per response id.
//
// The task view (BuildTasks) groups the same calls by session and by the
// parent links saved in the sidecars.
//
// The package reads sidecar files only. It never contacts the daemon and
// never writes to a session root.
package usage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Call is one model call recorded in a sidecar.
type Call struct {
	ResponseID string    `json:"responseId"`
	Session    string    `json:"session"`
	Root       string    `json:"root"`
	Model      string    `json:"model"`
	Time       time.Time `json:"time"`
	// Uncached is input the model processed without the prompt cache.
	Uncached int64 `json:"uncachedInput"`
	// Cached is input read from the prompt cache.
	Cached int64 `json:"cachedInput"`
	Output int64 `json:"output"`

	// The task view reads these; the report leaves them out.

	// Steps are the display numbers, from 1, of the steps the call generated.
	Steps []int `json:"-"`
	// Attempts counts the call's retryInfos entries, and FailedAttempts
	// those that record an error.
	Attempts       int `json:"-"`
	FailedAttempts int `json:"-"`
}

// Totals sums a set of calls.
type Totals struct {
	Calls    int   `json:"calls"`
	Uncached int64 `json:"uncachedInput"`
	Cached   int64 `json:"cachedInput"`
	Output   int64 `json:"output"`
}

// Add counts one call.
func (t *Totals) Add(c Call) {
	t.Calls++
	t.Uncached += c.Uncached
	t.Cached += c.Cached
	t.Output += c.Output
}

// Tokens is all input and output tokens.
func (t Totals) Tokens() int64 { return t.Uncached + t.Cached + t.Output }

// CacheHitRate is the share of input served from the prompt cache, 0 to 1.
func (t Totals) CacheHitRate() float64 {
	in := t.Uncached + t.Cached
	if in == 0 {
		return 0
	}
	return float64(t.Cached) / float64(in)
}

// Scan is the result of reading sidecars.
type Scan struct {
	// Calls holds each call once, sorted by time, then response id.
	Calls []Call
	// Sidecars is the number of sidecar files read.
	Sidecars int
	// Duplicates counts call records skipped because an earlier record had
	// the same response id.
	Duplicates int
	// Undated counts calls whose generated steps carry no creation time.
	// They cannot be placed in a time range and are left out of Calls.
	Undated int
	// Unreadable lists sidecars that could not be read or parsed, with why.
	Unreadable []string
	// SkippedRoots lists session directories that could not be listed, with
	// why, when ScanRoots was asked to skip them.
	SkippedRoots []string
}

// sidecarDirs are the root subdirectories that hold sessions and their
// sidecars.
var sidecarDirs = []string{"conversations", "implicit"}

// ScanRoots reads every *.trajectory.json sidecar under the session roots.
// A root, or a subdirectory of one, that does not exist is skipped. A
// directory that cannot be listed is an error, or with skipUnreadable is
// recorded in SkippedRoots and skipped.
//
// Either way, a scan that met an unreadable directory or sidecar and read no
// sidecar at all fails: a report built from nothing must not pass for one that
// found no calls. With at least one sidecar read, the problems are only
// reported in SkippedRoots and Unreadable.
func ScanRoots(roots []string, skipUnreadable bool) (Scan, error) {
	return scanRoots(roots, skipUnreadable, nil)
}

// visitFunc sees each sidecar that was read and parsed, in read order, with
// the number of its calls that have no time and the response ids of its
// records that were skipped as repeats.
type visitFunc func(f sidecarFile, data []byte, undated int, repeated []string)

func scanRoots(roots []string, skipUnreadable bool, visit visitFunc) (Scan, error) {
	var files []sidecarFile
	var skipped []string
	for _, root := range roots {
		for _, sub := range sidecarDirs {
			dir := filepath.Join(root, sub)
			entries, err := os.ReadDir(dir)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if skipUnreadable {
					skipped = append(skipped, fmt.Sprintf("%s: %v", dir, err))
					continue
				}
				return Scan{}, fmt.Errorf("usage: list %s: %w", dir, err)
			}
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".trajectory.json") {
					continue
				}
				files = append(files, sidecarFile{root: root, path: filepath.Join(dir, e.Name())})
			}
		}
	}
	s := scanFiles(files, visit)
	if problems := append(append([]string(nil), skipped...), s.Unreadable...); s.Sidecars == 0 && len(problems) > 0 {
		return Scan{}, fmt.Errorf("usage: no sidecar could be read: %s", strings.Join(problems, "; "))
	}
	s.SkippedRoots = skipped
	return s, nil
}

type sidecarFile struct {
	root string
	path string
}

func scanFiles(files []sidecarFile, visit visitFunc) Scan {
	// Read in a fixed order so a call found in several sidecars is always
	// attributed to the same one.
	sort.Slice(files, func(i, j int) bool {
		if files[i].root != files[j].root {
			return files[i].root < files[j].root
		}
		return files[i].path < files[j].path
	})
	var s Scan
	seen := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			s.Unreadable = append(s.Unreadable, fmt.Sprintf("%s: %v", f.path, err))
			continue
		}
		calls, undated, err := ParseSidecar(data)
		if err != nil {
			s.Unreadable = append(s.Unreadable, fmt.Sprintf("%s: %v", f.path, err))
			continue
		}
		s.Sidecars++
		s.Undated += undated
		var repeated []string
		for _, c := range calls {
			if seen[c.ResponseID] {
				s.Duplicates++
				repeated = append(repeated, c.ResponseID)
				continue
			}
			seen[c.ResponseID] = true
			c.Root = f.root
			if c.Session == "" {
				c.Session = strings.TrimSuffix(filepath.Base(f.path), ".trajectory.json")
			}
			s.Calls = append(s.Calls, c)
		}
		if visit != nil {
			visit(f, data, undated, repeated)
		}
	}
	sort.SliceStable(s.Calls, func(i, j int) bool {
		if !s.Calls[i].Time.Equal(s.Calls[j].Time) {
			return s.Calls[i].Time.Before(s.Calls[j].Time)
		}
		return s.Calls[i].ResponseID < s.Calls[j].ResponseID
	})
	return s
}

// tokenCount accepts a count written as a JSON string (protobuf int64) or a
// JSON number.
type tokenCount int64

func (n *tokenCount) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		b = []byte(s)
	}
	v, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return fmt.Errorf("token count %q: %w", b, err)
	}
	*n = tokenCount(v)
	return nil
}

// label accepts a JSON string, or a number written in its place (a model the
// writer could not name), as text. Any other value reads as empty, so the
// next name in the fallback chain is used. A label is only ever shown, so an
// unexpected type must not cost the file its token counts.
type label string

func (l *label) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		*l = label(s)
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) == nil {
		*l = label(n.String())
	}
	return nil
}

type sidecarDoc struct {
	CascadeID         label `json:"cascadeId"`
	GeneratorMetadata []struct {
		StepIndices []int `json:"stepIndices"`
		ChatModel   *struct {
			// Kept raw so an unexpected shape cannot cost the file its
			// token counts.
			RetryInfos json.RawMessage `json:"retryInfos"`

			Model            label `json:"model"`
			ModelDisplayName label `json:"modelDisplayName"`
			ResponseModel    label `json:"responseModel"`
			Usage            *struct {
				Model           label      `json:"model"`
				ResponseID      string     `json:"responseId"`
				InputTokens     tokenCount `json:"inputTokens"`
				CacheReadTokens tokenCount `json:"cacheReadTokens"`
				OutputTokens    tokenCount `json:"outputTokens"`
			} `json:"usage"`
		} `json:"chatModel"`
	} `json:"generatorMetadata"`
	Steps []struct {
		Metadata struct {
			CreatedAt string `json:"createdAt"`
		} `json:"metadata"`
	} `json:"steps"`
}

// ParseSidecar returns the model calls recorded in one sidecar. A call is
// timed by the earliest creation time among the steps it generated; calls
// with no such time are counted in undated and not returned. Entries with no
// response id and no token counts record no billed call (a request that failed
// before the model answered) and are skipped; token counts without a response
// id cannot be deduplicated, so they make the sidecar unreadable.
func ParseSidecar(data []byte) (calls []Call, undated int, err error) {
	var doc sidecarDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, 0, err
	}
	for _, g := range doc.GeneratorMetadata {
		cm := g.ChatModel
		if cm == nil || cm.Usage == nil {
			continue
		}
		if cm.Usage.ResponseID == "" {
			if cm.Usage.InputTokens != 0 || cm.Usage.CacheReadTokens != 0 || cm.Usage.OutputTokens != 0 {
				return nil, 0, errors.New("model call has token counts but no response id")
			}
			continue
		}
		var at time.Time
		for _, i := range g.StepIndices {
			if i < 0 || i >= len(doc.Steps) {
				continue
			}
			t, err := time.Parse(time.RFC3339Nano, doc.Steps[i].Metadata.CreatedAt)
			if err != nil {
				continue
			}
			if at.IsZero() || t.Before(at) {
				at = t
			}
		}
		if at.IsZero() {
			undated++
			continue
		}
		model := firstNonEmpty(string(cm.ModelDisplayName), string(cm.ResponseModel), string(cm.Usage.Model), string(cm.Model), "unknown")
		calls = append(calls, Call{
			ResponseID: cm.Usage.ResponseID,
			Session:    string(doc.CascadeID),
			Model:      model,
			Time:       at,
			Uncached:   int64(cm.Usage.InputTokens),
			Cached:     int64(cm.Usage.CacheReadTokens),
			Output:     int64(cm.Usage.OutputTokens),
			Steps:      displaySteps(g.StepIndices, len(doc.Steps)),
		})
		last := &calls[len(calls)-1]
		last.Attempts, last.FailedAttempts = countAttempts(cm.RetryInfos)
	}
	return calls, undated, nil
}

// displaySteps turns the step indices a call generated into the step numbers
// transcripts show, in order, leaving out indices with no step.
func displaySteps(indices []int, steps int) []int {
	out := []int{}
	for _, i := range indices {
		if i >= 0 && i < steps {
			out = append(out, i+1)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func countAttempts(raw json.RawMessage) (attempts, failed int) {
	var entries []struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return 0, 0
	}
	for _, e := range entries {
		if v := string(e.Error); v != "" && v != "null" && v != `""` {
			failed++
		}
	}
	return len(entries), failed
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// Group is the totals for one key (a day, a session or a model).
type Group struct {
	Key string `json:"key"`
	Totals
}

// Report summarises the calls in a time range.
type Report struct {
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
	Total      Totals    `json:"total"`
	ByDay      []Group   `json:"byDay"`
	BySession  []Group   `json:"bySession"`
	ByModel    []Group   `json:"byModel"`
	LargeInput []Call    `json:"largeUncachedInput"`
	// LargeInputThreshold is the uncached input, in tokens, at or above which
	// a call is listed in LargeInput.
	LargeInputThreshold int64 `json:"largeUncachedInputThreshold"`
}

// Build totals the calls whose time falls in [since, until). A zero bound is
// open. Days are calendar days in loc.
func Build(calls []Call, since, until time.Time, loc *time.Location, largeInput int64) Report {
	r := Report{Since: since, Until: until, LargeInputThreshold: largeInput}
	days := map[string]*Totals{}
	sessions := map[string]*Totals{}
	models := map[string]*Totals{}
	add := func(m map[string]*Totals, key string, c Call) {
		t := m[key]
		if t == nil {
			t = &Totals{}
			m[key] = t
		}
		t.Add(c)
	}
	for _, c := range calls {
		if !since.IsZero() && c.Time.Before(since) {
			continue
		}
		if !until.IsZero() && !c.Time.Before(until) {
			continue
		}
		r.Total.Add(c)
		add(days, c.Time.In(loc).Format("2006-01-02"), c)
		add(sessions, c.Session, c)
		add(models, c.Model, c)
		if largeInput > 0 && c.Uncached >= largeInput {
			r.LargeInput = append(r.LargeInput, c)
		}
	}
	r.ByDay = groups(days)
	sort.Slice(r.ByDay, func(i, j int) bool { return r.ByDay[i].Key < r.ByDay[j].Key })
	r.BySession = byTokens(groups(sessions))
	r.ByModel = byTokens(groups(models))
	return r
}

func groups(m map[string]*Totals) []Group {
	out := make([]Group, 0, len(m))
	for k, t := range m {
		out = append(out, Group{Key: k, Totals: *t})
	}
	return out
}

// byTokens orders groups by total tokens, largest first, then by key.
func byTokens(g []Group) []Group {
	sort.Slice(g, func(i, j int) bool {
		if a, b := g[i].Tokens(), g[j].Tokens(); a != b {
			return a > b
		}
		return g[i].Key < g[j].Key
	})
	return g
}
