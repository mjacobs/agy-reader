package watcher

import (
	"bytes"
	"encoding/json"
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

	"github.com/mjacobs/agy-reader/internal/completeness"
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
		!strings.Contains(logs.String(), "retrying every 30s without logging again") {
		t.Fatalf("earlier copy not refused by name: %s", logs.String())
	}
	now = now.Add(mismatchRetryDelay - time.Second)
	w.Tick()
	if got := d.calls.Load(); got != first {
		t.Fatalf("earlier copy fetched again before its deadline: %d -> %d", first, got)
	}
	for range 3 {
		before := d.calls.Load()
		now = now.Add(mismatchRetryDelay)
		w.Tick()
		if d.calls.Load() == before {
			t.Fatal("earlier copy not asked for again after the mismatch delay")
		}
	}
	if refusalLines(&logs) != 1 {
		t.Fatalf("the same earlier copy was logged again: %s", logs.String())
	}
	if _, err := os.Stat(s.SidecarPath); !os.IsNotExist(err) {
		t.Fatalf("earlier copy wrote a sidecar: %v", err)
	}
	d.serve(completePayload("current"), completePayload("current"))
	now = now.Add(mismatchRetryDelay)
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
	isolateTestHome(t)
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	d.serve(completePayload("current"), completePayload("wrong presentation"))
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
	for _, delay := range mismatchDelays[:3] {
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
}
