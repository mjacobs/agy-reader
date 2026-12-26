package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/mcp"
)

// RunHistory traces recorded file changes without opening the file or contacting agy.
func RunHistory(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	err := runHistory(ctx, argv, stdout, redactedWriter{stderr})
	if err == nil {
		return nil
	}
	if text := mcp.Redact(err.Error()); text != err.Error() {
		return errors.New(text)
	}
	return err
}

func runHistory(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable; defaults to the --list roots)")
	workspace := fs.String("workspace", "", "Directory to resolve a relative file name against")
	format := fs.String("format", "text", "Output format: text or json")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader history [--workspace=DIR] [--format=text|json] FILE

Trace recorded changes to one file in saved conversations. A relative path
uses the current directory if it matches, or a unique recorded workspace.
Use an absolute file name or --workspace to choose between workspaces.
Reads offline with the same masking as show.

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
	if len(words) != 1 || strings.TrimSpace(words[0]) == "" {
		fs.Usage()
		return errors.New("history needs one file path")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("history: unknown --format %q (want text or json)", mcp.Redact(*format))
	}
	query, err := newHistoryQuery(words[0], *workspace)
	if err != nil {
		return err
	}
	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	explicit := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	if explicit {
		for _, root := range roots {
			info, err := os.Stat(root)
			if err != nil {
				if masked := mcp.Redact(root); masked != root {
					return fmt.Errorf("history: cannot read session root %s", masked)
				}
				return fmt.Errorf("history: session root: %w", err)
			}
			if !info.IsDir() {
				return fmt.Errorf("history: session root %s is not a directory", mcp.Redact(root))
			}
		}
	}

	report, incomplete, err := query.scan(ctx, mcp.NewStore(roots), problems, stderr)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	} else {
		err = report.writeText(stdout)
	}
	if err == nil && explicit && incomplete {
		return errors.New("history: some conversations could not be listed")
	}
	return err
}

// scan reads one session at a time. A restored copy of the same step in
// another store contributes no second change. Keep the first readable match.
func (q historyQuery) scan(ctx context.Context, store *mcp.Store, problems []string, stderr io.Writer) (historyReport, bool, error) {
	report := historyReport{Changes: []historyChange{}, Warnings: []string{}, Limits: historyLimits}
	warn := func(message string) {
		message = mcp.Redact(message)
		report.Warnings = append(report.Warnings, message)
		fmt.Fprintf(stderr, "warning: %s\n", message)
	}
	for _, p := range problems {
		warn("cannot search for stores in " + p)
	}
	found, missing := store.Find("")
	for _, p := range missing {
		warn("some conversations could not be listed: " + p)
	}
	read := 0
	byPath := map[string][]historyChange{}
	type changeKey struct {
		id, path string
		step     int
	}
	seen := map[changeKey]bool{}
	for _, c := range found {
		if err := ctx.Err(); err != nil {
			return report, false, err
		}
		if strings.TrimSpace(c.ID) == "" {
			warn("skipping a saved file with no conversation id in its name")
			continue
		}
		saved, err := store.ReadSteps(ctx, c, "USER_INPUT", "CODE_ACTION", "RUN_COMMAND", "PLANNER_RESPONSE", "FINISH")
		if ctx.Err() != nil {
			return report, false, ctx.Err()
		}
		label := "conversation " + mcp.Redact(c.ID) + ": "
		reportProblem := func(message string) { warn(label + message) }
		if err != nil {
			reportProblem("unreadable conversation: " + err.Error())
			continue
		}
		read++
		for _, w := range saved.Warnings {
			reportProblem(w)
		}
		for _, change := range q.changes(c, saved, reportProblem) {
			key := changeKey{strings.ToLower(saved.ID), change.Path, change.Step}
			if !seen[key] {
				byPath[change.Path] = append(byPath[change.Path], change)
				seen[key] = true
			}
		}
	}
	if read == 0 && len(report.Warnings) != 0 {
		return report, false, errors.New("history: no saved conversation could be read")
	}
	if changes, ok := byPath[q.absolute]; ok {
		report.Changes = changes
	} else if paths := slices.Sorted(maps.Keys(byPath)); len(paths) > 1 {
		return report, false, fmt.Errorf("history: several workspaces match, use --workspace or an absolute path:\n  %s", strings.Join(paths, "\n  "))
	} else if len(paths) == 1 {
		report.Changes = byPath[paths[0]]
	}
	return report, len(missing) > 0, nil
}

const historyLimits = "A later command alone cannot prove test coverage, a commit, or what remains on disk."

type historyReport struct {
	Changes  []historyChange `json:"changes"`
	Warnings []string        `json:"warnings"`
	Limits   string          `json:"limits"`
}

type historyChange struct {
	Path        string         `json:"path"`
	Kind        string         `json:"kind"`
	SessionID   string         `json:"sessionId"`
	Root        string         `json:"root"`
	Source      string         `json:"source"`
	Step        int            `json:"step"`
	Time        string         `json:"time,omitempty"`
	Request     *historyEvent  `json:"request"`
	Description string         `json:"description,omitempty"`
	Instruction string         `json:"instruction,omitempty"`
	Diff        string         `json:"diff"`
	After       []historyEvent `json:"after"`
	Open        string         `json:"open"`
}

type historyEvent struct {
	Step     int    `json:"step,omitempty"` // absent for a subagent's starting prompt
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Cwd      string `json:"cwd,omitempty"`
	Status   string `json:"status,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

func (r historyReport) writeText(out io.Writer) error {
	w := &errWriter{w: out}
	if len(r.Changes) == 0 {
		fmt.Fprintln(w, "No recorded changes found.")
		return w.err
	}
	for i, c := range r.Changes {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, strings.TrimSpace(c.Path+"  "+c.Time))
		fmt.Fprintf(w, "%s  %s\n", c.SessionID, c.Source)
		if c.Request == nil {
			fmt.Fprintln(w, "  Request unavailable")
		} else if c.Request.Step == 0 {
			fmt.Fprintf(w, "  Request (starting prompt)  %s\n", c.Request.Text)
		} else {
			fmt.Fprintf(w, "  Request (step %d)  %s\n", c.Request.Step, c.Request.Text)
		}
		fmt.Fprintf(w, "  %s (step %d)", strings.ToUpper(c.Kind[:1])+c.Kind[1:], c.Step)
		if c.Description != "" {
			fmt.Fprintf(w, "  %s", c.Description)
		}
		fmt.Fprintln(w)
		if c.Instruction != "" {
			fmt.Fprintf(w, "  %s\n", c.Instruction)
		}
		if c.Diff == "" {
			fmt.Fprintln(w, "  Diff unavailable")
		} else {
			fmt.Fprintln(w, c.Diff)
		}
		var command, claim bool
		for _, e := range c.After {
			switch e.Kind {
			case "proposal":
				fmt.Fprintf(w, "  Proposed (step %d)  %s\n", e.Step, e.Text)
			case "command", "unconfirmed":
				command = true
				exit := "unknown"
				if e.ExitCode != nil {
					exit = fmt.Sprint(*e.ExitCode)
				}
				if e.Kind == "unconfirmed" {
					exit += ", execution unconfirmed"
				}
				if e.Status != "" && e.Status != "DONE" {
					exit += ", " + e.Status
				}
				fmt.Fprintf(w, "  Command (step %d, exit %s)  %s", e.Step, exit, e.Text)
				if e.Cwd != "" {
					fmt.Fprintf(w, "  (in %s)", e.Cwd)
				}
				fmt.Fprintln(w)
			case "claim":
				claim = true
				fmt.Fprintf(w, "  Agent claim (step %d)  %s\n", e.Step, e.Text)
			}
		}
		if !command {
			fmt.Fprintln(w, "  No commands recorded after this change in this turn.")
		}
		if !claim {
			fmt.Fprintln(w, "  No agent claim recorded.")
		}
		fmt.Fprintf(w, "  Open with  %s\n", c.Open)
	}
	fmt.Fprintf(w, "\n%s\n", r.Limits)
	return w.err
}
