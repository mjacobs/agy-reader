package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/mcp"
)

const (
	titleWidth   = 80
	projectWidth = 18
)

// RunListTitles is RunListToPolicy for people: each row shows the project and
// the first message instead of the storage details.
func RunListTitles(ctx context.Context, out, msg io.Writer, roots []string, includeImplicit, skipUnreadable bool) error {
	sessions, strictErr, err := collectSessions(msg, roots, includeImplicit, skipUnreadable)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return noSessions(msg, roots, strictErr)
	}
	err = eachOpening(ctx, sessions, func(s ListedSession, o completeness.Opening, err error) error {
		_, err = fmt.Fprintln(out, titleRow(s, o, err, len(roots) > 1))
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(msg, "\n(* = sidecar present)\nExport one with: agy-reader export last, or an id, the start of one, or words from its row\n")
	return strictErr
}

func titleRow(s ListedSession, o completeness.Opening, err error, multi bool) string {
	marker := " "
	if cache.Exists(s.SidecarPath) {
		marker = "*"
	}
	row := fmt.Sprintf("%s %s  %s", marker, s.CascadeID, s.ModTime.Local().Format("2006-01-02 15:04"))
	if multi {
		row += fmt.Sprintf("  %-3s", s.Surface)
	}
	project, title := oneLine(projectName(o), projectWidth), oneLine(o.Message, titleWidth)
	switch {
	case err != nil:
		title = "(could not be read)"
	case title == "":
		title = "(no message)"
	}
	if project == "" {
		project = "-"
	}
	if s.Bucket == "implicit" {
		title = "[background] " + title
	} else if o.Subagent {
		title = "[subagent] " + title
	}
	return fmt.Sprintf("%s  %-*s  %s", row, projectWidth, project, title)
}

// oneLine makes saved text safe to print in one table cell of at most n
// characters. A message can hold terminal control sequences.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// maskedLine is oneLine for text that is already masked. Removing an invisible
// character can join the pieces of a secret, so it masks the line again before
// cutting it.
func maskedLine(s string, n int) string {
	line := oneLine(s, len(s))
	if line != s {
		line = mcp.Redact(line)
	}
	return oneLine(line, n)
}

// projectName is the folder name of the first workspace.
func projectName(o completeness.Opening) string {
	for _, uri := range o.Workspaces {
		if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
			uri = u.Path
		}
		if name := path.Base(uri); name != "." && name != "/" {
			return name
		}
	}
	return ""
}

// eachOpening passes every session with its opening to fn, in order, as soon as
// it is read. The files are read on every core.
func eachOpening(ctx context.Context, sessions []ListedSession, fn func(ListedSession, completeness.Opening, error) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		opening completeness.Opening
		err     error
	}
	results := make([]chan result, len(sessions))
	for i := range results {
		results[i] = make(chan result, 1)
	}
	next := make(chan int)
	go func() {
		defer close(next)
		for i := range sessions {
			select {
			case next <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for range min(len(sessions), runtime.GOMAXPROCS(0)) {
		go func() {
			for i := range next {
				o, err := readOpening(ctx, sessions[i].Session)
				results[i] <- result{o, err}
			}
		}()
	}
	for i, s := range sessions {
		select {
		case r := <-results[i]:
			if err := fn(s, r.opening, r.err); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// readOpening prefers the sidecar, even an old one: the first message of a
// conversation does not change.
func readOpening(ctx context.Context, s discovery.Session) (completeness.Opening, error) {
	if err := ctx.Err(); err != nil {
		return completeness.Opening{}, err
	}
	if data, err := os.ReadFile(s.SidecarPath); err == nil {
		if o, err := parseOpening(data); err == nil && o.Message != "" {
			return o, nil
		}
	}
	if filepath.Ext(s.PBPath) != ".db" {
		snapshot, err := completeness.ReadOfflineSnapshot(ctx, s.PBPath)
		if err != nil {
			return completeness.Opening{}, err
		}
		data, err := snapshot.OfflineJSON()
		if err != nil {
			return completeness.Opening{}, err
		}
		return parseOpening(data)
	}
	o, err := completeness.ReadOpening(ctx, s.PBPath)
	for _, path := range o.AgentPaths {
		o.Subagent = o.Subagent || daemon.AgentPathParent(path) != ""
	}
	return o, err
}

// parseOpening reads the opening from trajectory JSON. A field of an unexpected
// type costs that field only.
func parseOpening(data []byte) (completeness.Opening, error) {
	var doc struct {
		GeneratorMetadata json.RawMessage `json:"generatorMetadata"`
		ExecutorMetadatas json.RawMessage `json:"executorMetadatas"`
		Metadata          struct {
			ParentConversationID any `json:"parentConversationId"`
			Workspaces           []struct {
				Folder string `json:"workspaceFolderAbsoluteUri"`
			} `json:"workspaces"`
			WorkspaceURIs []string `json:"workspaceUris"`
			SubagentSpec  *struct {
				InitialPrompt string `json:"initialPrompt"`
			} `json:"subagentSpec"`
		} `json:"metadata"`
		AgyReader struct {
			Parent string `json:"parentCascadeId"`
		} `json:"agyReader"`
		Steps []struct {
			UserInput struct {
				UserResponse string `json:"userResponse"`
			} `json:"userInput"`
		} `json:"steps"`
	}
	var o completeness.Opening
	var typeErr *json.UnmarshalTypeError
	if err := json.Unmarshal(data, &doc); err != nil && !errors.As(err, &typeErr) {
		return o, err
	}
	parent, _ := doc.Metadata.ParentConversationID.(string)
	o.Subagent = parent != "" || doc.AgyReader.Parent != "" || doc.Metadata.SubagentSpec != nil
	if !o.Subagent {
		// Older subagents name their parent only in the agent they ran.
		configs := daemon.Trajectory{GeneratorMetadata: doc.GeneratorMetadata, ExecutorMetadatas: doc.ExecutorMetadatas}
		o.Subagent = len(configs.AgentPathParentCascadeIDs()) > 0
	}
	for _, w := range doc.Metadata.Workspaces {
		o.Workspaces = append(o.Workspaces, w.Folder)
	}
	o.Workspaces = append(o.Workspaces, doc.Metadata.WorkspaceURIs...)
	for _, step := range doc.Steps {
		if o.Message = strings.TrimSpace(step.UserInput.UserResponse); o.Message != "" {
			return o, nil
		}
	}
	if spec := doc.Metadata.SubagentSpec; spec != nil {
		o.Message = strings.TrimSpace(spec.InitialPrompt)
	}
	return o, nil
}

// isTerminal reports whether w is a terminal, so that a script reading a pipe
// or a file keeps getting the plain rows.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
