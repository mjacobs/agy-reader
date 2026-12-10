package watcher

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

// manualDeadline is a check deadline that expires when the test says so, in
// place of five seconds of real time.
type manualDeadline struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newManualDeadline() *manualDeadline {
	return &manualDeadline{Context: context.Background(), done: make(chan struct{})}
}

func (d *manualDeadline) Done() <-chan struct{} { return d.done }

func (d *manualDeadline) Err() error {
	select {
	case <-d.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (d *manualDeadline) expire() { d.once.Do(func() { close(d.done) }) }

// slowCopyOf makes every private copy of path finish after its check's
// deadline, as a 5.1 s copy would with the real five-second deadline. Each
// hook in also runs after every private copy, of any path.
func slowCopyOf(t *testing.T, w *Watcher, path string, also ...func(string)) (copies *atomic.Int64) {
	t.Helper()
	return slowCopiesOf(t, w, []string{path}, also...)
}

// slowCopiesOf is slowCopyOf for every path in paths.
func slowCopiesOf(t *testing.T, w *Watcher, paths []string, also ...func(string)) (copies *atomic.Int64) {
	t.Helper()
	var mu sync.Mutex
	var current *manualDeadline
	restore := session.SetCheckContext(func() (context.Context, context.CancelFunc) {
		d := newManualDeadline()
		mu.Lock()
		current = d
		mu.Unlock()
		return d, func() {}
	})
	t.Cleanup(restore)
	copies = new(atomic.Int64)
	w.Verification.SetPrivateReadHooks(nil, func(p string) {
		for _, hook := range also {
			hook(p)
		}
		if !slices.Contains(paths, p) {
			return
		}
		copies.Add(1)
		mu.Lock()
		current.expire()
		mu.Unlock()
	})
	return copies
}

const deniedID = "22222222-2222-4222-8222-222222222222"

// slowDaemon serves completeID, refuses deniedID with 403, and counts each
// request by the conversation it names.
type slowDaemon struct {
	URL              string
	served, refusals atomic.Int64
}

func newSlowDaemon(t *testing.T, text string) *slowDaemon {
	t.Helper()
	d := &slowDaemon{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), deniedID) {
			d.refusals.Add(1)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		d.served.Add(1)
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, completePayload(text))
	}))
	t.Cleanup(srv.Close)
	d.URL = srv.URL
	return d
}

func slowWatcher(t *testing.T, root, url string, logs *bytes.Buffer) *Watcher {
	t.Helper()
	w := heldWatcher(t, root, url, logs)
	w.IdleTimeout = 2 * w.Interval
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	return w
}

func sidecarIdentity(t *testing.T, path string) (uint64, time.Time) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino, info.ModTime()
}

// Case (a), agy-reader#3xjr. Main: the copy outlasts the deadline, the decode
// returns the expired deadline, the check reports stale and the watcher
// fetches and rewrites the current transcript. Tip: the decode gets its own
// deadline, the check finds it current, and nothing is fetched or written.
func TestSlowCheckOfCurrentConversationSendsNoFetch(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	copies := slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	w.Tick()

	if copies.Load() != 1 {
		t.Fatalf("private copies = %d, want 1 (the slow check did not run)", copies.Load())
	}
	if got := d.served.Load(); got != 0 {
		t.Fatalf("daemon requests = %d, want 0 for a current conversation; logs:\n%s", got, logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatalf("sidecar rewritten: inode %d -> %d, mtime %v -> %v", inode, gotInode, mtime, gotMtime)
	}
	if !strings.Contains(logs.String(), "0 synced, 0 skipped, 1 up-to-date, 0 failed") {
		t.Fatalf("poll did not report the conversation up to date; logs:\n%s", logs)
	}
	if _, ok := w.slowCurrent[s.PBPath]; !ok {
		t.Fatal("slow current conversation was not remembered as slow-current")
	}
}

// Case (b). Main and tip: a stale conversation whose check is slow is still
// fetched and synced in the same poll.
func TestSlowCheckOfStaleConversationFetchesInSamePoll(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	if err := os.Remove(s.SidecarPath); err != nil {
		t.Fatal(err)
	}
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	copies := slowCopyOf(t, w, s.PBPath)

	w.Tick()

	if copies.Load() != 1 {
		t.Fatalf("private copies = %d, want 1", copies.Load())
	}
	if !strings.Contains(logs.String(), "1 synced") {
		t.Fatalf("stale conversation was not synced in the same poll; logs:\n%s", logs)
	}
	if _, err := cache.Read(s.SidecarPath); err != nil {
		t.Fatalf("sidecar not written: %v", err)
	}
	if _, ok := w.slowCurrent[s.PBPath]; ok {
		t.Fatal("stale conversation remembered as slow-current")
	}
}

// Case (a) liveness, the December 9 replay (fleet-3xjr): a slow current
// conversation beside one the daemon refuses with 403, idle timeout two
// intervals. Main fetched the slow conversation in every poll, which showed
// the credential works, and never expired. Without that fetch (option 3) the
// 403 counts and the root expires on poll 2. Tip (option 2): the fetch is sent
// only in a poll that would otherwise count, nothing is rewritten, and the
// root does not expire over four polls.
func TestSlowCurrentBesideForbiddenNeverExitsBeforeMain(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	deniedPath := filepath.Join(root, "conversations", deniedID+".db")
	db := testfixture.Source(t, deniedPath, []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"x"}}]}`, deniedID)))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	for poll := 1; poll <= 4; poll++ {
		if w.Tick() || w.IdleExpired {
			t.Fatalf("root expired on poll %d; main never expires on this input; logs:\n%s", poll, logs)
		}
	}
	if d.refusals.Load() == 0 {
		t.Fatalf("denied conversation was never fetched; logs:\n%s", logs)
	}
	if d.served.Load() == 0 {
		t.Fatalf("no fetch of the slow-current conversation supplied credential evidence; logs:\n%s", logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatalf("liveness fetch rewrote the sidecar: inode %d -> %d, mtime %v -> %v", inode, gotInode, mtime, gotMtime)
	}
	if strings.Contains(logs.String(), "synced "+completeID) {
		t.Fatalf("current conversation was synced; logs:\n%s", logs)
	}
}

// A served conversation clears nothing it was not asked about: with no refusal
// and no rejection carried in, a slow-current conversation gets no fetch.
func TestSlowCurrentWithoutRefusalSendsNoFetch(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	for poll := 1; poll <= 3; poll++ {
		w.Tick()
	}
	if got := d.served.Load(); got != 0 {
		t.Fatalf("daemon requests = %d, want 0; logs:\n%s", got, logs)
	}
	if _, ok := w.slowCurrent[s.PBPath]; !ok {
		t.Fatal("reused check dropped the slow-current state")
	}
}

// Case (b) in a read-only conversations folder. Main and tip: the slow check
// still finds the conversation stale from the private copy, and the fetch
// fails locally in the same poll, before any request, as main's does.
func TestSlowCheckOfStaleReadOnlyConversation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root, s, _ := walFixtureWithSidecar(t, "current")
	if err := os.Remove(s.SidecarPath); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.PBPath)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	copies := slowCopyOf(t, w, s.PBPath)

	w.Tick()

	if copies.Load() != 1 {
		t.Fatalf("private copies = %d, want 1", copies.Load())
	}
	if !strings.Contains(logs.String(), "0 synced, 1 skipped, 0 up-to-date, 1 failed (verification: 0 reused, 1 checked (1 private, 0 deferred))") ||
		!strings.Contains(logs.String(), "readonly database") {
		t.Fatalf("stale read-only conversation was not found stale and tried in the same poll; logs:\n%s", logs)
	}
	if got := d.served.Load(); got != 0 {
		t.Fatalf("daemon requests = %d, want 0: the fetch fails locally first", got)
	}
	if _, err := os.Stat(s.SidecarPath); !os.IsNotExist(err) {
		t.Fatalf("sidecar written in a read-only folder: %v", err)
	}
}

// A rejection carried into a poll: main fetched the slow conversation, was
// served and cleared the rejection. Tip sends the same fetch, clears it, and
// rewrites nothing.
func TestSlowCurrentClearsCarriedRejection(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	w.Tick()
	if d.served.Load() != 0 {
		t.Fatalf("unblocked poll fetched the current conversation; logs:\n%s", logs)
	}
	inode, mtime := sidecarIdentity(t, s.SidecarPath)
	w.AuthBlocked = true
	w.ConsecutiveFailures = 1

	w.Tick()

	if d.served.Load() == 0 {
		t.Fatalf("carried rejection did not send main's fetch; logs:\n%s", logs)
	}
	if w.AuthBlocked || w.ConsecutiveFailures != 0 || w.IdleTicks != 0 {
		t.Fatalf("served fetch did not clear the rejection: blocked=%v failures=%d idle=%d; logs:\n%s", w.AuthBlocked, w.ConsecutiveFailures, w.IdleTicks, logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatal("liveness fetch rewrote the sidecar")
	}
}

// addDenied adds the conversation slowDaemon refuses with 403, with no
// transcript, last modified at mtime.
func addDenied(t *testing.T, root string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(root, "conversations", deniedID+".db")
	db := testfixture.Source(t, path, []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"x"}}]}`, deniedID)))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

// expectNoExpiry runs polls and fails on the first that expires the root.
func expectNoExpiry(t *testing.T, w *Watcher, polls int, logs *bytes.Buffer) {
	t.Helper()
	for poll := 1; poll <= polls; poll++ {
		if w.Tick() || w.IdleExpired {
			t.Fatalf("root expired on poll %d; main never expires on this input; logs:\n%s", poll, logs)
		}
	}
}

// Verifier F1 (round 1). A held conversation whose digest read is slow. Main
// reads the digest under one five-second deadline, so the slow read fails, the
// hold is dropped, and the conversation is checked (stale on main) and fetched,
// which keeps the poll out of the idle streak beside a 403. Round 1 decoded the
// digest read under a fresh deadline too: the hold stayed, nothing showed the
// daemon served this credential, and the 403 expired the root on poll 2. Tip:
// the digest read keeps main's deadline and drops the hold; the check then
// finds the conversation slow-current and the liveness fetch confirms it.
func TestSlowHeldConversationLosesItsHoldAsOnMain(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now())
	snap, _, err := vcache.ReadSnapshot(t.Context(), s.PBPath, time.Now().Add(vcache.SettleWindow+time.Second), vcache.PrivateSnapshotMax)
	if err != nil {
		t.Fatal(err)
	}
	d := newSlowDaemon(t, "current")
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	w.Held = RefusalMemo{}
	w.Held.Hold(s, d.URL, snap.Digest)
	slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	expectNoExpiry(t, w, 4, logs)

	if _, ok := w.Held[s.PBPath]; ok {
		t.Fatalf("slow digest read kept the hold; main drops it; logs:\n%s", logs)
	}
	if d.served.Load() == 0 {
		t.Fatalf("held conversation was never fetched after its hold dropped; logs:\n%s", logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatal("current conversation's sidecar was rewritten")
	}
}

// agy-reader#2w4d. A slow current conversation checked once, then watch
// restarts on the same boot with the same verification cache, and a 403
// conversation appears. Main never cached a slow check (it was stale), so the
// restarted watcher checked and fetched it again and never expired. Round 1
// cached the slow verdict, reused it after the restart without knowing it was
// slow, sent no liveness fetch, and expired the root on poll 2. Tip: a slow
// verdict is not cached, so the restarted watcher rechecks it.
func TestSlowCurrentAfterRestartStillConfirmsTheDaemon(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	d := newSlowDaemon(t, "current")
	cacheDir := t.TempDir()
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	open := func(logs *bytes.Buffer) *Watcher {
		w := slowWatcher(t, root, d.URL, logs)
		w.Verification = vcache.Open(root, cacheDir, "test-boot")
		w.Verification.SetNow(func() time.Time { return now })
		slowCopyOf(t, w, s.PBPath)
		return w
	}
	first := new(bytes.Buffer)
	open(first).Tick()
	if d.served.Load() != 0 {
		t.Fatalf("first watcher fetched the current conversation; logs:\n%s", first)
	}

	addDenied(t, root, time.Now())
	logs := new(bytes.Buffer)
	w := open(logs)
	expectNoExpiry(t, w, 4, logs)

	if d.served.Load() == 0 {
		t.Fatalf("restarted watcher never confirmed the daemon with the slow conversation; logs:\n%s", logs)
	}
	if strings.Contains(logs.String(), "1 reused") {
		t.Fatalf("restarted watcher reused a slow verdict; logs:\n%s", logs)
	}
}

// agy-reader#adjy. Through a forward proxy that serves fetches but blocks the
// listing, a slow current conversation beside a 403 one. Main fetched (and
// synced) the slow conversation every poll, so no poll counted. Round 1 sent
// the liveness fetch only for a pending refusal: once the 403 was known to be
// specific to its conversation, nothing showed contact, the blocked listing
// failed, and the root expired on poll 3. Tip: a poll without contact whose
// daemon check fails also sends the liveness fetch.
func TestSlowCurrentThroughProxyWithBlockedListingNeverExitsBeforeMain(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now())
	var served, listings atomic.Int64
	client := proxiedClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			listings.Add(1)
			http.Error(w, "blocked by proxy", http.StatusForbidden)
		case strings.Contains(string(body), deniedID):
			http.Error(w, "forbidden", http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			served.Add(1)
			_, _ = io.WriteString(w, `{}`)
		default:
			served.Add(1)
			fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("current"))
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, client.BaseURL, logs)
	w.Client = client
	slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	expectNoExpiry(t, w, 5, logs)

	if served.Load() == 0 {
		t.Fatalf("slow conversation was never fetched; logs:\n%s", logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatal("liveness fetch rewrote the sidecar")
	}
}

// agy-reader#4616. Unpinned shared CLI server that refuses a new conversation
// with 401 and fails the slow current one with 500; a standalone session
// serves the slow one. Main fetched it through the standalone session and
// synced it, so no poll counted, though the rejection stayed the shared
// server's. Round 1 dropped that standalone success and expired the root on
// poll 2. Tip: a liveness fetch served in full by any daemon keeps the poll
// out of the idle streak, as main's sync did; the rejection still stands.
func TestSlowCurrentServedByStandaloneSessionNeverExitsBeforeMain(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now())
	shared := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == deniedID {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	t.Cleanup(shared.Close)
	standalone := newPayloadDaemon(t, completePayload("current"))
	advertiseCLIDaemon(t, root, standalone.URL)
	withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: "shared-secret", Shared: true})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, shared.URL, logs)
	w.UrlPinned = false
	w.Client = &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true}
	slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	expectNoExpiry(t, w, 4, logs)

	if standalone.calls.Load() == 0 {
		t.Fatalf("standalone session was never asked; logs:\n%s", logs)
	}
	if !w.AuthBlocked {
		t.Fatalf("the shared server's rejection was cleared by another daemon's reply; logs:\n%s", logs)
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatal("liveness fetch rewrote the sidecar")
	}
}

// A slow current conversation listed before one whose fetch finds the daemon
// down (an answer quoting a refused connection, and a failed listing). Main
// fetched and synced the slow conversation first, so that poll did not count
// toward idle, though the failure streak grew. Without the liveness fetch at
// that point the poll counts and the root expires on poll 2. Tip: the slow
// conversations main had already fetched are sent first, and the poll does not
// count; the streak still grows as on main.
func TestSlowCurrentBeforeDaemonDownCountsAsMain(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now().Add(-time.Hour))
	var served atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			http.Error(w, "listing failed", http.StatusInternalServerError)
		case strings.Contains(string(body), deniedID):
			http.Error(w, "dial tcp 127.0.0.1:9: connect: connection refused", http.StatusBadGateway)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			served.Add(1)
			_, _ = io.WriteString(w, `{}`)
		default:
			served.Add(1)
			fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("current"))
		}
	}))
	t.Cleanup(srv.Close)
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, srv.URL, logs)
	slowCopyOf(t, w, s.PBPath)

	expectNoExpiry(t, w, 4, logs)

	if !strings.Contains(logs.String(), "daemon unreachable") {
		t.Fatalf("the second conversation did not find the daemon down; logs:\n%s", logs)
	}
	if served.Load() == 0 || w.ConsecutiveFailures == 0 {
		t.Fatalf("served=%d failures=%d: want the slow conversation fetched and the streak kept as main; logs:\n%s", served.Load(), w.ConsecutiveFailures, logs)
	}
}
