package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"google.golang.org/protobuf/encoding/protowire"
)

const responseLimit = completeness.MaxResponseBytes

// ErrRecovery marks a response that could not be assembled within the reader's
// budget. Callers may try a source-qualified transcript or back off the retry.
var ErrRecovery = errors.New("trajectory recovery failed")

// ErrTranscriptTotalsMismatch marks a valid envelope whose record counts
// disagree with the persisted transcript.
var ErrTranscriptTotalsMismatch = errors.New("daemon trajectory totals differ from source")

// TranscriptTotalsError is ErrTranscriptTotalsMismatch with the record totals
// the daemon advertised, so a caller can fetch the daemon's own copy to say
// how it differs.
type TranscriptTotalsError struct {
	Steps, Generators, Executors int
}

func (e *TranscriptTotalsError) Error() string { return ErrTranscriptTotalsMismatch.Error() }

func (e *TranscriptTotalsError) Is(target error) bool { return target == ErrTranscriptTotalsMismatch }

// ErrCredentialAccepted marks an error from a fetch in which a daemon reply
// had already carried the conversation (ReplyEvidence), so the daemon accepted
// the credential whatever the later request hit. The marked error keeps its
// message and still matches what it wraps, including ErrAuthentication for a
// refused follow-up request.
var ErrCredentialAccepted = errors.New("daemon accepted the credential earlier in this fetch")

type credentialAcceptedError struct{ err error }

func (e *credentialAcceptedError) Error() string        { return e.err.Error() }
func (e *credentialAcceptedError) Unwrap() error        { return e.err }
func (e *credentialAcceptedError) Is(target error) bool { return target == ErrCredentialAccepted }

type recordCounts struct {
	Steps      *int `json:"numTotalSteps"`
	Generators *int `json:"numTotalGeneratorMetadata"`
	Executors  *int `json:"numTotalExecutorMetadata"`
}

// completeLists resumes a truncated list at its exact offset. The caller checks
// the assembled raw and presented records against one persisted snapshot.
// Each page of steps reports to the fetch's ReplyEvidence.
func (c *Client) completeLists(ctx context.Context, id string, full bool, fields map[string]json.RawMessage, counts recordCounts) (bool, error) {
	changed := false
	budget := responseLimit
	for k, v := range fields {
		budget -= len(k) + len(v) + 4
	}
	for _, spec := range []struct {
		field, method, offset, result string
		total                         *int
	}{
		{"steps", "GetCascadeTrajectorySteps", "stepOffset", "steps", counts.Steps},
		{"generatorMetadata", "GetCascadeTrajectoryGeneratorMetadata", "generatorMetadataOffset", "generatorMetadata", counts.Generators},
		{"executorMetadatas", "GetCascadeTrajectoryExecutorMetadatas", "executorMetadataOffset", "executorMetadata", counts.Executors},
	} {
		if spec.total == nil {
			continue
		}
		target := *spec.total
		if target < 0 || target > 100000 {
			return false, errors.New("invalid trajectory record count")
		}
		var rows []json.RawMessage
		if data, ok := fields[spec.field]; ok {
			if err := json.Unmarshal(data, &rows); err != nil {
				return false, err
			}
		}
		if len(rows) > target {
			return false, errors.New("trajectory exceeds advertised record count")
		}
		if len(rows) == target {
			continue
		}
		for len(rows) < target {
			args := map[string]any{"cascadeId": id, spec.offset: len(rows)}
			if spec.field == "steps" && full {
				args["trajectoryVerbosity"] = "CLIENT_TRAJECTORY_VERBOSITY_FULL"
				args["disableRehydration"] = true
			}
			if spec.field == "generatorMetadata" {
				args["includeMessages"] = true
			}
			payload, err := json.Marshal(args)
			if err != nil {
				return false, err
			}
			if budget <= 0 {
				return false, errors.New("recovered trajectory exceeds size limit")
			}
			page, err := c.request(ctx, spec.method, "application/json", payload, budget)
			if err != nil {
				return false, err
			}
			var envelope map[string]json.RawMessage
			if err = json.Unmarshal(page, &envelope); err != nil {
				return false, err
			}
			if !completeness.ObjectKeysUnique(page) {
				return false, fmt.Errorf("%s response has duplicate JSON object key", spec.method)
			}
			rawRows, ok, err := lookupEnvelopeField(envelope, spec.result)
			if err != nil {
				return false, fmt.Errorf("%s response has %w", spec.method, err)
			}
			var next []json.RawMessage
			if ok && !bytes.Equal(bytes.TrimSpace(rawRows), []byte("null")) {
				if err = json.Unmarshal(rawRows, &next); err != nil {
					return false, err
				}
			}
			if spec.field == "steps" {
				noteReply(ctx, "", len(next))
			}
			if len(next) == 0 || len(next) > target-len(rows) {
				return false, fmt.Errorf("%s returned invalid page length", spec.method)
			}
			for _, row := range next {
				budget -= len(row) + 1
			}
			rows = append(rows, next...)
		}
		data, err := json.Marshal(rows)
		if err != nil {
			return false, err
		}
		fields[spec.field] = data
		changed = true
	}
	return changed, nil
}

// lookupEnvelopeField matches name case-insensitively (matching encoding/json's
// struct-field rule) and rejects envelopes that carry more than one spelling of
// the same field.
func lookupEnvelopeField(env map[string]json.RawMessage, name string) (json.RawMessage, bool, error) {
	var (
		val   json.RawMessage
		found bool
	)
	for k, v := range env {
		if strings.EqualFold(k, name) {
			if found {
				return nil, false, fmt.Errorf("duplicate %s field", name)
			}
			val, found = v, true
		}
	}
	return val, found, nil
}

// GetTranscript uses the compact binary envelope because its JSON rendering
// can exceed the response bound even when the daemon capped the protobuf.
func (c *Client) GetTranscript(ctx context.Context, id string, full bool, steps, generators, executors int) (*Trajectory, error) {
	ctx, ev := replyEvidence(ctx)
	t, err := c.getTranscript(ctx, id, full, steps, generators, executors)
	return t, ev.Mark(err)
}

func (c *Client) getTranscript(ctx context.Context, id string, full bool, steps, generators, executors int) (*Trajectory, error) {
	req := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), id)
	if full {
		req = protowire.AppendVarint(protowire.AppendTag(req, 3, protowire.VarintType), 3)
		req = protowire.AppendVarint(protowire.AppendTag(req, 4, protowire.VarintType), 1)
	}
	data, err := c.request(ctx, "GetCascadeTrajectory", "application/proto", req, responseLimit)
	if err != nil {
		return nil, err
	}
	header, stepRecords, totalsErr := transcriptHeader(data, [3]int{steps, generators, executors})
	if totalsErr != nil && header == nil {
		return nil, totalsErr
	}
	// Report the reply before the strict header conversion, which refuses a
	// field this reader does not know: the conversation identity and the
	// envelope's step records are evidence whatever else the header carries
	// (agy-reader#yaqv), also when the totals differ from the source.
	noteReply(ctx, headerCascadeID(header), stepRecords)
	fields, err := completeness.TranscriptHeaderJSON(header)
	if totalsErr != nil {
		return nil, totalsErr
	}
	if err != nil {
		return nil, err
	}
	if _, err = c.completeLists(ctx, id, full, fields, recordCounts{Steps: &steps, Generators: &generators}); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	if len(raw) > responseLimit {
		return nil, errors.New("transcript exceeds size limit")
	}
	return trajectoryFromJSON(raw)
}

// headerCascadeID returns the conversation identity (gemini_coder.Trajectory
// field 6, cascade_id) from a transcript header, or "" when the header has
// none or cannot be read. It reads only that field, so a field this reader
// does not know elsewhere in the header does not hide the identity.
func headerCascadeID(header []byte) string {
	id := ""
	for len(header) > 0 {
		n, t, k := protowire.ConsumeTag(header)
		if k < 0 {
			return ""
		}
		header = header[k:]
		if n == 6 && t == protowire.BytesType {
			v, k := protowire.ConsumeBytes(header)
			if k < 0 {
				return ""
			}
			id = string(v)
			header = header[k:]
			continue
		}
		k = protowire.ConsumeFieldValue(n, t, header)
		if k < 0 {
			return ""
		}
		header = header[k:]
	}
	return id
}

// transcriptHeader returns the trajectory without its list fields and the
// number of step records it carried. When the totals differ from expected it
// still returns them, with a *TranscriptTotalsError.
func transcriptHeader(data []byte, expected [3]int) (header []byte, stepRecords int, err error) {
	var trajectory []byte
	var totals [3]int
	bad := errors.New("invalid trajectory protobuf envelope")
	seen := map[protowire.Number]bool{}
	for len(data) > 0 {
		n, t, k := protowire.ConsumeTag(data)
		if k < 0 || seen[n] {
			return nil, 0, bad
		}
		seen[n] = true
		data = data[k:]
		switch {
		case n == 1 && t == protowire.BytesType:
			v, k := protowire.ConsumeBytes(data)
			if k < 0 {
				return nil, 0, bad
			}
			trajectory = v
			data = data[k:]
		case n >= 2 && n <= 5 && t == protowire.VarintType:
			v, k := protowire.ConsumeVarint(data)
			if k < 0 || v > 1<<32-1 {
				return nil, 0, bad
			}
			if n >= 3 {
				totals[n-3] = int(v)
			}
			data = data[k:]
		default:
			return nil, 0, bad
		}
	}
	if trajectory == nil {
		return nil, 0, bad
	}
	mismatch := totals != expected
	totalsErr := &TranscriptTotalsError{Steps: totals[0], Generators: totals[1], Executors: totals[2]}
	// The dedicated RPCs supply complete step and generator lists. Executor
	// records are outside the transcript representation.
	header = []byte{}
	for len(trajectory) > 0 {
		n, t, k := protowire.ConsumeField(trajectory)
		if k < 0 || (n == 2 || n == 3 || n == 9) && t != protowire.BytesType {
			if mismatch {
				return nil, 0, totalsErr
			}
			return nil, 0, bad
		}
		switch n {
		case 2:
			stepRecords++
		case 3, 9:
		default:
			header = append(header, trajectory[:k]...)
		}
		trajectory = trajectory[k:]
	}
	if mismatch {
		return header, stepRecords, totalsErr
	}
	return header, stepRecords, nil
}
