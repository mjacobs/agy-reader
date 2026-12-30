package completeness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestPlanReturn166RetainedAndCompared(t *testing.T) {
	for _, cfg := range []string{
		`{"executionModel":"MODEL_PLACEHOLDER_M559","returnTarget":{"planningModel":"MODEL_PLACEHOLDER_M535"}}`,
		`{"executionModel":"MODEL_PLACEHOLDER_M559","returnTarget":{}}`,
	} {
		for _, metadata := range []string{
			`"generatorMetadata":[{"plannerConfig":{"planExecuteConfig":%s}}]`,
			`"executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"planExecuteConfig":%s}}}]`,
			`"executorMetadatas":[{"requestOverrideConfig":{"plannerConfig":{"planExecuteConfig":%s}}}]`,
		} {
			raw := `{"cascadeId":"fixture","metadata":{},` + fmt.Sprintf(metadata, cfg) + `,"steps":[]}`
			path := filepath.Join(t.TempDir(), "source.db")
			testfixture.Source(t, path, []byte(raw))
			s, err := ReadSnapshot(t.Context(), path)
			if err != nil {
				t.Fatalf("ReadSnapshot(%s): %v", cfg, err)
			}
			a, r := s.VerifyResponses([]byte(raw), []byte(raw))
			if r.State != Verified || len(a.SourceOnly) != 0 {
				t.Fatalf("configuration did not verify normally: %+v", r)
			}
			changes := []string{
				strings.Replace(raw, `"planExecuteConfig":`+cfg, `"planExecuteConfig":{"executionModel":"MODEL_PLACEHOLDER_M559"}`, 1),
				strings.Replace(raw, `{"planExecuteConfig":`+cfg+`}`, `{}`, 1),
			}
			if strings.Contains(cfg, "MODEL_PLACEHOLDER_M535") {
				changes = append(changes, strings.Replace(raw, "MODEL_PLACEHOLDER_M535", "MODEL_PLACEHOLDER_M319", 1))
			}
			for _, changed := range changes {
				if r := s.CompareFullRaw([]byte(changed)); r.State != Incomplete {
					t.Fatalf("changed configuration passed full comparison: %+v", r)
				}
				if r := s.ComparePresentation([]byte(changed)); r.State != Incomplete {
					t.Fatalf("changed configuration passed presentation comparison: %+v", r)
				}
			}
			exported, err := s.OfflineJSON()
			if err != nil || !bytes.Contains(exported, []byte(`"returnTarget"`)) {
				t.Fatalf("offline export lost returnTarget: %v", err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(exported, &fields); err != nil {
				t.Fatal(err)
			}
			delete(fields, "agyReader")
			offline, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if r := s.CompareFullRaw(offline); r.State != Verified {
				t.Fatalf("offline export changed configuration or presence: %+v", r)
			}
		}
	}
}

func TestPlanReturn166StrictWire(t *testing.T) {
	// PlanExecuteConfig field 2 (return_target) -> ReturnTarget field 1 (planning_model = 1535).
	valid := bytesField(60, append(options145Varint(1, 1559), bytesField(2, options145Varint(1, 1535)...)...)...)
	if _, err := decode("exa.cortex_pb.CascadePlannerConfig", valid); err != nil {
		t.Fatalf("valid return_target rejected: %v", err)
	}
	for name, data := range map[string][]byte{
		"unknown ReturnTarget field": bytesField(60, bytesField(2, options145Varint(99, 1)...)...),
		"unknown planning_model":     bytesField(60, bytesField(2, options145Varint(1, 999999)...)...),
		"wrong return_target wire":   bytesField(60, options145Varint(2, 1)...),
		"unknown PlanExecute field":  bytesField(60, options145Varint(3, 1)...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decode("exa.cortex_pb.CascadePlannerConfig", data); err == nil {
				t.Fatal("unsupported return_target accepted")
			}
		})
	}
	// TaskOncePermissionsState and TaskOncePermissionEntry were not observed saved and stay undeclared.
	if _, err := decode("exa.cortex_pb.TaskOncePermissionsState", nil); err == nil {
		t.Fatal("undeclared TaskOncePermissionsState accepted")
	}
	if _, err := decode("exa.cortex_pb.TaskOncePermissionEntry", nil); err == nil {
		t.Fatal("undeclared TaskOncePermissionEntry accepted")
	}
}

func TestPlanReturn166Profile(t *testing.T) {
	previous, ok := strings.CutSuffix(Profile, "-planreturn166-swarm166")
	if !ok || !strings.HasSuffix(previous, "-refused165") {
		t.Fatal("missing planreturn166-swarm166 profile change")
	}
	raw := `{"cascadeId":"fixture","metadata":{},"generatorMetadata":[{"plannerConfig":{"planExecuteConfig":{"executionModel":"MODEL_PLACEHOLDER_M559","returnTarget":{"planningModel":"MODEL_PLACEHOLDER_M535"}}}}],"steps":[]}`
	s := snapshot1216(t, raw)
	a, result := s.VerifyResponses([]byte(raw), []byte(raw))
	if result.State != Verified || a == nil {
		t.Fatalf("verification failed: %+v", result)
	}
	a.Profile = previous
	if result := s.CheckAttestation([]byte(raw), a); result.State != Unknown {
		t.Fatalf("accepted an earlier profile: %+v", result)
	}
}
