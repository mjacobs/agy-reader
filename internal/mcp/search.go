package mcp

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
)

// SearchInput lets the command line use the same query as search_sessions.
type SearchInput = searchInput

// Match is one step that holds every search term.
type Match struct {
	Step    int    `json:"step" jsonschema:"step number; pass it to get_session as start_step to read around it"`
	Type    string `json:"type,omitempty" jsonschema:"kind of step, such as USER_INPUT, PLANNER_RESPONSE or RUN_COMMAND"`
	Snippet string `json:"snippet"`
}

// SearchHit is one session with matching steps.
type SearchHit struct {
	Summary
	MatchingSteps int     `json:"matching_steps"`
	Matches       []Match `json:"matches" jsonschema:"the first matching steps"`

	// Only the CLI needs the store for show --root. Redact Root before use.
	Root  string `json:"-"`
	State string `json:"-"`
}

// searchTerms splits a query into lower-case terms. Double quotes keep a phrase
// together.
func searchTerms(query string) []string {
	var terms []string
	for i, part := range strings.Split(strings.ToLower(query), `"`) {
		if i%2 == 1 {
			if phrase := strings.TrimSpace(part); phrase != "" {
				terms = append(terms, phrase)
			}
			continue
		}
		terms = append(terms, strings.Fields(part)...)
	}
	return terms
}

// asciiRuns returns the runs of ASCII letters and digits in the terms.
func asciiRuns(terms []string) []string {
	var runs []string
	for _, term := range terms {
		runs = append(runs, strings.FieldsFunc(term, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9')
		})...)
	}
	return runs
}

func lowerASCII(data []byte) []byte {
	out := make([]byte, len(data))
	for i, c := range data {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// holdsRuns is false only for data that certainly lacks one of the runs.
func holdsRuns(data []byte, runs []string) bool {
	lower := lowerASCII(data)
	var decoded []byte // read once a run is missing: a link's label shows a name decoded
	for _, run := range runs {
		if bytes.Contains(lower, []byte(run)) || piecesHoldRun(lower, run) {
			continue
		}
		if decoded == nil {
			decoded = lowerASCII(decodedWords(data))
		}
		if !bytes.Contains(decoded, []byte(run)) {
			// A JSON writer may spell even an ASCII letter as a Unicode escape.
			return bytes.Contains(data, []byte(`\u00`)) || foldsToASCII(data) || foldsToASCII(decoded)
		}
	}
	return true
}

// decodedWords returns the words of data that have a percent escape, with each
// escape decoded once.
func decodedWords(data []byte) []byte {
	var out []byte
	for {
		i := bytes.IndexByte(data, '%')
		if i < 0 {
			return out
		}
		for i > 0 && isNameByte(data[i-1]) {
			i--
		}
		for data = data[i:]; len(data) > 0 && (isNameByte(data[0]) || data[0] == '%'); data = data[1:] {
			c := data[0]
			if d, ok := escapedByte(data); ok {
				c, data = d, data[2:]
			}
			out = append(out, c)
		}
		out = append(out, ' ')
	}
}

var textKey = []byte(`"text"`)

// piecesHoldRun reports a run that may lie across pieces of one reply, each
// saved as a "text" string of its own. Other records with a "text" string can
// sit between two pieces, such as a thought summary, a citation or a tool's
// arguments, so any string may continue the run or be passed over. That lets
// too much through, never too little: the caller checks the real text later.
func piecesHoldRun(lower []byte, run string) bool {
	if len(run) < 2 {
		return false // too short to be split
	}
	// started[n] says that strings so far can end in the first n bytes of run.
	started := make([]bool, len(run))
	for {
		at := bytes.Index(lower, textKey)
		if at < 0 {
			return false
		}
		lower = lower[at+len(textKey):]
		value := bytes.TrimLeft(lower, " \t\r\n:")
		if len(value) == 0 || value[0] != '"' {
			continue // an object that holds the string
		}
		value = value[1:]
		end := 0
		for end < len(value) && value[end] != '"' {
			if value[end] == '\\' {
				end++
			}
			end++
		}
		end = min(end, len(value))
		piece := value[:end]
		lower = value[end:]
		if len(piece) == 0 {
			continue
		}
		// Longest first, so that one string is not used twice.
		for n := len(run) - 1; n > 0; n-- {
			if !started[n] {
				continue
			}
			rest := run[n:]
			if len(piece) >= len(rest) {
				if string(piece[:len(rest)]) == rest {
					return true
				}
			} else if string(piece) == rest[:len(piece)] {
				started[n+len(piece)] = true
			}
		}
		for n := min(len(piece), len(run)-1); n > 0; n-- {
			if string(piece[len(piece)-n:]) == run[:n] {
				started[n] = true
			}
		}
	}
}

// foldsToASCII reports the two letters outside ASCII whose lower case is an
// ASCII letter, the dotted capital I and the Kelvin sign, plain or escaped.
// Text that holds one cannot be ruled out by its bytes.
func foldsToASCII(data []byte) bool {
	for _, letter := range []string{"\u0130", "\u212a", `\u0130`, `\u212a`, `\u212A`} {
		if bytes.Contains(data, []byte(letter)) {
			return true
		}
	}
	return false
}

func containsAll(text string, terms []string) bool {
	for _, term := range terms {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

var (
	// The line of an attachment, or of a file that was viewed or edited, in a
	// rendered step, with the link's label apart. Viewed lines can follow the link.
	fileLineRe = regexp.MustCompile(`(?m)^((?:- \*\*(?:Stored Media|Source File)|(?:- )?\*\*File):\*\* \[)(.*)(\]\([^()\s]*\)(?: \((?:Lines \d+-\d+|From line \d+)\))?)$`)
	// What the renderer writes in a label for a character of the name. In the label
	// of a file, a reference such as &lt; is part of the name and is itself escaped.
	labelEscapeRe = regexp.MustCompile(`\\[[:punct:]]|&#91;|&#93;|&lt;|&gt;`)
	labelEntities = map[string]string{"&#91;": "[", "&#93;": "]", "&lt;": "<", "&gt;": ">"}
)

// shownNames writes the names in links to files and attachments as a Markdown
// reader shows them, so that a search for a name finds it: the renderer escapes
// the underscore in draft_v2.pdf, for one. Only the text to search changes.
func shownNames(text string) string {
	if !strings.Contains(text, ":** [") {
		return text // no link line, so spare the pattern
	}
	return fileLineRe.ReplaceAllStringFunc(text, func(line string) string {
		m := fileLineRe.FindStringSubmatch(line)
		return m[1] + labelEscapeRe.ReplaceAllStringFunc(m[2], func(written string) string {
			if written[0] == '\\' {
				return written[1:]
			}
			return labelEntities[written]
		}) + m[3]
	})
}

// searchSession returns the steps of one session that hold every term. Only
// redacted text counts as a match: a query that guesses at a hidden value must
// get the same answer whether or not the guess is right.
func searchSession(ctx context.Context, data []byte, terms, runs []string, maxMatches int) (matches []Match, total int, err error) {
	if !holdsRuns(data, runs) {
		return nil, 0, nil
	}
	t, err := parseSteps(data)
	if err != nil {
		return nil, 0, err
	}
	for i := range t.steps {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if !holdsRuns(t.steps[i], runs) {
			continue
		}
		raw := t.rawMarkdown(i)
		if raw == unreadableStep(i) || !containsAll(strings.ToLower(raw), terms) && !containsAll(strings.ToLower(shownNames(raw)), terms) {
			continue
		}
		text := t.markdown(i)
		if !containsAll(strings.ToLower(text), terms) {
			// Redacted again: a name can look like a secret once it is plain.
			text = redactText(shownNames(text))
			if !containsAll(strings.ToLower(text), terms) {
				continue
			}
		}
		total++
		if len(matches) < maxMatches {
			matches = append(matches, Match{Step: i + 1, Type: stepType(text), Snippet: snippet(text, terms[0])})
		}
	}
	return matches, total, nil
}

// stepType reads the type from a rendered step's heading.
func stepType(text string) string {
	heading, _, _ := strings.Cut(text, "\n")
	_, rest, _ := strings.Cut(heading, ": ")
	kind, _, _ := strings.Cut(rest, " (")
	return kind
}

// snippet returns the text around term on one line.
func snippet(text, term string) string {
	const budget = 300 - 2 // leave room for both ellipses
	width := min(len([]rune(term)), budget)
	around := min(140, (budget-width)/2)
	// Lower-casing maps rune to rune, so rune offsets agree.
	r, lower := []rune(text), strings.ToLower(text)
	at := len([]rune(lower[:max(strings.Index(lower, term), 0)]))
	from, to := max(at-around, 0), min(at+width+around, len(r))
	out := strings.Join(strings.Fields(string(r[from:to])), " ")
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}

type searchResult struct {
	hits    []SearchHit
	more    bool
	failed  int // could not be read
	skipped int // steps that could not be decoded
	stale   int // searched in a copy older than the session file
}

// search scans sessions, the most recently active first, and stops once it has
// skip+limit hits and knows whether there are more. The order comes from the
// steps, as in a listing: a file that was copied or restored is newer than the
// session in it. Nothing is indexed on disk: an index would be a
// second, unmanaged copy of private transcripts.
func (s *Store) search(ctx context.Context, entries []entry, f filter, query string, skip, limit, maxMatches int) (searchResult, error) {
	terms := searchTerms(query)
	runs := asciiRuns(terms)
	var res searchResult
	var failed, skipped, stale atomic.Int64
	type candidate struct {
		entry
		cachedSummary
	}
	all := make([]candidate, len(entries))
	if err := forEach(ctx, len(entries), func(i int) { all[i] = candidate{entries[i], s.summarize(ctx, entries[i])} }); err != nil {
		return res, err
	}
	// Missing or outdated metadata cannot rule out a session. Keep those
	// entries so the warning survives even when a filter excludes the hit.
	all = slices.DeleteFunc(all, func(c candidate) bool {
		return c.err == nil && c.summary.Source != "stale-sidecar" && !f.match(c.cachedSummary)
	})
	slices.SortStableFunc(all, func(a, b candidate) int { return b.updated.Compare(a.updated) })
	// Start small, since a common word fills a page from the newest sessions.
	for start, batch := 0, 32; start < len(all); start, batch = start+batch, min(batch*2, 512) {
		part := all[start:min(start+batch, len(all))]
		found := make([]*SearchHit, len(part))
		err := forEach(ctx, len(part), func(i int) {
			e := part[i].entry
			var matches []Match
			var total int
			var read cachedSummary
			from, err := s.load(ctx, e, false, func(data []byte) (err error) {
				matches, total, err = searchSession(ctx, data, terms, runs, maxMatches)
				// The file may have changed since it was summarized: the hit
				// describes the copy its matches come from.
				if err == nil && total > 0 {
					read, err = parseSummary(data)
				}
				return err
			})
			if err != nil {
				failed.Add(1)
				return
			}
			if from == "stale-sidecar" {
				stale.Add(1)
			}
			if total == 0 {
				skipped.Add(int64(part[i].skipped))
				return
			}
			skipped.Add(int64(read.skipped))
			read.complete(e, from)
			if f == (filter{}) || f.match(read) {
				found[i] = &SearchHit{Summary: read.summary, MatchingSteps: total, Matches: matches,
					Root: e.root, State: e.state(from)}
			}
		})
		if err != nil {
			return res, err
		}
		for _, hit := range found {
			if hit != nil {
				res.hits = append(res.hits, *hit)
			}
		}
		if len(res.hits)-skip > limit {
			break
		}
	}
	res.failed, res.skipped, res.stale = int(failed.Load()), int(skipped.Load()), int(stale.Load())
	res.hits = res.hits[min(skip, len(res.hits)):]
	if len(res.hits) > limit {
		res.hits, res.more = res.hits[:limit], true
	}
	return res, nil
}
