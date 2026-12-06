package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func fetchSplitResponses(t *testing.T, s discovery.Session, presentationResp, fullResp string) (string, *daemon.Trajectory, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			var req struct {
				DisableRehydration bool `json:"disableRehydration"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.DisableRehydration {
				_, _ = w.Write([]byte(fullResp))
				return
			}
			_, _ = w.Write([]byte(presentationResp))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	tr, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err != nil {
		return "", nil, err
	}
	var buf bytes.Buffer
	if _, err := render.Markdown(&buf, tr, time.Now()); err != nil {
		t.Fatal(err)
	}
	return buf.String(), tr, nil
}

// A typed trajectory field spelled with its protobuf name (for example
// user_response or user_input) must be refused rather than verifying while
// rendering without the user message or step (agy-reader#s0c4).
func TestFetchRefusesProtobufFieldNames(t *testing.T) {
	for _, tc := range []struct {
		name, traj, page string
	}{
		{
			"user_response",
			fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"user_response":"current"}}]}}`, testCascadeID),
			`{}`,
		},
		{
			"user_input",
			fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","user_input":{"userResponse":"current"}}]}}`, testCascadeID),
			`{}`,
		},
		{
			"paged user_response",
			fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"numTotalSteps":1}`, testCascadeID),
			`{"Steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"user_response":"current"}}]}`,
		},
		{
			"paged user_input",
			fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"NumTotalSteps":1}`, testCascadeID),
			`{"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","user_input":{"userResponse":"current"}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, verified, err := fetchWithDaemon(t, tc.traj, tc.page)
			if err == nil {
				t.Fatalf("fetch succeeded (verified=%v, shows current=%v), want a refusal", verified, strings.Contains(md, "current"))
			}
		})
	}

	t.Run("full raw protobuf name only", func(t *testing.T) {
		_, s, _ := testFixture(t)
		canonical := fmt.Sprintf(`{"trajectory":%s}`, testPayload("current"))
		protoNamed := strings.Replace(canonical, `"userResponse"`, `"user_response"`, 1)
		md, tr, err := fetchSplitResponses(t, s, canonical, canonical)
		if err != nil || tr.Verification == nil || !strings.Contains(md, "current") {
			t.Fatalf("canonical baseline failed: err=%v tr=%+v", err, tr)
		}
		md, tr, err = fetchSplitResponses(t, s, canonical, protoNamed)
		if err == nil {
			t.Fatalf("fetch succeeded with proto-named full response (verified=%v, shows current=%v), want a refusal", tr.Verification != nil, strings.Contains(md, "current"))
		}
	})

	t.Run("embedded Any native step protobuf name", func(t *testing.T) {
		raw := fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC","metadata":{},"generic":{"result":{"result":"outer-only result","fullOutputUri":"scratch://output","payload":{"@type":"type.googleapis.com/gemini_coder.Step","type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}}}}]}`, testCascadeID)
		pres := fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}]}`, testCascadeID)

		p := filepath.Join(t.TempDir(), testCascadeID+".db")
		testfixture.Source(t, p, []byte(raw))
		s := discovery.Session{
			CascadeID:   testCascadeID,
			PBPath:      p,
			SidecarPath: strings.TrimSuffix(p, ".db") + ".trajectory.json",
		}

		if md, tr, err := fetchSplitResponses(t, s, fmt.Sprintf(`{"trajectory":%s}`, pres), fmt.Sprintf(`{"trajectory":%s}`, raw)); err != nil || tr.Verification == nil || !strings.Contains(md, "echo fixture") {
			t.Fatalf("canonical Any baseline failed: err=%v tr=%+v", err, tr)
		}

		protoPres := fmt.Sprintf(`{"trajectory":%s}`, strings.Replace(pres, `"commandLine"`, `"command_line"`, 1))
		protoFull := fmt.Sprintf(`{"trajectory":%s}`, strings.Replace(raw, `"commandLine"`, `"command_line"`, 1))

		if md, tr, err := fetchSplitResponses(t, s, protoPres, fmt.Sprintf(`{"trajectory":%s}`, raw)); err == nil {
			t.Fatalf("fetch succeeded with proto-named presentation command_line (verified=%v, shows command=%v)", tr.Verification != nil, strings.Contains(md, "echo fixture"))
		}
		if _, tr, err := fetchSplitResponses(t, s, fmt.Sprintf(`{"trajectory":%s}`, pres), protoFull); err == nil {
			t.Fatalf("fetch succeeded with proto-named Any command_line (verified=%v)", tr.Verification != nil)
		}
	})
}

// Daemon-supplied Go-only fields (agyReader and compactionInfo) must not be
// accepted on verified fetches, because render/markdown.go draws compaction
// markers from compactionInfo and subagent resolution reads agyReader.
func TestFetchRefusesDaemonGoOnlyTrajectoryFields(t *testing.T) {
	canonical := string(testPayload("current"))
	inject := func(extra string) string {
		return `{"trajectory":` + strings.Replace(canonical, `"steps":`, extra+`,"steps":`, 1) + `}`
	}

	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"agyReader", `"agyReader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"agyReader offline header", `"agyReader":{"offline":{"version":1,"profile":"test","sourceDigest":"abc"}}`},
		{"AgyReader", `"AgyReader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"agy_reader", `"agy_reader":{"parentCascadeId":"22222222-2222-4222-8222-222222222222"}`},
		{"compactionInfo", `"compactionInfo":{"compactedAtStepIndices":[0]}`},
		{"CompactionInfo", `"CompactionInfo":{"compactedAtStepIndices":[0]}`},
		{"compaction_info", `"compaction_info":{"compactedAtStepIndices":[0]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, verified, err := fetchWithDaemon(t, inject(tc.extra), `{}`)
			if err == nil {
				t.Fatalf("fetch succeeded with daemon %s (verified=%v, compacted=%v), want a refusal", tc.name, verified, strings.Contains(md, "compacted"))
			}

			_, s, _ := testFixture(t)
			fullOnly := inject(tc.extra)
			presOnly := `{"trajectory":` + canonical + `}`
			if _, tr, err := fetchSplitResponses(t, s, presOnly, fullOnly); err == nil {
				t.Fatalf("fetch succeeded with full-only %s (verified=%v), want a refusal", tc.name, tr.Verification != nil)
			}
		})
	}
}

func TestFetchPreservesSnakeCaseInStructAndEnvelope(t *testing.T) {
	raw := fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_RPC_ACTION","rpcAction":{"arguments":{"user_input":"kept_arg","user_response":"kept_struct","agyReader":"kept_reader","compactionInfo":"kept_compact","Fields":"mixed"}}}]}`, testCascadeID)
	p := filepath.Join(t.TempDir(), testCascadeID+".db")
	testfixture.Source(t, p, []byte(raw))
	s := discovery.Session{
		CascadeID:   testCascadeID,
		PBPath:      p,
		SidecarPath: strings.TrimSuffix(p, ".db") + ".trajectory.json",
	}

	steps := `[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_RPC_ACTION","rpcAction":{"arguments":{"user_input":"kept_arg","user_response":"kept_struct","agyReader":"kept_reader","compactionInfo":"kept_compact","Fields":"mixed"}}}]`
	pagedTraj := fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"NumTotalSteps":2}`, testCascadeID)
	page := `{"Steps":` + steps + `}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_, _ = w.Write([]byte(page))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			_, _ = w.Write([]byte(pagedTraj))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tr, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if tr.Verification == nil {
		t.Fatal("expected Verification to be populated")
	}
	var buf bytes.Buffer
	if _, err := render.Markdown(&buf, tr, time.Now()); err != nil {
		t.Fatal(err)
	}
	md := buf.String()
	if !strings.Contains(md, "current") {
		t.Fatalf("rendered markdown missing user message:\n%s", md)
	}
}
