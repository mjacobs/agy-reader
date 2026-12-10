package completeness

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
)

// OfflineJSON reconstructs the supported daemon presentation from persisted
// records. It does not contact a daemon or produce a completeness attestation.
// Declared source-only bytes remain available separately from the presentation.
func (s *Snapshot) OfflineJSON() ([]byte, error) {
	return s.offlineJSON(true)
}

// OfflineLinkJSON is OfflineJSON without the refusal of saved terminal records
// that contradict a reconstructed command (ErrOfflineTerminalConflict). It
// exists only so a caller that was refused can still read the conversation's
// links to other conversations and decide whether the refusal concerns its
// own export. Its output must never be shown or written as a transcript.
func (s *Snapshot) OfflineLinkJSON() ([]byte, error) {
	return s.offlineJSON(false)
}

func (s *Snapshot) offlineJSON(checkTerminal bool) ([]byte, error) {
	if current, ok := s.withoutLegacyModelChoices(); ok {
		s = current
	}
	projected, err := projectOfflineTrajectory(s.trajectory, checkTerminal)
	if err != nil {
		return nil, fmt.Errorf("offline presentation: %w", err)
	}
	// Export the current qualified presentation with persisted waits and
	// skill metadata derived from saved read results.
	projected, err = commandWaits147(s.trajectory, projected)
	if err != nil {
		return nil, fmt.Errorf("offline presentation: %w", err)
	}
	raw, err := (protojson.MarshalOptions{Resolver: schemaTypes}).Marshal(skillMetadata150(projected))
	if err != nil {
		return nil, fmt.Errorf("offline JSON: %w", err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if _, ok := fields["steps"]; !ok {
		fields["steps"] = json.RawMessage(`[]`)
	}
	metadata := struct {
		Offline struct {
			ImplicitScope          json.RawMessage   `json:"implicitScope,omitempty"`
			Version                int               `json:"version"`
			Profile                string            `json:"profile"`
			OmittedExecutorRecords int               `json:"omittedExecutorRecords,omitempty"`
			SourceDigest           string            `json:"sourceDigest"`
			SourceOnlyFields       []SourceOnlyField `json:"sourceOnlyFields,omitempty"`
		} `json:"offline"`
	}{}
	metadata.Offline.ImplicitScope = s.implicitScope
	metadata.Offline.Version = 1
	metadata.Offline.OmittedExecutorRecords = s.OmittedExecutors
	metadata.Offline.Profile = s.Profile
	metadata.Offline.SourceDigest = s.Digest
	metadata.Offline.SourceOnlyFields = s.sourceOnly
	fields["agyReader"], err = json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(fields, "", "  ")
}
