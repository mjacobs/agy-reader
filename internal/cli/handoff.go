package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/mjacobs/agy-reader/internal/mcp"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

// RunHandoff writes a masked Markdown summary for another agent. It reads local
// files only and sends nothing.
func RunHandoff(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	return maskedError(runHandoff(ctx, argv, stdout, redactedWriter{stderr}))
}

func runHandoff(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("handoff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to the --list roots)")
	out := fs.String("out", "", "New file to write (default stdout); an existing file is never replaced")
	excerpts := fs.Bool("excerpts", false, "Also include masked diffs, command output and messages, which can hold private data")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader handoff [--out=NEW_FILE] [--excerpts] latest|ID

Write a short Markdown handoff of a saved conversation for another agent:
the requests, where the work stands, recorded edits and checks. Values that
look like secrets show as [REDACTED]. Masking can miss some, so read the file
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
	if len(words) != 1 || strings.TrimSpace(words[0]) == "" {
		fs.Usage()
		return errors.New("handoff needs latest or one conversation id")
	}
	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	warnDefaultRootProblems(stderr, problems)
	if *out != "" {
		if err := outsideStores(*out, roots); err != nil {
			return err
		}
	}
	store := mcp.NewStore(roots)
	literal := len(argv) >= 2 && argv[len(argv)-2] == "--"
	c, err := findSaved(ctx, store, words[0], literal, stderr)
	if err != nil {
		return err
	}
	text, err := store.Handoff(ctx, c, *excerpts)
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = io.WriteString(stdout, text)
	} else {
		err = writeNewExport(*out, strings.NewReader(text))
	}
	if err != nil {
		return fmt.Errorf("handoff: %w", err)
	}
	fmt.Fprintln(stderr, "Masking can miss secrets. Read the handoff before you share it.")
	return nil
}

// outsideStores refuses an output file inside a session store.
func outsideStores(out string, roots []string) error {
	dir, _ := filepath.Split(out) // unlike Dir, this keeps a .. after a link
	var paths []string
	for _, path := range append([]string{cmp.Or(dir, ".")}, roots...) {
		path, err := storepath.Abs(path)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err != nil && len(paths) == 0 {
			return fmt.Errorf("handoff: output folder: %w", err)
		}
		paths = append(paths, path)
	}
	for _, root := range paths[1:] {
		if rel, err := filepath.Rel(root, paths[0]); err == nil && filepath.IsLocal(rel) {
			return errors.New("handoff: --out is inside a session store; choose another folder")
		}
	}
	return nil
}
