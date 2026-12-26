package render

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// earlyEndings explains the executor termination reasons that cut a turn
// short. Normal endings (NO_TOOL_CALL, TERMINAL_STEP_TYPE) and reasons whose
// meaning has not been observed are not reported.
var earlyEndings = map[string]string{
	"EXECUTOR_TERMINATION_REASON_USER_CANCELED":             "was canceled",
	"EXECUTOR_TERMINATION_REASON_ERROR":                     "ended with an error",
	"EXECUTOR_TERMINATION_REASON_TERMINAL_CUSTOM_HOOK":      "was stopped by a hook",
	"EXECUTOR_TERMINATION_REASON_MAX_INVOCATIONS":           "reached the limit on model calls",
	"EXECUTOR_TERMINATION_REASON_MAX_FORCED_INVOCATIONS":    "reached the limit on forced model calls",
	"EXECUTOR_TERMINATION_REASON_MAX_TOKEN_BUDGET_EXCEEDED": "exceeded its token budget",
	"EXECUTOR_TERMINATION_REASON_HALTED_STEP":               "was halted at a step",
}

// TurnEnding describes a recorded interruption. Step is one-based, or zero
// when the executor did not identify a step in this transcript.
type TurnEnding struct {
	Step                int
	Reason, Explanation string
}

// EarlyEndings returns only known interruptions, without inferring a cause
// from how much of the session is available. The second result reports
// damaged metadata, which must not hide other turns' recorded endings.
func EarlyEndings(raw json.RawMessage, steps int) ([]TurnEnding, bool) {
	var executors []struct {
		TerminationReason string          `json:"terminationReason"`
		LastStepIdx       json.RawMessage `json:"lastStepIdx"`
	}
	damaged := len(raw) > 0 && json.Unmarshal(raw, &executors) != nil
	var endings []TurnEnding
	for _, e := range executors {
		idx := -1
		if len(e.LastStepIdx) > 0 && json.Unmarshal(e.LastStepIdx, &idx) != nil {
			damaged = true
			idx = -1
		}
		explanation, ok := earlyEndings[e.TerminationReason]
		if !ok {
			continue
		}
		end := TurnEnding{Reason: e.TerminationReason, Explanation: explanation}
		if idx >= 0 && idx < steps {
			end.Step = idx + 1
		}
		endings = append(endings, end)
	}
	return endings, damaged
}

func (e TurnEnding) String() string {
	if e.Step == 0 {
		return "A turn " + e.Explanation
	}
	return fmt.Sprintf("The turn ending at step %d %s", e.Step, e.Explanation)
}

func writeTurnEndings(buf *bytes.Buffer, t *daemon.Trajectory) {
	endings, _ := EarlyEndings(t.ExecutorMetadatas, len(t.Steps))
	if len(endings) == 0 {
		return
	}
	buf.WriteString("## Turns That Ended Early\n")
	buf.WriteString("> [!NOTE]\n")
	for i, e := range endings {
		if i > 0 {
			buf.WriteString(">\n")
		}
		if e.Reason == "EXECUTOR_TERMINATION_REASON_USER_CANCELED" {
			e.Explanation += ", for example with Ctrl+C or when `--print-timeout` expired"
		}
		fmt.Fprintf(buf, "> %s (`%s`).\n", e, e.Reason)
	}
	buf.WriteString("\n---\n\n")
}
