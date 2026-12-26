package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/mcp"
)

// RunBrief reports recorded work without contacting a daemon or a model.
func RunBrief(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	err := runBrief(ctx, argv, stdout, redactedWriter{stderr})
	if err != nil {
		if masked := mcp.Redact(err.Error()); masked != err.Error() {
			return errors.New(masked)
		}
	}
	return err
}

func runBrief(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var roots RootsFlag
	fs.Var(&roots, "root", "Antigravity session root (repeatable, defaults to the --list roots)")
	format := fs.String("format", "text", "Output format: text or json")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: agy-reader brief [--format=text|json] latest|ID

Summarize recorded edits, checks and interruptions offline. Use latest for
the most recent conversation excluding subagents, or give a full or partial
conversation id. Values that look like secrets show as [REDACTED].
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
		return errors.New("brief needs latest or one conversation id")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("brief: unknown --format %q (want text or json)", *format)
	}
	paths, problems, err := ResolveRootsWithProblems(roots)
	if err != nil {
		return err
	}
	warnDefaultRootProblems(stderr, problems)
	store := mcp.NewStore(paths)
	c, err := findSaved(ctx, store, strings.TrimSpace(words[0]), stderr)
	if err != nil {
		return err
	}
	b, err := store.Brief(ctx, c)
	if err != nil {
		return err
	}
	root := mcp.Redact(c.Root)
	if root != c.Root {
		b.Warnings = append(b.Warnings, "the store path is masked in the show commands. Supply the original --root to open a step")
	}
	for _, warning := range b.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	id := briefWord(b.SessionID)
	if strings.HasPrefix(b.SessionID, "-") {
		id = "-- " + id
	}
	for i := range b.Events {
		e := &b.Events[i]
		e.Text = oneLine(e.Text, 160)
		if e.Step > 0 {
			e.Show = fmt.Sprintf("agy-reader show --around %d %s --root=%s", e.Step, id, briefWord(root))
		}
	}
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(b)
	}
	_, err = io.WriteString(stdout, briefText(b))
	return err
}

// briefWord quotes file names and store paths for the shell, including a
// masked id whose square brackets would otherwise be a glob.
func briefWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._/") == "" {
		return s
	}
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		// Keep the link on one line even for names containing terminal controls.
		quoted := strconv.Quote(s)
		return "$'" + strings.ReplaceAll(quoted[1:len(quoted)-1], "'", "\\'") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func briefText(b mcp.Brief) string {
	count := func(n int, name string) string {
		if n != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s", n, name)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Session %s · %s", briefWord(b.SessionID), count(b.Steps, "step"))
	if b.Duration != "" {
		fmt.Fprintf(&out, " · %s", b.Duration)
	}
	fmt.Fprintf(&out, "\nSource: %s\n", b.Source)
	fmt.Fprintf(&out, "%s · %s · %s · %s\n", count(b.Subagents, "subagent call"), count(b.Edits, "edit"), count(b.Commands, "command"), count(b.Failures, "failure"))
	if b.LastCheck == 0 {
		fmt.Fprintln(&out, "No check recorded with a known exit.")
	} else {
		fmt.Fprintf(&out, "Last check with an exit: step %d\n", b.LastCheck)
		if b.AfterCheck > 0 {
			fmt.Fprintf(&out, "%s since that check.\n", count(b.AfterCheck, "edit"))
		}
	}
	if b.Omitted > 0 {
		fmt.Fprintf(&out, "%s omitted\n", count(b.Omitted, "earlier item"))
	}
	labels := map[string]string{
		"request": "Request", "reply": "Last reply (agent's words)", "edit": "Edit", "edit attempt": "Attempted edit",
		"subagent": "Subagent", "failure": "Failure", "interruption": "Interruption",
		"proposal": "Proposed command", "check": "Check", "command": "Command",
	}
	for _, e := range b.Events {
		fmt.Fprintf(&out, "\n%s", labels[e.Kind])
		if e.Step > 0 && e.Kind != "interruption" {
			fmt.Fprintf(&out, " · step %d", e.Step)
		}
		fmt.Fprintf(&out, ": %s", e.Text)
		switch {
		case e.ExitCode != nil:
			fmt.Fprintf(&out, " (exit %d)", *e.ExitCode)
		case e.Kind == "command" || e.Kind == "check":
			out.WriteString(" (exit unknown)")
		case e.Kind == "edit attempt":
			out.WriteString(" (edit outcome unknown)")
		case e.Outcome != "":
			fmt.Fprintf(&out, " (outcome %s)", e.Outcome)
		}
		if e.AfterCheck {
			out.WriteString(" — after the last check with a recorded exit")
		}
		out.WriteByte('\n')
		if e.Show != "" {
			fmt.Fprintf(&out, "  %s\n", e.Show)
		}
	}
	return out.String()
}
