package watcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// servedCase is one way a daemon can answer a fetch. Every reply path must
// reach the same decision through daemon.Served: the daemon served the
// conversation only when a reply carried a conversation identity or a step.
type servedCase struct {
	name string
	// source seeds the conversation under test and returns its session.
	source func(t *testing.T, root string) discovery.Session
	// reply answers every request for that conversation.
	reply  func(w http.ResponseWriter, r *http.Request, body []byte)
	served bool
}

func jsonSource(steps int) func(t *testing.T, root string) discovery.Session {
	return func(t *testing.T, root string) discovery.Session {
		t.Helper()
		dir := filepath.Join(root, "conversations")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		step := daemon.Step{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}
		traj := daemon.Trajectory{CascadeID: "aaa"}
		for range steps {
			traj.Steps = append(traj.Steps, step)
		}
		raw, err := json.Marshal(traj)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "aaa.pb")
		testfixture.LegacySource(t, p, raw)
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return mkSession("aaa", p, filepath.Join(dir, "aaa.trajectory.json"), old)
	}
}

// binarySource has one step and one oversized executor record, so the fetch
// uses the compact binary transcript.
func binarySource(t *testing.T, root string) discovery.Session {
	t.Helper()
	p := filepath.Join(root, "conversations", completeID+".db")
	db := testfixture.Source(t, p, unsupportedProjectionPayload("first"))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	return mkSession(completeID, p, filepath.Join(root, "conversations", completeID+".trajectory.json"), time.Now())
}

// unknownFieldSource has a persisted field the profile does not know, so the
// fetch refuses it before any trajectory request and captures it instead.
func unknownFieldSource(t *testing.T, root string) discovery.Session {
	t.Helper()
	p := filepath.Join(root, "conversations", completeID+".db")
	db := testfixture.Source(t, p, completePayload("current"))
	var original []byte
	if err := db.QueryRow("SELECT step_payload FROM steps WHERE idx=0").Scan(&original); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", append(bytes.Clone(original), 0xf8, 0x7f, 0x01))
	return mkSession(completeID, p, filepath.Join(root, "conversations", completeID+".trajectory.json"), time.Now())
}

func emptyIdentitySource(t *testing.T, root string) discovery.Session {
	t.Helper()
	p := filepath.Join(root, "conversations", completeID+".db")
	db := testfixture.Source(t, p, completePayload("current"))
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET cascade_id=''")
	return mkSession(completeID, p, filepath.Join(root, "conversations", completeID+".trajectory.json"), time.Now())
}

func replyJSON(w http.ResponseWriter, text string) { _, _ = io.WriteString(w, text) }

func isPath(r *http.Request, method string) bool {
	return filepath.Base(r.URL.Path) == method
}

func servedCases() []servedCase {
	stepJSON := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"hi"}}`
	full := func(body []byte) bool { return bytes.Contains(body, []byte("CLIENT_TRAJECTORY_VERBOSITY_FULL")) }
	return []servedCase{
		{
			name:   "json empty replies",
			source: jsonSource(1),
			reply:  func(w http.ResponseWriter, _ *http.Request, _ []byte) { replyJSON(w, `{}`) },
		},
		{
			name:   "json step then full refused",
			source: jsonSource(1),
			reply: func(w http.ResponseWriter, r *http.Request, body []byte) {
				if isPath(r, "GetCascadeTrajectory") && full(body) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				if isPath(r, "GetCascadeTrajectory") {
					replyJSON(w, `{"trajectory":{"cascadeId":"aaa","steps":[`+stepJSON+`]}}`)
					return
				}
				replyJSON(w, `{}`)
			},
			served: true,
		},
		{
			name:   "json count only, page step, then page refused",
			source: jsonSource(2),
			reply: func(w http.ResponseWriter, r *http.Request, body []byte) {
				switch {
				case isPath(r, "GetCascadeTrajectory"):
					replyJSON(w, `{"numTotalSteps":2}`)
				case isPath(r, "GetCascadeTrajectorySteps") && bytes.Contains(body, []byte(`"stepOffset":0`)):
					replyJSON(w, `{"steps":[`+stepJSON+`]}`)
				case isPath(r, "GetCascadeTrajectorySteps"):
					http.Error(w, "forbidden", http.StatusForbidden)
				default:
					replyJSON(w, `{}`)
				}
			},
			served: true,
		},
		{
			name:   "json growing page",
			source: jsonSource(1),
			reply: func(w http.ResponseWriter, r *http.Request, _ []byte) {
				switch {
				case isPath(r, "GetCascadeTrajectory"):
					replyJSON(w, `{"trajectory":{"cascadeId":"aaa","steps":[`+stepJSON+`]},"numTotalSteps":2}`)
				case isPath(r, "GetCascadeTrajectorySteps"):
					replyJSON(w, `{"steps":[`+stepJSON+`,`+stepJSON+`]}`)
				default:
					replyJSON(w, `{}`)
				}
			},
			served: true,
		},
		{
			name:   "binary step without identity, page refused",
			source: binarySource,
			reply:  binaryReply([]byte{0x0a, 0x02, 0x12, 0x00, 0x18, 0x01, 0x28, 0x01}),
			served: true,
		},
		{
			// agy-reader#yaqv: a newer daemon's header carries cascade_id
			// "aaa" (field 6) beside trajectory field 2047, which the strict
			// header conversion refuses; the totals (two steps) differ too.
			name:   "binary identity beside an unknown field, totals mismatch",
			source: binarySource,
			reply:  binaryReply([]byte{0x0a, 0x08, 0x32, 0x03, 0x61, 0x61, 0x61, 0xf8, 0x7f, 0x01, 0x18, 0x02, 0x28, 0x01}),
			served: true,
		},
		{
			name:   "binary empty with matching totals, page refused",
			source: binarySource,
			reply:  binaryReply([]byte{0x0a, 0x00, 0x18, 0x01, 0x28, 0x01}),
		},
		{
			name:   "binary empty with mismatched totals",
			source: binarySource,
			reply:  binaryReply([]byte{0x0a, 0x00, 0x18, 0x02, 0x28, 0x01}),
		},
		{
			name:   "capture of empty replies",
			source: unknownFieldSource,
			reply:  func(w http.ResponseWriter, _ *http.Request, _ []byte) { replyJSON(w, `{}`) },
		},
		{
			name:   "empty persisted identity after load",
			source: emptyIdentitySource,
			reply:  func(w http.ResponseWriter, _ *http.Request, _ []byte) { replyJSON(w, `{}`) },
		},
	}
}

func binaryReply(envelope []byte) func(w http.ResponseWriter, r *http.Request, body []byte) {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch {
		case isPath(r, "GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			_, _ = w.Write(envelope)
		case isPath(r, "LoadTrajectory"):
			replyJSON(w, `{}`)
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}
}

// classify runs the fetch the watcher would run for s, including the
// capture of a refused source, and returns daemon.Served of its outcome.
func classify(t *testing.T, client *daemon.Client, s discovery.Session) (bool, error) {
	t.Helper()
	_, err := session.Fetch(t.Context(), client, s)
	var refusal *session.CompletenessError
	if errors.As(err, &refusal) && refusal.BeforeRPC && refusal.CaptureID != "" {
		err = captureRefusal(t.Context(), client, s, refusal, s.SidecarPath, log.New(io.Discard, "", 0))
	}
	return daemon.Served(err), err
}

// TestServedEvidenceAcrossReplyPaths drives every reply path through one
// classifier. A conversation `denied` is refused with HTTP 401 in the same
// polls: when the other conversation was served, the refusal is
// forbidden-only and the idle count stays at zero; otherwise it counts.
func TestServedEvidenceAcrossReplyPaths(t *testing.T) {
	for _, tc := range servedCases() {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root := t.TempDir()
			s := tc.source(t, root)
			seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if bytes.Contains(body, []byte("denied")) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				tc.reply(w, r, body)
			}))
			t.Cleanup(srv.Close)

			served, err := classify(t, daemon.NewClient(srv.URL), s)
			if served != tc.served {
				t.Fatalf("classifier: served=%v, want %v (fetch error: %v)", served, tc.served, err)
			}

			var logs bytes.Buffer
			w := authWatcher(t, root, daemon.NewClient(srv.URL), &logs)
			want := 1
			if tc.served {
				want = 0
			}
			assertTick(t, w, &logs, "poll beside the refused conversation", false, want)
		})
	}
}
