package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mjacobs/agy-reader/internal/mcp"
)

// RunCompare writes two saved conversations side by side as masked Markdown. It
// reads local files only and sends nothing.
func RunCompare(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	return maskedError(runCompare(ctx, argv, stdout, redactedWriter{stderr}))
}

func runCompare(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to the --list roots)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader compare A B

Write two saved conversations side by side as Markdown: the request, model,
time, tokens, files, checks, interruptions and subagents, then each agent's
last reply. A and B are full or partial conversation ids. Values that look
like secrets show as [REDACTED]. Masking can miss some, so read the text
before you share it. Nothing is sent anywhere.

`)
		fs.PrintDefaults()
	}
	words, err := parseFlagsAndWords(fs, argv)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(words) != 2 || strings.TrimSpace(words[0]) == "" || strings.TrimSpace(words[1]) == "" {
		fs.Usage()
		return errors.New("compare needs two conversation ids")
	}
	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	warnDefaultRootProblems(stderr, problems)
	store := mcp.NewStore(roots)
	literal := len(argv) >= 3 && argv[len(argv)-3] == "--"
	var c [2]mcp.Conversation
	for i := range c {
		if c[i], err = findSaved(ctx, store, words[i], literal, stderr); err != nil {
			return err
		}
	}
	if c[0].ID == c[1].ID && c[0].Root == c[1].Root {
		return errors.New("compare needs two different conversations")
	}
	text, err := store.Compare(ctx, c[0], c[1])
	if err != nil {
		return fmt.Errorf("compare: %w", err)
	}
	if _, err := io.WriteString(stdout, text); err != nil {
		return fmt.Errorf("compare: %w", err)
	}
	fmt.Fprintln(stderr, "Masking can miss secrets. Read the comparison before you share it.")
	return nil
}
