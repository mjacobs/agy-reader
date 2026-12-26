// Package mcp reads saved Antigravity sessions for agents and for the command
// line. Package mcpserver serves it over the Model Context Protocol; this
// package does not import the protocol's SDK, so that agy-reader does not link it.
//
// It reads the trajectory sidecars the watcher keeps and falls back to the
// offline reader behind export-offline. It is read-only by construction: it
// opens session files for reading, contacts no daemon, and offers no tool that
// changes anything. Every string it returns passes through redactText.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type listInput struct {
	Since     string `json:"since,omitempty" jsonschema:"only sessions active at or after this time: YYYY-MM-DD (local) or RFC 3339"`
	Until     string `json:"until,omitempty" jsonschema:"only sessions started by this time: YYYY-MM-DD (local, whole day included) or RFC 3339 (exclusive)"`
	Workspace string `json:"workspace,omitempty" jsonschema:"part of a workspace path, any letter case"`
	Model     string `json:"model,omitempty" jsonschema:"part of a model name, any letter case"`
	Limit     int    `json:"limit,omitempty" jsonschema:"sessions to return (default 20, at most 100)"`
	Offset    int    `json:"offset,omitempty" jsonschema:"sessions to skip; use next_offset from the previous page"`
}

type listOutput struct {
	Sessions   []Summary `json:"sessions"`
	Total      int       `json:"total" jsonschema:"sessions that match the filters"`
	NextOffset int       `json:"next_offset,omitempty" jsonschema:"offset of the next page; absent on the last page"`
	Warnings   []string  `json:"warnings,omitempty"`
}

type searchInput struct {
	Query             string `json:"query" jsonschema:"words that must all appear in one step, any letter case; put a phrase in double quotes"`
	Since             string `json:"since,omitempty" jsonschema:"as in list_sessions"`
	Until             string `json:"until,omitempty" jsonschema:"as in list_sessions"`
	Workspace         string `json:"workspace,omitempty" jsonschema:"as in list_sessions"`
	Model             string `json:"model,omitempty" jsonschema:"as in list_sessions"`
	Limit             int    `json:"limit,omitempty" jsonschema:"sessions to return (default 10, at most 50)"`
	Offset            int    `json:"offset,omitempty" jsonschema:"matching sessions to skip; use next_offset from the previous page"`
	MatchesPerSession int    `json:"matches_per_session,omitempty" jsonschema:"matching steps to show for each session (default 3, at most 20)"`
}

type searchOutput struct {
	Sessions   []SearchHit `json:"sessions" jsonschema:"most recently active first"`
	NextOffset int         `json:"next_offset,omitempty" jsonschema:"offset of the next page; absent on the last page"`
	Warnings   []string    `json:"warnings,omitempty"`

	ListingFailed bool `json:"-"` // the CLI treats a failure to list an explicit store as an error
}

type sessionInput struct {
	SessionID  string `json:"session_id"`
	StartStep  int    `json:"start_step,omitempty" jsonschema:"first step to show, counted from 1 (default 1)"`
	StepOffset int    `json:"step_offset,omitempty" jsonschema:"where to continue inside a step that was split; use the value the previous page gave"`
	MaxSteps   int    `json:"max_steps,omitempty" jsonschema:"steps to show (default 50, at most 500)"`
	MaxChars   int    `json:"max_chars,omitempty" jsonschema:"approximate size of the page in characters (default 30000, at most 100000)"`
}

type callsInput struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name,omitempty" jsonschema:"part of a tool name, any letter case"`
	IncludeResults bool   `json:"include_results,omitempty" jsonschema:"also return what each call produced"`
	MaxChars       int    `json:"max_chars,omitempty" jsonschema:"longest arguments, error or result to return for a call (default 1000, at most 20000)"`
	Limit          int    `json:"limit,omitempty" jsonschema:"calls to return (default 50, at most 200)"`
	Offset         int    `json:"offset,omitempty" jsonschema:"calls to skip; use next_offset from the previous page"`
}

type callsOutput struct {
	SessionID  string     `json:"session_id"`
	Calls      []ToolCall `json:"calls"`
	Total      int        `json:"total" jsonschema:"calls that match the name filter"`
	NextOffset int        `json:"next_offset,omitempty" jsonschema:"offset of the next page; absent on the last page"`
	Warning    string     `json:"warning,omitempty"`
}

// maxCallsPage bounds a get_tool_calls answer, whatever the limits given.
const maxCallsPage = 60000

const staleWarning = "this transcript may miss the most recent steps: the saved copy is older than the session file, which could not be read"

// Answer runs a tool's handler and makes redaction the last thing that happens
// to its answer, errors included. data is nil when the handler returns text,
// which it redacts itself: a page is cut from redacted text, and filtering the
// cut page again could change it where the next page has already moved past.
func Answer[In, Out any](ctx context.Context, in In, handle func(context.Context, In) (Out, error)) (text string, data any, err error) {
	out, err := handle(ctx, in)
	if err != nil {
		return "", nil, errors.New(redactText(err.Error()))
	}
	if text, ok := any(out).(string); ok {
		return text, nil, nil
	}
	data, err = redactOutput(out)
	return "", data, err
}

// redactOutput applies redactText to every string in a tool's answer.
func redactOutput(out any) (any, error) {
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	return redactStrings(v), nil
}

func redactStrings(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for key, child := range t {
			t[key] = redactStrings(child)
		}
	case []any:
		for i, child := range t {
			t[i] = redactStrings(child)
		}
	case string:
		return redactText(t)
	}
	return v
}

// ListSessions lists sessions by last activity.
func (s *Store) ListSessions(ctx context.Context, in listInput) (listOutput, error) {
	f, err := newFilter(in.Since, in.Until, in.Workspace, in.Model)
	if err != nil {
		return listOutput{}, err
	}
	entries, warnings := s.entries()
	entries = f.candidates(entries)
	found := make([]cachedSummary, len(entries))
	if err := forEach(ctx, len(entries), func(i int) { found[i] = s.summarize(ctx, entries[i]) }); err != nil {
		return listOutput{}, err
	}
	var unreadable []string
	found = slices.DeleteFunc(found, func(c cachedSummary) bool {
		if c.err != nil {
			unreadable = append(unreadable, c.summary.ID)
			return true
		}
		return !f.match(c)
	})
	if n := len(unreadable); n > 0 {
		warnings = append(warnings, fmt.Sprintf("%d session(s) could not be read and are not listed: %s", n, cut(strings.Join(unreadable, ", "), 200)))
	}
	slices.SortStableFunc(found, func(a, b cachedSummary) int { return b.updated.Compare(a.updated) })
	out := listOutput{Sessions: []Summary{}, Total: len(found), Warnings: warnings}
	from, to, next := window(len(found), in.Offset, clamp(in.Limit, 20, 100))
	for _, c := range found[from:to] {
		out.Sessions = append(out.Sessions, c.summary)
	}
	out.NextOffset = next
	return out, nil
}

// SearchSessions finds the sessions with a step that holds every word of a query.
func (s *Store) SearchSessions(ctx context.Context, in searchInput) (searchOutput, error) {
	if len(searchTerms(in.Query)) == 0 {
		return searchOutput{}, errors.New("query must contain at least one word")
	}
	f, err := newFilter(in.Since, in.Until, in.Workspace, in.Model)
	if err != nil {
		return searchOutput{}, err
	}
	entries, warnings := s.entries()
	skip, limit := max(in.Offset, 0), clamp(in.Limit, 10, 50)
	res, err := s.search(ctx, f.candidates(entries), f, in.Query, skip, limit, clamp(in.MatchesPerSession, 3, 20))
	if err != nil {
		return searchOutput{}, err
	}
	out := searchOutput{Sessions: res.hits, Warnings: warnings, ListingFailed: len(warnings) > 0}
	if out.Sessions == nil {
		out.Sessions = []SearchHit{}
	}
	if res.more {
		out.NextOffset = skip + limit
	}
	if res.failed > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) could not be read and were not searched", res.failed))
	}
	if res.skipped > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d step(s) could not be decoded and were not searched", res.skipped))
	}
	if res.stale > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d session(s) were searched in a saved copy older than the session file or another saved copy, so their latest steps may be missing", res.stale))
	}
	return out, nil
}

// transcript reads the newest readable version of e.
func (s *Store) transcript(ctx context.Context, e entry) (t transcript, from string, err error) {
	from, err = s.load(ctx, e, true, func(data []byte) (err error) {
		t, err = parseTranscript(data)
		return err
	})
	return t, from, err
}

// header is the redacted start of a rendered session: what is known about it,
// then the lines in more. Empty values are left out.
func (t transcript) header(id string, more ...[2]string) string {
	sum := t.summary
	var b strings.Builder
	fmt.Fprintf(&b, "# Antigravity session %s\n", id)
	for _, line := range append([][2]string{
		{"Title", sum.Title}, {"Created", sum.Created}, {"Updated", sum.Updated},
		{"Workspaces", strings.Join(sum.Workspaces, ", ")}, {"Models", strings.Join(sum.Models, ", ")},
		{"Started by session", sum.ParentID},
	}, more...) {
		if line[1] != "" {
			fmt.Fprintf(&b, "- %s: %s\n", line[0], line[1])
		}
	}
	return redactText(b.String())
}

// GetSession returns one page of a transcript as Markdown.
func (s *Store) GetSession(ctx context.Context, in sessionInput) (string, error) {
	e, err := s.find(in.SessionID)
	if err != nil {
		return "", err
	}
	t, from, err := s.transcript(ctx, e)
	if err != nil {
		return "", err
	}
	p, err := t.page(max(in.StartStep, 1), max(in.StepOffset, 0), clamp(in.MaxSteps, 50, 500), clamp(in.MaxChars, 30000, 100000))
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var warnings []string
	if e.blocked {
		warnings = append(warnings, "this transcript may miss the most recent steps because the current session file could not be opened")
	} else if from == "stale-sidecar" && e.source == "" {
		warnings = append(warnings, "this transcript may miss the most recent steps because the newest saved copy could not be read")
	} else if from == "stale-sidecar" {
		warnings = append(warnings, staleWarning)
	}
	warning := strings.Join(append(warnings, t.endingWarnings...), ". ")
	var b strings.Builder
	b.WriteString(t.header(e.id, [2]string{"Source", from}, [2]string{"Warning", warning}))
	if len(t.steps) == 0 {
		b.WriteString("- Steps: none\n")
	} else {
		fmt.Fprintf(&b, "- Steps: %d to %d of %d\n\n%s\n---\n", p.first, p.last, len(t.steps), p.text)
	}
	switch {
	case p.nextOffset > 0:
		fmt.Fprintf(&b, "Step %d continues. Next page: start_step=%d, step_offset=%d\n", p.nextStep, p.nextStep, p.nextOffset)
	case p.nextStep > 0:
		fmt.Fprintf(&b, "Next page: start_step=%d\n", p.nextStep)
	case len(t.endings) > 0 || warning != "":
		// Keep even a long series of interruptions from overwhelming a page.
		first := max(0, len(t.endings)-5)
		if first > 0 {
			fmt.Fprintf(&b, "%d earlier turn ending(s) omitted.\n", first)
		}
		for _, end := range t.endings[first:] {
			fmt.Fprintf(&b, "%s.\n", end)
		}
		b.WriteString("End of recorded steps.\n")
	case len(t.steps) > 0:
		b.WriteString("End of session.\n")
	}
	return b.String(), nil
}

// GetToolCalls lists a session's tool calls.
func (s *Store) GetToolCalls(ctx context.Context, in callsInput) (callsOutput, error) {
	e, err := s.find(in.SessionID)
	if err != nil {
		return callsOutput{}, err
	}
	t, from, err := s.transcript(ctx, e)
	if err != nil {
		return callsOutput{}, err
	}
	calls := slices.DeleteFunc(t.toolCalls(), func(c ToolCall) bool {
		return !strings.Contains(strings.ToLower(c.Name), strings.ToLower(in.Name))
	})
	out := callsOutput{SessionID: e.id, Calls: []ToolCall{}, Total: len(calls)}
	if from == "stale-sidecar" {
		out.Warning = staleWarning
	}
	first, to, next := window(len(calls), in.Offset, clamp(in.Limit, 50, 200))
	size := 0
	for i := first; i < to; i++ {
		c := calls[i]
		t.fill(&c, in.IncludeResults, clamp(in.MaxChars, 1000, 20000))
		size += len(c.Arguments) + len(c.Error) + len(c.Result)
		if size > maxCallsPage && i > first {
			next = i
			break
		}
		out.Calls = append(out.Calls, c)
	}
	out.NextOffset = next
	return out, nil
}

func newFilter(since, until, workspace, model string) (filter, error) {
	f := filter{workspace: strings.TrimSpace(workspace), model: strings.TrimSpace(model)}
	var err error
	if f.since, _, err = parseTime("since", since); err != nil {
		return f, err
	}
	var day bool
	if f.until, day, err = parseTime("until", until); err != nil {
		return f, err
	}
	if day { // the whole day counts
		f.until = f.until.AddDate(0, 0, 1)
	}
	return f, nil
}

func parseTime(name, v string) (t time.Time, day bool, err error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false, nil
	}
	if t, err = time.ParseInLocation("2006-01-02", v, time.Local); err == nil {
		return t, true, nil
	}
	if t, err = time.Parse(time.RFC3339, v); err != nil {
		return t, false, fmt.Errorf("%s must be YYYY-MM-DD or an RFC 3339 time such as 2026-01-31T09:00:00Z", name)
	}
	return t, false, nil
}

func clamp(v, fallback, most int) int {
	if v <= 0 {
		return fallback
	}
	return min(v, most)
}

// window bounds a page of n items. next is 0 on the last page.
func window(n, offset, limit int) (from, to, next int) {
	from = min(max(offset, 0), n)
	to = min(from+limit, n)
	if to < n {
		next = to
	}
	return from, to, next
}
