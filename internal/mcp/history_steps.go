package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// SavedSteps holds the requested kinds of steps in their original positions.
// Inherited and unrequested steps are zero values. A damaged step keeps
// its type (UNKNOWN when missing) so readers can stop at a possible new request.
type SavedSteps struct {
	ID         string // recorded identity for deduplication; pass through Redact to show it
	Source     string
	Workspaces []string
	Prompt     string // what started a subagent, before any message of its own
	Steps      []daemon.Step
	Warnings   []string
}

// IsWithheld reports a value hidden along with the rest of a step's output.
func IsWithheld(value string) bool { return value == withheld }

// ReadSteps uses Read's source selection and field masking. As with Markdown,
// pass text assembled from these fields through Redact before displaying it.
func (s *Store) ReadSteps(ctx context.Context, c Conversation, kinds ...string) (SavedSteps, error) {
	t, source, warnings, err := s.readSaved(ctx, c)
	if err != nil {
		return SavedSteps{}, err
	}
	id := t.summary.ID
	if id == "" {
		id = c.ID
	}
	out := SavedSteps{
		ID: id, Source: source, Workspaces: t.summary.Workspaces,
		Warnings: warnings, Steps: make([]daemon.Step, len(t.steps)), Prompt: redactText(t.prompt),
	}
	for i, raw := range t.steps {
		if err := ctx.Err(); err != nil {
			return SavedSteps{}, err
		}
		// Check ownership before a step touching a secrets file can have
		// its source metadata withheld. Skip unrelated payloads cheaply.
		var header struct {
			Type     string
			Metadata struct {
				Source json.RawMessage `json:"sourceTrajectoryStepInfo"`
			}
		}
		if json.Unmarshal(raw, &header) == nil && header.Type != "" {
			step := daemon.Step{Metadata: daemon.StepMetadata{SourceTrajectoryStepInfo: header.Metadata.Source}}
			if !slices.Contains(kinds, strings.TrimPrefix(header.Type, "CORTEX_STEP_TYPE_")) || step.IsInheritedFromAnotherCascade(id) {
				continue
			}
			masked, err := redactStep(raw)
			if err == nil && json.Unmarshal(masked, &out.Steps[i]) == nil {
				continue
			}
		}
		if header.Type == "" {
			header.Type = "UNKNOWN"
		}
		out.Steps[i] = daemon.Step{Type: Redact(header.Type)}
		out.Warnings = append(out.Warnings, fmt.Sprintf("step %d could not be decoded", i+1))
	}
	return out, nil
}
