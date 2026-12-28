// Package daemon defines the wire types for the Antigravity-CLI local
// language-server daemon (Connect-RPC over plain JSON at 127.0.0.1:43555).
//
// Field names follow the JSON shape returned by GetCascadeTrajectory. Step
// payloads vary by step type; only the discriminator-relevant subset is
// strongly typed. Anything whose shape we don't need for v0 stays as
// json.RawMessage so unmarshal stays loose-friendly across versions.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"strings"
)

// Trajectory is the top-level shape returned by GetCascadeTrajectory under
// the "trajectory" key.
type Trajectory struct {
	ParentReferences  []ParentReference  `json:"parentReferences,omitempty"`
	TrajectoryID      string             `json:"trajectoryId,omitempty"`
	CascadeID         string             `json:"cascadeId,omitempty"`
	TrajectoryType    string             `json:"trajectoryType,omitempty"`
	Source            string             `json:"source,omitempty"`
	Steps             []Step             `json:"steps,omitempty"`
	GeneratorMetadata json.RawMessage    `json:"generatorMetadata,omitempty"`
	ExecutorMetadatas json.RawMessage    `json:"executorMetadatas,omitempty"`
	Metadata          TrajectoryMetadata `json:"metadata,omitempty"`
	AgyReader         *ReaderMetadata    `json:"agyReader,omitempty"`
	CompactionInfo    *CompactionInfo    `json:"compactionInfo,omitempty"`

	// RawJSON is the bare trajectory object exactly as returned by the daemon
	// or read from a sidecar. It is deliberately excluded from JSON encoding:
	// cache.Write uses it directly so fields unknown to this typed view survive
	// the fetch/write boundary without numeric conversion or schema loss.
	RawJSON json.RawMessage `json:"-"`
	// Fetch evidence is process-local. Reading a sidecar cannot grant write authority.
	Verification     *completeness.Attestation                             `json:"-"`
	SourcePath       string                                                `json:"-"`
	SnapshotPath     string                                                `json:"-"`
	SnapshotFallback func(context.Context) (*completeness.Snapshot, error) `json:"-"`
	// SnapshotRecheck, if set, runs immediately before a transcript checked
	// against SnapshotFallback, or a claim about executor records, is published,
	// and stops it by failing.
	SnapshotRecheck func() error `json:"-"`
	// CheckExecutors, set when Verification omits executor records that can be
	// compared, compares them and puts the outcome in Verification. It can take
	// minutes: save the transcript before calling it.
	CheckExecutors func(context.Context) `json:"-"`
	FromCache      bool                  `json:"-"`
}

// ParentReference identifies the source conversation of a trajectory reference.
type ParentReference struct {
	ConversationID string `json:"conversationId,omitempty"`
	ReferenceType  string `json:"referenceType,omitempty"`
}

// ReaderMetadata is agy-reader-owned sidecar metadata. It is not part of the
// Antigravity daemon's trajectory schema and is omitted for root or unresolved
// sessions. Additional namespaced fields are preserved by cache's raw JSON
// splicer even when this typed view does not know about them.
type ReaderMetadata struct {
	ParentCascadeID string `json:"parentCascadeId,omitempty"`
}

// CompactionInfo records the step boundaries where context compaction occurred.
type CompactionInfo struct {
	CompactedAtStepIndices []int `json:"compactedAtStepIndices,omitempty"`
}

// TrajectoryMetadata is the top-level metadata block.
type TrajectoryMetadata struct {
	ParentConversationID  json.RawMessage `json:"parentConversationId,omitempty"`
	SourceMetadata        json.RawMessage `json:"sourceMetadata,omitempty"`
	CreatedAt             string          `json:"createdAt,omitempty"`
	InitializationStateID string          `json:"initializationStateId,omitempty"`
	MendelExperimentIDs   json.RawMessage `json:"mendelExperimentIds,omitempty"`
	ProjectID             string          `json:"projectId,omitempty"`
}

// Step is a single entry in Trajectory.Steps. Only one of the payload fields
// is populated, selected by Type. Unknown step types unmarshal cleanly with
// all payload pointers nil.
type Step struct {
	Type     string       `json:"type,omitempty"`
	Status   string       `json:"status,omitempty"`
	Metadata StepMetadata `json:"metadata,omitempty"`
	// Error is the top-level step error carried by failed steps of any type
	// (for example a VIEW_FILE step with status ERROR).
	Error *StepError `json:"error,omitempty"`

	Permissions           json.RawMessage `json:"permissions,omitempty"`
	CompletedInteractions json.RawMessage `json:"completedInteractions,omitempty"`
	RequestedInteraction  json.RawMessage `json:"requestedInteraction,omitempty"`
	TaskDetails           json.RawMessage `json:"taskDetails,omitempty"`

	UserInput           *UserInput       `json:"userInput,omitempty"`
	PlannerResponse     *PlannerResponse `json:"plannerResponse,omitempty"`
	RunCommand          *RunCommand      `json:"runCommand,omitempty"`
	ViewFile            *ViewFile        `json:"viewFile,omitempty"`
	CodeAction          *CodeAction      `json:"codeAction,omitempty"`
	GrepSearch          *GrepSearch      `json:"grepSearch,omitempty"`
	ErrorMessage        *ErrorMessage    `json:"errorMessage,omitempty"`
	SystemMessage       *SystemMessage   `json:"systemMessage,omitempty"`
	Checkpoint          *Checkpoint      `json:"checkpoint,omitempty"`
	ListDirectory       *ListDirectory   `json:"listDirectory,omitempty"`
	McpTool             json.RawMessage  `json:"mcpTool,omitempty"`
	Generic             json.RawMessage  `json:"generic,omitempty"`
	InvokeSubagent      json.RawMessage  `json:"invokeSubagent,omitempty"`
	SearchWeb           json.RawMessage  `json:"searchWeb,omitempty"`
	Find                json.RawMessage  `json:"find,omitempty"`
	ReadURLContent      json.RawMessage  `json:"readUrlContent,omitempty"`
	ListResources       json.RawMessage  `json:"listResources,omitempty"`
	RPCAction           json.RawMessage  `json:"rpcAction,omitempty"`
	GenerateImage       json.RawMessage  `json:"generateImage,omitempty"`
	AskQuestion         json.RawMessage  `json:"askQuestion,omitempty"`
	ConversationHistory json.RawMessage  `json:"conversationHistory,omitempty"`
	Finish              *Finish          `json:"finish,omitempty"`
}

// StepError is the top-level error block on a failed step. It is distinct from
// the ERROR_MESSAGE step payload.
type StepError struct {
	ShortError string `json:"shortError,omitempty"`
	FullError  string `json:"fullError,omitempty"`
}

// StepMetadata is the per-step metadata block.
type StepMetadata struct {
	PreToolHookResults       json.RawMessage `json:"preToolHookResults,omitempty"`
	ToolCall                 *ToolCall       `json:"toolCall,omitempty"`
	CreatedAt                string          `json:"createdAt,omitempty"`
	Source                   string          `json:"source,omitempty"`
	ExecutionID              string          `json:"executionId,omitempty"`
	ModelAPIContentID        string          `json:"modelApiContentId,omitempty"`
	SourceTrajectoryStepInfo json.RawMessage `json:"sourceTrajectoryStepInfo,omitempty"`
	InternalMetadata         json.RawMessage `json:"internalMetadata,omitempty"`
}

// UserInput is the payload for CORTEX_STEP_TYPE_USER_INPUT.
type UserInput struct {
	UserResponse    string          `json:"userResponse,omitempty"`
	Media           []Media         `json:"media,omitempty"`
	Items           json.RawMessage `json:"items,omitempty"`
	ActiveUserState json.RawMessage `json:"activeUserState,omitempty"`
	UserConfig      json.RawMessage `json:"userConfig,omitempty"`
}

type PlannerText struct {
	Text string `json:"text,omitempty"`
}

type PlannerContent struct {
	Text *PlannerText `json:"text,omitempty"`
}

type PlannerContentStep struct {
	Content []PlannerContent `json:"content,omitempty"`
}

type PlannerStep struct {
	Content     *PlannerContentStep `json:"content,omitempty"`
	ModelOutput *PlannerContentStep `json:"modelOutput,omitempty"`
	Text        *PlannerText        `json:"text,omitempty"`
}

// PlannerResponse is the payload for CORTEX_STEP_TYPE_PLANNER_RESPONSE.
// Thinking and Response are documented by the Python reference renderer but
// not present in every fixture — keep them optional.
type PlannerResponse struct {
	Steps      []PlannerStep `json:"steps,omitempty"`
	MessageID  string        `json:"messageId,omitempty"`
	Thinking   string        `json:"thinking,omitempty"`
	Response   string        `json:"response,omitempty"`
	StopReason string        `json:"stopReason,omitempty"`
	ToolCalls  []ToolCall    `json:"toolCalls,omitempty"`
	Media      []Media       `json:"media,omitempty"`
}

// ReplyText joins text parts in wire order. Some releases also populate
// the legacy response with a copy of the assembled structured reply.
func (pr *PlannerResponse) ReplyText() string {
	var replies []string
	for _, step := range pr.Steps {
		var parts []string
		for _, block := range []*PlannerContentStep{step.Content, step.ModelOutput} {
			if block == nil {
				continue
			}
			for _, item := range block.Content {
				if item.Text != nil {
					parts = append(parts, item.Text.Text)
				}
			}
		}
		if step.Text != nil {
			parts = append(parts, step.Text.Text)
		}
		if reply := strings.Join(parts, ""); reply != "" {
			replies = append(replies, reply)
		}
	}
	structured := strings.Join(replies, "\n\n")
	if pr.Response == "" {
		return structured
	}
	if structured == "" || structured == pr.Response {
		return pr.Response
	}
	return pr.Response + "\n\n" + structured
}

// ToolCall is one entry in PlannerResponse.ToolCalls.
type ToolCall struct {
	Name          string `json:"name,omitempty"`
	ArgumentsJSON string `json:"argumentsJson,omitempty"`
	ID            string `json:"id,omitempty"`
}

// RunCommand is the payload for CORTEX_STEP_TYPE_RUN_COMMAND.
type RunCommand struct {
	CommandLine         string          `json:"commandLine,omitempty"`
	ProposedCommandLine string          `json:"proposedCommandLine,omitempty"`
	Cwd                 string          `json:"cwd,omitempty"`
	WaitMsBeforeAsync   json.RawMessage `json:"waitMsBeforeAsync,omitempty"`
	Blocking            bool            `json:"blocking,omitempty"`
	ExitCode            *int            `json:"exitCode,omitempty"`
	CombinedOutput      json.RawMessage `json:"combinedOutput,omitempty"`
}

// CombinedOutputString returns CombinedOutput as a human-readable string.
// The daemon returns this field as either a JSON string or a JSON object
// (e.g. {"stdout":"...","stderr":"..."}), so we tolerate both. An empty
// object means the command produced no output (the daemon sends it for a step
// that never ran, such as one a pre-tool hook denied or the user rejected), so
// it returns "" rather than the literal "{}".
func (rc *RunCommand) CombinedOutputString() string {
	if rc == nil || len(rc.CombinedOutput) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(rc.CombinedOutput, &s); err == nil {
		return s
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(rc.CombinedOutput, &obj); err == nil {
		if len(obj) == 0 {
			return ""
		}
		parts := make([]string, 0, 4)
		for _, key := range []string{"stdout", "stderr", "output", "text", "full"} {
			if raw, ok := obj[key]; ok {
				var v string
				if json.Unmarshal(raw, &v) == nil && v != "" {
					parts = append(parts, v)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return string(rc.CombinedOutput)
}

// ViewFile is the payload for CORTEX_STEP_TYPE_VIEW_FILE.
//
// A view of an image (or other binary media) carries MediaData instead of
// Content. Such a step still reports StartLine/EndLine from the tool's
// default text window, but those numbers do not describe lines that were
// read.
type ViewFile struct {
	AbsolutePathURI string     `json:"absolutePathUri,omitempty"`
	StartLine       int        `json:"startLine,omitempty"`
	EndLine         int        `json:"endLine,omitempty"`
	Content         string     `json:"content,omitempty"`
	NumLines        int        `json:"numLines,omitempty"`
	NumBytes        int        `json:"numBytes,omitempty"`
	MediaData       *MediaData `json:"mediaData,omitempty"`
}

// MediaData describes binary media attached to a VIEW_FILE step. URI points
// at the copy the daemon stored for the model; InlineData, when present, is
// the base64 payload itself.
type MediaData struct {
	MimeType   string `json:"mimeType,omitempty"`
	URI        string `json:"uri,omitempty"`
	InlineData string `json:"inlineData,omitempty"`
}

// IsMedia reports whether the view carries binary media rather than text.
func (vf *ViewFile) IsMedia() bool {
	if vf == nil || vf.MediaData == nil {
		return false
	}
	m := vf.MediaData
	return m.MimeType != "" || m.URI != "" || m.InlineData != ""
}

// CodeAction is the payload for CORTEX_STEP_TYPE_CODE_ACTION.
type CodeAction struct {
	Description      string          `json:"description,omitempty"`
	ActionSpec       json.RawMessage `json:"actionSpec,omitempty"`
	ActionResult     json.RawMessage `json:"actionResult,omitempty"`
	UseFastApply     bool            `json:"useFastApply,omitempty"`
	IsArtifactFile   bool            `json:"isArtifactFile,omitempty"`
	ArtifactMetadata json.RawMessage `json:"artifactMetadata,omitempty"`
}

// ActionResultString returns CodeAction.ActionResult as a human-readable
// string. Tolerates both string and object shapes, the same way
// RunCommand.CombinedOutputString does.
func (ca *CodeAction) ActionResultString() string {
	if ca == nil || len(ca.ActionResult) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(ca.ActionResult, &s); err == nil {
		return s
	}
	// Object — pretty-print so the renderer can fence it.
	var v any
	if err := json.Unmarshal(ca.ActionResult, &v); err == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(b)
		}
	}
	return string(ca.ActionResult)
}

// GrepSearch is the payload for CORTEX_STEP_TYPE_GREP_SEARCH.
type GrepSearch struct {
	SearchPathURI   string          `json:"searchPathUri,omitempty"`
	Query           string          `json:"query,omitempty"`
	MatchPerLine    json.RawMessage `json:"matchPerLine,omitempty"`
	CaseInsensitive bool            `json:"caseInsensitive,omitempty"`
	CommandRun      string          `json:"commandRun,omitempty"`
}

// ErrorMessage is the payload for CORTEX_STEP_TYPE_ERROR_MESSAGE.
type ErrorMessage struct {
	Error           ErrorMessageError `json:"error,omitempty"`
	ShouldShowModel bool              `json:"shouldShowModel,omitempty"`
}

// ErrorMessageError is the structured error body returned inside an
// ErrorMessage step. The daemon returns this as an object, not a string.
type ErrorMessageError struct {
	UserErrorMessage  string `json:"userErrorMessage,omitempty"`
	ModelErrorMessage string `json:"modelErrorMessage,omitempty"`
	// ShortError is the only text a retried request saves.
	ShortError string `json:"shortError,omitempty"`
}

// SystemMessage is the payload for CORTEX_STEP_TYPE_SYSTEM_MESSAGE.
type SystemMessage struct {
	Message      string          `json:"message,omitempty"`
	EventType    string          `json:"eventType,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
	AgentMessage *AgentMessage   `json:"agentMessage,omitempty"`
}

type AgentMessage struct {
	Content string `json:"content,omitempty"`
}

// Checkpoint is the payload for CORTEX_STEP_TYPE_CHECKPOINT.
type Checkpoint struct {
	IntentOnly             bool                  `json:"intentOnly,omitempty"`
	IncludedStepIndexEnd   int                   `json:"includedStepIndexEnd,omitempty"`
	UserIntent             string                `json:"userIntent,omitempty"`
	ConversationLogURIs    []string              `json:"conversationLogUris,omitempty"`
	UserRequests           []string              `json:"userRequests,omitempty"`
	SessionSummary         string                `json:"sessionSummary,omitempty"`
	CapturedUserRequests   []CapturedUserRequest `json:"capturedUserRequests,omitempty"`
	CapturedParentMessages []CapturedUserRequest `json:"capturedParentMessages,omitempty"`
}

// ListDirectory is the payload for CORTEX_STEP_TYPE_LIST_DIRECTORY.
type ListDirectory struct {
	DirectoryPathURI string          `json:"directoryPathUri,omitempty"`
	Results          json.RawMessage `json:"results,omitempty"`
}

// LoadTrajectoryRequest is the body for the LoadTrajectory RPC.
type LoadTrajectoryRequest struct {
	CascadeID string `json:"cascadeId"`
}

// GetCascadeTrajectoryRequest is the body for the GetCascadeTrajectory RPC.
type GetCascadeTrajectoryRequest struct {
	CascadeID string `json:"cascadeId"`
}

// GetCascadeTrajectoryResponse wraps a Trajectory under the "trajectory" key.
type GetCascadeTrajectoryResponse struct {
	Trajectory Trajectory `json:"trajectory"`
}

// CodeActionSpec matches the JSON shape under "actionSpec".
type CodeActionSpec struct {
	Command    *CodeActionCommand    `json:"command,omitempty"`
	CreateFile *CodeActionCreateFile `json:"createFile,omitempty"`
}

// CodeActionCreateFile is the spec a write_file call presents: the file it
// writes, and whether it replaced an existing file.
type CodeActionCreateFile struct {
	Path      *CodeActionFile `json:"path,omitempty"`
	Overwrite bool            `json:"overwrite,omitempty"`
}

// CodeActionCommand contains the detailed edits.
type CodeActionCommand struct {
	Instruction       string             `json:"instruction,omitempty"`
	ReplacementChunks []ReplacementChunk `json:"replacementChunks,omitempty"`
	IsEdit            bool               `json:"isEdit,omitempty"`
	File              *CodeActionFile    `json:"file,omitempty"`
}

// ReplacementChunk represents one edit chunk.
type ReplacementChunk struct {
	TargetContent      string `json:"targetContent,omitempty"`
	ReplacementContent string `json:"replacementContent,omitempty"`
	StartLine          int    `json:"startLine,omitempty"`
	EndLine            int    `json:"endLine,omitempty"`
}

// CodeActionFile represents the file metadata for the edit.
type CodeActionFile struct {
	AbsoluteURI                  string            `json:"absoluteUri,omitempty"`
	WorkspaceURIsToRelativePaths map[string]string `json:"workspaceUrisToRelativePaths,omitempty"`
}

// CodeActionResult matches the JSON shape under "actionResult".
type CodeActionResult struct {
	Edit *CodeActionEdit `json:"edit,omitempty"`
}

// CodeActionEdit contains the diff details.
type CodeActionEdit struct {
	Diff *CodeActionDiff `json:"diff,omitempty"`
}

// CodeActionDiff has the unified diff lines.
type CodeActionDiff struct {
	StartLine   int           `json:"startLine,omitempty"`
	EndLine     int           `json:"endLine,omitempty"`
	UnifiedDiff *CodeActionUD `json:"unifiedDiff,omitempty"`
}

// CodeActionUD wraps the list of diff lines.
type CodeActionUD struct {
	Lines []CodeActionDiffLine `json:"lines,omitempty"`
}

// CodeActionDiffLine is a single line in a unified diff.
type CodeActionDiffLine struct {
	Text string `json:"text,omitempty"`
	Type string `json:"type,omitempty"`
}

// FormattedDiff returns the action result formatted as a git diff code block.
func (ca *CodeAction) FormattedDiff() string {
	if ca == nil || len(ca.ActionResult) == 0 {
		return ""
	}
	var res CodeActionResult
	if err := json.Unmarshal(ca.ActionResult, &res); err != nil {
		return ""
	}
	if res.Edit == nil || res.Edit.Diff == nil || res.Edit.Diff.UnifiedDiff == nil {
		return ""
	}
	lines := res.Edit.Diff.UnifiedDiff.Lines
	if len(lines) == 0 {
		return ""
	}

	var sb strings.Builder
	for _, line := range lines {
		switch line.Type {
		case "UNIFIED_DIFF_LINE_TYPE_INSERT":
			sb.WriteString("+" + line.Text + "\n")
		case "UNIFIED_DIFF_LINE_TYPE_DELETE":
			sb.WriteString("-" + line.Text + "\n")
		default:
			sb.WriteString(" " + line.Text + "\n")
		}
	}
	body := sb.String()
	fence := BacktickDelimiter(body, 3)
	return fence + "diff\n" + body + fence
}

// GetSpec unmarshals the code action specification.
func (ca *CodeAction) GetSpec() (*CodeActionCommand, error) {
	if ca == nil || len(ca.ActionSpec) == 0 {
		return nil, errors.New("no action spec")
	}
	var spec CodeActionSpec
	if err := json.Unmarshal(ca.ActionSpec, &spec); err != nil {
		return nil, err
	}
	if spec.Command == nil && spec.CreateFile != nil && spec.CreateFile.Path != nil {
		// A file creation names only its target; present it like a command.
		return &CodeActionCommand{File: spec.CreateFile.Path}, nil
	}
	if spec.Command == nil {
		return nil, errors.New("no command in spec")
	}
	return spec.Command, nil
}

// Overwrites reports whether the action replaced an existing file.
func (ca *CodeAction) Overwrites() bool {
	if ca == nil || len(ca.ActionSpec) == 0 {
		return false
	}
	var spec CodeActionSpec
	return json.Unmarshal(ca.ActionSpec, &spec) == nil && spec.CreateFile != nil && spec.CreateFile.Overwrite
}

// FilePath returns a relative path from the spec's workspace mapping,
// falling back to the absolute URI.
func (cmd *CodeActionCommand) FilePath() string {
	if cmd == nil || cmd.File == nil {
		return ""
	}
	for _, rel := range cmd.File.WorkspaceURIsToRelativePaths {
		if rel != "" {
			return rel
		}
	}
	return cmd.File.AbsoluteURI
}
