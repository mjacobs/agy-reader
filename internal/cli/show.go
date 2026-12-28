package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/mjacobs/agy-reader/internal/mcp"
)

// RunShow lists saved conversations or prints one, also when only the JSON copy
// remains. It reads files only: no daemon, no agy command, no writes to a store.
// Values that look like secrets are hidden, as in the MCP server.
func RunShow(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	err := runShow(ctx, argv, stdout, redactedWriter{stderr})
	if err == nil {
		return nil
	}
	if text := mcp.Redact(err.Error()); text != err.Error() {
		return errors.New(text)
	}
	return err
}

// redactedWriter masks messages, each of which arrives in one Write. A file or
// store name in one can hold a secret.
type redactedWriter struct{ w io.Writer }

func (r redactedWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, mcp.Redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func runShow(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	list := fs.Bool("list", false, "List every saved conversation, most recently active first")
	around := fs.Int("around", 0, "Show only the steps around this one, counted from 1")
	margin := fs.Int("context", 2, "With --around, the steps to show on each side")
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to the --list roots)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader show --list
       agy-reader show [--around=STEP] latest|ID

  latest  the most recently active conversation that is not a subagent's
  ID      a conversation id, or the start of one

Reads saved conversations from disk with Antigravity closed, also when only the
JSON copy remains. Values that look like secrets show as [REDACTED].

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
	aroundSet := false
	fs.Visit(func(f *flag.Flag) { aroundSet = aroundSet || f.Name == "around" })
	switch {
	case *list && (len(words) > 0 || aroundSet):
		return errors.New("show --list lists every conversation; leave it out to open one")
	case !*list && (len(words) != 1 || strings.TrimSpace(words[0]) == ""):
		fs.Usage()
		return errors.New("show needs --list, latest or one conversation id")
	case aroundSet && *around < 1:
		return errors.New("show --around counts steps from 1")
	case *margin < 0:
		return errors.New("show --context cannot be negative")
	}

	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	warnDefaultRootProblems(stderr, problems)
	store := mcp.NewStore(roots)
	if *list {
		explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
		return listSaved(ctx, store, roots, explicitRoots, stdout, stderr)
	}
	// Search puts -- before the exact id, which may itself be "last".
	literal := len(argv) >= 2 && argv[len(argv)-2] == "--"
	c, err := findSaved(ctx, store, words[0], literal, stderr)
	if err != nil {
		return err
	}
	text, warnings, err := store.Read(ctx, c, *around, *margin)
	for _, w := range warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, text)
	return err
}

// listSaved prints a row for each copy of each conversation. As with --list,
// what could not be listed is a warning, and fails the command after the rows
// when the user named the stores or when nothing was found.
func listSaved(ctx context.Context, store *mcp.Store, roots []string, explicitRoots bool, out, msg io.Writer) error {
	found, problems := store.Find("")
	if err := store.Describe(ctx, found); err != nil {
		return err
	}
	if err := writeSaved(out, found, storeName(found)); err != nil {
		return err
	}
	older := 0
	for _, c := range found {
		if c.Problem != "" {
			fmt.Fprintf(msg, "warning: %s: %s\n", c.ID, c.Problem)
		}
		if c.State == mcp.StateOlderCopy {
			older++
		}
	}
	if older > 0 {
		fmt.Fprintf(msg, "warning: %d conversation(s) are listed from a copy older than the session file\n", older)
	}
	if len(problems) > 0 && (explicitRoots || len(found) == 0) {
		return fmt.Errorf("some conversations could not be listed: %s", strings.Join(problems, "; "))
	}
	for _, p := range problems {
		fmt.Fprintf(msg, "warning: some conversations could not be listed: %s\n", p)
	}
	if len(found) == 0 {
		fmt.Fprintf(msg, "no saved conversations found under %s\n", strings.Join(roots, ", "))
		return nil
	}
	fmt.Fprintf(msg, "\n(original = session file, copy = saved JSON)\nOpen one with: agy-reader show latest, or an id or the start of one\n")
	return nil
}

// findSaved returns the one copy that name means. When several fit, it shows
// them and fails rather than choose.
func findSaved(ctx context.Context, store *mcp.Store, name string, literal bool, msg io.Writer) (mcp.Conversation, error) {
	if !literal {
		name = strings.TrimSpace(name)
	}
	latest := !literal && (strings.EqualFold(name, "latest") || strings.EqualFold(name, "last"))
	query := name
	if latest {
		query = ""
	}
	found, problems := store.Find(query)
	for _, p := range problems {
		fmt.Fprintf(msg, "warning: some conversations could not be searched: %s\n", p)
	}
	if latest {
		if err := store.Describe(ctx, found); err != nil {
			return mcp.Conversation{}, err
		}
		id, err := latestSaved(ctx, store, found, len(problems) > 0, msg)
		if err != nil {
			return mcp.Conversation{}, err
		}
		found = slices.DeleteFunc(found, func(c mcp.Conversation) bool { return !strings.EqualFold(c.ID, id) })
	}
	switch len(found) {
	case 0:
		return mcp.Conversation{}, fmt.Errorf("no saved conversation has an id that starts with %q; see agy-reader show --list", name)
	case 1:
		return found[0], nil
	}
	if err := store.Describe(ctx, found); err != nil {
		return mcp.Conversation{}, err
	}
	// The full path, to copy into --root.
	if err := writeSaved(msg, found[:min(len(found), maxChoices)], func(c mcp.Conversation) string { return c.Root }); err != nil {
		return mcp.Conversation{}, err
	}
	if n := len(found) - maxChoices; n > 0 {
		fmt.Fprintf(msg, "… and %d more\n", n)
	}
	return mcp.Conversation{}, fmt.Errorf("%d saved conversations match %q; use the full id, and --root=PATH when two stores hold it", len(found), name)
}

// latestSaved returns the id of the newest conversation the user started, given
// the newest first. It fails rather than guess whether a subagent's is meant, and
// says so when what could tell cannot be read. missing means that some
// conversations are not among found.
func latestSaved(ctx context.Context, store *mcp.Store, found []mcp.Conversation, missing bool, msg io.Writer) (string, error) {
	for i := 0; i < len(found); i++ {
		c := &found[i]
		if c.State == mcp.StateUnreadable {
			fmt.Fprintf(msg, "warning: skipping %s, which could not be read: %s\n", c.ID, c.Problem)
			continue
		}
		if c.Subagent {
			continue
		}
		store.AskSession(ctx, c)
		if !c.Subagent && i+1 < len(found) && c.Active.Before(found[i+1].Active) {
			// Its files changed later than its last step: another may be newer.
			slices.SortStableFunc(found[i:], func(a, b mcp.Conversation) int { return b.Active.Compare(a.Active) })
			i--
			continue
		}
		worker, unread := store.Started(ctx, *c, found)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if worker {
			fmt.Fprintf(msg, "warning: skipping %s: its saved copy does not say so, but a session file says it is a subagent's\n", c.ID)
			continue
		}
		if c.Unsure {
			if err := writeSaved(msg, []mcp.Conversation{*c}, func(c mcp.Conversation) string { return c.Root }); err != nil {
				return "", err
			}
			return "", errors.New("cannot tell whether the latest conversation is a subagent's; open it, or another from agy-reader show --list, by its id")
		}
		if missing {
			unread = append(unread, "those that could not be searched")
		}
		if len(unread) > 0 {
			fmt.Fprintf(msg, "warning: cannot tell for certain that %s is not a subagent's: what may have started it could not be read (%s)\n", c.ID, strings.Join(unread, ", "))
		}
		return c.ID, nil
	}
	return "", errors.New("no readable conversation that is not a subagent's; see agy-reader show --list")
}

// writeSaved prints one row for each conversation, with its names masked.
func writeSaved(w io.Writer, found []mcp.Conversation, store func(mcp.Conversation) string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range found {
		title := oneLine(c.Title, titleWidth)
		switch {
		case c.State == mcp.StateUnreadable:
			title = "(could not be read)"
		case title == "":
			title = "(no message)"
		}
		if c.Subagent {
			title = "[subagent] " + title
		} else if c.Unsure && c.State != mcp.StateUnreadable {
			title = "[subagent?] " + title
		}
		active := "-" // no file of it could be opened
		if !c.Active.IsZero() {
			active = c.Active.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", mcp.Redact(c.ID), active, mcp.Redact(store(c)), c.State, title)
	}
	return tw.Flush()
}

// storeName names a conversation's store by its product, or by its path when
// two of the stores belong to the same product.
func storeName(found []mcp.Conversation) func(mcp.Conversation) string {
	roots := map[string]string{}
	shared := map[string]bool{}
	for _, c := range found {
		if root, ok := roots[c.Surface]; ok && root != c.Root {
			shared[c.Surface] = true
		}
		roots[c.Surface] = c.Root
	}
	return func(c mcp.Conversation) string {
		if shared[c.Surface] {
			return c.Root
		}
		return c.Surface
	}
}
