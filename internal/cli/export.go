package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
)

// shortIDRe is the start of a conversation id, long enough to rarely be a word.
var shortIDRe = regexp.MustCompile(`^[0-9a-fA-F]{4}[0-9a-fA-F-]*$`)

const maxChoices = 10

// RunExport finds one saved conversation by name and exports its session file
// as export-offline does. It never contacts a daemon or writes to a store.
func RunExport(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	format := fs.String("format", "md", "Output format: md or json")
	out := fs.String("out", "", "New output file (default stdout; existing paths refused)")
	withChildren := fs.Bool("with-children", false, "Nest the transcripts of subagent conversations (md only)")
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to the --list roots)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader export [flags] last|ID|WORDS...

  last    the most recently changed conversation that is not a subagent's
  ID      a conversation id, or the first 4 or more characters of one
  WORDS   words that its first message or project folder contains, in any order

Flags can come before or after these.
`)
		fs.PrintDefaults()
	}
	words, err := parseFlagsAndWords(fs, argv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	query := strings.Join(strings.Fields(strings.Join(words, " ")), " ")
	if query == "" {
		fs.Usage()
		return errors.New("export needs last, a conversation id or words from its first message")
	}
	if *format != "md" && *format != "json" {
		return errors.New("export format must be md or json")
	}
	if *withChildren && *format == "json" {
		return errors.New("export --with-children is only supported with --format=md")
	}

	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	warnDefaultRootProblems(stderr, problems)
	explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	path, err := findConversation(ctx, roots, query, !explicitRoots, stderr)
	if err != nil {
		return err
	}
	return exportOfflineFile(ctx, path, *format, *out, *withChildren, stdout, stderr)
}

// parseFlagsAndWords parses argv and returns the words in it. The flag package
// stops at the first word, but flags after it are natural here:
// agy-reader export last --out=chat.md.
func parseFlagsAndWords(fs *flag.FlagSet, argv []string) (words []string, err error) {
	for rest := argv; ; {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return words, nil
		}
		words, rest = append(words, fs.Arg(0)), fs.Args()[1:]
	}
}

// findConversation returns the session file of the one conversation that query
// names. When several fit it shows them and fails rather than choose.
func findConversation(ctx context.Context, roots []string, query string, skipUnreadable bool, msg io.Writer) (string, error) {
	if id := daemon.CanonicalCascadeID(query); id != "" {
		// Session files have lower-case names. A file named otherwise is still
		// found below, where letter case does not matter.
		_, s, found, skipped, err := findSessionRootPolicy(roots, id, skipUnreadable, msg)
		if err != nil {
			return "", err
		}
		if found {
			return s.PBPath, nil
		}
		if err := unreadableSources(roots, skipped); err != nil {
			return "", err
		}
	}
	sessions, strictErr, err := collectSessions(msg, roots, false, skipUnreadable)
	if err != nil {
		return "", err
	}
	if strictErr != nil {
		if len(sessions) == 0 {
			return "", strictErr
		}
		fmt.Fprintf(msg, "warning: searching the readable conversations only; unreadable: %v\n", strictErr)
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no conversations found under %s", strings.Join(roots, ", "))
	}

	if strings.EqualFold(query, "last") {
		return lastConversation(ctx, sessions, msg)
	}

	sessions = firstStoreCopies(sessions, roots)
	matches := slices.DeleteFunc(slices.Clone(sessions), func(s ListedSession) bool { return !strings.EqualFold(s.CascadeID, query) })
	if len(matches) == 0 && shortIDRe.MatchString(query) {
		matches = slices.DeleteFunc(slices.Clone(sessions), func(s ListedSession) bool {
			return !strings.HasPrefix(strings.ToLower(s.CascadeID), strings.ToLower(query))
		})
	}
	var rows []string
	multi := len(roots) > 1
	if len(matches) > 0 {
		err = eachOpening(ctx, matches, func(s ListedSession, o completeness.Opening, err error) error {
			rows = append(rows, titleRow(s, o, err, multi))
			return nil
		})
	} else {
		matches, rows, err = matchWords(ctx, sessions, query, multi, msg)
	}
	if err != nil {
		return "", err
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no conversation matches %q in its id, project or first message; see agy-reader --list --titles", query)
	case 1:
		fmt.Fprintf(msg, "exporting%s\n", rows[0][1:])
		return matches[0].PBPath, nil
	}
	for _, row := range rows[:min(len(rows), maxChoices)] {
		fmt.Fprintln(msg, row)
	}
	if n := len(rows) - maxChoices; n > 0 {
		fmt.Fprintf(msg, "  … and %d more\n", n)
	}
	return "", fmt.Errorf("%d conversations match %q; use an id or more words", len(matches), query)
}

// lastConversation picks the newest conversation the user started: a subagent
// often finishes after the last change to the conversation that started it.
func lastConversation(ctx context.Context, sessions []ListedSession, msg io.Writer) (string, error) {
	for _, s := range sessions {
		o, err := readOpening(ctx, s.Session)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil && o.Subagent {
			continue
		}
		fmt.Fprintf(msg, "exporting%s\n", titleRow(s, o, err, false)[1:])
		return s.PBPath, nil
	}
	return "", errors.New("every conversation found belongs to a subagent; export one by its id")
}

// matchWords returns the conversations whose project or first message holds
// every word. A subagent's prompt often repeats its parent's words, so subagents
// count only when no other conversation matches.
func matchWords(ctx context.Context, sessions []ListedSession, query string, multi bool, msg io.Writer) (matches []ListedSession, rows []string, err error) {
	words := strings.Fields(strings.ToLower(query))
	var subagents []ListedSession
	var subagentRows []string
	unread := 0
	err = eachOpening(ctx, sessions, func(s ListedSession, o completeness.Opening, err error) error {
		if err != nil {
			unread++
			return nil
		}
		text := strings.ToLower(projectName(o) + "\n" + o.Message)
		for _, word := range words {
			if !strings.Contains(text, word) {
				return nil
			}
		}
		if row := titleRow(s, o, nil, multi); o.Subagent {
			subagents, subagentRows = append(subagents, s), append(subagentRows, row)
		} else {
			matches, rows = append(matches, s), append(rows, row)
		}
		return nil
	})
	if unread > 0 {
		fmt.Fprintf(msg, "warning: %d conversation(s) could not be read and were not searched\n", unread)
	}
	if len(matches) == 0 {
		matches, rows = subagents, subagentRows
	}
	return matches, rows, err
}

// firstStoreCopies keeps one copy of each conversation, from the first store
// that holds it, as a fetch by id does.
func firstStoreCopies(sessions []ListedSession, roots []string) []ListedSession {
	best := map[string]int{}
	for _, s := range sessions {
		id, rank := strings.ToLower(s.CascadeID), slices.Index(roots, s.Root)
		if at, ok := best[id]; !ok || rank < at {
			best[id] = rank
		}
	}
	return slices.DeleteFunc(slices.Clone(sessions), func(s ListedSession) bool {
		return best[strings.ToLower(s.CascadeID)] != slices.Index(roots, s.Root)
	})
}
