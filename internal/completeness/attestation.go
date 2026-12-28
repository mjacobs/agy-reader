package completeness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Attestation records a verified supported daemon projection. It is not a claim
// that the sidecar archives the generic wrapper fields omitted by the daemon.
// Parent-link metadata is outside the payload digest and cannot mint evidence.
//
// When the source carries declared source-only content, Reason is
// SourceOnlyReason and SourceOnly records that content; both must match the
// snapshot on every recheck.
type Attestation struct {
	OmittedExecutors int               `json:"omittedExecutorMetadata,omitempty"`
	State            string            `json:"state,omitempty"`
	Profile          string            `json:"profile"`
	SourceDigest     string            `json:"sourceDigest"`
	PayloadDigest    string            `json:"payloadDigest"`
	Representation   string            `json:"representation"`
	Reason           string            `json:"reason,omitempty"`
	SourceOnly       []SourceOnlyField `json:"sourceOnly,omitempty"`
	Executors        *ExecutorSet      `json:"executors,omitempty"`
	// Compared, beside a transcript alone, holds the records of the last
	// complete comparison, for reuse (KeepExecutors). It claims nothing.
	Compared      *ExecutorSet   `json:"comparedExecutors,omitempty"`
	ExecutorCheck *ExecutorCheck `json:"executorCheck,omitempty"`
}

const representation = "supported-daemon-projection"

const TranscriptRepresentation = "verified-transcript-v1"

// Recorded reports whether a has every field that verification writes. It says
// nothing about whether the payload or the source still match.
func (a *Attestation) Recorded() bool {
	digest, err := hex.DecodeString(a.SourceDigest)
	return a.State == "" && a.Profile != "" &&
		(a.Representation == representation || a.Representation == TranscriptRepresentation ||
			a.Representation == ExecutorsRepresentation && a.Executors != nil) &&
		err == nil && len(digest) == sha256.Size && a.SourceDigest == strings.ToLower(a.SourceDigest)
}

func (s *Snapshot) representation() string {
	if s.OmittedExecutors > 0 {
		return TranscriptRepresentation
	}
	return representation
}

func decodePayloadObject(raw []byte) (map[string]any, error) {
	if !objectKeysUnique(raw) {
		return nil, errors.New("invalid trajectory JSON")
	}
	var top map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&top); err != nil || top == nil {
		return nil, errors.New("invalid trajectory JSON")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("invalid trajectory JSON")
	}
	delete(top, "agyReader")
	return top, nil
}

func encodeCompactPayload(top map[string]any) ([]byte, error) {
	var compact bytes.Buffer
	encoder := json.NewEncoder(&compact)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(top); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(compact.Bytes()), nil
}

// hashHTMLEscapedJSON computes sha256 of the HTML-escaped encoding/json output
// from compact JSON produced with SetEscapeHTML(false). Outside string literals
// valid JSON contains only ASCII punctuation, digits and keywords, so every
// HTML-escaped sequence (<, >, &, U+2028, U+2029) can be substituted while
// streaming directly into the hash without marshaling a second time.
func hashHTMLEscapedJSON(compact []byte) string {
	h := sha256.New()
	start := 0
	for i := 0; i < len(compact); i++ {
		var esc []byte
		step := 1
		switch compact[i] {
		case '<':
			esc = []byte(`\u003c`)
		case '>':
			esc = []byte(`\u003e`)
		case '&':
			esc = []byte(`\u0026`)
		case 0xe2:
			if i+2 < len(compact) && compact[i+1] == 0x80 {
				switch compact[i+2] {
				case 0xa8:
					esc = []byte(`\u2028`)
					step = 3
				case 0xa9:
					esc = []byte(`\u2029`)
					step = 3
				}
			}
		}
		if esc != nil {
			if i > start {
				_, _ = h.Write(compact[start:i])
			}
			_, _ = h.Write(esc)
			start = i + step
			i += step - 1
		}
	}
	if start < len(compact) {
		_, _ = h.Write(compact[start:])
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func PayloadDigest(raw []byte) (string, error) {
	top, err := decodePayloadObject(raw)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(top)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Snapshot) VerifyResponses(fullRaw, presentation []byte) (*Attestation, Result) {
	a, r, _ := s.Verify(fullRaw, presentation)
	return a, r
}

// Verify is VerifyResponses that also reports whether a refusal is
// source-proven: fixed by the snapshot and Profile alone, so that retrying the
// same snapshot refuses it whatever the daemon answers. Only a projection of
// the snapshot that the profile does not support is source-proven; a refusal
// that comes from validating or comparing the daemon's responses is not.
func (s *Snapshot) Verify(fullRaw, presentation []byte) (a *Attestation, r Result, sourceProven bool) {
	checked, result := s.rpcSnapshot(fullRaw)
	if result.State != Verified {
		return nil, result, false
	}
	r, sourceProven = checked.compareSupportedPresentation(presentation)
	if r.State != Verified {
		return nil, r, sourceProven
	}
	digest, err := PayloadDigest(presentation)
	if err != nil {
		return nil, Result{Unknown, "invalid trajectory JSON"}, false
	}
	a = &Attestation{Profile: s.Profile, SourceDigest: s.Digest, PayloadDigest: digest, Representation: s.representation(), OmittedExecutors: s.OmittedExecutors}
	if len(checked.sourceOnly) > 0 {
		a.Reason, a.SourceOnly = SourceOnlyReason, checked.sourceOnly
		r = Result{Verified, SourceOnlyReason}
	}
	if s.OmittedExecutors > 0 {
		r.Reason = TranscriptReason
	}
	return a, r, false
}

// sourceOnlyMatches compares the attestation's source-only record with the
// snapshot's, through their JSON form so that an empty payload read back from
// a sidecar equals one computed from the source.
func (s *Snapshot) sourceOnlyMatches(a *Attestation) bool {
	want := ""
	if len(s.sourceOnly) > 0 {
		want = SourceOnlyReason
	}
	if a.Reason != want {
		return false
	}
	got, err1 := json.Marshal(a.SourceOnly)
	expected, err2 := json.Marshal(s.sourceOnly)
	return err1 == nil && err2 == nil && bytes.Equal(got, expected)
}

// CheckAttestation rechecks a cached projection against the current snapshot.
// Missing, old or malformed evidence is unknown, never mtime-only verification.
func (s *Snapshot) CheckAttestation(presentation []byte, a *Attestation) Result {
	if s == nil {
		return Result{Unknown, "source snapshot unavailable"}
	}
	saved := a
	a = s.transcriptClaim(a)
	if a == nil || a.State != "" || a.Profile != s.Profile || a.Representation != s.representation() || a.OmittedExecutors != s.OmittedExecutors {
		return Result{Unknown, "missing or unsupported completeness attestation"}
	}
	top, err := decodePayloadObject(presentation)
	if err != nil {
		return Result{Unknown, "invalid trajectory JSON"}
	}
	compact, err := encodeCompactPayload(top)
	if err != nil {
		return Result{Unknown, "invalid trajectory JSON"}
	}
	digest := hashHTMLEscapedJSON(compact)
	if a.SourceDigest != s.Digest {
		return Result{Incomplete, "persisted source content changed"}
	}
	if a.PayloadDigest != digest {
		return Result{Incomplete, "sidecar payload changed since verification"}
	}
	checked := s
	if !checked.sourceOnlyMatches(a) {
		current, ok := s.withoutLegacyModelChoices()
		if !ok || !current.sourceOnlyMatches(a) {
			return Result{Incomplete, "sidecar source-only record changed since verification"}
		}
		checked = current
	}
	// The attestation selected the source-only representation above. Do not
	// try another alternative with a different source-only record here.
	// A sidecar is re-indented and may HTML-escape every string when reader
	// metadata is added. Apply the RPC bound to its compact payload, not that
	// serialization overhead or the reader-owned namespace.
	r, _ := checked.compareSupportedPresentationParsed(compact, top)
	if r.State == Verified && len(checked.sourceOnly) > 0 {
		r.Reason = SourceOnlyReason
	}
	if r.State == Verified && s.OmittedExecutors > 0 {
		r.Reason = s.transcriptReason(saved)
	}
	return r
}

func ReadAttestation(raw []byte) *Attestation {
	var top struct {
		Reader struct {
			Completeness *Attestation `json:"completeness"`
		} `json:"agyReader"`
	}
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	return top.Reader.Completeness
}
