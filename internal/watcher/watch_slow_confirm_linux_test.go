package watcher

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

const thirdID = "33333333-3333-4333-8333-333333333333"

// quotedRefusal is a daemon answer that quotes a refused connection, as a
// language server answers when its own backend is unreachable.
const quotedRefusal = "dial tcp 127.0.0.1:9: connect: connection refused"

// addWALConversation adds a settled WAL database for id with no transcript,
// last modified at mtime.
func addWALConversation(t *testing.T, root, id string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(root, "conversations", id+".db")
	db := testfixture.Source(t, path, payloadFor(id, "x"))
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

// addWALWithSidecar adds a settled WAL database for id with a verified,
// current transcript; the source is last modified at mtime.
func addWALWithSidecar(t *testing.T, root, id string, mtime time.Time) discovery.Session {
	t.Helper()
	dbPath := filepath.Join(root, "conversations", id+".db")
	sidecarPath := strings.TrimSuffix(dbPath, ".db") + ".trajectory.json"
	raw := payloadFor(id, "x")
	db := testfixture.Source(t, dbPath, raw)
	snap, err := completeness.ReadSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses: %+v", res)
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dbPath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: dbPath, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	return mkSession(id, dbPath, sidecarPath, mtime)
}

// routedDaemon answers each request with reply(id, rpc), where rpc is the
// last path element, and counts requests per conversation id.
type routedDaemon struct {
	URL   string
	calls map[string]*atomic.Int64
}

func newRoutedDaemon(t *testing.T, reply func(id, rpc string) (int, string)) *routedDaemon {
	t.Helper()
	d := &routedDaemon{calls: map[string]*atomic.Int64{}}
	for _, id := range []string{completeID, secondID, thirdID, ""} {
		d.calls[id] = new(atomic.Int64)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := requestID(r)
		if c, ok := d.calls[id]; ok {
			c.Add(1)
		}
		rpc := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		status, body := reply(id, rpc)
		if status != http.StatusOK {
			http.Error(w, body, status)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	d.URL = srv.URL
	return d
}

func (d *routedDaemon) count(id string) int64 { return d.calls[id].Load() }

// serve is a daemon's full reply for a conversation whose transcript is
// payload.
func serve(rpc string, payload []byte) (int, string) {
	if rpc == "LoadTrajectory" {
		return http.StatusOK, `{}`
	}
	return http.StatusOK, fmt.Sprintf(`{"trajectory":%s}`, payload)
}

// countingVerifier is an isolated verifier that appends a line to a file at
// each launch and then runs script. It returns the launch count reader.
func countingVerifier(t *testing.T, script string) (*copyVerifier, func() int) {
	t.Helper()
	launches := filepath.Join(t.TempDir(), "launches")
	v := shellVerifier(t, `echo x >>'`+launches+`'; `+script)
	return v, func() int {
		b, err := os.ReadFile(launches)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Count(b, []byte("\n"))
	}
}

// readyScript is the helper script of an isolated agy daemon at url.
func readyScript(t *testing.T, url string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return `printf '{"Port":` + port + `,"Token":"isolated"}\n'; cat >/dev/null`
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

// agy-reader#8fdn. A pinned direct daemon stopped before the first poll, and
// the only conversation is current with a slow check. Before grsx (efa7bf8)
// the check found it stale, the fetch got a refused connection, and the root
// expired on poll 2. On b7a1069 the confirmation fetch counted the refused
// dial as contact with the daemon, cleared the failure streak, and the root
// never expired. A refused connection is no contact, as on the ordinary path.
func TestSlowCurrentWithStoppedPinnedDaemonExpires(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, url, logs)
	slowCopyOf(t, w, s.PBPath)

	if got := expiryPoll(w, 6, nil); got != 2 {
		t.Fatalf("root expired on poll %d (0 = never in 6), want 2 as before grsx: failures=%d idle=%d; logs:\n%s", got, w.ConsecutiveFailures, w.IdleTicks, logs)
	}
}

// agy-reader#dxp3. The isolated-verifier setup of TestPollThatSyncsKeepsWatchRunning
// with a slow current conversation A: the live daemon answers A with an empty
// trajectory and refuses B with 401; the isolated verifier serves A. Before
// grsx the watcher verified and synced A through the isolated daemon every
// poll and never expired. On b7a1069 the confirmation fetch only logged A's
// mismatch, never launched the verifier, and the root expired on poll 2. The
// mismatch now goes to the verifier, at most once per poll, and nothing is
// rewritten.
func TestSlowCurrentServedByIsolatedVerifierKeepsWatchRunning(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now().Add(-2*time.Hour))
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == deniedID {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(live.Close)
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	var launches func() int
	w.verifier, launches = countingVerifier(t, readyScript(t, isolated.URL))
	slowCopyOf(t, w, s.PBPath)
	inode, mtime := sidecarIdentity(t, s.SidecarPath)

	const polls = 4
	expectNoExpiry(t, w, polls, logs)

	if isolated.calls.Load() == 0 {
		t.Fatalf("isolated verifier never served the slow current conversation; logs:\n%s", logs)
	}
	if got := launches(); got > polls {
		t.Fatalf("isolated verifier launched %d times in %d polls, want at most one per poll; logs:\n%s", got, polls, logs)
	}
	if _, ok := w.verifier.lastAttempt[s.PBPath]; ok {
		t.Fatal("confirmation recorded an isolated verifier attempt, which reorders later polls")
	}
	if gotInode, gotMtime := sidecarIdentity(t, s.SidecarPath); gotInode != inode || !gotMtime.Equal(mtime) {
		t.Fatal("confirmation rewrote the sidecar")
	}
}

// agy-reader#80c6 (rv-0cha.1). Isolated verifier on, idle timeout two
// intervals. A and B are current, newest first; C has no transcript. The live
// daemon answers A with an empty trajectory, serves B in full, and refuses C
// with 401; the isolated verifier serves A. A's and B's checks are slow on
// poll 1 only. b7a1069 asked the live daemon for B after A's mismatch, so B's
// reply showed the credential works and C's refusal stayed C's own; it never
// expires. A verifier success is no evidence about the live credential, so it
// must not end the confirmation pass before B.
func TestSlowCurrentVerifierSuccessDoesNotEndConfirmationPass(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	live := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch id {
		case thirdID:
			return http.StatusUnauthorized, "unauthorized"
		case secondID:
			return serve(rpc, payloadFor(secondID, "x"))
		default:
			return http.StatusOK, `{}`
		}
	})
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	w.verifier = readyVerifier(t, isolated.URL)
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})
	t.Cleanup(func() { t.Logf("isolated verifier requests: %d", isolated.calls.Load()) })

	got := expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			// From poll 2 the checks finish within their deadline.
			w.Verification.SetPrivateReadHooks(nil, nil)
		}
	})
	if got != 0 {
		t.Fatalf("root expired on poll %d; b7a1069 never expires here; logs:\n%s", got, logs)
	}
	if live.count(secondID) == 0 {
		t.Fatalf("the live daemon was never asked for B; logs:\n%s", logs)
	}
}

// agy-reader#y1s1. A is current with a slow check on every poll; B has no
// transcript. The daemon answers A with a 502 that quotes a refused
// connection, answers the listing, and refuses B with 401. Before grsx
// (efa7bf8) A's fetch ran the listing check, which showed the credential
// works, and the root never expired; b7a1069 expired it on poll 2. The
// confirmation fetch now runs the main loop's check of a quoted refusal.
func TestSlowCurrentQuotedRefusalChecksTheListing(t *testing.T) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusOK, `{}`
		case id == secondID:
			return http.StatusUnauthorized, "unauthorized"
		default:
			return http.StatusBadGateway, quotedRefusal
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)

	if got := expiryPoll(w, replayPolls, nil); got != 0 {
		t.Fatalf("root expired on poll %d; efa7bf8 never expires here; logs:\n%s", got, logs)
	}
	if got := d.count(""); got > replayPolls {
		t.Fatalf("%d listing requests in %d polls, want at most one per poll", got, replayPolls)
	}
}

// agy-reader#5r11. Unpinned, confirmed shared server and standalone session.
// A and B are current (slow on poll 1 only); C has no transcript. The shared
// server returns a quoted-refusal 502 for A and B, 401 for C, and a valid
// listing. The standalone daemon serves B in full and refuses A. On poll 1,
// B's standalone success keeps the poll out of the idle streak without proving
// the shared credential, so the deferred listing probe must still run to
// explain C's 401. After poll 1, C is removed and the slow hooks are cleared;
// otherwise the stale AuthBlocked state expires the root on poll 3.
func TestSlowCurrentStandaloneFallbackChecksSharedListing(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	cPath := addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	shared := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusOK, `{}`
		case id == thirdID:
			return http.StatusUnauthorized, "unauthorized"
		default:
			return http.StatusBadGateway, quotedRefusal
		}
	})
	standalone := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		if id == secondID {
			return serve(rpc, payloadFor(secondID, "x"))
		}
		return http.StatusUnauthorized, "unauthorized"
	})
	advertiseCLIDaemon(t, root, standalone.URL)
	withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: "shared-secret", Shared: true})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, shared.URL, logs)
	w.UrlPinned = false
	w.Client = &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true}
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})

	got := expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			if shared.count("") == 0 {
				t.Errorf("poll 1 skipped the shared-server listing probe after standalone fallback; AuthBlocked=%v", w.AuthBlocked)
			}
			if w.AuthBlocked {
				t.Errorf("poll 1 left AuthBlocked set even though the shared listing answers")
			}
			if err := os.Remove(cPath); err != nil {
				t.Fatal(err)
			}
			w.Verification.SetPrivateReadHooks(nil, nil)
		}
	})
	if got != 0 {
		t.Fatalf("root expired on poll %d; logs:\n%s", got, logs)
	}
}

// agy-reader#40ns. Single-root pinned daemon, idle timeout two intervals. A
// and B are current, A newest, slow on poll 1 only; C has no transcript. The
// live daemon answers A with an empty trajectory, refuses C with 401, and on
// poll 1 serves B only if B's LoadTrajectory starts within two seconds of A's
// final reply (returning 503 after that window until poll 2). The isolated
// helper delays readiness by five seconds and serves A. Running the helper
// inline before B misses B's window, leaving C's 401 to set AuthBlocked and
// expire the root on poll 3. Deferring the helper start past the live pass
// lets B prove the live credential on poll 1.
func TestSlowCurrentDeferredVerifierDoesNotDelayLiveRequest(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	var (
		mu           sync.Mutex
		poll         atomic.Int64
		aLastEnd     time.Time
		bServedPoll1 atomic.Bool
	)
	live := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch id {
		case thirdID:
			return http.StatusUnauthorized, "unauthorized"
		case secondID:
			if poll.Load() == 1 {
				mu.Lock()
				elapsed := time.Since(aLastEnd)
				mu.Unlock()
				if aLastEnd.IsZero() || elapsed > 2*time.Second {
					return http.StatusServiceUnavailable, "temporarily unavailable"
				}
				bServedPoll1.Store(true)
			}
			return serve(rpc, payloadFor(secondID, "x"))
		default:
			if poll.Load() == 1 {
				mu.Lock()
				aLastEnd = time.Now()
				mu.Unlock()
			}
			return http.StatusOK, `{}`
		}
	})
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	w.verifier = shellVerifier(t, `sleep 5; `+readyScript(t, isolated.URL))
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})

	got := expiryPoll(w, replayPolls, func(p int) {
		poll.Store(int64(p))
		if p == 2 {
			w.Verification.SetPrivateReadHooks(nil, nil)
		}
	})
	if got != 0 {
		t.Fatalf("root expired on poll %d; b7a1069 reaches B inside its serving window and never expires; logs:\n%s", got, logs)
	}
	if !bServedPoll1.Load() {
		t.Fatalf("B missed its serving window on poll 1; logs:\n%s", logs)
	}
}

// agy-reader#f31e (rv-0cha.2). The dxp3 setup with the idle timeout disabled,
// as the agy-pair launcher runs watch. A confirmation cannot change whether
// watch exits then, so it must not copy the database and start the helper;
// b7a1069 launched none.
func TestSlowCurrentConfirmationLaunchesNoVerifierWithoutIdleTimeout(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now().Add(-2*time.Hour))
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestID(r) == deniedID {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(live.Close)
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	w.IdleTimeout = 0
	var launches func() int
	w.verifier, launches = countingVerifier(t, readyScript(t, isolated.URL))
	slowCopyOf(t, w, s.PBPath)

	expectNoExpiry(t, w, 3, logs)

	if got := launches(); got != 0 {
		t.Fatalf("isolated verifier launched %d times with the idle timeout disabled, want 0 as on b7a1069; logs:\n%s", got, logs)
	}
}

// agy-reader#wkdd option 1: the two confirmation fixes above must not make
// watch time out earlier than b7a1069. Each case replays a finding raised
// against the dropped agent/8fdn redesign (and agy-reader#n9g8, the known
// limit documented in docs/watch-mode.md) and checks that the root expires on
// the same poll as b7a1069 or later. mainExpiry is the poll on which b7a1069
// expires the root, 0 when it does not expire within the polls run.
func TestSlowCurrentConfirmationExpiresNoEarlierThanMain(t *testing.T) {
	cases := []struct {
		name       string
		mainExpiry int
		run        func(t *testing.T) (expiry int, logs *bytes.Buffer)
	}{
		{"z8md empty reply then served", 0, replayZ8md},
		{"wb2v quoted refusals beside a served current", 0, replayWb2v},
		{"4vrq isolated then live recovery", 0, replay4vrq},
		{"ds1d shared server and standalone", 0, replayDs1d},
		{"rsqd quoted refusal before a pending write", 0, replayRsqd},
		{"bfvp recovery during the poll", 0, replayBfvp},
		{"1zr4 older transcript timestamp", 0, replay1zr4},
		{"dc5c failing verifier beside a pending write", 0, replayDc5c},
		{"v0pq standalone serves a shared refusal", 0, replayV0pq},
		{"n9g8 daemon stops mid-poll", 2, replayN9g8},
		{"rv-31q1.1 listing does not end the pass", 0, replay31q1Listing},
		{"9m0n mid-poll archive move", 3, replay9m0n},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, logs := c.run(t)
			t.Logf("expiry poll: %d (b7a1069: %d; 0 = not within %d polls)", got, c.mainExpiry, replayPolls)
			if c.mainExpiry != 0 && (got == 0 || got >= c.mainExpiry) {
				return
			}
			if got != 0 {
				t.Fatalf("root expired on poll %d, earlier than b7a1069 (%d); logs:\n%s", got, c.mainExpiry, logs)
			}
		})
	}
}

// replayPolls is how many polls each replay runs.
const replayPolls = 6

// rv-y1nh.1 (agy-reader#z8md). A is slow-current, B is refused with 401. The
// daemon answers A with an empty trajectory on poll 1 and serves it from poll
// 2.
func replayZ8md(t *testing.T) (int, *bytes.Buffer) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now().Add(-time.Hour))
	var phase atomic.Int64
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case id == deniedID:
			return http.StatusUnauthorized, "unauthorized"
		case phase.Load() == 0:
			return http.StatusOK, `{}`
		default:
			return serve(rpc, completePayload("current"))
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	return expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			phase.Store(1)
		}
	}), logs
}

// rv-y1nh.2 (agy-reader#wb2v). A and B are slow-current, C has no
// transcript. The daemon answers A and C with a quoted refused connection,
// fails the listing, and serves B.
func replayWb2v(t *testing.T) (int, *bytes.Buffer) {
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusInternalServerError, "listing failed"
		case id == secondID:
			return serve(rpc, payloadFor(secondID, "x"))
		default:
			return http.StatusBadGateway, quotedRefusal
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})
	return expiryPoll(w, replayPolls, nil), logs
}

// rv-y1nh.3 (agy-reader#4vrq). Isolated verifier on. A is slow-current, B has
// no transcript and gets a quoted refused connection; the listing fails. On
// poll 1 the live daemon answers A with an empty trajectory and the isolated
// daemon serves it; from poll 2 the live daemon serves A.
func replay4vrq(t *testing.T) (int, *bytes.Buffer) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, _ := walFixtureWithSidecar(t, "current")
	addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	var phase atomic.Int64
	live := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusInternalServerError, "listing failed"
		case id == secondID:
			return http.StatusBadGateway, quotedRefusal
		case phase.Load() == 0:
			return http.StatusOK, `{}`
		default:
			return serve(rpc, completePayload("current"))
		}
	})
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	w.verifier = readyVerifier(t, isolated.URL)
	slowCopyOf(t, w, s.PBPath)
	return expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			phase.Store(1)
		}
	}), logs
}

// rv-15t3.1 (agy-reader#ds1d). Unpinned, shared CLI server and standalone
// session. A is slow-current, B has no transcript. The shared server serves
// B and answers A with stale text; the standalone session serves A and
// refuses B with 401. B's transcript must be written on poll 1, as on
// b7a1069.
func replayDs1d(t *testing.T) (int, *bytes.Buffer) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, s, _ := walFixtureWithSidecar(t, "current")
	b := addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	shared := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		if id == secondID {
			return serve(rpc, payloadFor(secondID, "x"))
		}
		return serve(rpc, completePayload("stale"))
	})
	standalone := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		if id == secondID {
			return http.StatusUnauthorized, "unauthorized"
		}
		return serve(rpc, completePayload("current"))
	})
	advertiseCLIDaemon(t, root, standalone.URL)
	withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: "shared-secret", Shared: true})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, shared.URL, logs)
	w.UrlPinned = false
	w.Client = &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true}
	slowCopyOf(t, w, s.PBPath)
	expiry := expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			sidecar := strings.TrimSuffix(b, ".db") + ".trajectory.json"
			if _, err := cache.Read(sidecar); err != nil {
				t.Errorf("B's transcript was not written on poll 1 (b7a1069 writes it): %v", err)
			}
		}
	})
	return expiry, logs
}

// rv-15t3.2 (agy-reader#rsqd). A is slow-current, B has no transcript. The
// daemon answers A with a quoted refused connection, fails the listing, and
// serves B.
func replayRsqd(t *testing.T) (int, *bytes.Buffer) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusInternalServerError, "listing failed"
		case id == secondID:
			return serve(rpc, payloadFor(secondID, "x"))
		default:
			return http.StatusBadGateway, quotedRefusal
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	return expiryPoll(w, replayPolls, nil), logs
}

// rv-e6s7.1 (agy-reader#bfvp). A is slow-current, B has no transcript and is
// refused with 401. A gets an empty trajectory until B's LoadTrajectory
// arrives on poll 2; from then on the daemon serves A.
func replayBfvp(t *testing.T) (int, *bytes.Buffer) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	addDenied(t, root, time.Now().Add(-time.Hour))
	var poll, recovered atomic.Int64
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case id == deniedID:
			if rpc == "LoadTrajectory" && poll.Load() == 2 {
				recovered.Store(1)
			}
			return http.StatusUnauthorized, "unauthorized"
		case recovered.Load() == 0:
			return http.StatusOK, `{}`
		default:
			return serve(rpc, completePayload("current"))
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	return expiryPoll(w, replayPolls, func(p int) { poll.Store(int64(p)) }), logs
}

// rv-e6s7.2 (agy-reader#1zr4). A is slow-current, B is current with its
// transcript stamped a minute before its database. The listener answers
// every request with 401.
func replay1zr4(t *testing.T) (int, *bytes.Buffer) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	dbTime := time.Now().Add(-time.Hour)
	b := addWALWithSidecar(t, root, secondID, dbTime)
	older := dbTime.Add(-time.Minute)
	if err := os.Chtimes(b.SidecarPath, older, older); err != nil {
		t.Fatal(err)
	}
	d := newRoutedDaemon(t, func(string, string) (int, string) {
		return http.StatusUnauthorized, "unauthorized"
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopyOf(t, w, s.PBPath)
	return expiryPoll(w, replayPolls, nil), logs
}

// rv-e6s7.3 (agy-reader#dc5c). Isolated verifier on, whose helper exits
// without becoming ready. A and B are slow-current and answered with empty
// trajectories; C has no transcript and is served. The helper must not be
// launched, as on b7a1069: C's sync needs no confirmation.
func replayDc5c(t *testing.T) (int, *bytes.Buffer) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		if id == thirdID {
			return serve(rpc, payloadFor(thirdID, "x"))
		}
		return http.StatusOK, `{}`
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	var launches func() int
	w.verifier, launches = countingVerifier(t, `exit 1`)
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})
	expiry := expiryPoll(w, replayPolls, nil)
	if got := launches(); got != 0 {
		t.Errorf("isolated helper launched %d times; b7a1069 launches none here", got)
	}
	return expiry, logs
}

// rv-e6s7.4 (agy-reader#v0pq). Unpinned, a confirmed shared server and an
// advertised standalone session, no isolated verifier. A, B and C newest
// first. Poll 1: A's transcript is moved aside, the shared server serves B
// and refuses A and C with 401 (both remembered as refused individually).
// A's transcript is then restored and its check made slow. Poll 2: the shared
// server answers A with an empty trajectory and refuses C; the standalone
// session serves A. Polls 3 and later: the shared server refuses A and C.
func replayV0pq(t *testing.T) (int, *bytes.Buffer) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, s, _ := walFixtureWithSidecar(t, "current")
	addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	aside := filepath.Join(t.TempDir(), "a.trajectory.json")
	if err := os.Rename(s.SidecarPath, aside); err != nil {
		t.Fatal(err)
	}
	var poll atomic.Int64
	shared := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case id == secondID:
			return serve(rpc, payloadFor(secondID, "x"))
		case id == completeID && poll.Load() == 2:
			return http.StatusOK, `{}`
		default:
			return http.StatusUnauthorized, "unauthorized"
		}
	})
	standalone := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		if id == completeID {
			return serve(rpc, completePayload("current"))
		}
		return http.StatusUnauthorized, "unauthorized"
	})
	advertiseCLIDaemon(t, root, standalone.URL)
	withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: "shared-secret", Shared: true})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, shared.URL, logs)
	w.UrlPinned = false
	w.Client = &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "shared-secret", Shared: true}
	return expiryPoll(w, replayPolls, func(p int) {
		poll.Store(int64(p))
		if p == 2 {
			if err := os.Rename(aside, s.SidecarPath); err != nil {
				t.Fatal(err)
			}
			slowCopyOf(t, w, s.PBPath)
		}
	}), logs
}

// agy-reader#n9g8, the known limit in docs/watch-mode.md. A is slow-current
// and listed first; B has no transcript. The daemon stops for good during
// B's first private copy, before B's fetch. Before grsx (efa7bf8) the root
// expired after poll 3; b7a1069 expires it after poll 2, and so does this
// change.
func replayN9g8(t *testing.T) (int, *bytes.Buffer) {
	root, s, _ := walFixtureWithSidecar(t, "current")
	other := addWALConversation(t, root, secondID, time.Now().Add(-time.Hour))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("current"))
	}))
	t.Cleanup(srv.Close)
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, srv.URL, logs)
	var stop sync.Once
	slowCopyOf(t, w, s.PBPath, func(p string) {
		if p == other {
			stop.Do(func() {
				srv.CloseClientConnections()
				_ = srv.Listener.Close()
			})
		}
	})
	return expiryPoll(w, replayPolls, nil), logs
}

// rv-31q1.1. No isolated verifier. A and B are current, A newest, with slow
// checks on poll 1 only; C has no transcript. The daemon answers A with a
// 502 quoting a refused connection, serves B, refuses C with 401 and answers
// the listing. b7a1069 fetches B on poll 1, which records C's refusal as C's
// own, and never expires. A listing that ended the pass before B expired on
// poll 3.
func replay31q1Listing(t *testing.T) (int, *bytes.Buffer) {
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	d := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch {
		case rpc == "GetAllCascadeTrajectories":
			return http.StatusOK, `{}`
		case id == secondID:
			return serve(rpc, payloadFor(secondID, "x"))
		case id == thirdID:
			return http.StatusUnauthorized, "unauthorized"
		default:
			return http.StatusBadGateway, quotedRefusal
		}
	})
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, d.URL, logs)
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})
	return expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			w.Verification.SetPrivateReadHooks(nil, nil)
		}
	}), logs
}

// rv-1py5.2 (agy-reader#9m0n, carried on agy-reader#40ns). Single-root
// pinned setup, idle timeout two intervals. A and B are current, A newest,
// slow on poll 1 only; C has no transcript. The live daemon answers A with an
// empty trajectory and C with 401. On B's first LoadTrajectory it renames A's
// database outside conversations/ before returning 503. Snapshotting A before
// advancing to B lets the deferred isolated helper still verify A's original
// content on poll 1, keeping poll 1 out of the idle streak so expiry occurs on
// poll 3 rather than poll 2.
func replay9m0n(t *testing.T) (int, *bytes.Buffer) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, a, _ := walFixtureWithSidecar(t, "current")
	b := addWALWithSidecar(t, root, secondID, time.Now().Add(-time.Hour))
	addWALConversation(t, root, thirdID, time.Now().Add(-2*time.Hour))
	aside := filepath.Join(t.TempDir(), "a.db")
	var moveOnce sync.Once
	live := newRoutedDaemon(t, func(id, rpc string) (int, string) {
		switch id {
		case thirdID:
			return http.StatusUnauthorized, "unauthorized"
		case secondID:
			if rpc == "LoadTrajectory" {
				moveOnce.Do(func() {
					if err := os.Rename(a.PBPath, aside); err != nil {
						t.Errorf("rename A out of conversations: %v", err)
					}
				})
			}
			return http.StatusServiceUnavailable, "temporarily unavailable"
		default:
			return http.StatusOK, `{}`
		}
	})
	isolated := newPayloadDaemon(t, completePayload("current"))
	logs := new(bytes.Buffer)
	w := slowWatcher(t, root, live.URL, logs)
	w.verifier = readyVerifier(t, isolated.URL)
	slowCopiesOf(t, w, []string{a.PBPath, b.PBPath})
	expiry := expiryPoll(w, replayPolls, func(poll int) {
		if poll == 2 {
			if isolated.calls.Load() == 0 {
				t.Errorf("poll 1 did not verify A's snapshot via the isolated helper after A was moved")
			}
			w.Verification.SetPrivateReadHooks(nil, nil)
		}
	})
	return expiry, logs
}
