package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// Brief describes the selected session only. Counts cover the whole recording,
// even when only the last few examples of each kind are shown.
type Brief struct {
	SessionID  string       `json:"session_id"`
	Source     string       `json:"source"`
	Warnings   []string     `json:"warnings,omitempty"`
	Steps      int          `json:"steps"`
	Duration   string       `json:"duration,omitempty"`
	Subagents  int          `json:"subagent_calls"`
	Edits      int          `json:"edits"`
	Commands   int          `json:"commands"`
	Failures   int          `json:"failures"`
	LastCheck  int          `json:"last_check_step,omitempty"`
	AfterCheck int          `json:"edits_after_check"`
	Events     []BriefEvent `json:"events"`
	Omitted    int          `json:"omitted_events,omitempty"`
}

// BriefEvent points to the evidence in one step. An executor can report an
// early ending without naming a step. A nil exit code never means zero.
type BriefEvent struct {
	Step       int    `json:"step,omitempty"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	Outcome    string `json:"outcome,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	AfterCheck bool   `json:"after_last_check,omitempty"`
	Show       string `json:"show,omitempty"` // filled by the CLI

	planned  bool // taken from the agent's request, not from a step that ran it
	unlinked bool // the step that ran does not name the request it came from
	omitted  bool // left out of a short list, but still evidence
}

// Brief uses the same source and redaction as Read. Neither claims in replies
// nor the text of command output are evidence that a check passed.
func (s *Store) Brief(ctx context.Context, c Conversation) (Brief, error) {
	t, source, warnings, err := s.readSaved(ctx, c)
	if err != nil {
		return Brief{}, err
	}
	b, err := s.brief(ctx, c, t, source, warnings, 5, nil)
	b.Events = slices.DeleteFunc(b.Events, func(e BriefEvent) bool { return e.omitted })
	return b, err
}

// brief marks all but the last few events of each kind as omitted. visit, if set, sees each masked
// step that decodes.
func (s *Store) brief(ctx context.Context, c Conversation, t transcript, source string, warnings []string, keep int, visit func(n int, step *daemon.Step)) (Brief, error) {
	b := Brief{SessionID: redactText(c.ID), Source: source, Warnings: warnings, Steps: len(t.steps), Events: []BriefEvent{}}
	if t.duration > 0 {
		b.Duration = t.duration.String()
	}
	if t.olderCopy {
		b.Source += " (older copy, may miss the latest steps)"
	}

	// Use the tool-call pairing from get_tool_calls. A planner proposal is
	// separate evidence only when it has no corresponding execution step.
	// Match by position here since masking can make distinct ids identical.
	proposed := map[[2]int]bool{}
	for _, call := range t.toolCalls() {
		if call.proposed && call.Name == "run_command" {
			proposed[[2]int{call.Step, call.plannerIndex}] = true
		}
	}
	var request, reply BriefEvent
	var children map[string]entry
	skipped := 0
	for i, raw := range t.steps {
		if err := ctx.Err(); err != nil {
			return Brief{}, err
		}
		n := i + 1
		masked, err := redactStep(raw)
		if err != nil {
			skipped++
			continue
		}
		var step daemon.Step
		if err := json.Unmarshal(masked, &step); err != nil {
			// A malformed exit can leave a non-nil pointer to zero. Keep the
			// command if possible, but never report a result for this step.
			skipped++
			if step.RunCommand == nil {
				continue
			}
			step.RunCommand.ExitCode = nil
		}
		if visit != nil {
			visit(n, &step)
		}
		// Masking a step that touches a secrets file also hides how it ran.
		// Only status names and approvals are read from the original.
		var record struct {
			Permissions json.RawMessage `json:"permissions"`
			Metadata    struct {
				InternalMetadata json.RawMessage `json:"internalMetadata"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal(raw, &record)
		step.Permissions, step.Metadata.InternalMetadata = record.Permissions, record.Metadata.InternalMetadata
		if step.UserInput != nil && request.Text == "" {
			request = BriefEvent{Step: n, Kind: "request", Text: title(step.UserInput.UserResponse)}
		}
		if p := step.PlannerResponse; p != nil {
			if text := title(p.ReplyText()); text != "" {
				reply = BriefEvent{Step: n, Kind: "reply", Text: text}
			}
			for j, call := range p.ToolCalls {
				if call.Name != "run_command" || call.ID != "" && !proposed[[2]int{n, j}] {
					continue
				}
				b.add(BriefEvent{Step: n, Kind: "proposal", Text: commandArgument(call.ArgumentsJSON), Outcome: "unknown", planned: true})
			}
		}
		if f := step.Finish; f != nil && f.OutputString != "" {
			reply = BriefEvent{Step: n, Kind: "reply", Text: title(f.OutputString)}
		}
		kind := strings.TrimPrefix(step.Type, "CORTEX_STEP_TYPE_")
		status := strings.TrimPrefix(step.Status, "CORTEX_STEP_STATUS_")
		failed := status == "ERROR" || step.Error != nil || step.ErrorMessage != nil || kind == "ERROR_MESSAGE"
		switch {
		case kind == "RUN_COMMAND" || step.RunCommand != nil || step.Metadata.ToolCall != nil && step.Metadata.ToolCall.Name == "run_command":
			e := briefCommand(n, step, status)
			e.unlinked = step.Metadata.ToolCall == nil || step.Metadata.ToolCall.ID == ""
			if e.Kind != "proposal" {
				b.Commands++
			}
			if e.Kind == "check" && e.ExitCode != nil {
				b.LastCheck = n
			}
			b.add(e)
			if e.ExitCode != nil && *e.ExitCode != 0 {
				b.Failures++
				failed = false // the exit already records this failure
			}
		case kind == "CODE_ACTION" || step.CodeAction != nil:
			e := briefEdit(n, step.CodeAction, !failed && status == "DONE")
			if e.Kind == "edit" {
				b.Edits++
			}
			b.add(e)
		case kind == "INVOKE_SUBAGENT" || len(step.InvokeSubagent) > 0:
			b.Subagents++
			if children == nil {
				children = map[string]entry{}
				files, _ := s.copies()
				for _, f := range files {
					if f.root == c.Root {
						children[strings.ToLower(f.id)] = f
					}
				}
			}
			b.subagents(ctx, s, n, step, children)
		}
		if failed {
			detail := kind
			if step.Error != nil && step.Error.ShortError != "" {
				detail += ": " + step.Error.ShortError
			}
			b.Failures++
			b.add(BriefEvent{Step: n, Kind: "failure", Text: detail})
		}
	}
	if skipped > 0 {
		b.Warnings = append(b.Warnings, fmt.Sprintf("%d step(s) could not be fully decoded", skipped))
	}
	if request.Text == "" && t.summary.Title != "" {
		// A child can have an initial prompt in its metadata and no user step.
		request = BriefEvent{Kind: "request", Text: t.summary.Title}
	}
	if request.Text != "" {
		b.add(request)
	}
	if reply.Text != "" {
		b.add(reply)
	}
	for _, ending := range t.endings {
		b.add(BriefEvent{Step: ending.Step, Kind: "interruption", Text: ending.String()})
	}
	b.finish(keep)
	return b, ctx.Err()
}

func (b *Brief) add(e BriefEvent) {
	e.Text = title(e.Text)
	b.Events = append(b.Events, e)
}

// dropRepeats leaves out a request whose command also ran in a later step that
// does not say which request it came from. Each such step answers one request.
func (b *Brief) dropRepeats() {
	ran := map[string][]int{}
	for _, e := range b.Events {
		if e.unlinked {
			ran[e.Text] = append(ran[e.Text], e.Step)
		}
	}
	b.Events = slices.DeleteFunc(b.Events, func(e BriefEvent) bool {
		if !e.planned {
			return false
		}
		steps := ran[e.Text]
		i := slices.IndexFunc(steps, func(step int) bool { return step > e.Step })
		if i >= 0 {
			ran[e.Text] = slices.Delete(steps, i, i+1)
		}
		return i >= 0
	})
}

func (b *Brief) finish(keep int) {
	b.dropRepeats()
	// Retain interruptions in executor order. An ending with no step number
	// can still be the most recent one.
	counts := map[string]int{}
	for i := len(b.Events) - 1; i >= 0; i-- {
		e := &b.Events[i]
		if e.Kind == "edit" && b.LastCheck > 0 && e.Step > b.LastCheck {
			e.AfterCheck = true
			b.AfterCheck++
		}
		group := e.Kind
		if e.ExitCode != nil && *e.ExitCode != 0 {
			group += " failure"
		}
		counts[group]++
		if counts[group] > keep && (e.Kind != "check" || e.Step != b.LastCheck) {
			e.omitted = true
			b.Omitted++
		}
	}
	slices.SortStableFunc(b.Events, func(a, c BriefEvent) int { return a.Step - c.Step })
}

func briefEdit(n int, action *daemon.CodeAction, done bool) BriefEvent {
	e := BriefEvent{Step: n, Kind: "edit attempt", Text: "unknown file", Outcome: "unknown"}
	if action == nil {
		return e
	}
	if spec, err := action.GetSpec(); err == nil && spec.File != nil {
		// With several workspaces the first map entry can vary between runs.
		path := spec.File.AbsoluteURI
		if len(spec.File.WorkspaceURIsToRelativePaths) <= 1 {
			path = spec.FilePath()
		}
		if path != "" {
			e.Text = path
		}
	}
	var result daemon.CodeActionResult
	if done && json.Unmarshal(action.ActionResult, &result) == nil && result.Edit != nil {
		e.Kind, e.Outcome = "edit", ""
	}
	return e
}

// commandArgument reads only the command, never the rest of the tool's arguments.
func commandArgument(args string) string {
	var a struct{ CommandLine string }
	_ = json.Unmarshal([]byte(args), &a)
	return a.CommandLine
}

func briefCommand(n int, step daemon.Step, status string) BriefEvent {
	e := BriefEvent{Step: n, Kind: "command", Outcome: "unknown"}
	proposal := status == "WAITING" || status == "PENDING" || status == "INVALID" || status == "NOT_RUN"
	if run := step.RunCommand; run != nil {
		e.Text = run.CommandLine
		if e.Text == "" && run.ProposedCommandLine != "" {
			proposal, e.Text = true, run.ProposedCommandLine
		}
		// A denial or cancellation at the permission prompt can also put
		// the proposed text in commandLine, with empty output and no exit.
		if (status == "CANCELED" || status == "ERROR") && !commandStarted(step, status) && run.ProposedCommandLine != "" && run.ExitCode == nil && run.CombinedOutputString() == "" {
			proposal = true
		}
		if !proposal && run.ExitCode != nil && *run.ExitCode >= 0 && (status == "" || status == "DONE" || status == "ERROR") {
			e.ExitCode, e.Outcome = run.ExitCode, ""
		}
	} else if status != "RUNNING" && status != "DONE" {
		proposal = true
	}
	if e.Text == "" && step.Metadata.ToolCall != nil {
		e.Text = commandArgument(step.Metadata.ToolCall.ArgumentsJSON)
	}
	if e.Text == "" {
		e.Text = "unknown command"
	}
	if proposal {
		e.Kind = "proposal"
	} else if isCheck(e.Text) {
		e.Kind = "check"
	}
	return e
}

// commandStarted recognizes a stopped command that left no output or exit. A
// background task only exists for one that ran. A refused command also passes
// through RUNNING, so one that waited at the prompt needs a recorded approval,
// and one that failed without a prompt was stopped by a hook.
func commandStarted(step daemon.Step, status string) bool {
	if len(step.TaskDetails) > 0 {
		return true
	}
	var m struct {
		StatusTransitions []struct {
			UpdatedStatus string `json:"updatedStatus"`
		} `json:"statusTransitions"`
	}
	_ = json.Unmarshal(step.Metadata.InternalMetadata, &m)
	running, asked := false, false
	for _, t := range m.StatusTransitions {
		switch strings.TrimPrefix(t.UpdatedStatus, "CORTEX_STEP_STATUS_") {
		case "WAITING":
			running, asked = false, true
		case "RUNNING":
			running = true
		}
	}
	if !running || !asked {
		return running && status == "CANCELED"
	}
	var p struct {
		PermissionGrants []struct {
			Allow bool `json:"allow"`
		} `json:"permissionGrants"`
	}
	_ = json.Unmarshal(step.Permissions, &p)
	for _, grant := range p.PermissionGrants {
		if grant.Allow {
			return true
		}
	}
	return false
}

// isCheck recognizes common direct checks. Shell lists and pipelines have one
// overall exit, which cannot safely be assigned to an individual check.
func isCheck(command string) bool {
	words, ok := simpleCommand(command)
	if !ok {
		return false
	}
	if len(words) == 0 || strings.Contains(words[0], "=") {
		return false
	}
	// Options that print help or list tests run none of them. Go and pytest
	// accept more than one spelling.
	for _, arg := range words[1:] {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "h", "help", "V", "version", "dry-run", "no-run", "list", "listTests",
			"co", "collect-only", "collectonly", "fixtures", "markers", "setup-plan":
			return false
		}
	}
	switch filepath.Base(words[0]) {
	case "pytest", "pytest-3":
		return true
	case "jest", "eslint", "vitest": // here -v asks for the version
		return !slices.Contains(words, "-v") && (len(words) < 2 || words[1] != "list")
	case "ruff":
		return len(words) > 1 && (words[1] == "check" || words[1] == "format" && slices.Contains(words, "--check"))
	case "python", "python3":
		return len(words) > 2 && words[1] == "-m" && (words[2] == "pytest" || words[2] == "unittest")
	case "go":
		for _, arg := range words[1:] {
			if arg == "-c" || arg == "--c" || arg == "-n" || arg == "--n" {
				return false
			}
		}
		return len(words) > 1 && (words[1] == "test" || words[1] == "vet")
	case "golangci-lint":
		return len(words) > 1 && words[1] == "run"
	case "cargo":
		return len(words) > 1 && (words[1] == "test" || words[1] == "check" || words[1] == "clippy")
	case "make":
		return len(words) > 1 && !slices.Contains(words, "-n") && checkTarget(words[1])
	case "npm", "pnpm", "yarn", "bun":
		words = words[1:]
		if len(words) > 0 && words[0] == "run" {
			words = words[1:]
		}
		return len(words) > 0 && checkTarget(words[0])
	}
	return false
}

// simpleCommand splits one shell command into words, without its quotes and
// redirections. It reports false for anything that runs a second command, whose
// exit could stand in for the first one's, and for an unfinished quote.
func simpleCommand(command string) (words []string, ok bool) {
	var word strings.Builder
	inWord, target := false, false // target: this word is where output goes
	end := func() {
		if inWord && !target {
			words = append(words, word.String())
		}
		if inWord {
			target = false
		}
		word.Reset()
		inWord = false
	}
	r := []rune(strings.TrimSpace(command))
	at := func(i int) rune {
		if i < len(r) {
			return r[i]
		}
		return 0
	}
	for i := 0; i < len(r); i++ {
		switch c := r[i]; c {
		case ' ', '\t':
			end()
		case '\\':
			i++
			if at(i) == 0 || at(i) == '\n' {
				continue // a line continuation
			}
			word.WriteRune(r[i])
			inWord = true
		case '\'', '"':
			inWord = true
			for i++; at(i) != c; i++ {
				if i >= len(r) || c == '"' && (r[i] == '`' || r[i] == '$' && at(i+1) == '(') {
					return nil, false
				}
				if c == '"' && r[i] == '\\' && strings.ContainsRune("\"\\$`", at(i+1)) {
					i++
				}
				word.WriteRune(r[i])
			}
		case '>', '<':
			if c == '<' && at(i+1) == '<' {
				return nil, false
			}
			if strings.Trim(word.String(), "0123456789") == "" {
				word.Reset() // the number of the stream to redirect
				inWord = false
			}
			end()
			if at(i+1) == '>' {
				i++
			}
			if at(i+1) == '&' {
				i++
			}
			target = true
		case '&':
			if at(i+1) != '>' {
				return nil, false
			}
			end()
		case ';', '|', '`', '(', ')', '\n':
			return nil, false
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	end()
	return words, !target
}

func checkTarget(word string) bool {
	return slices.Contains([]string{"test", "check", "lint", "typecheck", "validate", "verify"}, word)
}

func (b *Brief) subagents(ctx context.Context, s *Store, n int, step daemon.Step, children map[string]entry) {
	var ids []string
	expected := 1
	if inv, err := step.InvokeSubagentDetails(); err == nil {
		expected = max(expected, len(inv.Subagents), len(inv.Results))
		addUnique(&ids, inv.ConversationID)
		for _, r := range inv.Results {
			addUnique(&ids, r.ConversationID)
		}
	}
	if len(ids) < expected {
		b.add(BriefEvent{Step: n, Kind: "subagent", Text: "child session unknown", Outcome: "unknown"})
	}
	for _, id := range ids {
		state := "missing"
		if strings.Contains(id, redacted) || strings.Contains(id, withheld) {
			state = "unknown"
		} else if e, ok := children[strings.ToLower(id)]; ok {
			sum := s.summarize(ctx, e)
			state = sum.summary.Source
			if sum.err != nil {
				state = "unreadable"
			}
		}
		b.add(BriefEvent{Step: n, Kind: "subagent", Text: id + " (" + state + ")", Outcome: "unknown"})
	}
}
