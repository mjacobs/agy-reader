package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTrajectoryRejectsProtobufFieldNames(t *testing.T) {
	raw, shown := imageReadPair147("image/png")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, shown, Verified)

	for _, tc := range []struct {
		name        string
		target      string
		original    string
		replacement string
	}{
		{"trajectory cascade_id", "pres", `"cascadeId":"fixture-parent"`, `"cascade_id":"fixture-parent"`},
		{"trajectory cascade_id full", "raw", `"cascadeId":"fixture-parent"`, `"cascade_id":"fixture-parent"`},
		{"step view_file", "pres", `"viewFile":`, `"view_file":`},
		{"nested num_bytes", "pres", `"numBytes":5`, `"num_bytes":5`},
		{"nested null is_skill_file", "pres", `"viewFile":{`, `"viewFile":{"is_skill_file":null,`},
		{"escaped protobuf name", "pres", `"numBytes":5`, `"num\u005fbytes":5`},
		{"embedded Any read_file field", "raw", `"fileNumBytes":5`, `"file_num_bytes":5`},
		{"nested tool_call", "pres", `"toolCall":{`, `"tool_call":{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := raw, shown
			if tc.target == "raw" {
				r = strings.Replace(raw, tc.original, tc.replacement, 1)
				if r == raw {
					t.Fatalf("raw fixture does not contain %s", tc.original)
				}
			} else {
				p = strings.Replace(shown, tc.original, tc.replacement, 1)
				if p == shown {
					t.Fatalf("shown fixture does not contain %s", tc.original)
				}
			}
			require1216(t, s, r, p, Unknown)
		})
	}

	t.Run("custom json_name message rejects raw protobuf name", func(t *testing.T) {
		canonical := `{"cascadeId":"genai-mime","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"steps":[{"content":{"content":[{"image":{"legacy_mime_type_enum":"TYPE_PNG","data":"AQID"}}]}}]}}]}`
		snap := snapshot1216(t, canonical)
		require1216(t, snap, canonical, canonical, Verified)

		protoNamed := strings.Replace(canonical, `"legacy_mime_type_enum"`, `"mime_type"`, 1)
		require1216(t, snap, canonical, protoNamed, Unknown)
		require1216(t, snap, protoNamed, canonical, Unknown)
	})
}

func TestTrajectoryPreservesStructAndMapSnakeCaseKeys(t *testing.T) {
	const raw = `{
		"steps": [{
			"type": "CORTEX_STEP_TYPE_GENERIC",
			"generic": {
				"args": {"user_input": "arg_val", "User_Input": "mixed_val", "arguments_json": "ok"},
				"result": {
					"payload": {
						"@type": "type.googleapis.com/google.protobuf.Struct",
						"value": {"user_response": "struct_val", "agyReader": "struct_reader", "compactionInfo": "struct_compact"}
					}
				}
			}
		}]
	}`
	projected, err := rpcMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if result := compareProjection(projected, []byte(raw)); result.State != Verified {
		t.Fatal(result)
	}

	rpcActionRaw := `{"cascadeId":"struct-maps","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RPC_ACTION","rpcAction":{"arguments":{"user_input":"arg_val","agyReader":"struct_reader","compactionInfo":"struct_compact"}}},{"type":"CORTEX_STEP_TYPE_FINISH","status":"CORTEX_STEP_STATUS_DONE","finish":{"output":{"arguments_json":"{\"ok\":true}"},"outputString":"{\"ok\":true}"}}]}`
	s := snapshot1216(t, rpcActionRaw)
	require1216(t, s, rpcActionRaw, rpcActionRaw, Verified)
}

func TestTrajectoryRefusesGoOnlyFields(t *testing.T) {
	raw, shown := imageReadPair147("image/png")
	s := snapshot1216(t, raw)
	a, r := s.VerifyResponses([]byte(raw), []byte(shown))
	if r != (Result{State: Verified}) || a == nil {
		t.Fatalf("baseline VerifyResponses = %+v, %+v", a, r)
	}

	offline, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	if r := s.ComparePresentation(offline); r != (Result{State: Verified}) {
		t.Fatalf("ComparePresentation(OfflineJSON) = %+v, want Verified", r)
	}

	inject := func(base, extra string) string {
		return strings.Replace(base, `"steps":`, extra+`,"steps":`, 1)
	}

	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"agyReader parentCascadeId", `"agyReader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"agyReader offline in RPC", `"agyReader":{"offline":{"version":1}}`},
		{"agyReader null", `"agyReader":null`},
		{"AgyReader", `"AgyReader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"agy_reader", `"agy_reader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"compactionInfo", `"compactionInfo":{"compactedAtStepIndices":[0]}`},
		{"compactionInfo null", `"compactionInfo":null`},
		{"CompactionInfo", `"CompactionInfo":{"compactedAtStepIndices":[0]}`},
		{"compaction_info", `"compaction_info":{"compactedAtStepIndices":[0]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badPres := inject(shown, tc.extra)
			if r := s.ComparePresentation([]byte(badPres)); r.State != Unknown {
				t.Fatalf("ComparePresentation(%s) = %+v, want Unknown", tc.name, r)
			}
			if _, r := s.VerifyResponses([]byte(raw), []byte(badPres)); r.State != Unknown {
				t.Fatalf("VerifyResponses(pres %s) = %+v, want Unknown", tc.name, r)
			}
			badRaw := inject(raw, tc.extra)
			if r := s.CompareFullRaw([]byte(badRaw)); r.State != Unknown {
				t.Fatalf("CompareFullRaw(%s) = %+v, want Unknown", tc.name, r)
			}
			if _, r := s.VerifyResponses([]byte(badRaw), []byte(shown)); r.State != Unknown {
				t.Fatalf("VerifyResponses(full %s) = %+v, want Unknown", tc.name, r)
			}
		})
	}

	t.Run("full raw refuses even complete offline agyReader header", func(t *testing.T) {
		var offTop map[string]json.RawMessage
		if err := json.Unmarshal(offline, &offTop); err != nil {
			t.Fatal(err)
		}
		badRaw := inject(raw, `"agyReader":`+string(offTop["agyReader"]))
		if r := s.CompareFullRaw([]byte(badRaw)); r.State != Unknown {
			t.Fatalf("CompareFullRaw(full offline header) = %+v, want Unknown", r)
		}
		if _, r := s.VerifyResponses([]byte(badRaw), []byte(shown)); r.State != Unknown {
			t.Fatalf("VerifyResponses(full offline header) = %+v, want Unknown", r)
		}
	})

	t.Run("CheckAttestation allows exact agyReader but refuses wrong-case agyReader and compactionInfo", func(t *testing.T) {
		var validSidecar map[string]json.RawMessage
		if err := json.Unmarshal([]byte(shown), &validSidecar); err != nil {
			t.Fatal(err)
		}
		attJSON, _ := json.Marshal(a)
		validSidecar["agyReader"] = json.RawMessage(`{"parentCascadeId":"22222222-2222-4222-8222-222222222222","completeness":` + string(attJSON) + `}`)
		encodedValid, _ := json.MarshalIndent(validSidecar, "", "  ")
		if r := s.CheckAttestation(encodedValid, a); r != (Result{State: Verified}) {
			t.Fatalf("CheckAttestation(valid sidecar) = %+v, want Verified", r)
		}

		for _, extra := range []string{
			`"AgyReader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`,
			`"compactionInfo":{"compactedAtStepIndices":[0]}`,
			`"CompactionInfo":{"compactedAtStepIndices":[0]}`,
		} {
			forgedSidecar := inject(string(encodedValid), extra)
			forgedDigest, err := PayloadDigest([]byte(forgedSidecar))
			if err != nil {
				t.Fatal(err)
			}
			forgedAtt := *a
			forgedAtt.PayloadDigest = forgedDigest
			if r := s.CheckAttestation([]byte(forgedSidecar), &forgedAtt); r.State != Unknown {
				t.Fatalf("CheckAttestation(%s) = %+v, want Unknown", extra, r)
			}
		}
	})
}
