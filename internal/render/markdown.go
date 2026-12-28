// Package render turns a decrypted Trajectory into Markdown. The output
// shape is a near-direct port of the renderer in
// ~/.gemini/antigravity-cli/scratch/read_trajectory.py so transcripts
// produced by either tool look similar.
package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// SubagentResolver supplies the child (subagent) trajectories nested under a
// parent's subagent and swarm invocation steps. Implementations live outside render (which
// stays pure — no filesystem walking): Children returns the already-fetched
// child trajectories of the given cascade id, in stable order, or nil for a
// leaf. See internal/subagent.Resolver.
type SubagentResolver interface {
	Children(cascadeID string) []*daemon.Trajectory
}

// childPlacementFilter is an optional resolver policy for selecting invocation
// steps. Resolvers without this method can place children at any matching step.
type childPlacementFilter interface {
	ChildPlacementEligible(parentCascadeID string, step daemon.Step) bool
}

// maxSubagentDepth caps how deep the delegation tree renders, a backstop
// against pathological trees on top of the per-path cycle guard.
const maxSubagentDepth = 8

// MaxSubagentDepth is the deepest child transcript Markdown output expands;
// the root's children are depth 1.
const MaxSubagentDepth = maxSubagentDepth

// Markdown renders t to w as Markdown. Returns the number of bytes written
// and any I/O error. now is used for the "Generated on" header so tests can
// pin it; pass time.Time{} to use time.Now().
func Markdown(w io.Writer, t *daemon.Trajectory, now time.Time) (int, error) {
	return MarkdownTree(w, t, now, nil)
}

// MarkdownTree renders t like Markdown, additionally nesting each child
// subagent transcript (resolved via r) inline under the parent's
// subagent, swarm and workflow invocation steps, recursing into grandchildren.
// A nil resolver — or one that reports no children — produces output
// byte-identical to plain Markdown.
func MarkdownTree(w io.Writer, t *daemon.Trajectory, now time.Time, r SubagentResolver) (int, error) {
	if t == nil {
		return 0, errors.New("render markdown: nil trajectory")
	}
	if now.IsZero() {
		now = time.Now()
	}
	var buf bytes.Buffer
	cascadeID := t.CascadeID
	if cascadeID == "" {
		cascadeID = "Unknown"
	}
	fmt.Fprintf(&buf, "# Conversation Decrypted Transcript\n")
	fmt.Fprintf(&buf, "- **Cascade/Conversation ID:** `%s`\n", cascadeID)
	for _, ref := range t.ParentReferences {
		if ref.ReferenceType == "CORTEX_TRAJECTORY_REFERENCE_TYPE_FORK" && ref.ConversationID != "" {
			fmt.Fprintf(&buf, "- **Forked from:** %s\n", inlineCode(ref.ConversationID))
		}
	}
	fmt.Fprintf(&buf, "- **Total Steps:** %d\n", len(t.Steps))
	fmt.Fprintf(&buf, "- **Generated on:** %s\n", now.Format("2006-01-02 15:04:05"))
	buf.WriteString("\n---\n\n")

	// seen guards against cycles: a cascade already on the current render path
	// is never re-expanded. The root seeds the set.
	seen := map[string]bool{t.CascadeID: true}
	writeBody(&buf, t, r, 0, seen)

	n, err := w.Write(buf.Bytes())
	return n, err
}

// writeBody renders steps with their resolved children. Returned child IDs
// determine placement; legacy payload-free calls retain a bounded chronological
// fallback. Unmatched children are rendered in the trailing section.
func writeBody(buf *bytes.Buffer, t *daemon.Trajectory, r SubagentResolver, depth int, seen map[string]bool) {
	var children []*daemon.Trajectory
	if r != nil {
		children = r.Children(t.CascadeID)
	}

	filter, _ := r.(childPlacementFilter)
	childAt, leftover := placeChildren(t, children, filter)

	compactedSet := map[int]bool{}
	if t.CompactionInfo != nil {
		for _, idx := range t.CompactionInfo.CompactedAtStepIndices {
			compactedSet[idx] = true
		}
	}

	for i, step := range t.Steps {
		nested := childAt[i]
		renderStep(buf, i+1, step, len(nested) > 0, compactedSet[i])
		for _, child := range nested {
			renderChild(buf, child, r, depth+1, seen)
		}
		buf.WriteString("---\n\n")
	}
	writeTurnEndings(buf, t)

	if len(leftover) > 0 {
		buf.WriteString("## Subagent Transcripts\n\n")
		buf.WriteString("*Subagent transcripts linked to this conversation that are not " +
			"attached to a specific step above (the parent's stored trajectory has no " +
			"matching invoke step).*\n\n")
		for _, child := range leftover {
			renderChild(buf, child, r, depth+1, seen)
		}
	}
}

// renderChild nests one child transcript inside a <details> block at the given
// depth (root children = depth 1). The blank line after </summary>... the
// <summary> lets the inner Markdown render. Recurses into the child's own
// subagents via writeBody. depth and the seen-set bound the recursion.
func renderChild(buf *bytes.Buffer, child *daemon.Trajectory, r SubagentResolver, depth int, seen map[string]bool) {
	if child == nil {
		return
	}
	id := child.CascadeID
	if id == "" {
		id = "Unknown"
	}
	if depth > maxSubagentDepth {
		fmt.Fprintf(buf, "> *Subagent `%s` not expanded: max nesting depth %d reached.*\n\n", id, maxSubagentDepth)
		return
	}
	if child.CascadeID != "" && seen[child.CascadeID] {
		fmt.Fprintf(buf, "> *Subagent `%s` already shown above (cycle guard).*\n\n", id)
		return
	}
	if child.CascadeID != "" {
		seen[child.CascadeID] = true
	}

	fmt.Fprintf(buf, "<details><summary>Subagent transcript: <code>%s</code> (depth %d, %d steps)</summary>\n\n", id, depth, len(child.Steps))
	fmt.Fprintf(buf, "- **Cascade/Conversation ID:** `%s`\n", id)
	fmt.Fprintf(buf, "- **Total Steps:** %d\n\n", len(child.Steps))
	writeBody(buf, child, r, depth, seen)
	buf.WriteString("</details>\n\n")
}

// renderStep renders one step. hasChild is true when a subagent transcript is
// nested immediately after this step (an INVOKE_SUBAGENT step with a resolved
// child), which changes only the INVOKE_SUBAGENT marker wording. compacted is
// true when context compaction occurred at this step.
func renderStep(buf *bytes.Buffer, num int, s daemon.Step, hasChild bool, compacted bool) {
	stype := s.Type
	short := strings.TrimPrefix(stype, "CORTEX_STEP_TYPE_")
	fmt.Fprintf(buf, "## Step %d: %s (Status: %s)\n", num, short, defaultStr(s.Status, "UNKNOWN"))
	fmt.Fprintf(buf, "*Timestamp: %s*\n\n", formatTimestamp(s.Metadata.CreatedAt))

	if s.Metadata.ToolCall != nil && s.Metadata.ToolCall.ID != "" {
		fmt.Fprintf(buf, "**Tool call ID:** `%s`\n\n", s.Metadata.ToolCall.ID)
	}

	if compacted {
		buf.WriteString("> **Context Compaction:** Conversation context was compacted at this step. Earlier turn history was summarized.\n\n")
	}

	switch stype {
	case "CORTEX_STEP_TYPE_USER_INPUT":
		if s.UserInput != nil {
			renderUserInput(buf, s.UserInput)
		}
	case "CORTEX_STEP_TYPE_PLANNER_RESPONSE":
		if s.PlannerResponse != nil {
			pr := s.PlannerResponse
			if pr.Thinking != "" {
				buf.WriteString("### Agent Internal Thought\n")
				fmt.Fprintf(buf, "%s\n\n", pr.Thinking)
			}
			if response := pr.ReplyText(); response != "" {
				buf.WriteString("### Agent Chat Response\n")
				fmt.Fprintf(buf, "%s\n\n", response)
			}
			renderAttachments(buf, "Agent Attachments", pr.Media)
			if len(pr.ToolCalls) > 0 {
				buf.WriteString("### Tool Calls Proposed\n")
				for _, tc := range pr.ToolCalls {
					name := defaultStr(tc.Name, "unknown_tool")
					args := defaultStr(tc.ArgumentsJSON, "{}")
					formatted := args
					var anyVal any
					if err := json.Unmarshal([]byte(args), &anyVal); err == nil {
						if pretty, err := json.MarshalIndent(anyVal, "", "  "); err == nil {
							formatted = string(pretty)
						}
					}
					fmt.Fprintf(buf, "- **Tool:** `%s`\n", name)
					if tc.ID != "" {
						fmt.Fprintf(buf, "  **Tool call ID:** `%s`\n", tc.ID)
					}
					buf.WriteString("  **Arguments:**\n")
					var arguments bytes.Buffer
					writeFence(&arguments, "json", formatted)
					for _, line := range strings.Split(strings.TrimSuffix(arguments.String(), "\n"), "\n") {
						if line == "" {
							buf.WriteString("\n")
							continue
						}
						fmt.Fprintf(buf, "  %s\n", line)
					}
				}
			}
		}
	case "CORTEX_STEP_TYPE_RUN_COMMAND":
		if s.RunCommand != nil {
			rc := s.RunCommand
			cmd := rc.CommandLine
			if cmd == "" && rc.ProposedCommandLine != "" {
				cmd = rc.ProposedCommandLine
				buf.WriteString("### Proposed Command\n")
			} else {
				buf.WriteString("### Command Execution\n")
			}
			fmt.Fprintf(buf, "**Directory:** `%s`\n", rc.Cwd)
			fmt.Fprintf(buf, "**Command:** `%s`\n", cmd)
			exit := "unknown"
			if rc.ExitCode != nil {
				exit = fmt.Sprintf("%d", *rc.ExitCode)
			}
			fmt.Fprintf(buf, "**Exit Code:** `%s`\n", exit)
			if out := rc.CombinedOutputString(); out != "" {
				buf.WriteString("**Output:**\n")
				writeFence(buf, "", out)
			} else {
				buf.WriteString("**Output:** *(No output)*\n\n")
			}
		}
	case "CORTEX_STEP_TYPE_VIEW_FILE":
		if s.ViewFile != nil {
			vf := s.ViewFile
			buf.WriteString("### File Viewed\n")
			switch {
			case vf.IsMedia():
				renderMediaView(buf, vf)
			default:
				fmt.Fprintf(buf, "**File:** %s", clickableLink(vf.AbsolutePathURI))
				if start, end := requestedLines(s); s.Error != nil && start > 0 && end < start {
					// The view holds no usable end line: none was asked for, or
					// the range ran backwards.
					if end > 0 {
						fmt.Fprintf(buf, " (Lines %d-%d)", start, end)
					} else if vf.StartLine > 0 {
						fmt.Fprintf(buf, " (From line %d)", start)
					}
				} else if vf.NumLines > 0 || vf.StartLine > 0 || vf.EndLine > 0 || (s.Error != nil && end == 1) {
					fmt.Fprintf(buf, " (Lines %d-%d)", vf.StartLine+1, vf.EndLine+1)
				}
				buf.WriteByte('\n')
				if vf.Content != "" || s.Error == nil {
					writeFence(buf, "", vf.Content)
				} else {
					buf.WriteString("\n")
				}
			}
		}
	case "CORTEX_STEP_TYPE_CODE_ACTION":
		if s.CodeAction != nil {
			ca := s.CodeAction
			buf.WriteString("### Code Action (File Edit/Create)\n")
			if ca.Description != "" {
				fmt.Fprintf(buf, "**Description:** %s\n", ca.Description)
			}
			if spec, err := ca.GetSpec(); err == nil && spec != nil {
				if filePath := spec.FilePath(); filePath != "" {
					var fileURI string
					if spec.File != nil {
						fileURI = spec.File.AbsoluteURI
					}
					if fileURI != "" {
						fmt.Fprintf(buf, "**File:** %s\n", clickableLinkLabeled(filePath, fileURI))
					} else {
						fmt.Fprintf(buf, "**File:** `%s`\n", filePath)
					}
				}
				if spec.Instruction != "" {
					fmt.Fprintf(buf, "**Instruction:** %s\n", spec.Instruction)
				}
			}
			if ca.Overwrites() {
				// A failed write keeps the request but has no action result.
				if len(ca.ActionResult) > 0 {
					buf.WriteString("*Replaced the existing file.*\n")
				} else {
					buf.WriteString("*Asked to replace the existing file.*\n")
				}
			}
			if diff := ca.FormattedDiff(); diff != "" {
				buf.WriteString("**Changes:**\n" + diff + "\n\n")
			} else if r := ca.ActionResultString(); r != "" {
				if strings.ContainsAny(r, "\n{") {
					buf.WriteString("**Result:**\n")
					writeFence(buf, "", r)
				} else {
					fmt.Fprintf(buf, "**Result:** %s\n\n", r)
				}
			} else {
				buf.WriteString("**Result:** *(none)*\n\n")
			}
		}
	case "CORTEX_STEP_TYPE_GREP_SEARCH":
		if s.GrepSearch != nil {
			gs := s.GrepSearch
			buf.WriteString("### Ripgrep Search\n")
			fmt.Fprintf(buf, "- **Query:** `%s`\n", gs.Query)
			fmt.Fprintf(buf, "- **Path:** %s\n\n", clickableLink(gs.SearchPathURI))
		}
	case "CORTEX_STEP_TYPE_ERROR_MESSAGE":
		if s.ErrorMessage != nil {
			em := s.ErrorMessage
			buf.WriteString("### Tool Execution Error\n")
			buf.WriteString("> [!WARNING]\n")
			summary := em.Error.UserErrorMessage
			if summary == "" && em.Error.ModelErrorMessage == "" {
				summary = em.Error.ShortError
			}
			if summary == "" && em.Error.ModelErrorMessage == "" {
				buf.WriteString("> (error details unavailable)\n\n")
			} else {
				if summary != "" {
					for _, line := range strings.Split(summary, "\n") {
						fmt.Fprintf(buf, "> %s\n", line)
					}
					buf.WriteString(">\n")
				}
				if em.Error.ModelErrorMessage != "" {
					buf.WriteString("\n<details><summary>Model error detail</summary>\n\n")
					writeFence(buf, "", em.Error.ModelErrorMessage)
					buf.WriteString("</details>\n\n")
				} else {
					buf.WriteString("\n")
				}
			}
		}
	case "CORTEX_STEP_TYPE_SYSTEM_MESSAGE":
		if s.SystemMessage != nil {
			buf.WriteString("### System Message\n")
			text := s.SystemMessage.Message
			if text == "" && s.SystemMessage.AgentMessage != nil {
				text = s.SystemMessage.AgentMessage.Content
			}
			for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
				if s.SystemMessage.EventType == "fork_notice" && (line == "<fork_notice>" || line == "</fork_notice>") {
					line = html.EscapeString(line)
				}
				fmt.Fprintf(buf, "> %s\n", line)
			}
			buf.WriteByte('\n')
		}
	case "CORTEX_STEP_TYPE_CHECKPOINT":
		if s.Checkpoint != nil {
			renderCheckpoint(buf, s.Checkpoint)
		}
	case "CORTEX_STEP_TYPE_INVOKE_SUBAGENT":
		// When a child transcript is nested just below (hasChild), point at
		// it; otherwise note that the subagent lives in its own trajectory.
		// Stored child identity, when present, is listed either way.
		renderInvokeSubagent(buf, s, hasChild)
	case "CORTEX_STEP_TYPE_SEARCH_WEB":
		renderSearchWeb(buf, s)
	case "CORTEX_STEP_TYPE_FIND":
		renderFind(buf, s)
	case "CORTEX_STEP_TYPE_READ_URL_CONTENT":
		renderReadURLContent(buf, s)
	case "CORTEX_STEP_TYPE_LIST_RESOURCES":
		renderListResources(buf, s)
	case "CORTEX_STEP_TYPE_RPC_ACTION":
		renderRPCAction(buf, s)
	case "CORTEX_STEP_TYPE_GENERATE_IMAGE":
		renderGenerateImage(buf, s)
	case "CORTEX_STEP_TYPE_ASK_QUESTION":
		renderAskQuestion(buf, s)
	case "CORTEX_STEP_TYPE_MCP_TOOL":
		renderMcpTool(buf, s)
	case "CORTEX_STEP_TYPE_GENERIC":
		renderGeneric(buf, s)
	case "CORTEX_STEP_TYPE_FINISH":
		if s.Finish != nil {
			renderFinish(buf, s.Finish)
		}
	default:
		// Fallback: dump generic / listDirectory if present, otherwise note.
		var raw json.RawMessage
		switch {
		case len(s.McpTool) > 0:
			raw = s.McpTool
		case len(s.Generic) > 0:
			raw = s.Generic
		case s.ListDirectory != nil:
			b, _ := json.Marshal(s.ListDirectory)
			raw = b
		case len(s.ConversationHistory) > 0:
			raw = s.ConversationHistory
		}
		if len(raw) > 0 {
			pretty, err := indentJSON(raw)
			if err != nil {
				pretty = string(raw)
			}
			writeFence(buf, "json", pretty)
		} else {
			buf.WriteString(noDetails)
		}
	}
	renderExecutionMetadata(buf, s)
	renderStepError(buf, s.Error)
}

func renderAttachments(buf *bytes.Buffer, title string, media []daemon.Media) {
	if len(media) == 0 {
		return
	}
	fmt.Fprintf(buf, "### %s\n\n", title)
	for i, attachment := range media {
		fmt.Fprintf(buf, "**Attachment %d:**\n", i+1)
		renderMedia(buf, attachment)
		buf.WriteString("\n")
	}
}

// requestedLines returns the line numbers a read_file call asked for, zero for
// each one it left out. A failed read omits both endpoints from its view when the
// call asked for line one only.
func requestedLines(step daemon.Step) (start, end int) {
	if step.Metadata.ToolCall == nil || step.Metadata.ToolCall.Name != "read_file" {
		return 0, 0
	}
	var requested struct{ StartLine, EndLine int }
	if json.Unmarshal([]byte(step.Metadata.ToolCall.ArgumentsJSON), &requested) != nil {
		return 0, 0
	}
	return requested.StartLine, requested.EndLine
}

// renderMediaView renders a VIEW_FILE step that carries binary media (an
// image, for example) instead of text. Such steps still report the tool's
// default line window, so the line range and the text fence are omitted:
// printing them would claim text coverage that never happened.
func renderMediaView(buf *bytes.Buffer, vf *daemon.ViewFile) {
	m := vf.MediaData
	if vf.AbsolutePathURI != "" {
		fmt.Fprintf(buf, "- **File:** %s\n", clickableLink(vf.AbsolutePathURI))
	}
	if m.MimeType != "" {
		fmt.Fprintf(buf, "- **Media Type:** `%s`\n", m.MimeType)
	}
	if m.URI != "" {
		fmt.Fprintf(buf, "- **Stored Media:** %s\n", clickableLink(m.URI))
	}
	if vf.NumBytes > 0 {
		fmt.Fprintf(buf, "- **Size:** %s\n", formatByteSize(vf.NumBytes))
	}
	if m.InlineData != "" {
		fmt.Fprintf(buf, "- **Inline Data:** embedded, not shown (%d base64 characters)\n", len(m.InlineData))
	}
	buf.WriteString("\n*Binary media view: no text lines were read.*\n\n")
	if vf.Content != "" {
		writeFence(buf, "", vf.Content)
	}
}

// formatByteSize renders n as an exact byte count, followed by a binary-unit
// approximation once n reaches 1 KiB.
func formatByteSize(n int) string {
	if n == 1 {
		return "1 byte"
	}
	exact := fmt.Sprintf("%d bytes", n)
	const unit = 1024
	if n < unit {
		return exact
	}
	value := float64(n)
	suffix := ""
	for _, s := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		suffix = s
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%s (%.1f %s)", exact, value, suffix)
}

// renderStepError prints the top-level step error, independent of the
// type-specific payload, so a failed step explains itself without a later
// assistant summary.
func renderStepError(buf *bytes.Buffer, e *daemon.StepError) {
	if e == nil || (e.ShortError == "" && e.FullError == "") {
		return
	}
	buf.WriteString("### Step Error\n")
	buf.WriteString("> [!WARNING]\n")
	short := e.ShortError
	if short == "" {
		short = e.FullError
	}
	for _, line := range strings.Split(short, "\n") {
		fmt.Fprintf(buf, "> %s\n", line)
	}
	buf.WriteString("\n")
	if e.FullError != "" && e.FullError != short {
		buf.WriteString("<details><summary>Full error</summary>\n\n")
		writeFence(buf, "", e.FullError)
		buf.WriteString("</details>\n\n")
	}
}

func indentJSON(raw json.RawMessage) (string, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func formatTimestamp(ts string) string {
	if ts == "" {
		return "Unknown Time"
	}
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	return ts
}

func defaultStr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func clickableLink(uri string) string {
	if uri == "" {
		return ""
	}
	if summary, ok := summariseDataURI(uri); ok {
		return summary
	}
	clean := strings.TrimPrefix(uri, "file://")
	// Extract filename from path
	idx := strings.LastIndex(clean, "/")
	if idx != -1 && idx < len(clean)-1 {
		filename := clean[idx+1:]
		target := uri
		if strings.HasPrefix(uri, "file://") || strings.HasPrefix(uri, "/") {
			if strings.IndexFunc(uri, unicode.IsControl) >= 0 {
				return inlineCode(uri)
			}
			// agy writes "file://" + path with nothing escaped, so the rest is a
			// path as is, including literal #, ? and %. Do not url.Parse it.
			target = filePathLinkTarget(clean, strings.HasPrefix(uri, "file://"))
		}
		return fmt.Sprintf("[%s](%s)", escapeLinkLabel(filename), target)
	}
	return fmt.Sprintf("[%s](%s)", uri, uri)
}

// clickableLinkLabeled is clickableLink with a caller-chosen label, for places
// that show a path or name other than the file's base name. The destination is
// encoded exactly as clickableLink does, so no path is written raw.
func clickableLinkLabeled(label, uri string) string {
	if strings.IndexFunc(uri, unicode.IsControl) >= 0 || strings.IndexFunc(label, unicode.IsControl) >= 0 {
		return inlineCode(uri)
	}
	target := uri
	if strings.HasPrefix(uri, "file://") || strings.HasPrefix(uri, "/") {
		target = filePathLinkTarget(strings.TrimPrefix(uri, "file://"), strings.HasPrefix(uri, "file://"))
	}
	return fmt.Sprintf("[%s](%s)", escapeLinkLabel(label), target)
}

// Normalize only absolute drive paths, even for sessions exported on Unix.
func driveURLPath(path string) string {
	if len(path) >= 3 && (path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') && path[1] == ':' && (path[2] == '/' || path[2] == '\\') {
		return "/" + strings.ReplaceAll(path, `\`, "/")
	}
	return path
}

// filePathLinkTarget percent-encodes a filesystem path for use as a Markdown
// link destination. A literal % becomes %25, so a name containing "%20" stays
// distinct from a space, and #, ?, spaces, brackets and parentheses are encoded.
func filePathLinkTarget(path string, asFileURL bool) string {
	if normalized := driveURLPath(path); normalized != path {
		path = normalized
		asFileURL = true
	}
	u := &url.URL{Path: path}
	target := strings.NewReplacer("(", "%28", ")", "%29", "[", "%5B", "]", "%5D", "<", "%3C", ">", "%3E", "\\", "%5C", "\"", "%22", "'", "%27", "*", "%2A", "!", "%21", "&", "%26").Replace(u.EscapedPath())
	if asFileURL {
		return "file://" + target
	}
	return target
}

// escapeLinkLabel backslash-escapes characters that would end or alter a
// Markdown link label.
func escapeLinkLabel(s string) string {
	s = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "`", "\\`", "<", "\\<", ">", "\\>", "*", "\\*", "_", "\\_").Replace(s)
	// CommonMark decodes character references such as &amp; in labels.
	return entityRef.ReplaceAllString(s, `\&$1`)
}

var entityRef = regexp.MustCompile(`&(#[0-9]+;|#[xX][0-9a-fA-F]+;|[A-Za-z][A-Za-z0-9]*;)`)

// summariseDataURI returns a one-line summary for a data: URI, which embeds
// the media bytes in the link itself, so printing it would dump them. The
// summary gives the media type and the URI's length in characters. Any other
// string reports false.
func summariseDataURI(uri string) (string, bool) {
	if len(uri) < len("data:") || !strings.EqualFold(uri[:len("data:")], "data:") {
		return "", false
	}
	rest := uri[len("data:"):]
	header := rest
	if i := strings.IndexByte(rest, ','); i >= 0 {
		header = rest[:i]
	}
	mediaType := strings.TrimSpace(strings.SplitN(header, ";", 2)[0])
	if mediaType == "" {
		mediaType = "text/plain"
	}
	return fmt.Sprintf("data URI (`%s`), embedded, not shown (%d characters)", oneLine(mediaType), len(uri)), true
}
