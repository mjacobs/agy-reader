package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/mcp"
)

// RunSearch searches saved conversations without contacting Antigravity.
func RunSearch(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	err := runSearch(ctx, argv, stdout, redactedWriter{stderr})
	if err != nil {
		text := mcp.Redact(err.Error())
		if strings.ContainsFunc(text, unicode.IsControl) {
			text = maskedLine(text, len(text))
		}
		if text != err.Error() {
			return errors.New(text)
		}
	}
	return err
}

func runSearch(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootsFlag RootsFlag
	var in mcp.SearchInput
	fs.Var(&rootsFlag, "root", "Session root (repeatable, defaults to the --list roots)")
	fs.StringVar(&in.Workspace, "workspace", "", "Part of a workspace path, any letter case")
	fs.StringVar(&in.Model, "model", "", "Part of a model name, any letter case")
	fs.StringVar(&in.Since, "since", "", "Active at or after this local date (YYYY-MM-DD) or RFC 3339 time")
	fs.StringVar(&in.Until, "until", "", "Started by this local date (inclusive) or before this RFC 3339 time")
	fs.IntVar(&in.Limit, "limit", 0, "Conversations per page (default 10, at most 50)")
	fs.IntVar(&in.Offset, "offset", 0, "Matching conversations to skip")
	fs.IntVar(&in.MatchesPerSession, "matches-per-session", 0, "Steps to show per conversation (default 3, at most 20)")
	format := fs.String("format", "text", "Output format: text or json")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader search [flags] WORDS...

Search saved steps offline, most recently active conversations first.
All words must occur in the same step, in any order and letter case.
Keep double quotes around a phrase: agy-reader search '"health check"'
Use -- before a query that includes flags: agy-reader search -- test --verbose
Values that look like secrets are hidden before matching.

`)
		fs.PrintDefaults()
	}
	// parseFlagsAndWords resumes parsing after each word. Keep everything
	// after -- literal, including later words that look like flags.
	var literal []string
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			argv, literal = argv[:i], argv[i+1:]
			break
		}
		if arg != "-" && strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") {
			i++ // every search flag takes a value, which can itself be --
		}
	}
	words, err := parseFlagsAndWords(fs, argv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	words = append(words, literal...)
	in.Query = strings.Join(words, " ")
	switch {
	case len(words) == 0:
		fs.Usage()
		return errors.New("search needs at least one word")
	case *format != "text" && *format != "json":
		return errors.New("search --format must be text or json")
	case slices.Contains(rootsFlag, ""):
		return errors.New("search --root needs a directory")
	case in.Limit < 0 || in.Offset < 0 || in.MatchesPerSession < 0:
		return errors.New("search --limit, --offset and --matches-per-session cannot be negative")
	}

	roots, problems, err := ResolveRootsWithProblems(rootsFlag)
	if err != nil {
		return err
	}
	explicit := len(rootsFlag) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	if explicit {
		// Absent default stores are normal. A typo in --root must not
		// look like a successful search of an empty store.
		for _, root := range roots {
			if info, err := os.Stat(root); err != nil {
				return fmt.Errorf("search: session root: %w", err)
			} else if !info.IsDir() {
				return fmt.Errorf("search: session root %s is not a directory", root)
			}
		}
	}
	result, err := mcp.NewStore(roots).SearchSessions(ctx, in)
	if err != nil {
		return err
	}
	page := searchPage{Sessions: make([]searchSession, 0, len(result.Sessions)), NextOffset: result.NextOffset}
	for _, p := range problems {
		page.Warnings = append(page.Warnings, "cannot search for stores in "+mcp.Redact(p))
	}
	for _, w := range result.Warnings {
		page.Warnings = append(page.Warnings, mcp.Redact(w))
	}
	for _, w := range page.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", maskedLine(w, len(w)))
	}
	for _, hit := range result.Sessions {
		page.Sessions = append(page.Sessions, describeSearchHit(hit))
	}
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(page)
	} else {
		err = page.writeText(stdout, in.Offset)
	}
	if err != nil {
		return err
	}
	if explicit && result.ListingFailed {
		return &ExitError{Code: 1}
	}
	return nil
}

type searchPage struct {
	Sessions   []searchSession `json:"sessions"`
	NextOffset int             `json:"next_offset,omitempty"`
	Warnings   []string        `json:"warnings,omitempty"`
}

type searchSession struct {
	ID            string        `json:"id"`
	Title         string        `json:"title"`
	Store         string        `json:"store"`
	Surface       string        `json:"surface"`
	State         string        `json:"state"`
	Source        string        `json:"source"`
	MatchingSteps int           `json:"matching_steps"`
	Matches       []searchMatch `json:"matches"`
}

type searchMatch struct {
	mcp.Match
	Open string `json:"open"`
}

// Search already masks each step before matching. As in mcp.Answer, mask
// every displayed string from disk again, including names and cut snippets.
func describeSearchHit(hit mcp.SearchHit) searchSession {
	h := searchSession{
		ID: mcp.Redact(hit.ID), Title: mcp.Redact(hit.Title), Store: mcp.Redact(hit.Root),
		Surface: hit.Surface, State: hit.State, Source: hit.Source, MatchingSteps: hit.MatchingSteps,
	}
	root := shellWord(h.Store)
	if h.Store != hit.Root {
		// A masked path would select a different directory.
		root = `"${ANTIGRAVITY_CLI_ROOT:?set ANTIGRAVITY_CLI_ROOT to the masked store}"`
	}
	for _, m := range hit.Matches {
		m.Type, m.Snippet = mcp.Redact(m.Type), mcp.Redact(m.Snippet)
		open := showStep(m.Step, root, h.ID)
		h.Matches = append(h.Matches, searchMatch{Match: m, Open: open})
	}
	return h
}

func (p searchPage) writeText(stdout io.Writer, offset int) error {
	out := &errWriter{w: stdout}
	if len(p.Sessions) == 0 {
		switch {
		case offset > 0:
			fmt.Fprintln(out, "No matches on this page.")
		case len(p.Warnings) != 0:
			fmt.Fprintln(out, "No matches in the records searched. See warnings.")
		default:
			fmt.Fprintln(out, "No matches.")
		}
	}
	for i, h := range p.Sessions {
		if i > 0 {
			fmt.Fprintln(out)
		}
		title := maskedLine(h.Title, len(h.Title))
		if title == "" {
			title = "(no message)"
		}
		fmt.Fprintf(out, "%s\n  %s  %s  %s  (matches shown %d/%d)\n",
			title, h.Surface, maskedLine(h.Store, len(h.Store)), h.State, len(h.Matches), h.MatchingSteps)
		for _, m := range h.Matches {
			label := fmt.Sprintf("Step %d: ", m.Step)
			snippet := strings.TrimPrefix(m.Snippet, "## "+label)
			fmt.Fprintf(out, "  %s%s\n    %s\n", label, maskedLine(snippet, len(snippet)), m.Open)
		}
	}
	if p.NextOffset != 0 {
		fmt.Fprintf(out, "\nNext page: repeat with --offset=%d\n", p.NextOffset)
	}
	return out.err
}
