package completeness

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// StaleDaemonCopy names an RPC mismatch where the daemon serves an earlier
// copy of the saved conversation (agy-reader#fzpd). A daemon that loads a
// conversation while another agy process is still writing it keeps that copy:
// a later LoadTrajectory does not re-read the file. Its steps are a prefix of
// the saved steps, except that steps still running at load time appear as
// CANCELED where the saved conversation finished them. The refusal stands; the
// separate reason lets the watcher wait for a different daemon instead of
// asking the same one again every few seconds.
const StaleDaemonCopy = "daemon serves an earlier copy of the saved trajectory"

// PresentationDiffers names a daemon presentation whose content no rule of this
// profile derives from the source, although the full response matched it. The
// same daemon usually repeats it until the reader or the conversation changes.
const PresentationDiffers = "daemon presentation differs from supported source projection"

// PresentationStepsDiffer names a daemon presentation of another conversation
// or with another number of steps than the source. A daemon that is catching up
// answers this way, so a retry can succeed without any file changing.
const PresentationStepsDiffer = "daemon presentation identity or step count differs from source"

const canceledStepStatus = "CORTEX_STEP_STATUS_CANCELED"

// staleCopyVaries lists the top-level Trajectory fields an earlier copy may
// differ in. Every other field, the conversation's identity included, must
// match. Generator and executor metadata grow and are rewritten as a run
// continues, so they are not compared; steps are compared below.
var staleCopyVaries = map[protoreflect.Name]bool{
	"steps":              true,
	"generator_metadata": true,
	"executor_metadatas": true,
}

// earlierDaemonCopy reports whether incoming is the saved trajectory as it
// stood earlier in its run. It only labels a refusal, never accepts content.
func earlierDaemonCopy(saved, incoming proto.Message) bool {
	sm, im := saved.ProtoReflect(), incoming.ProtoReflect()
	if sm.Descriptor() != im.Descriptor() {
		return false
	}
	fields := sm.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if !staleCopyVaries[fd.Name()] && (sm.Has(fd) != im.Has(fd) || !sm.Get(fd).Equal(im.Get(fd))) {
			return false
		}
	}
	stepsField := fields.ByName("steps")
	if stepsField == nil {
		return false
	}
	savedSteps, incomingSteps := sm.Get(stepsField).List(), im.Get(stepsField).List()
	if incomingSteps.Len() > savedSteps.Len() {
		return false
	}
	earlier := incomingSteps.Len() < savedSteps.Len()
	for i := 0; i < incomingSteps.Len(); i++ {
		s, in := savedSteps.Get(i).Message(), incomingSteps.Get(i).Message()
		if proto.Equal(s.Interface(), in.Interface()) {
			continue
		}
		if !canceledStandIn(s, in) {
			return false
		}
		earlier = true
	}
	return earlier
}

// canceledStandIn reports whether in is the daemon's CANCELED record of a
// step that the saved conversation later finished with another status: the
// same step type and the same tool call, if either names one.
func canceledStandIn(saved, in protoreflect.Message) bool {
	fields := saved.Descriptor().Fields()
	typ, meta := fields.ByName("type"), fields.ByName("metadata")
	if typ == nil || meta == nil || saved.Get(typ).Enum() != in.Get(typ).Enum() {
		return false
	}
	savedMeta, inMeta := saved.Get(meta).Message(), in.Get(meta).Message()
	call := savedMeta.Descriptor().Fields().ByName("tool_call")
	if call == nil || savedMeta.Has(call) != inMeta.Has(call) || !savedMeta.Get(call).Equal(inMeta.Get(call)) {
		return false
	}
	return statusName(in) == canceledStepStatus && statusName(saved) != canceledStepStatus
}

// EarlierCopy reports whether raw, a daemon trajectory in RPC JSON, is an
// earlier copy of this snapshot by the same rule as StaleDaemonCopy. Callers
// use it to label a refusal they already made, such as a transcript whose
// totals differ from the source; it never verifies anything.
func (s *Snapshot) EarlierCopy(raw []byte) bool {
	if s == nil || s.trajectory == nil {
		return false
	}
	incoming, err := rpcMessage(raw)
	return err == nil && earlierDaemonCopy(s.trajectory, incoming)
}
