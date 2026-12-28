package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/mcp"
)

// The saved workspace need not be on the machine reading the session.
// Preserve POSIX roots on Windows, and normalize file:///C:/... to C:/... .
func historyPath(s string) string {
	s = strings.TrimPrefix(s, "file://")
	if filepath.Separator != '/' && len(s) > 3 && s[0] == '/' && s[2] == ':' && s[3] == '/' {
		s = s[1:]
	}
	if filepath.Separator != '/' && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return path.Clean(s)
	}
	return filepath.Clean(s)
}
func historyAbsolute(s string) bool { return strings.HasPrefix(s, "/") || filepath.IsAbs(s) }
func historyJoin(dir, rel string) string {
	return historyPath(strings.TrimSuffix(dir, "/") + "/" + filepath.ToSlash(rel))
}

// Always prefer the exact path. A relative query can also name a saved
// workspace's file when the original directory is no longer available.
type historyQuery struct {
	absolute string
	relative string
}

func newHistoryQuery(file, workspace string) (historyQuery, error) {
	file = historyPath(file)
	if historyAbsolute(file) {
		if workspace != "" {
			return historyQuery{}, errors.New("history: use --workspace only with a relative path")
		}
		return historyQuery{absolute: file}, nil
	}
	if !filepath.IsLocal(file) || file == "." {
		return historyQuery{}, errors.New("history: give a file inside the workspace or an absolute path")
	}
	dir := historyPath(workspace)
	if historyAbsolute(dir) {
		return historyQuery{absolute: historyJoin(dir, file)}, nil
	}
	path, err := filepath.Abs(filepath.Join(dir, file))
	if err != nil {
		return historyQuery{}, err
	}
	q := historyQuery{absolute: path}
	if workspace == "" {
		q.relative = file
	}
	return q, nil
}

// agy prefixes literal paths with file://, including any #, ? or %.
// Never match a basename or suffix, or let a mapping contradict the target.
func (q historyQuery) match(file *daemon.CodeActionFile, result string, workspaces []string) (string, error) {
	var path string
	for _, uri := range []string{file.AbsoluteURI, result} {
		if uri == "" || mcp.IsWithheld(uri) {
			continue
		}
		target := historyPath(uri)
		if !historyAbsolute(target) {
			return "", errors.New("invalid absolute file path")
		}
		target = mcp.Redact(target)
		if path != "" && path != target {
			return "", errors.New("requested and recorded file paths disagree")
		}
		path = target
	}
	relativeMatch := false
	for uri, rel := range file.WorkspaceURIsToRelativePaths {
		dir := historyPath(uri)
		if !historyAbsolute(dir) || !filepath.IsLocal(rel) {
			if file.AbsoluteURI == "" {
				return "", errors.New("invalid workspace mapping")
			}
			continue
		}
		target := mcp.Redact(historyJoin(dir, rel))
		if path != "" && path != target {
			return "", errors.New("workspace mapping and file paths disagree")
		}
		path = target
		relativeMatch = relativeMatch || historyPath(rel) == q.relative
	}
	if path == "" {
		return "", errors.New("missing file path")
	}
	if path == q.absolute || relativeMatch {
		return path, nil
	}
	for _, ws := range workspaces {
		if q.relative != "" && historyAbsolute(historyPath(ws)) && historyJoin(historyPath(ws), q.relative) == path {
			return path, nil
		}
	}
	return "", nil
}

// changes associates each write with the request that preceded it. Later
// commands and replies belong only to changes in the same turn.
func (q historyQuery) changes(c mcp.Conversation, saved mcp.SavedSteps, warn func(string)) []historyChange {
	var changes []historyChange
	var request *historyEvent
	if saved.Prompt != "" {
		request = &historyEvent{Kind: "request", Text: mcp.Redact(saved.Prompt)}
	}
	first := 0
	// Changes in one turn share the same later events. Store each event
	// once, even when a long turn writes the file many times.
	events := []historyEvent{}
	endTurn := func() {
		for j := first; j < len(changes); j++ {
			for len(events) > 0 && events[0].Step < changes[j].Step {
				events = events[1:]
			}
			changes[j].After = events
		}
		first = len(changes)
		events = []historyEvent{}
	}
	for i, s := range saved.Steps {
		n := i + 1
		switch strings.TrimPrefix(s.Type, "CORTEX_STEP_TYPE_") {
		case "USER_INPUT", "UNKNOWN":
			endTurn()
			request = nil
			if s.UserInput != nil && s.UserInput.UserResponse != "" {
				request = &historyEvent{Step: n, Kind: "request", Text: mcp.Redact(s.UserInput.UserResponse)}
			}
		case "CODE_ACTION":
			if s.Status == "" {
				warn(fmt.Sprintf("step %d: missing file action status", n))
			}
			if s.Status != "CORTEX_STEP_STATUS_DONE" || s.Error != nil {
				continue
			}
			change, err := q.change(s, saved.Workspaces)
			if err != nil {
				warn(fmt.Sprintf("step %d: %v", n, err))
				continue
			}
			if change.Path == "" {
				continue
			}
			change.Step, change.Time = n, s.Metadata.CreatedAt
			change.Root, change.SessionID = mcp.Redact(c.Root), mcp.Redact(saved.ID)
			change.Source, change.Request = saved.Source, request
			// A restored copy's file name may differ from the recorded id.
			change.Open = showStep(n, shellRoot(c.Root, change.Root), mcp.Redact(c.ID))
			changes = append(changes, change)
		default:
			if first == len(changes) {
				continue
			}
			later := historyEvents(n, s)
			if len(later) == 0 && strings.TrimPrefix(s.Type, "CORTEX_STEP_TYPE_") == "RUN_COMMAND" {
				warn(fmt.Sprintf("step %d: missing command line", n))
			}
			events = append(events, later...)
		}
	}
	endTurn()
	return changes
}

func (q historyQuery) change(s daemon.Step, workspaces []string) (historyChange, error) {
	action := s.CodeAction
	var result struct {
		Edit *struct{ AbsoluteURI string }
	}
	if action == nil || json.Unmarshal(action.ActionResult, &result) != nil || result.Edit == nil {
		return historyChange{}, errors.New("no recorded edit result")
	}
	var spec struct {
		Command    *daemon.CodeActionCommand
		CreateFile *struct {
			daemon.CodeActionCreateFile
			Append bool
		}
	}
	if json.Unmarshal(action.ActionSpec, &spec) != nil {
		return historyChange{}, errors.New("cannot read the file change")
	}
	var change historyChange
	var file *daemon.CodeActionFile
	switch {
	case spec.Command != nil:
		file = spec.Command.File
		change.Kind = "edit"
		change.Instruction = mcp.Redact(spec.Command.Instruction)
	case spec.CreateFile != nil:
		file = spec.CreateFile.Path
		change.Kind = "create"
		if spec.CreateFile.Append || appendCalled(s) {
			change.Kind = "append"
		} else if spec.CreateFile.Overwrite {
			change.Kind = "overwrite"
		}
	}
	if file == nil || file.AbsoluteURI == "" && len(file.WorkspaceURIsToRelativePaths) == 0 {
		return historyChange{}, errors.New("missing file path")
	}
	path, err := q.match(file, result.Edit.AbsoluteURI, workspaces)
	if path != "" {
		change.Path = path
		change.Description = mcp.Redact(action.Description)
		change.Diff = mcp.Redact(action.FormattedDiff())
	}
	return change, err
}

// appendCalled reports whether the tool call asked to append. agy 1.5.7 records
// an append to a file as an overwrite, and only the call's arguments differ.
func appendCalled(s daemon.Step) bool {
	var args struct{ Append bool }
	call := s.Metadata.ToolCall
	return call != nil && json.Unmarshal([]byte(call.ArgumentsJSON), &args) == nil && args.Append
}

func historyEvents(n int, s daemon.Step) []historyEvent {
	var events []historyEvent
	add := func(kind, text string) {
		if text != "" {
			events = append(events, historyEvent{Step: n, Kind: kind, Text: mcp.Redact(text)})
		}
	}
	switch strings.TrimPrefix(s.Type, "CORTEX_STEP_TYPE_") {
	case "RUN_COMMAND":
		if cmd := s.RunCommand; cmd != nil {
			if cmd.ProposedCommandLine != cmd.CommandLine {
				add("proposal", cmd.ProposedCommandLine)
			}
			if cmd.CommandLine != "" {
				status := mcp.Redact(strings.TrimPrefix(s.Status, "CORTEX_STEP_STATUS_"))
				kind := "command"
				// A refused command can still carry a commandLine. Keep
				// a recorded exit, but flag a zero that conflicts with an error.
				missing := cmd.ExitCode == nil && (status != "DONE" || s.Error != nil)
				conflict := cmd.ExitCode != nil && *cmd.ExitCode == 0 && (s.Error != nil || status != "" && status != "DONE")
				if missing || conflict {
					kind = "unconfirmed"
				}
				events = append(events, historyEvent{Step: n, Kind: kind, Text: mcp.Redact(cmd.CommandLine),
					Status: status, Cwd: mcp.Redact(cmd.Cwd), ExitCode: cmd.ExitCode})
			}
		}
	case "PLANNER_RESPONSE":
		if p := s.PlannerResponse; p != nil {
			add("claim", p.ReplyText())
			for _, call := range p.ToolCalls {
				var args struct{ CommandLine string }
				if call.Name == "run_command" && json.Unmarshal([]byte(call.ArgumentsJSON), &args) == nil {
					add("proposal", args.CommandLine)
				}
			}
		}
	case "FINISH":
		if s.Finish != nil {
			add("claim", s.Finish.OutputString)
		}
	}
	return events
}
