package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

var uuidInReplyRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// WorkflowOrigin is the parent step a workflow child names in its
// metadata.sourceMetadata.tool block.
type WorkflowOrigin struct {
	ParentCascadeID string
	StepIndex       int
	ToolCall        daemon.ToolCall
}

// WorkflowStep is a completed run_workflow step of a possible parent. A
// WorkflowOrigin counts only when the parent has the matching step.
type WorkflowStep struct {
	StepIndex int
	ToolCall  daemon.ToolCall
}

// InvocationCandidate pairs the invoke_subagent prompts of one planner response
// with the cascade IDs mentioned in the next planner response.
type InvocationCandidate struct {
	Prompts  []string
	ChildIDs []string
}

// ParentEvidence is the part of a sidecar that parent-link reconciliation
// needs. It keeps no reference to the decoded trajectory or the file's bytes.
type ParentEvidence struct {
	RawCascadeID          string
	CascadeID             string
	RawParentStamp        string
	StampedParent         string
	AgentPathParents      []string
	NativeParent          string
	WorkflowOrigin        *WorkflowOrigin
	WorkflowSteps         []WorkflowStep
	InvokeSubagentResults []string
	FirstUserPrompt       string
	Invocations           []InvocationCandidate
}

// FileIdentity captures the filesystem identity and change metadata of a
// regular sidecar file for safe cache invalidation.
type FileIdentity struct {
	Device uint64
	Inode  uint64
	Size   int64
	Mtime  int64
	Ctime  int64
}

// StatParentEvidence returns the FileIdentity of sidecarPath when it is a
// regular file and the platform supplies full inode/ctime metadata.
func StatParentEvidence(sidecarPath string) (FileIdentity, bool, error) {
	return statParentEvidenceTarget(sidecarTarget{path: sidecarPath})
}

// StatParentEvidenceIn returns the FileIdentity of name inside dir when it is
// a regular file and the platform supplies full inode/ctime metadata.
func StatParentEvidenceIn(dir *os.Root, name string) (FileIdentity, bool, error) {
	if dir == nil {
		return FileIdentity{}, false, errors.New("cache: nil root directory")
	}
	return statParentEvidenceTarget(sidecarTarget{dir: dir, path: name})
}

// StatDirIdentity returns the device and inode of dir (or root "." when root
// is non-nil) when the platform supplies them.
func StatDirIdentity(root *os.Root, dir string) (uint64, uint64, bool) {
	var (
		info os.FileInfo
		err  error
	)
	if root != nil {
		info, err = root.Stat(".")
	} else {
		info, err = os.Stat(dir)
	}
	if err != nil {
		return 0, 0, false
	}
	return dirIdentityFromInfo(info)
}

func statParentEvidenceTarget(src sidecarTarget) (FileIdentity, bool, error) {
	info, err := src.stat()
	if err != nil {
		return FileIdentity{}, false, err
	}
	id, ok := fileIdentityFromInfo(info)
	return id, ok, nil
}

// ReadParentEvidence decodes sidecarPath as Read does, with the same errors, and
// returns only its parent-link evidence.
func ReadParentEvidence(sidecarPath string) (*ParentEvidence, error) {
	ev, _, _, err := readParentEvidenceFrom(sidecarTarget{path: sidecarPath}, false)
	return ev, err
}

// ReadParentEvidenceIn is ReadParentEvidence for name inside the pinned
// directory dir.
func ReadParentEvidenceIn(dir *os.Root, name string) (*ParentEvidence, error) {
	if dir == nil {
		return nil, errors.New("cache: nil root directory")
	}
	ev, _, _, err := readParentEvidenceFrom(sidecarTarget{dir: dir, path: name}, false)
	return ev, err
}

// ReadParentEvidenceChecked is ReadParentEvidence that also returns the identity
// of the file it read. stable is true only when that identity was the same
// before the read, after it, and at the path once the file was closed.
func ReadParentEvidenceChecked(sidecarPath string) (ev *ParentEvidence, id FileIdentity, stable bool, err error) {
	return readParentEvidenceFrom(sidecarTarget{path: sidecarPath}, true)
}

// ReadParentEvidenceCheckedIn is ReadParentEvidenceChecked inside dir.
func ReadParentEvidenceCheckedIn(dir *os.Root, name string) (ev *ParentEvidence, id FileIdentity, stable bool, err error) {
	if dir == nil {
		return nil, FileIdentity{}, false, errors.New("cache: nil root directory")
	}
	return readParentEvidenceFrom(sidecarTarget{dir: dir, path: name}, true)
}

func (s sidecarTarget) openFile() (*os.File, error) {
	if s.dir != nil {
		return s.dir.Open(s.path)
	}
	return os.Open(s.path)
}

func readParentEvidenceFrom(src sidecarTarget, checkIdentity bool) (*ParentEvidence, FileIdentity, bool, error) {
	f, err := src.openFile()
	if err != nil {
		return nil, FileIdentity{}, false, err
	}
	var (
		data     bytes.Buffer
		beforeID FileIdentity
		okBefore bool
	)
	if info, statErr := f.Stat(); statErr == nil {
		beforeID, okBefore = fileIdentityFromInfo(info)
		if size := info.Size(); info.Mode().IsRegular() && size > 0 && size < 1<<30 {
			data.Grow(int(size) + bytes.MinRead)
		}
	}
	_, readErr := data.ReadFrom(f)
	var (
		afterID FileIdentity
		okAfter bool
	)
	if readErr == nil && checkIdentity && okBefore {
		if info, statErr := f.Stat(); statErr == nil {
			afterID, okAfter = fileIdentityFromInfo(info)
		}
	}
	_ = f.Close()
	if readErr != nil {
		return nil, FileIdentity{}, false, readErr
	}
	t, err := decodeSidecar(data.Bytes())
	if err != nil {
		return nil, FileIdentity{}, false, err
	}
	ev := parentEvidenceFrom(t)
	if !okAfter || beforeID != afterID {
		return ev, FileIdentity{}, false, nil
	}
	pathID, okPath, pathErr := statParentEvidenceTarget(src)
	if pathErr != nil || !okPath || pathID != afterID {
		return ev, FileIdentity{}, false, nil
	}
	return ev, afterID, true, nil
}

func parentEvidenceFrom(t *daemon.Trajectory) *ParentEvidence {
	ev := &ParentEvidence{
		RawCascadeID:     t.CascadeID,
		CascadeID:        daemon.CanonicalCascadeID(t.CascadeID),
		StampedParent:    t.StampedParentCascadeID(),
		AgentPathParents: t.AgentPathParentCascadeIDs(),
	}
	if t.AgyReader != nil {
		ev.RawParentStamp = t.AgyReader.ParentCascadeID
	}
	var native string
	if json.Unmarshal(t.Metadata.ParentConversationID, &native) == nil {
		ev.NativeParent = daemon.CanonicalCascadeID(native)
	}
	if parent, step, call, ok := t.WorkflowOrigin(); ok {
		ev.WorkflowOrigin = &WorkflowOrigin{ParentCascadeID: parent, StepIndex: step, ToolCall: call}
	}
	var pendingPrompts []string
	for i, step := range t.Steps {
		if call := step.Metadata.ToolCall; step.Type == "CORTEX_STEP_TYPE_GENERIC" &&
			step.Status == "CORTEX_STEP_STATUS_DONE" && call != nil && call.Name == "run_workflow" {
			ev.WorkflowSteps = append(ev.WorkflowSteps, WorkflowStep{StepIndex: i, ToolCall: *call})
		}
		if ev.FirstUserPrompt == "" && step.UserInput != nil {
			ev.FirstUserPrompt = strings.TrimSpace(step.UserInput.UserResponse)
		}
		if step.Type == "CORTEX_STEP_TYPE_INVOKE_SUBAGENT" {
			ev.InvokeSubagentResults = append(ev.InvokeSubagentResults, invokeResultIDs(step.InvokeSubagent)...)
		}
		if step.PlannerResponse != nil {
			// Prompts are consumed by the next planner response, whether or not
			// it names a child.
			if len(pendingPrompts) > 0 {
				if ids := cascadeIDsInText(step.PlannerResponse.ReplyText()); len(ids) > 0 {
					ev.Invocations = append(ev.Invocations, InvocationCandidate{Prompts: pendingPrompts, ChildIDs: ids})
				}
			}
			pendingPrompts = nil
			for _, call := range step.PlannerResponse.ToolCalls {
				if isInvokeTool(call.Name) {
					pendingPrompts = append(pendingPrompts, invocationPrompts(call.ArgumentsJSON)...)
				}
			}
		}
	}
	return ev
}

func isInvokeTool(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	return normalized == "invoke_subagent" || normalized == "spawnagents" || normalized == "spawn_agents"
}

func invocationPrompts(argumentsJSON string) []string {
	var args struct {
		Subagents []struct {
			Prompt string `json:"prompt"`
		} `json:"subagents"`
	}
	if json.Unmarshal([]byte(argumentsJSON), &args) != nil {
		return nil
	}
	out := make([]string, 0, len(args.Subagents))
	for _, child := range args.Subagents {
		if prompt := strings.TrimSpace(child.Prompt); prompt != "" {
			out = append(out, prompt)
		}
	}
	return out
}

func invokeResultIDs(raw json.RawMessage) []string {
	var invocation struct {
		Results []struct {
			ConversationID string `json:"conversationId"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &invocation) != nil {
		return nil
	}
	var ids []string
	for _, result := range invocation.Results {
		if id := daemon.CanonicalCascadeID(result.ConversationID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func cascadeIDsInText(text string) []string {
	var ids []string
	for _, match := range uuidInReplyRe.FindAllString(text, -1) {
		// match is a slice of the whole reply; clone it so that keeping the ID
		// does not keep the reply in memory.
		if id := daemon.CanonicalCascadeID(match); !slices.Contains(ids, id) {
			ids = append(ids, strings.Clone(id))
		}
	}
	return ids
}
