package completeness

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const (
	staleCopyID     = "11111111-1111-4111-8111-111111111111"
	staleCopyInput  = `{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","userInput":{"userResponse":"fixture"}}`
	staleCopyFirst  = `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"response":"first","thinking":"first thought"}}`
	staleCopySecond = `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"response":"second"}}`
	// A daemon that loaded the run while this step was generating shows it
	// canceled, with only what had been written by then.
	staleCopyFirstCanceled = `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_CANCELED","plannerResponse":{"thinking":"first"}}`
)

func staleCopyTrajectory(id string, steps ...string) string {
	return `{"cascadeId":"` + id + `","metadata":{},"steps":[` + strings.Join(steps, ",") + `]}`
}

func staleCopySnapshot(t *testing.T, raw string) *Snapshot {
	t.Helper()
	p := filepath.Join(t.TempDir(), "source.db")
	testfixture.Source(t, p, []byte(raw))
	s, err := ReadSnapshot(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEarlierDaemonCopyIsNamed(t *testing.T) {
	saved := staleCopySnapshot(t, staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst, staleCopySecond))
	for name, rpc := range map[string]string{
		"no steps yet":                     staleCopyTrajectory(staleCopyID),
		"first step only":                  staleCopyTrajectory(staleCopyID, staleCopyInput),
		"two of three steps":               staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst),
		"canceled stand-in, fewer steps":   staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirstCanceled),
		"canceled stand-in, same count":    staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirstCanceled, staleCopySecond),
		"canceled stand-ins, middle steps": staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirstCanceled, strings.Replace(staleCopyFirstCanceled, "first", "second", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			if r := saved.CompareFullRaw([]byte(rpc)); r != (Result{Incomplete, StaleDaemonCopy}) {
				t.Fatalf("CompareFullRaw = %+v, want Incomplete/%q", r, StaleDaemonCopy)
			}
		})
	}
	if r := saved.CompareFullRaw([]byte(staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst, staleCopySecond))); r.State != Verified {
		t.Fatalf("identical copy: %+v", r)
	}
}

func TestOtherMismatchesAreNotEarlierCopies(t *testing.T) {
	saved := staleCopySnapshot(t, staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst, staleCopySecond))
	thirdPlanner := `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"response":"third"}}`
	for name, rpc := range map[string]string{
		"another conversation":            staleCopyTrajectory("22222222-2222-4222-8222-222222222222", staleCopyInput),
		"other conversation metadata":     strings.Replace(staleCopyTrajectory(staleCopyID, staleCopyInput), `"metadata":{}`, `"metadata":{"workspaceUris":["file:///fixture"]}`, 1),
		"conversation metadata missing":   strings.Replace(staleCopyTrajectory(staleCopyID, staleCopyInput), `"metadata":{},`, ``, 1),
		"more steps than saved":           staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst, staleCopySecond, thirdPlanner),
		"changed finished step":           staleCopyTrajectory(staleCopyID, staleCopyInput, strings.Replace(staleCopyFirst, `"response":"first"`, `"response":"edited"`, 1)),
		"changed step status, not cancel": staleCopyTrajectory(staleCopyID, staleCopyInput, strings.Replace(staleCopyFirstCanceled, "CANCELED", "RUNNING", 1)),
		"canceled step of another type":   staleCopyTrajectory(staleCopyID, `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_CANCELED","plannerResponse":{}}`),
		"stand-in, then a changed step":   staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirstCanceled, strings.Replace(staleCopySecond, "second", "edited", 1)),
		// Every step matches, so nothing shows the copy is earlier.
		"only generator metadata differs": strings.Replace(staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirst, staleCopySecond), `"metadata":{}`, `"metadata":{},"generatorMetadata":[{"chatModel":{"systemPrompt":"fixture"}}]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if r := saved.CompareFullRaw([]byte(rpc)); r != (Result{Incomplete, PersistedRPCMismatch}) {
				t.Fatalf("CompareFullRaw = %+v, want Incomplete/%q", r, PersistedRPCMismatch)
			}
		})
	}
}

func TestSavedCanceledStepIsNotAStandIn(t *testing.T) {
	saved := staleCopySnapshot(t, staleCopyTrajectory(staleCopyID, staleCopyInput, staleCopyFirstCanceled, staleCopySecond))
	differentCanceled := strings.Replace(staleCopyFirstCanceled, `"thinking":"first"`, `"thinking":"other"`, 1)
	if r := saved.CompareFullRaw([]byte(staleCopyTrajectory(staleCopyID, staleCopyInput, differentCanceled))); r != (Result{Incomplete, PersistedRPCMismatch}) {
		t.Fatalf("CompareFullRaw = %+v, want Incomplete/%q", r, PersistedRPCMismatch)
	}
}

func TestCanceledStandInMustBeTheSameToolCall(t *testing.T) {
	saved := staleCopySnapshot(t, currentViewRaw)
	otherCall := strings.Replace(currentCanceledRaw, `"cascadeId":"canceled-fixture"`, `"cascadeId":"view-fixture"`, 1)
	if r := saved.CompareFullRaw([]byte(otherCall)); r != (Result{Incomplete, PersistedRPCMismatch}) {
		t.Fatalf("a canceled run_command stood in for a finished view_file: %+v", r)
	}
	// The same call, canceled before it returned, is a stand-in.
	sameCall := strings.Replace(currentViewRaw, `"status":"CORTEX_STEP_STATUS_DONE"`, `"status":"CORTEX_STEP_STATUS_CANCELED"`, 1)
	sameCall = sameCall[:strings.Index(sameCall, `,"result":`)] + `}}]}`
	if r := saved.CompareFullRaw([]byte(sameCall)); r != (Result{Incomplete, StaleDaemonCopy}) {
		t.Fatalf("the same call canceled early: %+v", r)
	}
	noCall := strings.Replace(sameCall, `"toolCall":{"id":"call-view","name":"view_file","argumentsJson":"`+currentViewArguments+`"},`, ``, 1)
	if noCall == sameCall {
		t.Fatal("fixture did not drop the tool call")
	}
	if r := saved.CompareFullRaw([]byte(noCall)); r != (Result{Incomplete, PersistedRPCMismatch}) {
		t.Fatalf("a canceled step without the saved tool call: %+v", r)
	}
}
