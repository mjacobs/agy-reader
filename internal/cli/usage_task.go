package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mjacobs/agy-reader/internal/usage"
)

// writeTaskText prints the task view. It carries what the JSON form does,
// except that --top can shorten the lists of tasks, large calls, retries,
// repeated reads and unlinked sessions.
func writeTaskText(w io.Writer, r usage.TaskReport, scan usage.Scan, roots []string, loc *time.Location, top int) error {
	rangeEnd := "now"
	if !r.Until.IsZero() {
		rangeEnd = r.Until.In(loc).Format("2006-01-02 15:04 MST")
	}
	rangeStart := "the first recorded call"
	if !r.Since.IsZero() {
		rangeStart = r.Since.In(loc).Format("2006-01-02 15:04 MST")
	}
	fmt.Fprintf(w, "Model usage by task from %s to %s\n", rangeStart, rangeEnd)
	fmt.Fprintf(w, "Total: %s\n", usageLine(r.Total))
	fmt.Fprintf(w, "Repeated call records (counted once): %d\n", r.Duplicates)
	fmt.Fprintf(w, "Calls without a time (not counted): %d\n", r.Undated)
	fmt.Fprintf(w, "Source: %d sidecars under %s\n", scan.Sidecars, strings.Join(roots, ", "))
	for _, u := range scan.Unreadable {
		fmt.Fprintf(w, "Unreadable sidecar (not counted): %s\n", u)
	}
	for _, s := range scan.SkippedRoots {
		fmt.Fprintf(w, "Unreadable store (not counted): %s\n", s)
	}
	for _, loop := range r.Cycles {
		fmt.Fprintf(w, "Parent links form a cycle (not followed): %s -> %s\n", strings.Join(loop, " -> "), loop[0])
	}
	// listed prints how many entries --top left out, and reports whether to
	// stop.
	listed := func(i, n int) bool {
		if top > 0 && i == top {
			fmt.Fprintf(w, "  (%d more)\n", n-top)
			return true
		}
		return false
	}
	for i, t := range r.Tasks {
		if top > 0 && i == top {
			fmt.Fprintf(w, "\n(%d more tasks%s)\n", len(r.Tasks)-top, foldedUnassigned(r.Tasks[top:]))
			break
		}
		fmt.Fprintf(w, "\nTask %s\n", t.Session)
		if t.Parent != "" {
			fmt.Fprintf(w, "Saved parent, not counted here: %s\n", t.Parent)
		}
		fmt.Fprintf(w, "Task total: %s\n", usageLine(t.Total))

		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "session\tcalls\tuncached in\tcached in\toutput\tcache hit\trepeated\tuntimed\tnotes")
		for _, s := range t.Sessions {
			var notes []string
			if s.Depth > 0 {
				notes = append(notes, "child of "+s.Parent)
			}
			if !s.Saved {
				notes = append(notes, "no readable saved copy")
			}
			if s.InvalidLink {
				notes = append(notes, "its saved parent link is not a session id")
			}
			if len(s.DuplicatesCountedIn) > 0 {
				notes = append(notes, "repeats counted in "+strings.Join(s.DuplicatesCountedIn, ", "))
			}
			fmt.Fprintf(tw, "%s%s\t%d\t%s\t%s\t%s\t%s\t%d\t%d\t%s\n", strings.Repeat("  ", s.Depth), s.Session,
				s.Total.Calls, human(s.Total.Uncached), human(s.Total.Cached), human(s.Total.Output), percent(s.Total.Totals),
				s.Duplicates, s.Undated, strings.Join(notes, "; "))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		for _, m := range t.ByModel {
			fmt.Fprintf(w, "By model, %s: %s\n", m.Model, usageLine(m.Usage))
		}

		if r.LargeInputThreshold > 0 {
			fmt.Fprintf(w, "Calls with at least %s uncached input: %d\n", human(r.LargeInputThreshold), len(t.LargeCalls))
			for i, c := range t.LargeCalls {
				if listed(i, len(t.LargeCalls)) {
					break
				}
				fmt.Fprintf(w, "  %s, %s: %s uncached, %s cached, %s output\n", callText(c.CallRef, loc), c.Model, human(c.Uncached), human(c.Cached), human(c.Output))
				fmt.Fprintf(w, "    cache hit %s; previous call: %s; next call: %s\n", rateText(c.Rate), neighborText(c.Previous, loc), neighborText(c.Next, loc))
			}
		}
		fmt.Fprintf(w, "Recorded retries: %d\n", len(t.Retries))
		for i, c := range t.Retries {
			if listed(i, len(t.Retries)) {
				break
			}
			fmt.Fprintf(w, "  %s: %d attempts recorded, %d with an error\n", callText(c.CallRef, loc), c.Attempts, c.Failed)
		}
		fmt.Fprintf(w, "Files read more than once in a session: %d\n", len(t.Reads))
		for i, f := range t.Reads {
			if listed(i, len(t.Reads)) {
				break
			}
			fmt.Fprintf(w, "  session %s, file %d: %d reads, steps %s\n", f.Session, f.File, f.Reads, stepList(f.Steps))
		}
		if t.UndatedRead > 0 {
			fmt.Fprintf(w, "File reads without a time (not compared): %d\n", t.UndatedRead)
		}
		fmt.Fprintf(w, "Unlinked subagent sessions: %d\n", len(t.Unlinked))
		for i, u := range t.Unlinked {
			if listed(i, len(t.Unlinked)) {
				break
			}
			saved := "usage unknown"
			if u.Total != nil {
				saved = usageLine(*u.Total)
			}
			fmt.Fprintf(w, "  %s, launched by %s: %s; %s\n", u.Session, u.LaunchedBy, u.Reason, saved)
		}
		if len(t.Unlinked) > 0 {
			fmt.Fprintf(w, "Unassigned, not in the task total: %s\n", usageLine(t.Unassigned))
		}
	}
	return nil
}

// foldedUnassigned says how many of the tasks that --top leaves out have
// unassigned calls. Their sum is left out: tasks can share a subagent.
func foldedUnassigned(tasks []usage.Task) string {
	n := 0
	for _, t := range tasks {
		if t.Unassigned.Calls > 0 {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d with unassigned calls; --top=0 lists all", n)
}

func usageLine(u usage.Usage) string {
	return fmt.Sprintf("%d calls  %s uncached input  %s cached input  %s output  %s cache hit",
		u.Calls, human(u.Uncached), human(u.Cached), human(u.Output), percent(u.Totals))
}

func rateText(r *float64) string {
	if r == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100**r)
}

func stepList(steps []int) string {
	if len(steps) == 0 {
		return "unknown"
	}
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = strconv.Itoa(s)
	}
	return strings.Join(out, ", ")
}

func callText(c usage.CallRef, loc *time.Location) string {
	return fmt.Sprintf("%s session %s (%s) steps %s", c.Time.In(loc).Format("2006-01-02 15:04:05"), c.Session, filepath.Base(c.Root), stepList(c.Steps))
}

func neighborText(c *usage.Neighbor, loc *time.Location) string {
	if c == nil {
		return "none saved"
	}
	return fmt.Sprintf("%s, cache hit %s", callText(c.CallRef, loc), rateText(c.Rate))
}
