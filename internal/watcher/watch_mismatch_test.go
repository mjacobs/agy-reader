package watcher

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestWatchBacksOffMismatchAndRetriesSameEndpoint(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("stale"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	first := d.calls.Load()
	if first == 0 || !strings.Contains(logs.String(), "retrying in 30s") {
		t.Fatalf("no bounded mismatch refusal: %s", logs.String())
	}
	for range 5 {
		now = now.Add(time.Second)
		w.Tick()
	}
	if got := d.calls.Load(); got != first {
		t.Fatalf("unchanged mismatch fetched every tick: %d -> %d", first, got)
	}
	if refusalLines(&logs) != 1 {
		t.Fatalf("repeated mismatch logs: %s", logs.String())
	}
	if _, err := os.Stat(s.SidecarPath); !os.IsNotExist(err) {
		t.Fatalf("mismatch wrote sidecar: %v", err)
	}
	d.serve(completePayload("current"), completePayload("current"))
	now = now.Add(mismatchRetryDelay)
	w.Tick()
	if r := session.Completeness(s); r.State != "verified" {
		t.Fatalf("same endpoint did not recover: %+v; %s", r, logs.String())
	}
}

func TestMismatchBackoffReleasesOnChanges(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	for _, kind := range []string{"source", "endpoint", "sidecar", "profile"} {
		t.Run(kind, func(t *testing.T) {
			root, s, db := completeFixture(t)
			d := newPayloadDaemon(t, completePayload("current"))
			d.serve(completePayload("current"), completePayload("wrong presentation"))
			w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
			w.Tick()
			now = now.Add(mismatchRetryDelay)
			w.Tick()
			if delay := w.Held[s.PBPath].RetryAt.Sub(now); delay != 2*time.Minute {
				t.Fatalf("second delay %v", delay)
			}
			first := d.calls.Load()
			switch kind {
			case "source":
				replaceStep(t, db, completePayload("changed"))
			case "endpoint":
				next := newPayloadDaemon(t, completePayload("current"))
				w.BaseURL = next.URL
				w.Client.BaseURL = next.URL
				d = next
				first = 0
			case "sidecar":
				if err := os.WriteFile(s.SidecarPath, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "profile":
				held := w.Held[s.PBPath]
				held.Profile = "old-profile"
				w.Held[s.PBPath] = held
			}
			w.Tick()
			if d.calls.Load() <= first {
				t.Fatal("change did not release mismatch backoff")
			}
			if h, ok := w.Held[s.PBPath]; ok && h.RetryAt.Sub(now) != mismatchRetryDelay {
				t.Fatal("change did not reset mismatch delay")
			}
		})
	}
}

func TestSyncLogExplainsMissingSidecar(t *testing.T) {
	root, _, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	if !strings.Contains(logs.String(), "[sidecar unavailable]") || strings.Contains(logs.String(), "[unknown]") {
		t.Fatalf("sync log lost the staleness reason: %s", logs.String())
	}
}

// earlierCopyPayload is the saved fixture conversation before its one step was
// written: what a daemon that loaded the run early keeps serving.
func earlierCopyPayload() []byte {
	return []byte(`{"cascadeId":"` + completeID + `","metadata":{},"steps":[]}`)
}

func TestWatchRetriesEarlierDaemonCopyAndLogsItOnce(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, earlierCopyPayload())
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	first := d.calls.Load()
	if first == 0 || !strings.Contains(logs.String(), "daemon serves an earlier copy of the saved trajectory") ||
		!strings.Contains(logs.String(), "retrying after 30s, then 2m0s, then every 10m0s without logging again") {
		t.Fatalf("earlier copy not refused by name: %s", logs.String())
	}
	for _, delay := range []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 10 * time.Minute} {
		before := d.calls.Load()
		now = now.Add(delay - time.Second)
		w.Tick()
		if got := d.calls.Load(); got != before {
			t.Fatalf("earlier copy fetched again before %v: %d -> %d", delay, before, got)
		}
		now = now.Add(time.Second)
		w.Tick()
		if d.calls.Load() == before {
			t.Fatalf("earlier copy not asked for again after %v", delay)
		}
	}
	if refusalLines(&logs) != 1 {
		t.Fatalf("the same earlier copy was logged again: %s", logs.String())
	}
	if _, err := os.Stat(s.SidecarPath); !os.IsNotExist(err) {
		t.Fatalf("earlier copy wrote a sidecar: %v", err)
	}
	d.serve(completePayload("current"), completePayload("current"))
	now = now.Add(10 * time.Minute)
	w.Tick()
	if r := session.Completeness(s); r.State != "verified" {
		t.Fatalf("same endpoint did not recover: %+v; %s", r, logs.String())
	}
}

func TestEarlierDaemonCopyIsLoggedAgainAfterAChange(t *testing.T) {
	for _, kind := range []string{"endpoint", "sidecar", "other refusal"} {
		t.Run(kind, func(t *testing.T) {
			now := time.Now()
			old := refusalNow
			refusalNow = func() time.Time { return now }
			t.Cleanup(func() { refusalNow = old })
			root, s, _ := completeFixture(t)
			d := newPayloadDaemon(t, earlierCopyPayload())
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)
			w.Tick()
			switch kind {
			case "endpoint":
				next := newPayloadDaemon(t, earlierCopyPayload())
				w.BaseURL, w.Client.BaseURL = next.URL, next.URL
			case "sidecar":
				if err := os.WriteFile(s.SidecarPath, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "other refusal":
				d.serve(completePayload("stale"), completePayload("stale"))
				now = now.Add(mismatchRetryDelay)
				w.Tick()
				d.serve(earlierCopyPayload(), earlierCopyPayload())
			}
			now = now.Add(mismatchRetryDelay)
			w.Tick()
			if got := strings.Count(logs.String(), "daemon serves an earlier copy"); got != 2 {
				t.Fatalf("earlier copy logged %d times after the change, want 2: %s", got, logs.String())
			}
		})
	}
}

// transcriptDaemon serves the binary trajectory envelope that a conversation
// with oversized executor metadata is fetched through. Its header is
// header's trajectory without lists, it advertises totals, and the step pages
// serve steps.
type transcriptDaemon struct {
	URL    string
	envs   atomic.Int64
	pages  atomic.Int64
	header []byte
	totals atomic.Pointer[[3]int]
	steps  []json.RawMessage
	gens   []json.RawMessage
}

func newTranscriptDaemon(t *testing.T, header string, steps []string, totals [3]int) *transcriptDaemon {
	t.Helper()
	d := &transcriptDaemon{header: testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(header)).ProtoReflect())}
	for _, s := range steps {
		d.steps = append(d.steps, json.RawMessage(s))
	}
	d.totals.Store(&totals)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			d.envs.Add(1)
			totals := *d.totals.Load()
			env := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), d.header)
			for i, n := range totals {
				env = protowire.AppendVarint(protowire.AppendTag(env, protowire.Number(3+i), protowire.VarintType), uint64(n))
			}
			_, _ = w.Write(env)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			d.pages.Add(1)
			var req struct{ StepOffset int }
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": d.steps[req.StepOffset:(*d.totals.Load())[0]]})
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectoryGeneratorMetadata"):
			var req struct{ GeneratorMetadataOffset int }
			_ = json.NewDecoder(r.Body).Decode(&req)
			gens := d.gens[req.GeneratorMetadataOffset:(*d.totals.Load())[1]]
			if gens == nil {
				gens = []json.RawMessage{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"generatorMetadata": gens})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	d.URL = srv.URL
	return d
}

// oversizedFixture is completeFixture with executor metadata over the source
// budget, so the conversation is fetched as a transcript.
func oversizedFixture(t *testing.T) (string, discovery.Session) {
	t.Helper()
	root, s, db := completeFixture(t)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	return root, s
}

const (
	transcriptHeader = `{"cascadeId":"` + completeID + `","metadata":{}}`
	transcriptStep   = `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}`
)

func TestEarlyTranscriptCopyIgnoresGeneratorRecords(t *testing.T) {
	root, _ := oversizedFixture(t)
	// The daemon's copy has a generator record the saved conversation lacks,
	// as a run that had started a model call can; the full-response rule does
	// not compare generator records either.
	d := newTranscriptDaemon(t, transcriptHeader, []string{transcriptStep}, [3]int{0, 1, 0})
	d.gens = []json.RawMessage{json.RawMessage(`{"chatModel":{"systemPrompt":"fixture"}}`)}
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	if !strings.Contains(logs.String(), "daemon serves an earlier copy of the saved trajectory") {
		t.Fatalf("early copy with an extra generator record not named: %s", logs.String())
	}
}

func TestWatchLogsEarlyTranscriptCopyOnceAtTheCaptureDelay(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, _ := oversizedFixture(t)
	// The saved conversation has one step and one oversized executor record;
	// the daemon loaded it before either was written.
	d := newTranscriptDaemon(t, transcriptHeader, []string{transcriptStep}, [3]int{0, 0, 0})
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	first := d.envs.Load()
	if first != 2 || !strings.Contains(logs.String(), "daemon serves an earlier copy of the saved trajectory") ||
		!strings.Contains(logs.String(), "retrying every 5m0s without logging again") {
		t.Fatalf("early transcript copy not named after %d envelopes: %s", first, logs.String())
	}
	now = now.Add(captureRetryDelay - time.Second)
	w.Tick()
	if d.envs.Load() != first {
		t.Fatal("early transcript copy fetched again before the capture delay")
	}
	pages := d.pages.Load()
	for range 3 {
		before := d.envs.Load()
		now = now.Add(captureRetryDelay)
		w.Tick()
		// One envelope, refused for its totals; the copy is not fetched
		// again to label it.
		if got := d.envs.Load() - before; got != 1 {
			t.Fatalf("retry fetched %d envelopes, want 1", got)
		}
	}
	if d.pages.Load() != pages {
		t.Fatal("a retry fetched the reported early copy's steps again")
	}
	if refusalLines(&logs) != 1 {
		t.Fatalf("the same early transcript copy was logged again: %s", logs.String())
	}
}

// expiryPoll runs up to polls polls, calling before(poll) first when it is
// set, and returns the poll that expired the root, or 0 if none did.
func expiryPoll(w *Watcher, polls int, before func(poll int)) int {
	for poll := 1; poll <= polls; poll++ {
		if before != nil {
			before(poll)
		}
		if w.Tick() || w.IdleExpired {
			return poll
		}
	}
	return 0
}

// replayPolls is how many polls each replay runs.
const replayPolls = 6

func oversizedTwoStepFixture(t *testing.T) (string, discovery.Session) {
	t.Helper()
	return oversizedTwoStepSession(t, t.TempDir(), completeID, completeID)
}

func oversizedTwoStepSession(t *testing.T, root, filenameID, cascadeID string) (string, discovery.Session) {
	t.Helper()
	dbPath := filepath.Join(root, "conversations", filenameID+".db")
	sidecarPath := strings.TrimSuffix(dbPath, ".db") + ".trajectory.json"
	secondStep := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}`
	db := testfixture.Source(t, dbPath, []byte(`{"cascadeId":"`+cascadeID+`","metadata":{},"steps":[`+transcriptStep+`,`+secondStep+`]}`))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return root, mkSession(filenameID, dbPath, sidecarPath, info.ModTime())
}

func addPlainSession(t *testing.T, root, id string) string {
	t.Helper()
	dbPath := filepath.Join(root, "conversations", id+".db")
	db := testfixture.Source(t, dbPath, payloadFor(id, "x"))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func writeSidecar(t *testing.T, dbPath string) {
	t.Helper()
	sidecar := strings.TrimSuffix(dbPath, ".db") + ".trajectory.json"
	if err := os.WriteFile(sidecar, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func transcriptEnvelope(header []byte, steps int) []byte {
	env := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), header)
	if steps > 0 {
		env = protowire.AppendVarint(protowire.AppendTag(env, 3, protowire.VarintType), uint64(steps))
	}
	return env
}

// agy-reader#56c2. When the paired verifier exits before readiness after the
// watcher identified an earlier copy of an oversized transcript, the retry hold
// must still remember that the copy was reported so the next poll skips
// GetCascadeTrajectorySteps and avoids logging the same early copy again.
func TestFailedVerifierRetryDoesNotRefetchReportedEarlyCopy(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, _ := oversizedTwoStepFixture(t)
	d := newTranscriptDaemon(t, transcriptHeader, []string{transcriptStep}, [3]int{1, 0, 0})
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.verifier = shellVerifier(t, `exit 1`)
	w.Tick()
	if got := d.pages.Load(); got != 1 {
		t.Fatalf("poll 1 paged steps %d times, want 1: %s", got, logs.String())
	}
	if got := d.envs.Load(); got != 2 {
		t.Fatalf("poll 1 fetched %d envelopes, want 2: %s", got, logs.String())
	}
	now = now.Add(captureRetryDelay)
	w.Tick()
	if got := d.pages.Load(); got != 1 {
		t.Fatalf("retry after failed verifier paged the reported early copy again (%d calls total): %s", got, logs.String())
	}
	if got := d.envs.Load(); got != 3 {
		t.Fatalf("retry fetched %d envelopes total, want 3 (compact only on poll 2): %s", got, logs.String())
	}
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("reported early copy logged %d times, want 1: %s", got, logs.String())
	}
}

func isFullTranscriptRequest(body []byte) bool {
	for len(body) > 0 {
		n, _, k := protowire.ConsumeField(body)
		if k < 0 {
			return false
		}
		if n == 3 || n == 4 {
			return true
		}
		body = body[k:]
	}
	return false
}

func protoCascadeID(body []byte) string {
	for len(body) > 0 {
		n, typ, k := protowire.ConsumeTag(body)
		if k < 0 {
			return ""
		}
		body = body[k:]
		if n == 1 && typ == protowire.BytesType {
			v, vk := protowire.ConsumeBytes(body)
			if vk < 0 {
				return ""
			}
			return string(v)
		}
		vk := protowire.ConsumeFieldValue(n, typ, body)
		if vk < 0 {
			return ""
		}
		body = body[vk:]
	}
	return ""
}

// rv-1py5.1 (agy-reader#73m4, carried on agy-reader#56c2). Compact transcript
// responses carry an empty trajectory and totals (1, 0, 0), giving no
// credential evidence; only the full/raw reply and step page carry A's header
// and first step. Remembering the early copy after a failed verifier must not
// suppress that credential evidence when another conversation B returns 401.
func replay73m4(t *testing.T, aNewer bool) (int, *bytes.Buffer) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, a := oversizedTwoStepFixture(t)
	if aNewer {
		future := now.Add(time.Hour)
		if err := os.Chtimes(a.PBPath, future, future); err != nil {
			t.Fatal(err)
		}
	}
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(transcriptHeader)).ProtoReflect())
	step := json.RawMessage(transcriptStep)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(secondID)) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			h := []byte{}
			if isFullTranscriptRequest(body) {
				h = header
			}
			_, _ = w.Write(transcriptEnvelope(h, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.Interval = captureRetryDelay
	w.IdleTimeout = 2 * captureRetryDelay
	w.verifier = shellVerifier(t, `exit 1`)
	expiry := expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			bTime := now.Add(time.Hour)
			if aNewer {
				bTime = now.Add(-time.Hour)
			}
			bPath := addPlainSession(t, root, secondID)
			if err := os.Chtimes(bPath, bTime, bTime); err != nil {
				t.Fatal(err)
			}
		}
		if poll >= 2 {
			now = now.Add(captureRetryDelay)
		}
		if poll >= 3 && w.AuthBlocked {
			t.Errorf("poll %d left AuthBlocked set after poll %d despite raw early-copy evidence", poll-1, poll-1)
		}
	})
	return expiry, &logs
}

func TestFailedVerifierRetryPreservesEarlyCopyCredentialEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		aNewer bool
	}{
		{"B newer than A", false},
		{"A newer than B", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, logs := replay73m4(t, tc.aNewer)
			if got != 0 {
				t.Fatalf("root expired on poll %d; b7a1069 keeps polling; logs:\n%s", got, logs)
			}
		})
	}
}

// A deferred raw transcript probe must use its own timeout instead of the
// poll's shared EarlyCopyBudget, so a slow early-copy check on another
// conversation cannot drain the budget and drop credential evidence.
func TestSkippedEarlyCopyProbeNotStarvedByPollBudget(t *testing.T) {
	now := time.Now()
	oldNow := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = oldNow })
	oldBudget := earlyCopyPollBudget
	earlyCopyPollBudget = 100 * time.Millisecond
	t.Cleanup(func() { earlyCopyPollBudget = oldBudget })

	const cID = "33333333-3333-4333-8333-333333333333"
	root, _ := oversizedTwoStepFixture(t)
	aHeader := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(transcriptHeader)).ProtoReflect())
	step := json.RawMessage(transcriptStep)

	var (
		refuseB   atomic.Bool
		retryA    atomic.Bool
		aRetryRaw atomic.Int64
		cPages    atomic.Int64
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(secondID)) && refuseB.Load() {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") != "application/proto":
			_, _ = fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(secondID, "different"))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			if id == completeID && full && retryA.Load() {
				aRetryRaw.Add(1)
			}
			// C returns an empty header on both compact and raw envelopes so
			// draining earlyCopies on C's stalled step page carries no
			// credential evidence; only probing A can excuse B's 401.
			h := []byte{}
			if full && id == completeID {
				h = aHeader
			}
			_, _ = w.Write(transcriptEnvelope(h, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			var req struct{ CascadeID string }
			_ = json.Unmarshal(body, &req)
			if req.CascadeID == cID {
				cPages.Add(1)
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute
	w.verifier = shellVerifier(t, `exit 1`)

	// Poll 1: A logs its early copy and spends the first verifier attempt.
	w.Tick()
	// Poll 2: C drains the shared budget on a slow step page and spends attempt 2.
	now = now.Add(time.Minute)
	_, c := oversizedTwoStepSession(t, root, cID, cID)
	w.Tick()
	// Poll 3: B spends attempt 3 so verifier.order puts A, then C, then B on retry.
	now = now.Add(time.Minute)
	bPath := addPlainSession(t, root, secondID)
	w.Tick()
	if cPages.Load() == 0 {
		t.Fatalf("expected C's slow step page to run before retry; logs:\n%s", logs.String())
	}

	// Invalidate C's and B's holds so C drains the budget again and B returns 401
	// right after C on A's retry poll.
	writeSidecar(t, c.PBPath)
	writeSidecar(t, bPath)
	refuseB.Store(true)
	cPages.Store(0)
	retryA.Store(true)
	now = now.Add(captureRetryDelay - 2*time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("retry poll expired the root; logs:\n%s", logs.String())
	}
	if cPages.Load() == 0 {
		t.Fatalf("C did not drain earlyCopies on A's retry poll; logs:\n%s", logs.String())
	}
	if aRetryRaw.Load() != 1 {
		t.Fatalf("A raw probe ran %d times on retry poll, want 1; logs:\n%s", aRetryRaw.Load(), logs.String())
	}
	if w.AuthBlocked {
		t.Fatalf("retry poll left AuthBlocked set after probing A; logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "refuses only this one") {
		t.Fatalf("expected B to be marked forbidden-only using A's probe; logs:\n%s", logs.String())
	}
}

// On a proxied client, FetchContactedDaemon returns false for
// TranscriptTotalsError, so a skipped early-copy check must still be probed
// when tickContactedDaemon is false.
func TestFailedVerifierRetryPreservesProxiedDaemonContact(t *testing.T) {
	for _, tc := range []struct {
		name         string
		retrySteps   int
		retryHeader  bool
		retryStatus  int
		wantFailures int
		wantListings int
	}{
		{"carried raw reply", 1, true, http.StatusOK, 0, 0},
		{"non-serving nil error", 0, false, http.StatusOK, 0, 0},
		{"non-serving 404 error", 1, false, http.StatusNotFound, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			old := refusalNow
			refusalNow = func() time.Time { return now }
			t.Cleanup(func() { refusalNow = old })
			root, _ := oversizedTwoStepFixture(t)
			header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(transcriptHeader)).ProtoReflect())
			step := json.RawMessage(transcriptStep)

			var (
				onRetry  atomic.Bool
				rawCalls atomic.Int64
				listings atomic.Int64
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				switch {
				case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
					_, _ = io.WriteString(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
					full := isFullTranscriptRequest(body)
					if !onRetry.Load() {
						h := []byte{}
						if full {
							h = header
						}
						_, _ = w.Write(transcriptEnvelope(h, 1))
						return
					}
					if !full {
						_, _ = w.Write(transcriptEnvelope(nil, tc.retrySteps))
						return
					}
					rawCalls.Add(1)
					if tc.retryStatus != http.StatusOK {
						http.Error(w, "missing", tc.retryStatus)
						return
					}
					h := []byte{}
					if tc.retryHeader {
						h = header
					}
					_, _ = w.Write(transcriptEnvelope(h, tc.retrySteps))
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
					_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
				default:
					listings.Add(1)
					http.Error(w, "listing unavailable", http.StatusInternalServerError)
				}
			}))
			t.Cleanup(srv.Close)

			proxyURL, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
			t.Cleanup(transport.CloseIdleConnections)
			client := daemon.NewClient("http://daemon.invalid:41234")
			client.HTTP.Transport = transport

			var logs bytes.Buffer
			w := heldWatcher(t, root, client.BaseURL, &logs)
			w.Client = client
			w.Interval = time.Minute
			w.IdleTimeout = 2 * time.Minute
			w.verifier = shellVerifier(t, `exit 1`)

			w.Tick()
			onRetry.Store(true)
			now = now.Add(captureRetryDelay)
			w.Tick()
			if rawCalls.Load() != 1 {
				t.Fatalf("proxied retry probed raw transcript %d times, want 1; logs:\n%s", rawCalls.Load(), logs.String())
			}
			if w.ConsecutiveFailures != tc.wantFailures {
				t.Fatalf("consecutiveFailures = %d, want %d; logs:\n%s", w.ConsecutiveFailures, tc.wantFailures, logs.String())
			}
			if got := int(listings.Load()); got != tc.wantListings {
				t.Fatalf("listing RPC called %d times, want %d; logs:\n%s", got, tc.wantListings, logs.String())
			}
		})
	}
}

// agy-reader#w0c5. Through a forward proxy, stalled step pages on multiple
// skipped early-copy probes must share one poll-wide budget instead of
// accumulating a fresh earlyCopyCheckTimeout per conversation before watch
// tries the healthy listing RPC.
func TestSkippedEarlyCopyStalledProxiedProbesShareBudget(t *testing.T) {
	now := time.Now()
	oldNow := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = oldNow })
	oldBudget := earlyCopyPollBudget
	earlyCopyPollBudget = 100 * time.Millisecond
	t.Cleanup(func() { earlyCopyPollBudget = oldBudget })

	ids := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
	}
	root := t.TempDir()
	headers := make(map[string][]byte, len(ids))
	for _, id := range ids {
		oversizedTwoStepSession(t, root, id, id)
		headers[id] = testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+id+`","metadata":{}}`)).ProtoReflect())
	}
	step := json.RawMessage(transcriptStep)

	var (
		onPoll2        atomic.Bool
		poll2RawEnvs   atomic.Int64
		poll2StepPages atomic.Int64
		poll2Listings  atomic.Int64
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			if !onPoll2.Load() {
				h := []byte{}
				if full {
					h = headers[id]
				}
				_, _ = w.Write(transcriptEnvelope(h, 1))
				return
			}
			if full {
				poll2RawEnvs.Add(1)
			}
			_, _ = w.Write(transcriptEnvelope(nil, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			if onPoll2.Load() {
				poll2StepPages.Add(1)
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			if onPoll2.Load() {
				poll2Listings.Add(1)
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	proxyURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	client := daemon.NewClient("http://daemon.invalid:41234")
	client.HTTP.Transport = transport

	var logs bytes.Buffer
	w := heldWatcher(t, root, client.BaseURL, &logs)
	w.Client = client
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute

	w.Tick()
	if w.ConsecutiveFailures != 0 || refusalLines(&logs) != len(ids) {
		t.Fatalf("poll 1 failures=%d refusalLines=%d, want 0 and %d; logs:\n%s", w.ConsecutiveFailures, refusalLines(&logs), len(ids), logs.String())
	}

	onPoll2.Store(true)
	now = now.Add(captureRetryDelay)
	start := time.Now()
	w.Tick()
	elapsed := time.Since(start)
	if got := poll2StepPages.Load(); got != 1 {
		t.Fatalf("poll 2 sent %d stalled step-page requests in %v, want 1 within budget; logs:\n%s", got, elapsed, logs.String())
	}
	if got := poll2RawEnvs.Load(); got != 1 {
		t.Fatalf("poll 2 sent %d raw probe envelopes in %v, want 1 within budget; logs:\n%s", got, elapsed, logs.String())
	}
	if got := poll2Listings.Load(); got != 1 {
		t.Fatalf("poll 2 sent %d listing RPCs, want 1; logs:\n%s", got, logs.String())
	}
	if w.ConsecutiveFailures != 0 || w.IdleExpired {
		t.Fatalf("poll 2 failures=%d idleExpired=%v; logs:\n%s", w.ConsecutiveFailures, w.IdleExpired, logs.String())
	}
}

// agy-reader#w49d. Through a forward proxy with the production five-second
// budget, one stalled skipped early-copy probe (A) must not consume the
// budget and starve a prompt later probe (B) whose reply resolves a 401 on C.
func TestSkippedEarlyCopyStalledProbePreservesCredentialEvidence(t *testing.T) {
	now := time.Now()
	oldNow := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = oldNow })

	const (
		aID = "11111111-1111-4111-8111-111111111111"
		bID = "22222222-2222-4222-8222-222222222222"
		cID = "33333333-3333-4333-8333-333333333333"
	)
	root, a := oversizedTwoStepSession(t, t.TempDir(), aID, aID)
	_, b := oversizedTwoStepSession(t, root, bID, bID)
	aTime := now.Add(-time.Minute)
	bTime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(a.PBPath, aTime, aTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(b.PBPath, bTime, bTime); err != nil {
		t.Fatal(err)
	}
	headers := map[string][]byte{
		aID: testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+aID+`","metadata":{}}`)).ProtoReflect()),
		bID: testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+bID+`","metadata":{}}`)).ProtoReflect()),
	}
	step := json.RawMessage(transcriptStep)

	var onPoll2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if onPoll2.Load() && bytes.Contains(body, []byte(cID)) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			if !onPoll2.Load() {
				var h []byte
				if full {
					h = headers[id]
				}
				_, _ = w.Write(transcriptEnvelope(h, 1))
				return
			}
			var h []byte
			if full && id == bID {
				h = headers[bID]
			}
			_, _ = w.Write(transcriptEnvelope(h, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			var req struct{ CascadeID string }
			_ = json.Unmarshal(body, &req)
			if onPoll2.Load() && req.CascadeID == aID {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	proxyURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	client := daemon.NewClient("http://daemon.invalid:41234")
	client.HTTP.Transport = transport

	var logs bytes.Buffer
	w := heldWatcher(t, root, client.BaseURL, &logs)
	w.Client = client
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute

	w.Tick()
	if w.ConsecutiveFailures != 0 || refusalLines(&logs) != 2 {
		t.Fatalf("poll 1 failures=%d refusalLines=%d, want 0 and 2; logs:\n%s", w.ConsecutiveFailures, refusalLines(&logs), logs.String())
	}

	onPoll2.Store(true)
	now = now.Add(captureRetryDelay)
	cPath := addPlainSession(t, root, cID)
	cTime := bTime.Add(-time.Minute)
	if err := os.Chtimes(cPath, cTime, cTime); err != nil {
		t.Fatal(err)
	}
	if w.Tick() || w.AuthBlocked || w.ConsecutiveFailures != 0 || w.IdleExpired {
		t.Fatalf("poll 2 authBlocked=%v failures=%d idleExpired=%v; logs:\n%s", w.AuthBlocked, w.ConsecutiveFailures, w.IdleExpired, logs.String())
	}
	if !strings.Contains(logs.String(), "refuses only this one") {
		t.Fatalf("expected C refusal to be classified as specific to C; logs:\n%s", logs.String())
	}

	if err := os.Remove(cPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if w.Tick() || w.AuthBlocked || w.ConsecutiveFailures != 0 || w.IdleExpired {
		t.Fatalf("poll 3 authBlocked=%v failures=%d idleExpired=%v; logs:\n%s", w.AuthBlocked, w.ConsecutiveFailures, w.IdleExpired, logs.String())
	}
}

// agy-reader#r8mh. Multiple stalled skipped early-copy probes in one store
// during credential doubt must not stack five-second timeouts serially and
// delay polling another healthy store past its watch interval.
func TestSkippedEarlyCopyStalledProbesDoNotDelayOtherStores(t *testing.T) {
	now := time.Now()
	oldNow := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = oldNow })

	aIDs := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
		"44444444-4444-4444-8444-444444444444",
	}
	const (
		cID = "55555555-5555-4555-8555-555555555555"
		dID = "66666666-6666-4666-8666-666666666666"
	)
	root1 := t.TempDir()
	headers := make(map[string][]byte, len(aIDs))
	isA := make(map[string]bool, len(aIDs))
	for i, id := range aIDs {
		_, s := oversizedTwoStepSession(t, root1, id, id)
		mtime := now.Add(-time.Duration(i+1) * time.Minute)
		if err := os.Chtimes(s.PBPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		headers[id] = testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+id+`","metadata":{}}`)).ProtoReflect())
		isA[id] = true
	}
	root2 := t.TempDir()
	step := json.RawMessage(transcriptStep)

	var (
		onPoll2        atomic.Bool
		firstStallNano atomic.Int64
		firstDReqNano  atomic.Int64
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(dID)) {
				firstDReqNano.CompareAndSwap(0, time.Now().UnixNano())
			}
			if onPoll2.Load() && bytes.Contains(body, []byte(cID)) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") != "application/proto":
			if bytes.Contains(body, []byte(dID)) {
				firstDReqNano.CompareAndSwap(0, time.Now().UnixNano())
				_, _ = fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(dID, "x"))
				return
			}
			http.NotFound(w, r)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			var h []byte
			if !onPoll2.Load() && full {
				h = headers[id]
			}
			_, _ = w.Write(transcriptEnvelope(h, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			var req struct{ CascadeID string }
			_ = json.Unmarshal(body, &req)
			if onPoll2.Load() && isA[req.CascadeID] {
				firstStallNano.CompareAndSwap(0, time.Now().UnixNano())
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	proxyURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	client := daemon.NewClient("http://daemon.invalid:41234")
	client.HTTP.Transport = transport

	var logs1, logs2 bytes.Buffer
	w1 := heldWatcher(t, root1, client.BaseURL, &logs1)
	w1.Client = client
	w1.Interval = 10 * time.Second
	w1.IdleTimeout = 2 * time.Minute

	w2 := heldWatcher(t, root2, client.BaseURL, &logs2)
	w2.Client = client
	w2.Interval = 10 * time.Second
	w2.IdleTimeout = 2 * time.Minute

	w1.Tick()
	if w1.ConsecutiveFailures != 0 || refusalLines(&logs1) != len(aIDs) {
		t.Fatalf("poll 1 failures=%d refusalLines=%d, want 0 and %d; logs:\n%s", w1.ConsecutiveFailures, refusalLines(&logs1), len(aIDs), logs1.String())
	}

	onPoll2.Store(true)
	cTime := now.Add(-5 * time.Minute)
	now = now.Add(captureRetryDelay)
	cPath := addPlainSession(t, root1, cID)
	if err := os.Chtimes(cPath, cTime, cTime); err != nil {
		t.Fatal(err)
	}
	dPath := addPlainSession(t, root2, dID)

	w1.Tick()
	w2.Tick()

	stallAt := firstStallNano.Load()
	dAt := firstDReqNano.Load()
	if stallAt == 0 || dAt == 0 {
		t.Fatalf("missing timestamps stallAt=%d dAt=%d; logs1:\n%s\nlogs2:\n%s", stallAt, dAt, logs1.String(), logs2.String())
	}
	if elapsed := time.Unix(0, dAt).Sub(time.Unix(0, stallAt)); elapsed >= 10*time.Second {
		t.Fatalf("second store waited %s behind stalled probes, want <10s; logs1:\n%s\nlogs2:\n%s", elapsed, logs1.String(), logs2.String())
	}
	if _, err := cache.Read(strings.TrimSuffix(dPath, ".db") + ".trajectory.json"); err != nil {
		t.Fatalf("expected second store conversation to sync: %v\nlogs2:\n%s", err, logs2.String())
	}
}

// rv-6kth.3 (agy-reader#akh2). Archiving a renamed conversation mid-poll before
// a deferred raw probe runs must not fall back to the filename ID; the probe
// must keep the persisted cascade ID read in that poll's snapshot.
func TestFailedVerifierRetryArchiveUsesPersistedCascadeID(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })

	const (
		filenameID = "11111111-1111-4111-8111-111111111111"
		internalID = "22222222-2222-4222-8222-222222222222"
		bID        = "33333333-3333-4333-8333-333333333333"
	)
	root, a := oversizedTwoStepSession(t, t.TempDir(), filenameID, internalID)
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+internalID+`","metadata":{}}`)).ProtoReflect())
	step := json.RawMessage(transcriptStep)

	var (
		refuseB         atomic.Bool
		archiveOnB      atomic.Bool
		filenameRawHits atomic.Int64
		internalRawHits atomic.Int64
	)
	archivePath := filepath.Join(root, "archived-a.db")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(bID)) && refuseB.Load() {
				if archiveOnB.CompareAndSwap(true, false) {
					_ = os.Rename(a.PBPath, archivePath)
				}
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") != "application/proto":
			_, _ = fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(bID, "different"))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			if full && id == filenameID {
				filenameRawHits.Add(1)
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if id != internalID {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			h := []byte{}
			if full {
				internalRawHits.Add(1)
				h = header
			}
			_, _ = w.Write(transcriptEnvelope(h, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute
	w.verifier = shellVerifier(t, `exit 1`)

	// Poll 1: A logs its early copy with persisted internalID and spends attempt 1.
	w.Tick()
	// Poll 2: B spends attempt 2 so A sorts before B when A retries.
	now = now.Add(time.Minute)
	bPath := addPlainSession(t, root, bID)
	w.Tick()
	// Invalidate B's hold and move A out of conversations/ when B gets 401.
	writeSidecar(t, bPath)
	refuseB.Store(true)
	archiveOnB.Store(true)
	internalRawHits.Store(0)

	now = now.Add(captureRetryDelay - time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("retry poll expired the root; logs:\n%s", logs.String())
	}
	if filenameRawHits.Load() != 0 {
		t.Fatalf("probe used filename ID %s instead of persisted ID %s (%d hits); logs:\n%s", filenameID, internalID, filenameRawHits.Load(), logs.String())
	}
	if internalRawHits.Load() != 1 {
		t.Fatalf("probe requested persisted ID %s %d times, want 1; logs:\n%s", internalID, internalRawHits.Load(), logs.String())
	}
	if w.AuthBlocked {
		t.Fatalf("retry poll left AuthBlocked set after mid-poll archive; logs:\n%s", logs.String())
	}
	// Poll 4: B keeps returning 401 after A is archived; watch must keep polling.
	now = now.Add(time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("poll after archive expired the root; logs:\n%s", logs.String())
	}
}

// agy-reader#r4b9. A slow-failing isolated verifier on A must not run before
// B's live request and A's deferred raw probe. Otherwise the verifier outlasts
// A's brief raw-serving window, leaving B's 401 to set AuthBlocked and expire
// the root on the next poll after B is removed.
func TestDeferredVerifierPreservesBriefEarlyCopyWindow(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })

	const (
		filenameID = "11111111-1111-4111-8111-111111111111"
		internalID = "22222222-2222-4222-8222-222222222222"
		bID        = "33333333-3333-4333-8333-333333333333"
	)
	root, _ := oversizedTwoStepSession(t, t.TempDir(), filenameID, internalID)
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+internalID+`","metadata":{}}`)).ProtoReflect())
	step := json.RawMessage(transcriptStep)

	var (
		refuseB            atomic.Bool
		onPoll3            atomic.Bool
		poll3CompactAtNano atomic.Int64
		aRawWithinWindow   atomic.Bool
		aRawAfterWindow    atomic.Bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(bID)) && refuseB.Load() {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") != "application/proto":
			_, _ = fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(bID, "different"))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			id := protoCascadeID(body)
			full := isFullTranscriptRequest(body)
			if id != internalID {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if !onPoll3.Load() {
				h := []byte{}
				if full {
					h = header
				}
				_, _ = w.Write(transcriptEnvelope(h, 1))
				return
			}
			if !full {
				_, _ = w.Write(transcriptEnvelope(nil, 1))
				poll3CompactAtNano.CompareAndSwap(0, time.Now().UnixNano())
				return
			}
			startNano := poll3CompactAtNano.Load()
			if startNano == 0 || time.Since(time.Unix(0, startNano)) > 2*time.Second {
				aRawAfterWindow.Store(true)
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			aRawWithinWindow.Store(true)
			_, _ = w.Write(transcriptEnvelope(header, 1))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute
	w.verifier = shellVerifier(t, `sleep 5; exit 1`)

	// Poll 1: A records its earlier copy and spends attempt 1.
	w.Tick()
	// Poll 2: B spends attempt 2 so verifier.order puts A before B on poll 3.
	now = now.Add(time.Minute)
	bPath := addPlainSession(t, root, bID)
	w.Tick()

	// Poll 3: invalidate B's hold, refuse B with 401, and open A's 2s raw window.
	writeSidecar(t, bPath)
	refuseB.Store(true)
	onPoll3.Store(true)
	now = now.Add(captureRetryDelay - time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("poll 3 expired the root; logs:\n%s", logs.String())
	}
	if aRawAfterWindow.Load() || !aRawWithinWindow.Load() {
		t.Fatalf("poll 3 raw probe withinWindow=%v afterWindow=%v, want true/false; logs:\n%s", aRawWithinWindow.Load(), aRawAfterWindow.Load(), logs.String())
	}
	if w.AuthBlocked {
		t.Fatalf("poll 3 set AuthBlocked despite A's valid raw reply inside its 2s window; logs:\n%s", logs.String())
	}

	// Poll 4: remove B while A is held again; watch must not expire.
	if err := os.Remove(bPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("poll 4 expired the root after B was removed; logs:\n%s", logs.String())
	}
}

// agy-reader#k2kn. When a conversation is archived out of conversations/ during
// the same poll before deferred isolated verification writes its transcript,
// writeVerified must still verify against the prepared snapshot and publish
// A's .trajectory.json.
func TestDeferredVerifierPublishesAfterMidPollArchive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked bool
	}{
		{"unlocked store", false},
		{"locked store", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root, s, _ := completeFixture(t)
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(s.PBPath, old, old); err != nil {
				t.Fatal(err)
			}
			seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
			archiveDir := filepath.Join(root, "archive")
			if err := os.MkdirAll(archiveDir, 0o755); err != nil {
				t.Fatal(err)
			}
			archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

			var archived atomic.Bool
			live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requestID(r) == "denied" {
					if archived.CompareAndSwap(false, true) {
						if err := os.Rename(s.PBPath, archivedPath); err != nil {
							t.Errorf("rename %s -> %s: %v", s.PBPath, archivedPath, err)
						}
					}
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(live.Close)

			isolated := newPayloadDaemon(t, completePayload("current"))
			var logs bytes.Buffer
			w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
			w.IdleTimeout = w.Interval
			w.verifier = readyVerifier(t, isolated.URL)
			if tc.locked {
				info, err := os.Stat(root)
				if err != nil {
					t.Fatal(err)
				}
				w.polled = info
			}
			w.IdleTicks = 1

			expired, synced := oneTick(t, w, &logs)
			if !archived.Load() {
				t.Fatalf("expected denied LoadTrajectory to archive A; logs:\n%s", logs.String())
			}
			if synced != 1 || expired || w.IdleTicks != 0 {
				t.Fatalf("synced=%d expired=%v idleTicks=%d; logs:\n%s", synced, expired, w.IdleTicks, logs.String())
			}
			if strings.Contains(logs.String(), "write sidecar") || strings.Contains(logs.String(), "sync blocked") {
				t.Fatalf("unexpected write failure or sync blocked; logs:\n%s", logs.String())
			}
			traj, err := cache.Read(s.SidecarPath)
			if err != nil {
				t.Fatalf("expected A's sidecar %s to be published: %v\nlogs:\n%s", s.SidecarPath, err, logs.String())
			}
			if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "current" {
				t.Fatalf("unexpected A sidecar payload: %+v", traj.Steps)
			}
		})
	}
}

// agy-reader#3yjc (rv-thz0.2). An existing unverified capture must not block
// deferred isolated verification from promoting it to a verified export when
// the database is archived mid-poll.
func TestDeferredVerifierReplacesUnverifiedCaptureAfterMidPollArchive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked bool
	}{
		{"unlocked store", false},
		{"locked store", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root, s, _ := completeFixture(t)
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(s.PBPath, old, old); err != nil {
				t.Fatal(err)
			}
			created, err := cache.Capture(s.SidecarPath, &daemon.Trajectory{
				CascadeID:  completeID,
				RawJSON:    completePayload("older"),
				SourcePath: s.PBPath,
			}, completeID, "unsupported projection", old)
			if err != nil || !created {
				t.Fatalf("seed Capture = (%v, %v), want (true, nil)", created, err)
			}
			seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
			archiveDir := filepath.Join(root, "archive")
			if err := os.MkdirAll(archiveDir, 0o755); err != nil {
				t.Fatal(err)
			}
			archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

			var archived atomic.Bool
			live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requestID(r) == "denied" {
					if archived.CompareAndSwap(false, true) {
						if err := os.Rename(s.PBPath, archivedPath); err != nil {
							t.Errorf("rename %s -> %s: %v", s.PBPath, archivedPath, err)
						}
					}
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(live.Close)

			isolated := newPayloadDaemon(t, completePayload("current"))
			var logs bytes.Buffer
			w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
			w.IdleTimeout = w.Interval
			w.verifier = readyVerifier(t, isolated.URL)
			if tc.locked {
				info, err := os.Stat(root)
				if err != nil {
					t.Fatal(err)
				}
				w.polled = info
			}
			w.IdleTicks = 1

			expired, synced := oneTick(t, w, &logs)
			if !archived.Load() {
				t.Fatalf("expected denied LoadTrajectory to archive A; logs:\n%s", logs.String())
			}
			if synced != 1 || expired || w.IdleTicks != 0 {
				t.Fatalf("synced=%d expired=%v idleTicks=%d; logs:\n%s", synced, expired, w.IdleTicks, logs.String())
			}
			if strings.Contains(logs.String(), "write sidecar") || strings.Contains(logs.String(), "sync blocked") {
				t.Fatalf("unexpected write failure or sync blocked; logs:\n%s", logs.String())
			}
			raw, err := os.ReadFile(s.SidecarPath)
			if err != nil {
				t.Fatalf("read A's sidecar %s: %v\nlogs:\n%s", s.SidecarPath, err, logs.String())
			}
			att := completeness.ReadAttestation(raw)
			if att == nil || att.State != "" {
				t.Fatalf("expected verified attestation (empty state), got %+v\nsidecar:\n%s", att, raw)
			}
			traj, err := cache.Read(s.SidecarPath)
			if err != nil {
				t.Fatalf("read A's sidecar trajectory: %v", err)
			}
			if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "current" {
				t.Fatalf("unexpected A sidecar payload: %+v", traj.Steps)
			}
		})
	}
}

// agy-reader#2755 (rv-kche.2). If A gains a turn and a verified export is
// saved before A's database is archived mid-poll, deferred verification's
// SnapshotPath fallback must not overwrite the newer export with the stale
// backup.
func TestDeferredVerifierDoesNotOverwriteNewerSidecarAfterMidPollArchive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked bool
	}{
		{"unlocked store", false},
		{"locked store", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root, s, db := completeFixture(t)
			t.Cleanup(func() { _ = db.Close() })
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(s.PBPath, old, old); err != nil {
				t.Fatal(err)
			}
			s.ModTime = old
			seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
			archiveDir := filepath.Join(root, "archive")
			if err := os.MkdirAll(archiveDir, 0o755); err != nil {
				t.Fatal(err)
			}
			archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

			twoStepRaw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID))
			var updated atomic.Bool
			live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requestID(r) == "denied" {
					if updated.CompareAndSwap(false, true) {
						m := testfixture.Message(t, "gemini_coder.Trajectory", twoStepRaw).ProtoReflect()
						steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
						step2 := steps.Get(1).Message()
						sf := step2.Descriptor().Fields()
						testfixture.Exec(t, db, "INSERT INTO steps VALUES(?,?,?,?,?,?,?,?,?,?,?)", 1, int32(step2.Get(sf.ByName("type")).Enum()), int32(step2.Get(sf.ByName("status")).Enum()), 0, nil, nil, nil, nil, nil, testfixture.Binary(t, step2), 0)
						if err := db.Close(); err != nil {
							t.Errorf("close db: %v", err)
						}
						snap, err := completeness.ReadSyncSnapshot(r.Context(), s.PBPath)
						if err != nil {
							t.Errorf("ReadSyncSnapshot: %v", err)
						} else {
							att, res, _ := snap.Verify(twoStepRaw, twoStepRaw)
							if res.State != completeness.Verified {
								t.Errorf("Verify two-step = %+v", res)
							} else if err := cache.WriteVerified(s.SidecarPath, &daemon.Trajectory{RawJSON: twoStepRaw, Verification: att, SourcePath: s.PBPath}, s.ModTime); err != nil {
								t.Errorf("WriteVerified two-step: %v", err)
							}
						}
						if err := os.Rename(s.PBPath, archivedPath); err != nil {
							t.Errorf("rename %s -> %s: %v", s.PBPath, archivedPath, err)
						}
					}
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(live.Close)

			isolated := newPayloadDaemon(t, completePayload("current"))
			var logs bytes.Buffer
			w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
			w.IdleTimeout = w.Interval
			w.verifier = readyVerifier(t, isolated.URL)
			if tc.locked {
				info, err := os.Stat(root)
				if err != nil {
					t.Fatal(err)
				}
				w.polled = info
			}
			w.IdleTicks = 1

			oneTick(t, w, &logs)
			if !updated.Load() {
				t.Fatalf("expected denied LoadTrajectory to update and archive A; logs:\n%s", logs.String())
			}
			traj, err := cache.Read(s.SidecarPath)
			if err != nil {
				t.Fatalf("read A's sidecar %s: %v\nlogs:\n%s", s.SidecarPath, err, logs.String())
			}
			if len(traj.Steps) != 2 || traj.Steps[1].UserInput == nil || traj.Steps[1].UserInput.UserResponse != "second" {
				t.Fatalf("A's 2-step sidecar was overwritten: %+v\nlogs:\n%s", traj.Steps, logs.String())
			}
		})
	}
}

// agy-reader#vzdk (rv-thz0.1). If A gains a turn after prepareCopy and is
// archived mid-poll with no existing sidecar, deferred verification must not
// publish the earlier 1-step snapshot as a verified export.
func TestDeferredVerifierDoesNotExportStaleArchiveAfterMidPollAppend(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked bool
	}{
		{"unlocked store", false},
		{"locked store", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root, s, db := completeFixture(t)
			t.Cleanup(func() { _ = db.Close() })
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(s.PBPath, old, old); err != nil {
				t.Fatal(err)
			}
			s.ModTime = old
			seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
			archiveDir := filepath.Join(root, "archive")
			if err := os.MkdirAll(archiveDir, 0o755); err != nil {
				t.Fatal(err)
			}
			archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

			twoStepRaw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID))
			var updated atomic.Bool
			live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requestID(r) == "denied" {
					if updated.CompareAndSwap(false, true) {
						m := testfixture.Message(t, "gemini_coder.Trajectory", twoStepRaw).ProtoReflect()
						steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
						step2 := steps.Get(1).Message()
						sf := step2.Descriptor().Fields()
						testfixture.Exec(t, db, "INSERT INTO steps VALUES(?,?,?,?,?,?,?,?,?,?,?)", 1, int32(step2.Get(sf.ByName("type")).Enum()), int32(step2.Get(sf.ByName("status")).Enum()), 0, nil, nil, nil, nil, nil, testfixture.Binary(t, step2), 0)
						if err := db.Close(); err != nil {
							t.Errorf("close db: %v", err)
						}
						if err := os.Rename(s.PBPath, archivedPath); err != nil {
							t.Errorf("rename %s -> %s: %v", s.PBPath, archivedPath, err)
						}
					}
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(live.Close)

			isolated := newPayloadDaemon(t, completePayload("current"))
			var logs bytes.Buffer
			w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
			w.IdleTimeout = w.Interval
			w.verifier = readyVerifier(t, isolated.URL)
			if tc.locked {
				info, err := os.Stat(root)
				if err != nil {
					t.Fatal(err)
				}
				w.polled = info
			}
			w.IdleTicks = 1

			_, synced := oneTick(t, w, &logs)
			if !updated.Load() {
				t.Fatalf("expected denied LoadTrajectory to update and archive A; logs:\n%s", logs.String())
			}
			if synced != 0 || strings.Contains(logs.String(), "synced ") {
				t.Fatalf("expected stale 1-step backup not to be synced (synced=%d); logs:\n%s", synced, logs.String())
			}
			if _, err := os.Lstat(s.SidecarPath); !os.IsNotExist(err) {
				t.Fatalf("expected stale 1-step sidecar not to be published, got stat err=%v; logs:\n%s", err, logs.String())
			}
			snap, err := completeness.ReadSyncSnapshot(t.Context(), archivedPath)
			if err != nil {
				t.Fatalf("ReadSyncSnapshot archivedPath: %v", err)
			}
			if snap.StepCount != 2 {
				t.Fatalf("archived DB StepCount = %d, want 2", snap.StepCount)
			}
		})
	}
}

// agy-reader#p4kh (rv-ypde.1). When A is in WAL mode, a checkpoint updates
// the main database header, a second turn is appended only to -wal, and
// .db/-wal/-shm are archived together, deferred verification must not promote
// an existing unverified capture to a verified 1-step export.
func TestDeferredVerifierDoesNotExportUnverifiedWALAfterCheckpointAndAppend(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, db := completeFixture(t)
	t.Cleanup(func() { _ = db.Close() })
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.PBPath, old, old); err != nil {
		t.Fatal(err)
	}
	s.ModTime = old
	created, err := cache.Capture(s.SidecarPath, &daemon.Trajectory{
		CascadeID:  completeID,
		RawJSON:    completePayload("older"),
		SourcePath: s.PBPath,
	}, completeID, "unsupported projection", old)
	if err != nil || !created {
		t.Fatalf("seed Capture = (%v, %v), want (true, nil)", created, err)
	}
	seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
	archiveDir := filepath.Join(root, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

	twoStepRaw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID))
	var updated atomic.Bool
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == "denied" {
			if updated.CompareAndSwap(false, true) {
				testfixture.Exec(t, db, "PRAGMA wal_checkpoint(FULL)")
				m := testfixture.Message(t, "gemini_coder.Trajectory", twoStepRaw).ProtoReflect()
				steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
				step2 := steps.Get(1).Message()
				sf := step2.Descriptor().Fields()
				testfixture.Exec(t, db, "INSERT INTO steps VALUES(?,?,?,?,?,?,?,?,?,?,?)", 1, int32(step2.Get(sf.ByName("type")).Enum()), int32(step2.Get(sf.ByName("status")).Enum()), 0, nil, nil, nil, nil, nil, testfixture.Binary(t, step2), 0)
				for _, suffix := range []string{"", "-wal", "-shm"} {
					src := s.PBPath + suffix
					dst := archivedPath + suffix
					if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
						t.Errorf("rename %s -> %s: %v", src, dst, err)
					}
				}
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(live.Close)

	isolated := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
	w.IdleTimeout = w.Interval
	w.verifier = readyVerifier(t, isolated.URL)
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	w.polled = info
	w.IdleTicks = 1

	_, synced := oneTick(t, w, &logs)
	if !updated.Load() {
		t.Fatalf("expected denied LoadTrajectory to checkpoint, append, and archive A; logs:\n%s", logs.String())
	}
	if synced != 0 || strings.Contains(logs.String(), "synced ") {
		t.Fatalf("expected stale WAL archive not to promote unverified capture (synced=%d); logs:\n%s", synced, logs.String())
	}
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatalf("read A's sidecar %s: %v", s.SidecarPath, err)
	}
	if att := completeness.ReadAttestation(raw); att == nil || att.State != "unverified" {
		t.Fatalf("expected sidecar to remain unverified, got %+v\nsidecar:\n%s", att, raw)
	}
	snap, err := completeness.ReadSyncSnapshot(t.Context(), archivedPath)
	if err != nil {
		t.Fatalf("ReadSyncSnapshot archivedPath: %v", err)
	}
	if snap.StepCount != 2 {
		t.Fatalf("archived DB StepCount = %d, want 2", snap.StepCount)
	}
}

// Rollback-to-WAL variant of agy-reader#p4kh: A starts without a -wal at
// prepareCopy, switches to WAL mode mid-poll, appends step 2 only to -wal, and
// moves .db/-wal/-shm together to archive/.
func TestDeferredVerifierDoesNotExportWhenSwitchedToWALAfterPrepareCopy(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, db := completeFixture(t)
	t.Cleanup(func() { _ = db.Close() })
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.PBPath, old, old); err != nil {
		t.Fatal(err)
	}
	s.ModTime = old
	created, err := cache.Capture(s.SidecarPath, &daemon.Trajectory{
		CascadeID:  completeID,
		RawJSON:    completePayload("older"),
		SourcePath: s.PBPath,
	}, completeID, "unsupported projection", old)
	if err != nil || !created {
		t.Fatalf("seed Capture = (%v, %v), want (true, nil)", created, err)
	}
	seedPB(t, root, "conversations", "denied", time.Now().Add(-2*time.Hour))
	archiveDir := filepath.Join(root, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))

	twoStepRaw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID))
	var updated atomic.Bool
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == "denied" {
			if updated.CompareAndSwap(false, true) {
				testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0")
				m := testfixture.Message(t, "gemini_coder.Trajectory", twoStepRaw).ProtoReflect()
				steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
				step2 := steps.Get(1).Message()
				sf := step2.Descriptor().Fields()
				testfixture.Exec(t, db, "INSERT INTO steps VALUES(?,?,?,?,?,?,?,?,?,?,?)", 1, int32(step2.Get(sf.ByName("type")).Enum()), int32(step2.Get(sf.ByName("status")).Enum()), 0, nil, nil, nil, nil, nil, testfixture.Binary(t, step2), 0)
				for _, suffix := range []string{"", "-wal", "-shm"} {
					src := s.PBPath + suffix
					dst := archivedPath + suffix
					if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
						t.Errorf("rename %s -> %s: %v", src, dst, err)
					}
				}
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(live.Close)

	isolated := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(live.URL), &logs)
	w.IdleTimeout = w.Interval
	w.verifier = readyVerifier(t, isolated.URL)
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	w.polled = info
	w.IdleTicks = 1

	_, synced := oneTick(t, w, &logs)
	if !updated.Load() {
		t.Fatalf("expected denied LoadTrajectory to switch to WAL, append, and archive A; logs:\n%s", logs.String())
	}
	if synced != 0 || strings.Contains(logs.String(), "synced ") {
		t.Fatalf("expected post-prepareCopy WAL archive not to promote unverified capture (synced=%d); logs:\n%s", synced, logs.String())
	}
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatalf("read A's sidecar %s: %v", s.SidecarPath, err)
	}
	if att := completeness.ReadAttestation(raw); att == nil || att.State != "unverified" {
		t.Fatalf("expected sidecar to remain unverified, got %+v\nsidecar:\n%s", att, raw)
	}
	snap, err := completeness.ReadSyncSnapshot(t.Context(), archivedPath)
	if err != nil {
		t.Fatalf("ReadSyncSnapshot archivedPath: %v", err)
	}
	if snap.StepCount != 2 {
		t.Fatalf("archived DB StepCount = %d, want 2", snap.StepCount)
	}
}

// agy-reader#kd4g (rv-kndz.3). When a journal-free WAL database (header
// bytes 18..19 == {2, 2}, -wal absent at prepareCopy) reopens, appends a turn
// only to a new -wal leaving the main .db unchanged, and .db/-wal/-shm are
// archived together, snapshotForArchivedSource must fail closed instead of
// promoting an existing unverified capture.
func TestDeferredVerifierDoesNotExportJournalFreeWALReopenedAndArchived(t *testing.T) {
	isolateTestHome(t)
	root, s, db := completeFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_checkpoint(TRUNCATE)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.PBPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("expected absent -wal after clean WAL close, got err=%v", err)
	}
	origBytes, err := os.ReadFile(s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(origBytes) < 20 || origBytes[18] != 2 || origBytes[19] != 2 {
		t.Fatalf("expected WAL header format bytes [2, 2], got %v", origBytes[18:20])
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(s.PBPath, old, old); err != nil {
		t.Fatal(err)
	}
	s.ModTime = old
	created, err := cache.Capture(s.SidecarPath, &daemon.Trajectory{
		CascadeID:  completeID,
		RawJSON:    completePayload("older"),
		SourcePath: s.PBPath,
	}, completeID, "unsupported projection", old)
	if err != nil || !created {
		t.Fatalf("seed Capture = (%v, %v), want (true, nil)", created, err)
	}

	isolated := newPayloadDaemon(t, completePayload("current"))
	verifier := readyVerifier(t, isolated.URL)
	prepared, err := prepareCopy(t.Context(), verifier.config, s)
	if err != nil {
		t.Fatalf("prepareCopy: %v", err)
	}
	defer prepared.close()
	if prepared.origWAL != nil {
		t.Fatalf("expected nil origWAL when -wal was absent at prepareCopy")
	}

	reopened, err := sql.Open("sqlite", s.PBPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer reopened.Close()
	reopened.SetMaxOpenConns(1)
	testfixture.Exec(t, reopened, "PRAGMA wal_autocheckpoint=0")
	twoStepRaw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"second"}}]}`, completeID))
	m := testfixture.Message(t, "gemini_coder.Trajectory", twoStepRaw).ProtoReflect()
	steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
	step2 := steps.Get(1).Message()
	sf := step2.Descriptor().Fields()
	testfixture.Exec(t, reopened, "INSERT INTO steps VALUES(?,?,?,?,?,?,?,?,?,?,?)", 1, int32(step2.Get(sf.ByName("type")).Enum()), int32(step2.Get(sf.ByName("status")).Enum()), 0, nil, nil, nil, nil, nil, testfixture.Binary(t, step2), 0)

	afterBytes, err := os.ReadFile(s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origBytes, afterBytes) {
		t.Fatalf("expected main .db bytes to remain unchanged after WAL-only insert")
	}
	afterInfo, err := os.Stat(s.PBPath)
	if err != nil || !afterInfo.ModTime().Equal(old) {
		t.Fatalf("expected main .db mtime unchanged (%v vs %v, err=%v)", afterInfo, old, err)
	}

	archiveDir := filepath.Join(root, "archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archivedPath := filepath.Join(archiveDir, filepath.Base(s.PBPath))
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src := s.PBPath + suffix
		dst := archivedPath + suffix
		if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
			t.Fatalf("rename %s -> %s: %v", src, dst, err)
		}
	}

	traj, err := prepared.verify(t.Context(), verifier.config)
	if err != nil {
		t.Fatalf("prepared.verify: %v", err)
	}
	if replaced, err := cache.ReplaceVerified(s.SidecarPath, traj, s.ModTime); err == nil || replaced {
		t.Fatalf("expected ReplaceVerified to refuse journal-free WAL archive after reopen (replaced=%v, err=%v)", replaced, err)
	}

	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatalf("read A's sidecar %s: %v", s.SidecarPath, err)
	}
	if att := completeness.ReadAttestation(raw); att == nil || att.State != "unverified" {
		t.Fatalf("expected sidecar to remain unverified, got %+v\nsidecar:\n%s", att, raw)
	}
	snap, err := completeness.ReadSyncSnapshot(t.Context(), archivedPath)
	if err != nil {
		t.Fatalf("ReadSyncSnapshot archivedPath: %v", err)
	}
	if snap.StepCount != 2 {
		t.Fatalf("archived DB StepCount = %d, want 2", snap.StepCount)
	}
}

// rv-6kth.2 (agy-reader#892cy). When the daemon advertises different totals on
// retry after a failed verifier, the skipped early-copy check must still be
// queued so a later 401 on another conversation triggers the raw probe.
func TestFailedVerifierRetryChangedTotalsPreservesCredentialEvidence(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })

	root, _ := oversizedTwoStepFixture(t)
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(transcriptHeader)).ProtoReflect())
	step := json.RawMessage(transcriptStep)

	var (
		refuseB atomic.Bool
		zeroA   atomic.Bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			if bytes.Contains(body, []byte(secondID)) && refuseB.Load() {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") != "application/proto":
			_, _ = fmt.Fprintf(w, `{"trajectory":%s}`, payloadFor(secondID, "different"))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			steps := 1
			if zeroA.Load() {
				steps = 0
			}
			h := []byte{}
			if isFullTranscriptRequest(body) {
				h = header
			}
			_, _ = w.Write(transcriptEnvelope(h, steps))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_ = json.NewEncoder(w).Encode(map[string]any{"steps": []json.RawMessage{step}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.Interval = time.Minute
	w.IdleTimeout = 2 * time.Minute
	w.verifier = shellVerifier(t, `exit 1`)

	// Poll 1: A reports totals (1, 0, 0) and spends verifier attempt 1.
	w.Tick()
	// Poll 2: B returns empty trajectory and spends verifier attempt 2 so A sorts first.
	now = now.Add(time.Minute)
	bPath := addPlainSession(t, root, secondID)
	w.Tick()
	// Invalidate B's hold, refuse B with 401, and change A's advertised totals to (0, 0, 0).
	writeSidecar(t, bPath)
	refuseB.Store(true)
	zeroA.Store(true)

	// Poll 3 (A's retry): A runs before B with changed totals (0, 0, 0).
	now = now.Add(captureRetryDelay - time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("retry poll with changed totals expired the root; logs:\n%s", logs.String())
	}
	if w.AuthBlocked {
		t.Fatalf("retry poll with changed totals left AuthBlocked set; logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "refuses only this one") {
		t.Fatalf("expected B to be marked forbidden-only after changed totals probe; logs:\n%s", logs.String())
	}
	// Poll 4: 1 minute later while A is held again, B's 401 must not expire watch.
	now = now.Add(time.Minute)
	if w.Tick() || w.IdleExpired {
		t.Fatalf("poll after changed-totals retry expired the root; logs:\n%s", logs.String())
	}
}

func TestEarlyTranscriptChecksShareOnePollBudget(t *testing.T) {
	old := earlyCopyPollBudget
	earlyCopyPollBudget = 100 * time.Millisecond
	t.Cleanup(func() { earlyCopyPollBudget = old })
	root, _ := oversizedFixture(t)
	const second = "22222222-2222-4222-8222-222222222222"
	db := testfixture.Source(t, filepath.Join(root, "conversations", second+".db"), []byte(`{"cascadeId":"`+second+`","metadata":{},"steps":[`+transcriptStep+`]}`))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(transcriptHeader)).ProtoReflect())
	secondHeader := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+second+`","metadata":{}}`)).ProtoReflect())
	// Both daemon copies advertise one step and no executor record, and the
	// daemon never finishes paging that step out.
	var pages atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			h := header
			if strings.Contains(string(body), second) {
				h = secondHeader
			}
			env := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), h)
			env = protowire.AppendVarint(protowire.AppendTag(env, 3, protowire.VarintType), 1)
			_, _ = w.Write(env)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			pages.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	w := heldWatcher(t, root, srv.URL, new(bytes.Buffer))
	w.Tick()
	if got := pages.Load(); got != 1 {
		t.Fatalf("checks in one poll asked for %d step pages, want 1 within the shared budget", got)
	}
}

func TestChangedTranscriptTotalsAfterAnEarlyCopyAreLogged(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, _ := oversizedFixture(t)
	d := newTranscriptDaemon(t, transcriptHeader, []string{transcriptStep}, [3]int{0, 0, 0})
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	// The same daemon now has the step but still no executor record: a
	// different refusal, which is not the copy already reported.
	d.totals.Store(&[3]int{1, 0, 0})
	now = now.Add(captureRetryDelay)
	w.Tick()
	if refusalLines(&logs) != 2 || strings.Count(logs.String(), "earlier copy") != 1 {
		t.Fatalf("changed totals refusal not logged: %s", logs.String())
	}
}

func TestOtherTranscriptTotalsAreNotEarlyCopies(t *testing.T) {
	other := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"other"}}`
	// fetches counts envelopes in the first poll: the refused one, plus the
	// daemon's own copy when it might be an earlier one.
	for name, tc := range map[string]struct {
		header  string
		steps   []string
		totals  [3]int
		fetches int64
	}{
		"different first step":  {transcriptHeader, []string{other}, [3]int{1, 0, 0}, 2},
		"more steps than saved": {transcriptHeader, []string{transcriptStep, other}, [3]int{2, 0, 1}, 1},
		"another conversation":  {`{"cascadeId":"22222222-2222-4222-8222-222222222222","metadata":{}}`, nil, [3]int{0, 0, 0}, 2},
		"same steps, executors": {transcriptHeader, []string{transcriptStep}, [3]int{1, 0, 0}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Now()
			old := refusalNow
			refusalNow = func() time.Time { return now }
			t.Cleanup(func() { refusalNow = old })
			root, _ := oversizedFixture(t)
			d := newTranscriptDaemon(t, tc.header, tc.steps, tc.totals)
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)
			w.Tick()
			if got := d.envs.Load(); got != tc.fetches {
				t.Fatalf("first poll fetched %d envelopes, want %d", got, tc.fetches)
			}
			now = now.Add(captureRetryDelay)
			w.Tick()
			if !strings.Contains(logs.String(), "daemon trajectory totals differ from source") {
				t.Fatalf("fixture did not reach the totals mismatch: %s", logs.String())
			}
			if strings.Contains(logs.String(), "earlier copy") || refusalLines(&logs) != 2 {
				t.Fatalf("totals mismatch labelled or logged differently: %s", logs.String())
			}
		})
	}
}

func TestRepeatedPresentationMismatchBackoff(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, s, _ := completeFixture(t)
	current := completePayload("current")
	d := newPayloadDaemon(t, current)
	d.serve(current, completePayload("wrong presentation"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	for _, delay := range []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, time.Hour} {
		logs.Reset()
		before := d.calls.Load()
		w.Tick()
		attempted := d.calls.Load()
		if attempted == before || !strings.Contains(logs.String(), "retrying in "+delay.String()) {
			t.Fatalf("expected retry in %v: %s", delay, logs.String())
		}
		now = now.Add(delay - time.Second)
		w.Tick()
		if d.calls.Load() != attempted {
			t.Fatalf("retried before %v", delay)
		}
		now = now.Add(time.Second)
	}
	// A full-response mismatch at the same endpoint starts its own streak.
	d.serve(completePayload("stale"), completePayload("stale"))
	w.Tick()
	if delay := w.Held[s.PBPath].RetryAt.Sub(now); delay != 30*time.Second {
		t.Fatalf("new reason inherited delay %v", delay)
	}
	now = now.Add(30 * time.Second)
	d.serve(current, current)
	w.Tick()
	if _, held := w.Held[s.PBPath]; held || session.Completeness(s).State != "verified" {
		t.Fatalf("recovery failed: %s", logs.String())
	}
}

// A daemon that is catching up is retried every 30 seconds however often it
// answers wrong, and the transcript is saved soon after it answers right
// (agy-reader#qndv).
func TestMismatchThatCanPassKeepsShortRetry(t *testing.T) {
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	for _, tc := range []struct {
		name          string
		source        func(*testing.T) (string, discovery.Session)
		full, current []byte
	}{
		{"unknown field", func(t *testing.T) (string, discovery.Session) {
			root := t.TempDir()
			return root, unknownFieldSource(t, root)
		}, earlierCopyPayload(), completePayload("current")},
		{"unsupported projection", func(t *testing.T) (string, discovery.Session) {
			root, s, _ := unsupportedProjectionFixture(t)
			return root, s
		}, unsupportedProjectionPayload("first"), unsupportedProjectionPayload("first")},
		{"supported source", func(t *testing.T) (string, discovery.Session) {
			root, s, _ := completeFixture(t)
			return root, s
		}, completePayload("current"), completePayload("current")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, s := tc.source(t)
			d := newPayloadDaemon(t, earlierCopyPayload())
			d.serve(tc.full, earlierCopyPayload())
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)
			for try := 1; try <= 5; try++ {
				before := d.calls.Load()
				w.Tick()
				if d.calls.Load() == before {
					t.Fatalf("try %d was held: %s", try, logs.String())
				}
				if delay := w.Held[s.PBPath].RetryAt.Sub(now); delay != mismatchRetryDelay {
					t.Fatalf("try %d delayed %v: %s", try, delay, logs.String())
				}
				now = now.Add(mismatchRetryDelay)
			}
			d.serve(tc.current, tc.current)
			w.Tick()
			if _, err := os.Stat(s.SidecarPath); err != nil {
				t.Fatalf("transcript not saved after the daemon caught up: %v\n%s", err, logs.String())
			}
		})
	}
}

// Only a presentation the reader cannot derive earns a longer delay.
func TestOnlyPresentationMismatchLengthensDelay(t *testing.T) {
	_, s, _ := completeFixture(t)
	for reason, want := range map[string]time.Duration{
		completeness.PresentationDiffers:        time.Hour,
		completeness.PresentationStepsDiffer:    mismatchRetryDelay,
		completeness.PersistedRPCMismatch:       mismatchRetryDelay,
		"persisted source changed during fetch": mismatchRetryDelay,
	} {
		m := RefusalMemo{}
		var delay time.Duration
		for range mismatchDelays {
			delay = m.holdMismatch(s, "endpoint", reason, m.takeMismatch(s.PBPath))
		}
		if delay != want {
			t.Errorf("%s: delay %v after %d tries, want %v", reason, delay, len(mismatchDelays), want)
		}
	}
}

// One conversation is on a long mismatch hold when the daemon starts refusing
// another. The held one is still served, which shows the credential works, so
// the watch must not count the refusal toward its idle timeout
// (agy-reader#dgr8).
func TestLongMismatchHoldStillProvesCredential(t *testing.T) {
	for _, tc := range []struct {
		name               string
		full, presentation []byte
		delays             []time.Duration
	}{
		{"presentation differs", completePayload("current"), completePayload("wrong presentation"), mismatchDelays[:3]},
		{"earlier copy", earlierCopyPayload(), earlierCopyPayload(), staleCopyDelays[:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			now := time.Now()
			old := refusalNow
			refusalNow = func() time.Time { return now }
			t.Cleanup(func() { refusalNow = old })
			root, s, _ := completeFixture(t)
			d := newPayloadDaemon(t, completePayload("current"))
			d.serve(tc.full, tc.presentation)
			target, err := url.Parse(d.URL)
			if err != nil {
				t.Fatal(err)
			}
			forward := httputil.NewSingleHostReverseProxy(target)
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if bytes.Contains(body, []byte("denied")) {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				forward.ServeHTTP(w, r)
			}))
			t.Cleanup(front.Close)
			var logs bytes.Buffer
			w := heldWatcher(t, root, front.URL, &logs)
			w.Interval, w.IdleTimeout = time.Minute, 2*time.Minute
			for _, delay := range tc.delays {
				w.Tick()
				if got := w.Held[s.PBPath].RetryAt.Sub(now); got != delay {
					t.Fatalf("delay %v, want %v: %s", got, delay, logs.String())
				}
				if delay != mismatchDelays[2] {
					now = now.Add(delay)
				}
			}
			seedPB(t, root, "conversations", "denied", time.Now().Add(time.Minute))
			for poll := 1; poll <= 5; poll++ {
				now = now.Add(time.Minute)
				if w.Tick() {
					t.Fatalf("poll %d: watch went idle while the daemon accepts the credential\n%s", poll, logs.String())
				}
			}
			if got := w.Held[s.PBPath].MismatchAttempt; got != 3 {
				t.Fatalf("credential checks moved the retry delay to step %d\n%s", got, logs.String())
			}
			if !strings.Contains(logs.String(), "refuses only this one") {
				t.Fatalf("refusal not judged to be about one conversation\n%s", logs.String())
			}
			if w.AuthBlocked || w.ConsecutiveFailures != 0 {
				t.Fatalf("blocked=%v failures=%d\n%s", w.AuthBlocked, w.ConsecutiveFailures, logs.String())
			}
		})
	}
}

// emptyWALChurn returns the two halves of what a daemon leaves beside path when
// it opens the database and closes it again: an empty -wal with a new -shm, and
// neither.
func emptyWALChurn(t *testing.T, path string) (write func(seededSalt bool, salt2 uint32), remove func()) {
	t.Helper()
	walPath, shmPath := path+"-wal", path+"-shm"
	write = func(seededSalt bool, salt2 uint32) {
		t.Helper()
		if err := os.WriteFile(walPath, nil, 0600); err != nil {
			t.Fatal(err)
		}
		h := make([]byte, 48)
		// iVersion = 3007000 (little-endian), isInit = 1
		h[0], h[1], h[2], h[3] = 0x18, 0xe2, 0x2d, 0x00
		h[12] = 1
		if seededSalt {
			h[35] = 1
			h[36] = byte(salt2)
			h[37] = byte(salt2 >> 8)
			h[38] = byte(salt2 >> 16)
			h[39] = byte(salt2 >> 24)
		}
		var s1, s2 uint32
		for i := 0; i < 40; i += 8 {
			w0 := uint32(h[i]) | uint32(h[i+1])<<8 | uint32(h[i+2])<<16 | uint32(h[i+3])<<24
			w1 := uint32(h[i+4]) | uint32(h[i+5])<<8 | uint32(h[i+6])<<16 | uint32(h[i+7])<<24
			s1 += w0 + s2
			s2 += w1 + s1
		}
		h[40], h[41], h[42], h[43] = byte(s1), byte(s1>>8), byte(s1>>16), byte(s1>>24)
		h[44], h[45], h[46], h[47] = byte(s2), byte(s2>>8), byte(s2>>16), byte(s2>>24)
		shm := append(append([]byte{}, h...), h...)
		if err := os.WriteFile(shmPath, shm, 0600); err != nil {
			t.Fatal(err)
		}
	}
	remove = func() {
		t.Helper()
		for _, p := range []string{walPath, shmPath} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	return write, remove
}

// When the daemon opens a WAL-mode database during a refused fetch, SQLite
// creates an empty -wal and a freshly initialized -shm (often with seeded
// salts and zero frames) and unlinks them later when the daemon closes the
// connection. That empty-WAL churn must not wipe the PresentationDiffers
// backoff streak back to 30s on every pass.
func TestPresentationMismatchBacksOffAcrossEmptyWALChurn(t *testing.T) {
	isolateTestHome(t)
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })

	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	d.serve(completePayload("current"), completePayload("wrong presentation"))

	walPath := s.PBPath + "-wal"
	writeEmptyWAL, removeWAL := emptyWALChurn(t, s.PBPath)

	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	for i, wantDelay := range mismatchDelays {
		// Daemon creates empty WAL + shm during the fetch (first zero-salt, then seeded-salt).
		writeEmptyWAL(i > 0, uint32(0x1000+i))
		w.Tick()
		gotDelay := w.Held[s.PBPath].RetryAt.Sub(now)
		if gotDelay != wantDelay {
			t.Fatalf("attempt %d: delay %v, want %v\n%s", i+1, gotDelay, wantDelay, logs.String())
		}
		// Daemon evicts/closes DB between ticks, unlinking empty -wal/-shm.
		removeWAL()
		// Mid-hold tick must stay skipped even though -wal/-shm disappeared.
		beforeCalls := d.calls.Load()
		now = now.Add(wantDelay / 2)
		w.Tick()
		if d.calls.Load() != beforeCalls {
			t.Fatalf("attempt %d: empty WAL removal released hold early at %v/%v\n%s", i+1, wantDelay/2, wantDelay, logs.String())
		}
		now = now.Add(wantDelay - wantDelay/2)
	}
	// Writing real WAL content must still release the hold immediately.
	if err := os.WriteFile(walPath, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	beforeCalls := d.calls.Load()
	w.Tick()
	if d.calls.Load() == beforeCalls {
		t.Fatalf("non-empty WAL write did not release hold\n%s", logs.String())
	}
}

// An index left without its WAL, and that cannot be trusted, must not stop a
// mismatch from being held or its delay from growing.
func TestPresentationMismatchBacksOffWithUntrustedIndex(t *testing.T) {
	_, s, _ := completeFixture(t)
	if err := os.WriteFile(s.PBPath+"-shm", make([]byte, 32768), 0600); err != nil {
		t.Fatal(err)
	}
	m := RefusalMemo{}
	for i, want := range mismatchDelays {
		if delay := m.holdMismatch(s, "endpoint", completeness.PresentationDiffers, m.takeMismatch(s.PBPath)); delay != want {
			t.Fatalf("attempt %d: delay %v, want %v", i+1, delay, want)
		}
		if !m.Holds(s, "endpoint") {
			t.Fatalf("attempt %d: not held", i+1)
		}
	}
}
