package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
)

// transcript is a session with its steps still encoded, so a page decodes and
// redacts only the steps it shows.
type transcript struct {
	summary        Summary // set by parseTranscript, without the fields the store adds
	steps          []json.RawMessage
	compacted      map[int]bool
	endings        []render.TurnEnding
	endingWarnings []string
	duration       time.Duration
	olderCopy      bool
	prompt         string // what started a subagent; not yet masked
}

func parseTranscript(data []byte) (transcript, error) {
	t, err := parseSteps(data)
	if err != nil {
		return t, err
	}
	c, err := parseSummary(data)
	t.summary = c.summary
	if c.omitted > 0 {
		t.endingWarnings = append(t.endingWarnings, fmt.Sprintf("%d executor metadata record(s) were too large to read and were skipped", c.omitted))
	}
	if !c.created.IsZero() && c.updated.After(c.created) {
		t.duration = c.updated.Sub(c.created)
	}
	return t, err
}

func parseSteps(data []byte) (transcript, error) {
	var doc struct {
		Steps          stepList[json.RawMessage] `json:"steps"`
		Executors      json.RawMessage           `json:"executorMetadatas"`
		Metadata       json.RawMessage           `json:"metadata"`
		CompactionInfo struct {
			Indices []int `json:"compactedAtStepIndices"`
		} `json:"compactionInfo"`
	}
	if !isObject(data) {
		return transcript{}, errNotObject
	}
	var typeErr *json.UnmarshalTypeError
	if err := json.Unmarshal(data, &doc); err != nil && !errors.As(err, &typeErr) {
		return transcript{}, err
	}
	t := transcript{steps: doc.Steps, compacted: map[int]bool{}}
	var meta struct {
		SubagentSpec struct {
			InitialPrompt string `json:"initialPrompt"`
		} `json:"subagentSpec"`
	}
	_ = json.Unmarshal(doc.Metadata, &meta)
	t.prompt = meta.SubagentSpec.InitialPrompt
	var damaged bool
	t.endings, damaged = render.EarlyEndings(doc.Executors, len(t.steps))
	if damaged {
		t.endingWarnings = append(t.endingWarnings, "some executor metadata could not be decoded")
	}
	for _, i := range doc.CompactionInfo.Indices {
		t.compacted[i] = true
	}
	return t, nil
}

// markdown renders step i (from 0) redacted, with the renderer the CLI uses.
func (t transcript) markdown(i int) string {
	raw, err := redactStep(t.steps[i])
	if err != nil {
		return unreadableStep(i)
	}
	return redactText(t.render(i, raw))
}

// rawMarkdown is markdown before redaction. Search uses it to skip steps
// cheaply; its text must never leave the package.
func (t transcript) rawMarkdown(i int) string { return t.render(i, t.steps[i]) }

func (t transcript) render(i int, raw json.RawMessage) string {
	var step daemon.Step
	if json.Unmarshal(raw, &step) != nil {
		return unreadableStep(i)
	}
	one := &daemon.Trajectory{Steps: []daemon.Step{step}}
	if t.compacted[i] {
		one.CompactionInfo = &daemon.CompactionInfo{CompactedAtStepIndices: []int{0}}
	}
	var b bytes.Buffer
	if _, err := render.Markdown(&b, one, time.Unix(0, 0)); err != nil {
		return unreadableStep(i)
	}
	// Drop the document header and number the step within its session.
	_, body, _ := strings.Cut(b.String(), "\n---\n\n")
	body = strings.TrimSuffix(strings.TrimSpace(body), "---")
	if rest, ok := strings.CutPrefix(body, "## Step 1:"); ok {
		body = fmt.Sprintf("## Step %d:%s", i+1, rest)
	}
	body = strings.TrimSpace(body) + "\n"
	if step.GrepSearch != nil {
		var saved struct {
			GrepSearch grepSaved `json:"grepSearch"`
		}
		var typeErr *json.UnmarshalTypeError
		if err := json.Unmarshal(raw, &saved); err == nil || errors.As(err, &typeErr) {
			body += saved.GrepSearch.section()
		}
	}
	return body
}

// grepSaved is what agy's built-in file search found, which the CLI's renderer
// leaves out.
type grepSaved struct {
	Results []grepResult `json:"results"`
	// Matches is set by redactStep, in place of the results.
	Matches string `json:"matches"`
}

type grepResult struct {
	RelativePath string `json:"relativePath"`
	AbsolutePath string `json:"absolutePath"`
	Content      string `json:"content"`
	LineNumber   int    `json:"lineNumber"` // counted from 0
}

func (r grepResult) path() string {
	if r.RelativePath != "" {
		return r.RelativePath
	}
	return r.AbsolutePath
}

func (g grepSaved) section() string {
	text := g.Matches
	if text == "" {
		text = grepText(g.Results)
	}
	if text == "" {
		return ""
	}
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return "\n**Matches:**\n" + fence + "\n" + text + "\n" + fence + "\n"
}

// grepText lists matches as grep does: each file's name, then its lines behind
// their numbers, with "--" where lines are missing between them.
func grepText(results []grepResult) string {
	var lines []string
	file, last := "", 0
	for _, r := range results {
		path, number := r.path(), r.LineNumber+1
		if path != file {
			lines = append(lines, path)
		} else if number != last+1 && r.Content != "" {
			lines = append(lines, "--")
		}
		file, last = path, number
		if r.Content != "" { // empty when the search lists only files
			lines = append(lines, fmt.Sprintf("%d: %s", number, strings.TrimRight(r.Content, "\r\n")))
		}
	}
	return strings.Join(lines, "\n")
}

func unreadableStep(i int) string {
	return fmt.Sprintf("## Step %d: (this step could not be decoded)\n", i+1)
}

// page is part of a transcript. NextStep is 0 at the end.
type page struct {
	text                 string
	first, last          int
	nextStep, nextOffset int
}

// page renders whole steps from step (from 1) until maxSteps or maxChars is
// reached. A step longer than the page is split: the next page continues it at
// an offset. Offsets count runes of the redacted text, so a cut cannot expose
// part of a hidden value.
func (t transcript) page(step, offset, maxSteps, maxChars int) (page, error) {
	if len(t.steps) == 0 {
		return page{}, nil
	}
	if step < 1 || step > len(t.steps) {
		return page{}, fmt.Errorf("start_step %d is outside this session's %d steps", step, len(t.steps))
	}
	p := page{first: step}
	var b strings.Builder
	used := 0
	for i := step - 1; i < len(t.steps); i++ {
		text := []rune(t.markdown(i))
		if i == step-1 && offset > 0 {
			if offset >= len(text) {
				return page{}, fmt.Errorf("step_offset %d is past the end of step %d", offset, step)
			}
			text = text[offset:]
		} else {
			offset = 0
		}
		if i-step+1 >= maxSteps || (used > 0 && used+len(text) > maxChars) {
			p.nextStep = i + 1
			break
		}
		p.last = i + 1
		if len(text) > maxChars {
			b.WriteString(string(text[:maxChars]))
			p.nextStep, p.nextOffset = i+1, offset+maxChars
			break
		}
		b.WriteString(string(text))
		b.WriteByte('\n')
		used += len(text)
	}
	p.text = b.String()
	return p, nil
}

// ToolCall is one tool call and what came of it.
type ToolCall struct {
	Step      int    `json:"step" jsonschema:"step that ran the call; pass it to get_session as start_step for the full output"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty" jsonschema:"the call's arguments as JSON text"`
	Status    string `json:"status" jsonschema:"the step's status, such as DONE, ERROR or CANCELED, NOT_RUN for a proposed call with no step, or UNKNOWN when the session does not say"`
	Error     string `json:"error,omitempty"`
	Time      string `json:"time,omitempty"`
	Result    string `json:"result,omitempty" jsonschema:"the rendered step, which repeats the action and gives its output"`
	Truncated bool   `json:"truncated,omitempty" jsonschema:"arguments or result were cut to max_chars"`

	index        int
	proposed     bool
	plannerIndex int // position in the planner's toolCalls, before masking ids
}

type callStep struct {
	Type       string `json:"type"`
	RunCommand *struct {
		CommandLine string `json:"commandLine,omitempty"`
		Cwd         string `json:"cwd,omitempty"`
	} `json:"runCommand"`
	Status   string `json:"status"`
	Metadata struct {
		CreatedAt string           `json:"createdAt"`
		ToolCall  *daemon.ToolCall `json:"toolCall"`
	} `json:"metadata"`
	PlannerResponse *struct {
		ToolCalls []daemon.ToolCall `json:"toolCalls"`
	} `json:"plannerResponse"`
	Generic struct {
		Args json.RawMessage `json:"args"`
	} `json:"generic"`
	Error *daemon.StepError `json:"error"`
}

// toolSteps are the step types that record a tool at work. Some saved steps
// carry no tool call of their own, so the type has to name the tool.
var toolSteps = map[string]bool{
	"RUN_COMMAND": true, "VIEW_FILE": true, "CODE_ACTION": true, "GREP_SEARCH": true, "LIST_DIRECTORY": true,
	"FIND": true, "FINISH": true, "MCP_TOOL": true, "GENERIC": true, "INVOKE_SUBAGENT": true, "SEARCH_WEB": true,
	"READ_URL_CONTENT": true, "LIST_RESOURCES": true, "RPC_ACTION": true, "GENERATE_IMAGE": true, "ASK_QUESTION": true,
}

// toolNames are the tools whose name differs from their step type.
var toolNames = map[string]string{"FIND": "find_by_name", "LIST_DIRECTORY": "list_dir", "MCP_TOOL": "call_mcp_tool"}

// toolCalls lists the session's calls in order, without arguments or results.
// The step that ran a call normally carries it, so a call that only its planner
// step carries never ran, unless a later step fails to say which call it ran.
func (t transcript) toolCalls() []ToolCall {
	steps := make([]callStep, len(t.steps))
	ran := map[string]bool{}
	lastUnnamed, lastFinish := -1, -1
	for i, raw := range t.steps {
		_ = json.Unmarshal(raw, &steps[i]) // an undecodable step has no calls
		if call := steps[i].Metadata.ToolCall; call != nil {
			ran[call.ID] = true
		} else if kind := steps[i].kind(); kind == "FINISH" { // runs only the finish tool
			lastFinish = i
		} else if toolSteps[kind] {
			lastUnnamed = i
		}
	}
	var out []ToolCall
	for i, s := range steps {
		base := ToolCall{Step: i + 1, Time: s.Metadata.CreatedAt, index: i}
		if call := s.Metadata.ToolCall; call != nil {
			base.ID, base.Name = call.ID, call.Name
		} else if toolSteps[s.kind()] {
			if base.Name = toolNames[s.kind()]; base.Name == "" {
				base.Name = strings.ToLower(s.kind())
			}
		}
		if base.Name != "" || base.ID != "" {
			base.Status = strings.TrimPrefix(s.Status, "CORTEX_STEP_STATUS_")
			out = append(out, base)
		}
		if s.PlannerResponse == nil {
			continue
		}
		for j, call := range s.PlannerResponse.ToolCalls {
			if call.ID != "" && !ran[call.ID] {
				base.ID, base.Name, base.Status = call.ID, call.Name, "NOT_RUN"
				if (call.Name == "finish" && lastFinish > i) || (call.Name != "finish" && lastUnnamed > i) {
					base.Status = "UNKNOWN"
				}
				base.proposed = true
				base.plannerIndex = j
				out = append(out, base)
			}
		}
	}
	return out
}

func (s callStep) kind() string { return strings.TrimPrefix(s.Type, "CORTEX_STEP_TYPE_") }

// fill adds c's redacted arguments, error and, when asked, its result.
func (t transcript) fill(c *ToolCall, withResult bool, maxChars int) {
	raw, err := redactStep(t.steps[c.index])
	var s callStep
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return
	}
	shorten := func(text string) string {
		text = redactText(text)
		short := cut(text, maxChars)
		c.Truncated = c.Truncated || short != text
		return short
	}
	if c.proposed {
		if s.PlannerResponse != nil {
			for _, call := range s.PlannerResponse.ToolCalls {
				if call.ID == c.ID {
					c.Arguments = shorten(call.ArgumentsJSON)
				}
			}
		}
		return
	}
	if s.Metadata.ToolCall != nil {
		c.Arguments = shorten(s.Metadata.ToolCall.ArgumentsJSON)
	} else if s.RunCommand != nil {
		if args, err := json.Marshal(s.RunCommand); err == nil {
			c.Arguments = shorten(string(args))
		}
	}
	if c.Arguments == "" && len(s.Generic.Args) > 0 { // some failed calls keep them only here
		c.Arguments = shorten(string(s.Generic.Args))
	}
	if s.Error != nil {
		c.Error = s.Error.ShortError
		if c.Error == "" {
			c.Error = s.Error.FullError
		}
		c.Error = shorten(c.Error)
	}
	if withResult {
		c.Result = shorten(t.markdown(c.index))
	}
}
