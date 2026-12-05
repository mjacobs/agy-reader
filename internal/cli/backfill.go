package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mjacobs/agy-reader/internal/subagent"
)

func RunBackfillParentLinks(args []string) error {
	return RunBackfillParentLinksTo(args, os.Stderr)
}

func RunBackfillParentLinksTo(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("backfill-parent-links", flag.ContinueOnError)
	fs.SetOutput(out)
	var rootFlags RootsFlag
	repair := fs.Bool("repair", false, "recompute all parent stamps from directional evidence; clear unsupported or cyclic links (use a complete corpus)")
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to discovered roots)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(out, "usage: agy-reader backfill-parent-links [--repair] [--root=PATH]...")
		_, _ = fmt.Fprintln(out, "scan existing <root>/conversations/*.trajectory.json sidecars and stamp unambiguous immediate-parent links")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return fmt.Errorf("backfill-parent-links: unexpected arguments: %v", fs.Args())
	}
	roots, err := ResolveRoots(rootFlags)
	if err != nil {
		return err
	}
	explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	scanned := 0
	skipped := 0
	var lastErr error
	for _, root := range roots {
		dir := filepath.Join(root, "conversations")
		report, err := subagent.BackfillWithOptions(dir, out, subagent.BackfillOptions{Repair: *repair})
		if err != nil {
			if !explicitRoots {
				fmt.Fprintf(out, "warning: skipping unreadable store %s: %v\n", root, err)
				skipped++
				if lastErr == nil || !errors.Is(err, os.ErrNotExist) {
					lastErr = err
				}
				continue
			}
			return fmt.Errorf("backfill parent links under %s: %w", root, err)
		}
		scanned++
		if _, err := fmt.Fprintf(out,
			"backfill-parent-links: root=%s scanned=%d stamped=%d cleared=%d unchanged=%d unresolved=%d diagnostics=%d\n",
			root, report.Scanned, report.Stamped, report.Cleared, report.Unchanged, report.Unresolved, len(report.Diagnostics),
		); err != nil {
			return fmt.Errorf("write backfill summary: %w", err)
		}
	}
	if !explicitRoots && scanned == 0 && skipped > 0 {
		return fmt.Errorf("no readable stores found: %w", lastErr)
	}
	return nil
}
