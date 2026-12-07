package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
)

// ReplyEvidence records whether any reply in one fetch through one client
// carried a conversation. A fetch that got such a reply was served with the
// client's endpoint and credential, whatever a later request in the same fetch
// hit. Every daemon reply that can carry conversation data reports to it
// (noteReply); carriesConversation alone decides what counts.
type ReplyEvidence struct{ carried atomic.Bool }

type replyEvidenceKey struct{}

// WithReplyEvidence starts a fresh record for one fetch through one client.
// Requests made with the returned context report to it.
func WithReplyEvidence(ctx context.Context) (context.Context, *ReplyEvidence) {
	if ctx == nil {
		ctx = context.Background()
	}
	ev := &ReplyEvidence{}
	return context.WithValue(ctx, replyEvidenceKey{}, ev), ev
}

// replyEvidence returns the record a caller started, or a new one for a
// request made outside any fetch.
func replyEvidence(ctx context.Context) (context.Context, *ReplyEvidence) {
	if ctx != nil {
		if ev, ok := ctx.Value(replyEvidenceKey{}).(*ReplyEvidence); ok {
			return ctx, ev
		}
	}
	return WithReplyEvidence(ctx)
}

// carriesConversation is the one test of whether a daemon reply carried a
// conversation: a non-empty conversation identity (cascadeId), or at least
// one step. An empty reply such as {}, which decodes to a zero trajectory,
// carries neither.
func carriesConversation(cascadeID string, steps int) bool {
	return cascadeID != "" || steps > 0
}

// noteReply reports a reply's identity and step count to the fetch's record.
func noteReply(ctx context.Context, cascadeID string, steps int) {
	if ctx == nil || !carriesConversation(cascadeID, steps) {
		return
	}
	if ev, ok := ctx.Value(replyEvidenceKey{}).(*ReplyEvidence); ok {
		ev.carried.Store(true)
	}
}

// noteFields reports a decoded JSON trajectory object.
func noteFields(ctx context.Context, fields map[string]json.RawMessage) {
	var id string
	if raw, ok, err := lookupEnvelopeField(fields, "cascadeId"); err == nil && ok {
		_ = json.Unmarshal(raw, &id)
	}
	var steps []json.RawMessage
	if raw, ok, err := lookupEnvelopeField(fields, "steps"); err == nil && ok {
		_ = json.Unmarshal(raw, &steps)
	}
	noteReply(ctx, id, len(steps))
}

// Carried reports whether a reply in this fetch carried a conversation.
func (e *ReplyEvidence) Carried() bool { return e != nil && e.carried.Load() }

// Mark returns err marked with ErrCredentialAccepted when a reply in this
// fetch carried a conversation, and err unchanged otherwise.
func (e *ReplyEvidence) Mark(err error) error {
	if err == nil || !e.Carried() || errors.Is(err, ErrCredentialAccepted) {
		return err
	}
	return &credentialAcceptedError{err}
}

// Served reports whether a fetch's outcome shows that the daemon served a
// conversation with the client's endpoint and credential: the fetch succeeded,
// or a reply carried a conversation before it failed. The watcher decides
// served-ness only through this.
func Served(err error) bool {
	return err == nil || errors.Is(err, ErrCredentialAccepted)
}
