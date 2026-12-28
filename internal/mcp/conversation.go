package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
)

// Source states of a conversation: which of its files a listing found and used.
const (
	StateOriginal   = "original"      // read from the session file
	StateBoth       = "original+copy" // read from a saved copy as new as the session file
	StateCopyOnly   = "copy only"     // the session file is gone
	StateOlderCopy  = "older copy"    // read from a copy that may miss the latest steps
	StateUnreadable = "unreadable"
)

// Conversation is one conversation in one store. Unlike the server's tools,
// which take the first store's copy, the command line sees every copy.
type Conversation struct {
	ID      string // as in the file name; pass it through Redact to show it
	Root    string // likewise
	Surface string

	// The rest is set by Describe, with redacted text.
	Title    string
	Active   time.Time // last recorded step, or the last change to its files
	State    string
	Subagent bool
	Unsure   bool   // it may be a subagent's, but its saved data does not tell
	Problem  string // a file that could not be read, even if another could

	entry   entry
	inside  string    // the id it records
	created time.Time // its first recorded step, zero if none has a time
}

// Redact hides what looks like a secret in text.
func Redact(text string) string { return redactText(text) }

// Find returns every copy of the conversation with this id, given in full or as
// Redact shows it, or, if there is none, of those whose id starts with it; an
// empty id returns all. An id also matches a file that cannot be opened, listed
// as unreadable; a listing of all leaves those to the problems. It reads no
// conversation. Letter case tells copies apart only inside one store. The
// problems name what could not be listed.
func (s *Store) Find(id string) (found []Conversation, problems []string) {
	copies, closed, problems := s.scan()
	if id != "" {
		copies = append(copies, closed...)
	}
	for i, p := range problems {
		problems[i] = redactText(p)
	}
	match := func(e entry) bool { return id == "" || strings.EqualFold(e.id, id) || redactText(e.id) == id }
	if !slices.ContainsFunc(copies, match) {
		match = func(e entry) bool { return strings.HasPrefix(strings.ToLower(e.id), strings.ToLower(id)) }
	}
	for _, e := range copies {
		if match(e) {
			c := Conversation{ID: e.id, Root: e.root, Surface: string(e.surface), entry: e}
			if e.closed != nil {
				c.State, c.Problem = StateUnreadable, redactText(e.closed.Error())
			}
			found = append(found, c)
		}
	}
	if id == "" { // An unnamed copy must not turn a listing into an exact lookup.
		return found, problems
	}
	exact := slices.IndexFunc(found, func(c Conversation) bool { return c.ID == id })
	if exact >= 0 && !slices.ContainsFunc(found, func(c Conversation) bool { return c.Root != found[exact].Root }) {
		found = found[exact : exact+1]
	}
	return found, problems
}

// state describes the files behind a readable listing or search hit.
func (e entry) state(from string) string {
	switch {
	case e.blocked || from == "stale-sidecar":
		return StateOlderCopy
	case from == "offline":
		return StateOriginal
	case e.source == "":
		return StateCopyOnly
	default:
		return StateBoth
	}
}

// Describe fills in what a listing shows and sorts the most recently active
// first. Like the server's listing, it reads a saved copy where there is one.
// One that another of those found says it started is a subagent's, so give it
// every conversation to learn that of each.
func (s *Store) Describe(ctx context.Context, found []Conversation) error {
	named := make([][]string, len(found))
	err := forEach(ctx, len(found), func(i int) {
		c := &found[i]
		if c.entry.closed != nil {
			return // Find said all there is to say
		}
		e, sum := c.entry, s.summarize(ctx, c.entry)
		named[i] = sum.others()
		unused := "could not be read"
		if sum.err == nil && e.holdsAnother(sum) {
			// The session file is what opens, unless it cannot be read.
			if opens := s.summarize(ctx, e.original()); opens.err == nil && !strings.EqualFold(opens.recorded, sum.recorded) {
				sum, unused = opens, "holds another conversation"
				named[i] = append(named[i], sum.others()...)
			}
		}
		c.Title, c.Active, c.Subagent, c.Unsure = sum.summary.Title, sum.latest, sum.subagent, sum.unsure
		c.inside, c.created = strings.ToLower(sum.recorded), sum.created
		if sum.err != nil {
			c.State = StateUnreadable
			c.Problem = redactText(sum.err.Error())
			return
		}
		c.State = e.state(sum.summary.Source)
		if c.State == StateOriginal && e.sidecar != "" {
			c.Problem = "the saved copy " + filepath.Base(e.sidecar) + " " + unused + "; the session file was read instead"
		}
	})
	started := map[string]bool{}
	for _, ids := range named {
		for _, id := range ids {
			started[id] = true
		}
	}
	for i := range found {
		if c := &found[i]; started[c.inside] {
			c.Subagent, c.Unsure = true, false
		}
	}
	slices.SortStableFunc(found, func(a, b Conversation) int { return b.Active.Compare(a.Active) })
	return err
}

// original is e without its saved copies.
func (e entry) original() entry {
	e.sidecar, e.older, e.sidecarStamp = "", "", fileStamp{}
	return e
}

// holdsAnother reports whether sum, read from e's saved copy, describes another
// conversation than the session file beside it, as after a restore. A file that
// does not give its id at a glance is taken to hold the one it is named for.
func (e entry) holdsAnother(sum cachedSummary) bool {
	if e.source == "" || e.blocked || sum.summary.Source == "offline" {
		return false
	}
	id, _ := discovery.ReadSQLiteCascadeID(e.source)
	return !strings.EqualFold(cmp.Or(id, e.id), sum.recorded)
}

// AskSession corrects c, listed from a saved copy, by its session file: whether
// that says it is a subagent's and, if the copy is older, when it was last
// active. Decoding a session file takes seconds, so ask only about one that is
// to be opened. A file that cannot be read says nothing, nor does an older one
// beside a session file that cannot be opened: the copy is opened before it.
func (s *Store) AskSession(ctx context.Context, c *Conversation) {
	if c.entry.source == "" || c.entry.blocked || c.State != StateBoth && c.State != StateOlderCopy {
		return
	}
	sum := s.summarize(ctx, c.entry.original())
	if sum.err != nil {
		return
	}
	c.Subagent = c.Subagent || sum.subagent
	if c.State == StateOlderCopy && sum.latest.Before(c.Active) {
		c.Active = sum.latest
	}
}

// Started reports whether another conversation started c: one known already, or
// one of found by a step that only its session file has, as its copy is older. It
// asks those that changed after c began. unread names the ones that could not be
// read as they are now and may have started it.
func (s *Store) Started(ctx context.Context, c Conversation, found []Conversation) (started bool, unread []string) {
	if c.Subagent {
		return true, nil
	}
	asked := slices.DeleteFunc(slices.Clone(found), func(p Conversation) bool {
		return p.entry.key() == c.entry.key() || p.State != StateOlderCopy && p.State != StateUnreadable || p.entry.modTime().Before(c.created)
	})
	sums := make([]cachedSummary, len(asked))
	_ = forEach(ctx, len(asked), func(i int) { // the caller checks ctx
		if p := asked[i]; p.State == StateOlderCopy && !p.entry.blocked && p.entry.source != "" {
			sums[i] = s.summarize(ctx, p.entry.original())
		} else {
			sums[i].err = errors.New("no current session file to read")
		}
	})
	for i, sum := range sums {
		started = started || slices.Contains(sum.others(), c.inside)
		if sum.err != nil {
			unread = append(unread, asked[i].ID)
		}
	}
	return started, unread
}

// readSaved selects the same transcript and reports the same fallback evidence
// for show, brief and history. Its steps still need redaction.
func (s *Store) readSaved(ctx context.Context, c Conversation) (t transcript, source string, warnings []string, err error) {
	e := c.entry
	original, saved := e, e
	original.sidecar, original.older, saved.source = "", "", ""
	tries := []entry{original, saved}
	if e.blocked { // source is at best a file that the blocked one replaced
		slices.Reverse(tries)
	}
	var about provenance
	var from string
	var errs []error
	if e.closed != nil {
		errs = append(errs, maskNames(e, e.closed))
	}
	for _, try := range tries {
		if from != "" || try.key() == "" {
			continue
		}
		used, err := s.load(ctx, try, false, func(data []byte) (err error) {
			if t, err = parseTranscript(data); err == nil {
				about = readProvenance(data)
			}
			return err
		})
		if ctx.Err() != nil {
			return transcript{}, "", nil, ctx.Err()
		}
		if err != nil {
			errs = append(errs, maskNames(e, err))
			continue
		}
		from = used
	}
	if from == "" {
		return transcript{}, "", nil, errors.New(redactText(errors.Join(errs...).Error()))
	}
	warn := func(format string, args ...any) {
		warnings = append(warnings, redactText(fmt.Sprintf(format, args...)))
	}

	source = "session file"
	switch {
	case from == "offline" && e.blocked:
		source = "older session file; the current one could not be opened"
		warn("the current session file could not be opened; showing an older one, which may miss the latest steps")
	case from != "offline":
		source = "saved copy, " + about.evidence()
		t.olderCopy = e.blocked || e.stale() || from == "stale-sidecar"
		switch {
		case from == "stale-sidecar" && e.source == "":
			warn("the newest saved copy could not be read; showing an older one, which may miss the latest steps")
		case e.source == "" && !e.blocked:
			warn("the session file is gone; showing the saved copy, %s", about.evidence())
		case e.stale():
			warn("the session file could not be read; showing a saved copy older than it, which may miss the latest steps")
		default:
			warn("the session file could not be read; showing the saved copy, which may miss the latest steps")
		}
	}
	for _, err := range errs {
		warn("%v", err)
	}
	if about.id == "" && from != "offline" {
		warn("the saved copy does not say which conversation it holds")
	} else if about.id != "" && !strings.EqualFold(about.id, e.id) {
		warn("the file is named for conversation %s but holds conversation %s", redactText(e.id), redactText(about.id))
	}
	warnings = append(warnings, t.endingWarnings...)
	t.summary.ID = about.id
	return t, source, warnings, nil
}

// maskNames masks e's store and file name in err. A file name can itself be an
// assignment, so it is masked as a whole before it becomes part of a longer
// diagnostic.
func maskNames(e entry, err error) error {
	for _, name := range []string{e.root, e.id} {
		if masked := redactText(name); masked != name {
			err = errors.New(strings.ReplaceAll(err.Error(), name, masked))
		}
	}
	return err
}

// Read renders c as redacted Markdown: every step or, when around is not 0,
// that step and up to margin steps on each side. It reads the session file, and
// the saved copy only when that file is gone or cannot be read. The warnings
// name every fallback and everything left out.
func (s *Store) Read(ctx context.Context, c Conversation, around, margin int) (text string, warnings []string, err error) {
	t, source, warnings, err := s.readSaved(ctx, c)
	if err != nil {
		return "", warnings, err
	}
	e := c.entry
	first, last := 1, len(t.steps)
	if around != 0 {
		if around < 1 || around > last {
			return "", warnings, fmt.Errorf("conversation %s has %d step(s); there is no step %d", e.id, last, around)
		}
		margin = min(margin, last)
		first, last = max(first, around-margin), min(last, around+margin)
	}
	var b strings.Builder
	b.WriteString(t.header(redactText(e.id), [2]string{"Store", redactText(e.root)}, [2]string{"Source", source}))
	if last == 0 {
		b.WriteString("- Steps: none\n")
		return b.String(), warnings, nil
	}
	fmt.Fprintf(&b, "- Steps: %d to %d of %d\n", first, last, len(t.steps))
	skipped := 0
	for i := first - 1; i < last; i++ {
		step := t.markdown(i)
		if step == unreadableStep(i) {
			skipped++
		}
		b.WriteString("\n" + step)
	}
	if skipped > 0 {
		warnings = append(warnings, fmt.Sprintf("%d step(s) could not be decoded", skipped))
	}
	for _, end := range t.endings {
		if end.Step >= first && end.Step <= last {
			fmt.Fprintf(&b, "\n%s.\n", end)
		}
	}
	return b.String(), warnings, nil
}

// provenance is what a saved conversation says about itself.
type provenance struct {
	id       string
	verified bool
}

func readProvenance(data []byte) provenance {
	var doc struct {
		CascadeID string `json:"cascadeId"`
	}
	_ = json.Unmarshal(data, &doc) // parseTranscript accepted it
	p := provenance{id: doc.CascadeID}
	if a := completeness.ReadAttestation(data); a != nil {
		digest, err := completeness.PayloadDigest(data)
		p.verified = err == nil && a.Recorded() && a.PayloadDigest == digest
	}
	return p
}

// evidence says what a saved copy proves without its session file: that sync
// compared these contents with the file at the time, or nothing.
func (p provenance) evidence() string {
	if p.verified {
		return "verified against the session file when it was saved"
	}
	return "not verified"
}
