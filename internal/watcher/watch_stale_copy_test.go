package watcher

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

// refusalClock starts the hold clock at the current time and returns how to
// move it forward.
func refusalClock(t *testing.T) (advance func(time.Duration), now func() time.Time) {
	t.Helper()
	at := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return at }
	t.Cleanup(func() { refusalNow = old })
	return func(d time.Duration) { at = at.Add(d) }, func() time.Time { return at }
}

// climbStaleCopy polls w until the early copy of path waits out the longest
// delay.
func climbStaleCopy(t *testing.T, w *Watcher, path string, advance func(time.Duration)) {
	t.Helper()
	for i, want := range staleCopyDelays {
		w.Tick()
		held := w.Held[path]
		if got := held.RetryAt.Sub(refusalNow()); !held.StaleCopyLogged || got != want {
			t.Fatalf("try %d waits %v, want %v (hold %+v)", i+1, got, want, held)
		}
		if i < len(staleCopyDelays)-1 {
			advance(want)
		}
	}
}

// Every change that ends the short hold of an early copy ends the longest one
// too, and the next refusal waits the shortest delay again.
func TestStaleCopyWaitEndsOnChanges(t *testing.T) {
	for _, kind := range []string{"source", "sidecar", "endpoint", "profile"} {
		t.Run(kind, func(t *testing.T) {
			advance, now := refusalClock(t)
			root, s, db := completeFixture(t)
			d := newPayloadDaemon(t, earlierCopyPayload())
			w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
			climbStaleCopy(t, w, s.PBPath, advance)
			before := d.calls.Load()
			switch kind {
			case "source":
				replaceStep(t, db, completePayload("changed"))
			case "sidecar":
				if err := os.WriteFile(s.SidecarPath, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "endpoint":
				d = newPayloadDaemon(t, earlierCopyPayload())
				w.BaseURL, w.Client.BaseURL = d.URL, d.URL
				before = 0
			case "profile":
				held := w.Held[s.PBPath]
				held.Profile = "old-profile"
				w.Held[s.PBPath] = held
			}
			w.Tick()
			if d.calls.Load() == before {
				t.Fatal("the change did not release the hold")
			}
			if got := w.Held[s.PBPath].RetryAt.Sub(now()); got != mismatchRetryDelay {
				t.Fatalf("the wait after the change is %v, want %v", got, mismatchRetryDelay)
			}
		})
	}
}

// Only the same early copy lengthens the wait. One with more steps is a daemon
// catching up, and any other failure in between ends the streak.
func TestStaleCopyWaitGrowsOnlyForTheSameCopy(t *testing.T) {
	_, s, _ := completeFixture(t)
	copyOf := func(steps int) error {
		return &session.CompletenessError{
			Result:    completeness.Result{State: completeness.Incomplete, Reason: completeness.StaleDaemonCopy},
			CopySteps: steps,
		}
	}
	m := RefusalMemo{}
	try := func(steps int) (time.Duration, bool) {
		logged := m.HoldStaleCopy(s, "endpoint", copyOf(steps), m.takeMismatch(s.PBPath), false)
		return m[s.PBPath].RetryAt.Sub(m[s.PBPath].TriedAt), logged
	}
	for i, want := range append(staleCopyDelays[:], staleCopyDelays[len(staleCopyDelays)-1]) {
		if got, logged := try(1); got != want || logged != (i == 0) {
			t.Fatalf("try %d waits %v (logged %v), want %v", i+1, got, logged, want)
		}
	}
	if got, logged := try(2); got != mismatchRetryDelay || logged {
		t.Fatalf("a longer copy waits %v (logged %v), want %v", got, logged, mismatchRetryDelay)
	}
	if got, _ := try(2); got != staleCopyDelays[1] {
		t.Fatalf("the repeated longer copy waits %v, want %v", got, staleCopyDelays[1])
	}
	// A try that fails some other way, such as a dropped connection, records
	// no hold.
	m.takeMismatch(s.PBPath)
	if m.Holds(s, "endpoint") {
		t.Fatal("a try without the early copy left it held")
	}
	if got, logged := try(2); got != mismatchRetryDelay || logged {
		t.Fatalf("the copy after another failure waits %v (logged %v), want %v", got, logged, mismatchRetryDelay)
	}
	// A transcript keeps its own delay, neither shorter nor longer.
	transcript := &session.StaleTranscriptError{Err: daemon.ErrRecovery}
	for range 4 {
		m.HoldStaleCopy(s, "endpoint", transcript, m.takeMismatch(s.PBPath), false)
		if got := m[s.PBPath].RetryAt.Sub(m[s.PBPath].TriedAt); got != captureRetryDelay {
			t.Fatalf("an early transcript copy waits %v, want %v", got, captureRetryDelay)
		}
	}
}

func TestStaleCopyWaitGrowsAcrossEmptyWALChurn(t *testing.T) {
	advance, now := refusalClock(t)
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, earlierCopyPayload())
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	write, remove := emptyWALChurn(t, s.PBPath)
	for i, want := range staleCopyDelays {
		write(i > 0, uint32(0x1000+i))
		w.Tick()
		if got := w.Held[s.PBPath].RetryAt.Sub(now()); got != want {
			t.Fatalf("try %d waits %v, want %v\n%s", i+1, got, want, logs.String())
		}
		remove()
		before := d.calls.Load()
		advance(want / 2)
		w.Tick()
		if d.calls.Load() != before {
			t.Fatalf("removing the empty WAL released the %v hold\n%s", want, logs.String())
		}
		advance(want - want/2)
	}
	if refusalLines(&logs) != 1 {
		t.Fatalf("the same early copy was logged again:\n%s", logs.String())
	}
}

// A poll that postpones reading the source asks no daemon, so it must not send
// the wait back to its shortest delay.
func TestDeferredCheckKeepsStaleCopyWait(t *testing.T) {
	advance, now := refusalClock(t)
	root, s, db := completeFixture(t)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// A current sidecar that no longer matches makes each check read the source.
	seed := newPayloadDaemon(t, completePayload("current"))
	heldWatcher(t, root, seed.URL, new(bytes.Buffer)).Tick()
	saved, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SidecarPath, bytes.Replace(saved, []byte(`"current"`), []byte(`"altered"`), 1), 0600); err != nil {
		t.Fatal(err)
	}
	d := newPayloadDaemon(t, earlierCopyPayload())
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	settled := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return settled })
	w.Tick()
	advance(staleCopyDelays[0])
	w.Verification.SetNow(time.Now) // too soon after the last write to read
	before := d.calls.Load()
	w.Tick()
	if _, _, _, deferred := w.Verification.DetailedStats(); deferred != 1 || d.calls.Load() != before {
		t.Fatalf("the check was not postponed (%d deferred)\n%s", deferred, logs.String())
	}
	w.Verification.SetNow(func() time.Time { return settled })
	w.Tick()
	if got := w.Held[s.PBPath].RetryAt.Sub(now()); d.calls.Load() == before || got != staleCopyDelays[1] {
		t.Fatalf("the try after a postponed check waits %v, want %v\n%s", got, staleCopyDelays[1], logs.String())
	}
}

// A standalone session that opens while an early copy waits may hold the full
// copy, and may close long before the wait ends (agy-reader#fzpd).
func TestNewDaemonEndsStaleCopyWait(t *testing.T) {
	isolateTestHome(t)
	for _, tc := range []struct {
		name   string
		copy   []byte
		synced bool
	}{
		{"full copy", completePayload("current"), true},
		{"same early copy", earlierCopyPayload(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			advance, now := refusalClock(t)
			root, s, _ := completeFixture(t)
			d := newPayloadDaemon(t, earlierCopyPayload())
			advertiseCLIDaemon(t, root, d.URL)
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)
			w.UrlPinned = false
			climbStaleCopy(t, w, s.PBPath, advance)
			before := d.calls.Load()
			advance(mismatchRetryDelay)
			w.Tick()
			if d.calls.Load() != before {
				t.Fatalf("a daemon already known ended the wait\n%s", logs.String())
			}
			standalone := newPayloadDaemon(t, tc.copy)
			advertiseCLIDaemon(t, root, standalone.URL)
			advance(mismatchRetryDelay)
			w.Tick()
			if standalone.calls.Load() == 0 {
				t.Fatalf("the new daemon was not asked while the early copy waited\n%s", logs.String())
			}
			if synced := session.Completeness(s).State == completeness.Verified; synced != tc.synced {
				t.Fatalf("synced = %v, want %v\n%s", synced, tc.synced, logs.String())
			}
			if tc.synced {
				return
			}
			if got := w.Held[s.PBPath].RetryAt.Sub(now()); got != mismatchRetryDelay {
				t.Fatalf("the wait with a new daemon is %v, want %v", got, mismatchRetryDelay)
			}
			if refusalLines(&logs) != 1 {
				t.Fatalf("the same early copy was logged again:\n%s", logs.String())
			}
		})
	}
}

// A daemon that stopped and came back at the same address has loaded the
// conversation again, so the wait for its old copy does not apply.
func TestReturnedDaemonEndsStaleCopyWait(t *testing.T) {
	advance, _ := refusalClock(t)
	root, s, _ := completeFixture(t)
	serve := func(l net.Listener, payload []byte) *httptest.Server {
		srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
				_, _ = io.WriteString(w, `{}`)
				return
			}
			_, _ = io.WriteString(w, `{"trajectory":`+string(payload)+`}`)
		})}}
		srv.Start()
		return srv
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	early := serve(listener, earlierCopyPayload())
	t.Cleanup(early.Close)
	var logs bytes.Buffer
	w := heldWatcher(t, root, early.URL, &logs)
	climbStaleCopy(t, w, s.PBPath, advance)
	early.Close()
	advance(mismatchRetryDelay)
	w.Tick()
	if w.ConsecutiveFailures == 0 {
		t.Fatalf("the stopped daemon was not noticed\n%s", logs.String())
	}
	listener, err = net.Listen("tcp", address)
	if err != nil {
		t.Skipf("the address was taken meanwhile: %v", err)
	}
	t.Cleanup(serve(listener, completePayload("current")).Close)
	advance(mismatchRetryDelay)
	w.Tick()
	if r := session.Completeness(s); r.State != completeness.Verified {
		t.Fatalf("the returned daemon was not asked: %+v\n%s", r, logs.String())
	}
}
