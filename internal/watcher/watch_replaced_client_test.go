package watcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// mismatchStore seeds one CLI store for the content-mismatch tests: the older
// conversation is a `.db` whose text is "current", and `newer` is a legacy
// conversation the shared server refuses. Both lack sidecars.
func mismatchStore(t *testing.T) (root string, olderSidecar, newer string) {
	t.Helper()
	root = t.TempDir()
	now := time.Now()
	older := filepath.Join(root, "conversations", completeID+".db")
	testfixture.Source(t, older, completePayload("current"))
	if err := os.Chtimes(older, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	newer = seedPB(t, root, "conversations", "newer", now)
	return root, strings.TrimSuffix(older, ".db") + ".trajectory.json", newer
}

// sharedWatcher is an unpinned watcher whose confirmed shared CLI server is
// shared; a poll goes idle after three counted polls.
func sharedWatcher(t *testing.T, root string, shared *httptest.Server, logs *bytes.Buffer) *Watcher {
	t.Helper()
	const token = "shared-secret"
	withSharedServer(t, &discovery.Connection{BaseURL: shared.URL, Token: token, Shared: true})
	return &Watcher{
		Ctx: t.Context(), Root: root, BaseURL: shared.URL,
		Client:   &daemon.Client{BaseURL: shared.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: token, Shared: true},
		Logger:   log.New(logs, "", 0),
		Interval: 10 * time.Millisecond, IdleTimeout: 30 * time.Millisecond,
	}
}

// agy-reader#zqm3, the review's scenario. A confirmed shared server A refuses
// the newer conversation with HTTP 401 and returns the older one with the right
// id but stale text. A standalone session B returns the current text, so the
// first poll syncs the older conversation through B (a content mismatch moves
// the watcher's client to B while the fetch runs). A's reply carried the older
// conversation with A's endpoint and token, so its 401 for the newer one is
// specific to that conversation and stays forbidden-only on later polls, when
// only the newer one is left to fetch. Before, the poll credited B instead of
// A, dismissed the 401 without remembering it, and the next three polls
// counted toward the idle timeout.
func TestSharedServerReplyBeforeContentMismatchKeepsRefusalForbiddenOnly(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, olderSidecar, newer := mismatchStore(t)
	shared := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case requestID(r) == "newer":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		default:
			fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("stale"))
		}
	}))
	t.Cleanup(shared.Close)
	standalone := newPayloadDaemon(t, completePayload("current"))
	advertiseCLIDaemon(t, root, standalone.URL)
	var logs bytes.Buffer
	w := sharedWatcher(t, root, shared, &logs)

	if w.Tick() {
		t.Fatalf("poll 1 expired\n%s", logs.String())
	}
	if _, err := os.Stat(olderSidecar); err != nil || standalone.calls.Load() == 0 {
		t.Fatalf("poll 1 did not sync the older conversation through the standalone session: %v\n%s", err, logs.String())
	}
	// Poll 1 synced, so it never counts toward the idle timeout. Three counted
	// polls would end the watch on poll 4, as the review saw.
	expiredOn := 0
	for poll := 2; poll <= 8; poll++ {
		if w.Tick() && expiredOn == 0 {
			expiredOn = poll
		}
	}
	if expiredOn != 0 {
		t.Fatalf("the watch went idle on poll %d although the shared server served a conversation with the same endpoint and token\n%s", expiredOn, logs.String())
	}
	if w.ConsecutiveFailures != 0 || w.AuthBlocked {
		t.Fatalf("failures=%d blocked=%v, want the shared server's refusal to keep counting as contact\n%s", w.ConsecutiveFailures, w.AuthBlocked, logs.String())
	}
	if !w.forbiddenOnly.has(newer, authRefusal{endpoint: shared.URL, token: "shared-secret"}) {
		t.Fatalf("the shared server's refusal was not remembered as specific to its conversation: %v\n%s", w.forbiddenOnly, logs.String())
	}
	if !strings.Contains(logs.String(), "refused for this conversation only") {
		t.Fatalf("later polls did not skip the newer conversation as refused for itself only\n%s", logs.String())
	}
}

// agy-reader#zqm3: when the shared server's replies carry no conversation (an
// empty trajectory), it did not serve the older conversation, so its 401 for
// the newer one is not specific to it. The poll that syncs the older one
// through the standalone session does not count toward the idle timeout, and
// the three polls after it do, so the watch exits on poll 4 exactly as it did
// before the change: the attribution never ends a watch sooner than main.
func TestSharedServerEmptyReplyBeforeContentMismatchStillExitsOnTime(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root, olderSidecar, newer := mismatchStore(t)
	shared := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case requestID(r) == "newer":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{"trajectory":{}}`)
		}
	}))
	t.Cleanup(shared.Close)
	standalone := newPayloadDaemon(t, completePayload("current"))
	advertiseCLIDaemon(t, root, standalone.URL)
	var logs bytes.Buffer
	w := sharedWatcher(t, root, shared, &logs)

	if w.Tick() {
		t.Fatalf("poll 1 expired\n%s", logs.String())
	}
	if _, err := os.Stat(olderSidecar); err != nil {
		t.Fatalf("poll 1 did not sync the older conversation through the standalone session: %v\n%s", err, logs.String())
	}
	if w.forbiddenOnly.has(newer, authRefusal{endpoint: shared.URL, token: "shared-secret"}) {
		t.Fatalf("a shared server whose replies carried nothing was credited with serving\n%s", logs.String())
	}
	for poll := 2; poll <= 4; poll++ {
		got := w.Tick()
		if want := poll == 4; got != want {
			t.Fatalf("poll %d: expired=%v, want %v (the idle timeout is three counted polls after the sync)\n%s", poll, got, want, logs.String())
		}
	}
}

// After a content mismatch the standalone session becomes the watcher's client
// and serves the rest of the poll. Its own success still credits its own
// endpoint and credential, so a conversation it refuses after serving another
// stays forbidden-only for it, exactly as before the change.
func TestStandaloneSessionAfterContentMismatchStaysCreditedForItsOwnRefusals(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	now := time.Now()
	older := filepath.Join(root, "conversations", completeID+".db")
	testfixture.Source(t, older, completePayload("current"))
	if err := os.Chtimes(older, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	denied := seedPB(t, root, "conversations", "denied", now.Add(-2*time.Hour))
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("stale"))
	}))
	t.Cleanup(first.Close)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case requestID(r) == "denied":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		default:
			fmt.Fprintf(w, `{"trajectory":%s}`, completePayload("current"))
		}
	}))
	t.Cleanup(second.Close)
	advertiseCLIDaemon(t, root, second.URL)
	client := &daemon.Client{BaseURL: first.URL, HTTP: &http.Client{Timeout: time.Second}, CSRFToken: "first-token"}
	logs := new(bytes.Buffer)
	logger := log.New(logs, "", 0)
	failures, blocked, forbidden, held := new(int), new(bool), forbiddenOnly{}, RefusalMemo{}
	poll := func() int {
		synced, _, _, _, authBlocked := watchTickCachedPolicy(t.Context(), client, root, logger, failures, false, held, nil, nil, *blocked, nil, forbidden, nil, nil, nil, nil)
		*blocked = authBlocked
		return synced
	}
	if synced := poll(); synced != 1 || client.BaseURL != second.URL {
		t.Fatalf("poll 1: synced=%d client=%s, want the older conversation synced and the client moved to %s\n%s", synced, client.BaseURL, second.URL, logs.String())
	}
	if !forbidden.has(denied, refusalKey(client)) {
		t.Fatalf("the standalone session's refusal was not remembered as specific to its conversation: %v\n%s", forbidden, logs.String())
	}
	for i := 2; i <= 5; i++ {
		if synced := poll(); synced != 0 || *failures != 0 || *blocked {
			t.Fatalf("poll %d: synced=%d failures=%d blocked=%v, want the remembered refusal to keep counting as contact\n%s", i, synced, *failures, *blocked, logs.String())
		}
	}
}

// agy-reader#zqm3: FetchCandidatesContext reports the first daemon's own
// outcome after a content mismatch, not the standalone session's success, so a
// caller can tell whether the first daemon served the conversation.
func TestFetchAfterContentMismatchKeepsFirstDaemonsOwnOutcome(t *testing.T) {
	for _, tc := range []struct {
		name       string
		first      string
		wantServed bool
	}{
		{"stale copy carries the conversation", string(completePayload("stale")), true},
		{"empty copy carries nothing", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, s, _ := completeFixture(t)
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
					_, _ = io.WriteString(w, `{}`)
					return
				}
				fmt.Fprintf(w, `{"trajectory":%s}`, tc.first)
			}))
			t.Cleanup(first.Close)
			standalone := newPayloadDaemon(t, completePayload("current"))
			client := daemon.NewClient(first.URL)
			client.CSRFToken = "first-token"
			candidates := func(context.Context, string) []discovery.Connection {
				return []discovery.Connection{{BaseURL: first.URL}, {BaseURL: standalone.URL}}
			}
			traj, from, own, err := session.FetchCandidatesContext(t.Context(), client, root, s, false, candidates)
			if err != nil || traj == nil {
				t.Fatalf("the standalone session did not recover the conversation: %v", err)
			}
			if from != client || client.BaseURL != standalone.URL {
				t.Fatalf("the client did not move to the daemon that served: client=%s from=%p", client.BaseURL, from)
			}
			var mismatch *session.CompletenessError
			if !errors.As(own, &mismatch) || daemon.Served(own) != tc.wantServed {
				t.Fatalf("own = %v (served %v), want the first daemon's mismatch with served=%v", own, daemon.Served(own), tc.wantServed)
			}
		})
	}
}
