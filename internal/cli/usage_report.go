package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mjacobs/agy-reader/internal/usage"
)

// RunUsage prints model token usage from the sidecars under the session roots.
// It reads sidecar files only: no daemon, no agy command, no writes.
func RunUsage(argv []string, stdout, stderr io.Writer) error {
	return runUsageAt(argv, stdout, stderr, time.Now(), time.Local)
}

func runUsageAt(argv []string, stdout, stderr io.Writer, now time.Time, loc *time.Location) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		rootFlags  RootsFlag
		sinceFlag  string
		untilFlag  string
		formatFlag string
		topFlag    int
		largeFlag  int64
		utcFlag    bool
		taskFlag   string
	)
	fs.Var(&rootFlags, "root", "Session root (repeatable; default: the same roots as --list)")
	fs.StringVar(&sinceFlag, "since", "7d", "Start of the range: RFC 3339 time, YYYY-MM-DD (local midnight), or an age such as 36h or 7d")
	fs.StringVar(&untilFlag, "until", "", "End of the range, exclusive, in the same forms as --since (default: now)")
	fs.StringVar(&formatFlag, "format", "text", "Output format: text or json")
	fs.IntVar(&topFlag, "top", 15, "Sessions and large-input calls to list in text output; with --task, tasks, large calls, retries, repeated reads and unlinked sessions (0 = all)")
	fs.Int64Var(&largeFlag, "large-input", 100_000, "List calls that sent at least this many uncached input tokens (0 = none)")
	fs.BoolVar(&utcFlag, "utc", false, "Show times and group days in UTC instead of local time")
	fs.StringVar(&taskFlag, "task", "", "Task view instead of the report: a session id, for that session and its subagents, or \"all\"")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agy-reader usage [--since=TIME] [--until=TIME] [--root=PATH]... [--format=text|json]")
		fmt.Fprintln(stderr, "  Totals model calls and tokens from trajectory sidecars by day, session")
		fmt.Fprintln(stderr, "  and model. Reads sidecars only; run --sync or --watch to keep them current.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return fmt.Errorf("usage: unexpected argument %q", fs.Arg(0))
	}
	taskSet := false
	fs.Visit(func(f *flag.Flag) { taskSet = taskSet || f.Name == "task" })
	if taskSet && taskFlag == "" {
		return errors.New(`usage: --task needs a session id or "all"`)
	}
	if utcFlag {
		loc = time.UTC
	}
	since, err := parseUsageTime(sinceFlag, now, loc)
	if err != nil {
		return fmt.Errorf("usage: --since: %w", err)
	}
	until, err := parseUsageTime(untilFlag, now, loc)
	if err != nil {
		return fmt.Errorf("usage: --until: %w", err)
	}
	if until.IsZero() {
		// The report ends now, so a call saved while the scan runs, or one
		// stamped by a clock that ran ahead, is not counted.
		until = now
	}
	if !since.IsZero() {
		since = since.In(loc)
	}
	until = until.In(loc)
	if !since.IsZero() && !until.IsZero() && !since.Before(until) {
		return fmt.Errorf("usage: --since (%s) is not before --until (%s)", since.Format(time.RFC3339), until.Format(time.RFC3339))
	}
	if formatFlag != "text" && formatFlag != "json" {
		return fmt.Errorf("usage: unknown --format %q (want text or json)", formatFlag)
	}

	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	// Printed before the scan, so a failure below still names a providers
	// directory that hid stores.
	warnDefaultRootProblems(stderr, problems)
	// Like --list: with default roots, one unreadable store is reported and
	// skipped; a root named with --root or ANTIGRAVITY_CLI_ROOT must be read.
	explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	// The scan joins paths lexically (filepath.Join cleans "dir/.."), so
	// check and scan the same cleaned path.
	for i, r := range roots {
		roots[i] = filepath.Clean(r)
	}
	if explicitRoots {
		// A named root that is missing would otherwise read as a store with
		// no activity.
		for _, r := range roots {
			info, err := os.Stat(r)
			if err != nil {
				return fmt.Errorf("usage: session root: %w", err)
			}
			if !info.IsDir() {
				return fmt.Errorf("usage: session root %s is not a directory", r)
			}
		}
	}
	var (
		scan  usage.Scan
		tasks usage.TaskScan
	)
	if taskSet {
		tasks, err = usage.ScanTasks(roots, !explicitRoots)
		scan = tasks.Scan
	} else {
		scan, err = usage.ScanRoots(roots, !explicitRoots)
	}
	if err != nil {
		return err
	}
	for _, r := range scan.SkippedRoots {
		fmt.Fprintf(stderr, "warning: skipping unreadable store %s\n", r)
	}
	// A store hidden by an unsearchable providers directory is a store this
	// report could not read: with nothing else read, zero calls would be false.
	if len(problems) > 0 && scan.Sidecars == 0 {
		return fmt.Errorf("usage: no sidecar could be read: %s", strings.Join(problems, "; "))
	}
	for _, u := range scan.Unreadable {
		fmt.Fprintf(stderr, "warning: skipping unreadable sidecar %s\n", u)
	}
	if taskSet {
		view, err := usage.BuildTasks(tasks, taskFlag, since, until, largeFlag)
		if err != nil {
			return fmt.Errorf("usage: --task: %w", err)
		}
		if formatFlag == "json" {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				usage.TaskReport
				Roots      []string `json:"roots"`
				Sidecars   int      `json:"sidecars"`
				Unreadable []string `json:"unreadableSidecars"`
				Skipped    []string `json:"unreadableStores"`
			}{view, roots, scan.Sidecars, append([]string{}, scan.Unreadable...), append([]string{}, scan.SkippedRoots...)})
		}
		ew := &errWriter{w: stdout}
		if err := writeTaskText(ew, view, scan, roots, loc, topFlag); err != nil {
			return err
		}
		return ew.err
	}
	report := usage.Build(scan.Calls, since, until, loc, largeFlag)

	if formatFlag == "json" {
		out := struct {
			usage.Report
			Roots      []string `json:"roots"`
			Sidecars   int      `json:"sidecars"`
			Duplicates int      `json:"duplicateRecords"`
			Undated    int      `json:"undatedCalls"`
		}{report, roots, scan.Sidecars, scan.Duplicates, scan.Undated}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	ew := &errWriter{w: stdout}
	if err := writeUsageText(ew, report, scan, roots, loc, topFlag); err != nil {
		return err
	}
	return ew.err
}

// errWriter keeps the first write error so a report that could not be
// written does not exit successfully.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}

// parseUsageTime reads an RFC 3339 time, a YYYY-MM-DD date (midnight in loc),
// or an age before now such as 90m, 36h or 7d. Empty means unbounded.
func parseUsageTime(v string, now time.Time, loc *time.Location) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", v, loc); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
		return t, nil
	}
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.Atoi(days)
		if err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is not an RFC 3339 time, YYYY-MM-DD, YYYY-MM-DDTHH:MM, or an age such as 36h or 7d", v)
}

func writeUsageText(w io.Writer, r usage.Report, scan usage.Scan, roots []string, loc *time.Location, top int) error {
	rangeEnd := "now"
	if !r.Until.IsZero() {
		rangeEnd = r.Until.In(loc).Format("2006-01-02 15:04 MST")
	}
	rangeStart := "the first recorded call"
	if !r.Since.IsZero() {
		rangeStart = r.Since.In(loc).Format("2006-01-02 15:04 MST")
	}
	fmt.Fprintf(w, "Model usage from %s to %s\n", rangeStart, rangeEnd)
	fmt.Fprintf(w, "%d calls  %s uncached input  %s cached input  %s output  %s cache hit\n",
		r.Total.Calls, human(r.Total.Uncached), human(r.Total.Cached), human(r.Total.Output), percent(r.Total))
	fmt.Fprintf(w, "Source: %d sidecars under %s", scan.Sidecars, strings.Join(roots, ", "))
	if scan.Duplicates > 0 {
		fmt.Fprintf(w, "; %d repeated call records counted once", scan.Duplicates)
	}
	if scan.Undated > 0 {
		fmt.Fprintf(w, "; %d calls without a time left out", scan.Undated)
	}
	fmt.Fprintln(w)
	if r.Total.Calls == 0 {
		return nil
	}

	section := func(title, keyHeader string, groups []usage.Group, limit int) error {
		fmt.Fprintf(w, "\n%s\n", title)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintf(tw, "%s\tcalls\tuncached in\tcached in\toutput\tcache hit\tshare\t\n", keyHeader)
		total := r.Total.Tokens()
		for i, g := range groups {
			if limit > 0 && i == limit {
				fmt.Fprintf(tw, "(%d more)\t\t\t\t\t\t\t\n", len(groups)-limit)
				break
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t\n", g.Key, g.Calls, human(g.Uncached), human(g.Cached), human(g.Output), percent(g.Totals), share(g.Tokens(), total))
		}
		return tw.Flush()
	}
	if err := section("By day ("+zoneName(loc)+")", "day", r.ByDay, 0); err != nil {
		return err
	}
	if err := section("By model", "model", r.ByModel, 0); err != nil {
		return err
	}
	if err := section("By session", "session", r.BySession, top); err != nil {
		return err
	}

	if r.LargeInputThreshold <= 0 {
		return nil
	}
	fmt.Fprintf(w, "\nCalls with at least %s uncached input: %d\n", human(r.LargeInputThreshold), len(r.LargeInput))
	if len(r.LargeInput) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "time\tuncached in\tcached in\tmodel\tsession\troot")
	for i, c := range r.LargeInput {
		if top > 0 && i == top {
			fmt.Fprintf(tw, "(%d more)\t\t\t\t\t\n", len(r.LargeInput)-top)
			break
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.Time.In(loc).Format("2006-01-02 15:04:05"), human(c.Uncached), human(c.Cached), c.Model, c.Session, filepath.Base(c.Root))
	}
	return tw.Flush()
}

// human prints a token count with a K or M suffix.
func human(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fK", float64(n)/1e3)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func percent(t usage.Totals) string {
	if t.Uncached+t.Cached == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*t.CacheHitRate())
}

func share(part, total int64) string {
	if total == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(part)/float64(total))
}

// zoneName names loc for the by-day heading: "UTC", or the local zone's
// abbreviation (such as PST) rather than Go's "Local".
func zoneName(loc *time.Location) string {
	if loc.String() != "Local" {
		return loc.String()
	}
	name, _ := time.Now().In(loc).Zone()
	return name
}
