package watcher

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// authDaemon is a loopback daemon (or the proxy in front of one) that accepts
// one CSRF token. It counts every request, and the listing RPC separately, so
// tests can assert that idle checks send no HTTP at all.
type authDaemon struct {
	*httptest.Server
	token         atomic.Pointer[string]
	rejectStatus  int
	failStatus    atomic.Int32             // answer every request with this status when set
	forbidListing atomic.Bool              // reverse proxy that blocks GetAllCascadeTrajectories
	openListing   atomic.Bool              // answer GetAllCascadeTrajectories without checking the token
	forbidIDs     atomic.Pointer[[]string] // conversations answered with HTTP 403
	requests      atomic.Int32
	listings      atomic.Int32
	rejects       atomic.Int32
}

// forbid makes the daemon answer exactly these conversation ids with HTTP 403.
// The handler runs on server goroutines, so the ids are published atomically.
func (d *authDaemon) forbid(ids ...string) {
	d.forbidIDs.Store(&ids)
}

func newAuthDaemon(t *testing.T, validToken string, rejectStatus int) *authDaemon {
	t.Helper()
	d := &authDaemon{rejectStatus: rejectStatus}
	d.token.Store(&validToken)
	d.Server = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.Close)
	return d
}

func (d *authDaemon) serve(w http.ResponseWriter, r *http.Request) {
	d.requests.Add(1)
	listing := strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories")
	if listing {
		d.listings.Add(1)
	}
	if status := d.failStatus.Load(); status != 0 {
		http.Error(w, "unavailable", int(status))
		return
	}
	checkToken := !listing || !d.openListing.Load()
	if valid := *d.token.Load(); checkToken && (valid == "" || r.Header.Get(daemon.CSRFHeader) != valid) {
		d.rejects.Add(1)
		http.Error(w, "unauthorized", d.rejectStatus)
		return
	}
	if listing {
		if d.forbidListing.Load() {
			http.Error(w, "forbidden by reverse proxy", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		return
	}
	var req struct {
		CascadeID string `json:"cascadeId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if ids := d.forbidIDs.Load(); ids != nil && slices.Contains(*ids, req.CascadeID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
		_, _ = io.WriteString(w, `{}`)
	case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
		_ = json.NewEncoder(w).Encode(daemon.GetCascadeTrajectoryResponse{
			Trajectory: daemon.Trajectory{
				CascadeID: req.CascadeID,
				Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}},
			},
		})
	default:
		http.NotFound(w, r)
	}
}

// authClient reaches d directly, or through d acting as a forward proxy for a
// daemon URL that does not resolve.
func authClient(t *testing.T, d *authDaemon, proxied bool) *daemon.Client {
	t.Helper()
	if !proxied {
		return daemon.NewClient(d.URL)
	}
	proxyURL, err := url.Parse(d.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	client := daemon.NewClient("http://daemon.invalid:41234")
	client.HTTP.Transport = transport
	return client
}

// authWatcher polls every 10 ms and goes idle after 30 ms: the third
// consecutive failed poll expires it.
func authWatcher(t *testing.T, root string, client *daemon.Client, logs *bytes.Buffer) *Watcher {
	t.Helper()
	return &Watcher{
		Ctx:         t.Context(),
		Root:        root,
		BaseURL:     client.BaseURL,
		Client:      client,
		UrlPinned:   true,
		Logger:      log.New(logs, "", 0),
		Interval:    10 * time.Millisecond,
		IdleTimeout: 30 * time.Millisecond,
	}
}

// isolateTestHome points every per-user directory the watcher or discovery
// can resolve (including os.UserConfigDir on macOS, which ignores
// XDG_CONFIG_HOME) at a temporary home, so no test writes the developer's real
// Antigravity logs (agy-reader#zvce).
func isolateTestHome(t *testing.T) (ideLogsDir string) {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, "config")
	cacheDir := filepath.Join(home, "cache")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("APPDATA", cfg)
	t.Setenv("LocalAppData", cacheDir)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	logsDir, err := discovery.IDELogsDir()
	if err != nil {
		t.Fatalf("IDELogsDir: %v", err)
	}
	if rel, err := filepath.Rel(home, logsDir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("IDE logs dir %q is outside the test home %q", logsDir, home)
	}
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return logsDir
}

func assertTick(t *testing.T, w *Watcher, logs *bytes.Buffer, label string, wantExpired bool, wantFailures int) {
	t.Helper()
	if got := w.Tick(); got != wantExpired || w.ConsecutiveFailures != wantFailures {
		t.Fatalf("%s: expired=%v failures=%d, want expired=%v failures=%d\n%s",
			label, got, w.ConsecutiveFailures, wantExpired, wantFailures, logs.String())
	}
}

// agy-reader#jqbm: a daemon that answers every fetch with 401 or 403 is not a
// usable daemon. The rejection counts toward the idle timeout, no listing probe
// is sent, and a valid token resumes syncing and clears the streak.
func TestWatchDirectAuthRejectionExpiresIdleAndRecovers(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
			root := t.TempDir()
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			d := newAuthDaemon(t, "fresh-token", status)
			var logs bytes.Buffer
			w := authWatcher(t, root, authClient(t, d, false), &logs)

			assertTick(t, w, &logs, "poll 1", false, 1)
			if !w.AuthBlocked {
				t.Fatal("a rejected fetch did not mark the watch authentication-blocked")
			}
			assertTick(t, w, &logs, "poll 2", false, 2)
			assertTick(t, w, &logs, "poll 3", true, 3)
			if !strings.Contains(logs.String(), "daemon rejected authentication for ~30ms; root is idle") {
				t.Fatalf("idle line does not name the rejection:\n%s", logs.String())
			}
			if n := d.listings.Load(); n != 0 {
				t.Fatalf("sent %d listing probes; fetch-driven authentication sends none", n)
			}

			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fresh-token")
			assertTick(t, w, &logs, "recovery poll", false, 0)
			if w.AuthBlocked || w.IdleTicks != 0 || w.IdleExpired {
				t.Fatalf("recovery left blocked=%v idle=%d expired=%v", w.AuthBlocked, w.IdleTicks, w.IdleExpired)
			}
			if _, err := os.Stat(filepath.Join(root, "conversations", "aaa.trajectory.json")); err != nil {
				t.Fatalf("valid token did not resume syncing: %v", err)
			}
		})
	}
}

// agy-reader#jqbm done-when: with the CLI and IDE daemons both answering 401,
// the whole process exits at its idle timeout instead of retrying forever.
func TestRunLoopExitsWhenEveryDaemonRejectsAuth(t *testing.T) {
	ideLogsDir := isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	cliRoot := t.TempDir()
	seedPB(t, cliRoot, "conversations", "cli-1", time.Now().Add(-time.Hour))
	cli := newAuthDaemon(t, "valid-cli", http.StatusUnauthorized)
	advertiseCLIDaemon(t, cliRoot, cli.URL)

	ideRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(ideRoot, "antigravity_state.pbtxt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedPB(t, ideRoot, "conversations", "ide-1", time.Now().Add(-time.Hour))
	ide := newAuthDaemon(t, "valid-ide", http.StatusUnauthorized)
	port := strings.TrimPrefix(ide.URL, "http://127.0.0.1:")
	if err := os.WriteFile(filepath.Join(ideLogsDir, "language_server.log"),
		[]byte("Language server listening on random port at "+port+" for HTTP\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := RunLoop(ctx, []string{cliRoot, ideRoot}, 15*time.Millisecond, 45*time.Millisecond); err != nil {
		t.Fatalf("RunLoop: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("RunLoop kept polling past its idle timeout while every daemon answered 401")
	}
	if cli.rejects.Load() == 0 || ide.rejects.Load() == 0 {
		t.Fatalf("expected both daemons to be tried: cli=%d ide=%d", cli.rejects.Load(), ide.rejects.Load())
	}
}

// agy-reader#xdh9: a conversation synced in a poll resets the idle streak even
// when another conversation in the same poll is refused. Once nothing syncs,
// the refused conversation is forbidden-only (agy-reader#jqbm Option 2): a
// direct daemon's refusal of it is daemon contact, as on main, so the watch
// keeps running. Through a forward proxy whose listing is forbidden, nothing
// confirms the daemon, and the quiet polls count toward the idle timeout, as
// on main.
func TestWatchActiveSyncResetsStreakDespiteRefusedOlderConversation(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		name := map[bool]string{false: "direct", true: "proxied"}[proxied]
		t.Run(name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root := t.TempDir()
			now := time.Now()
			seedPB(t, root, "conversations", "newest", now)
			seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
			newest := filepath.Join(root, "conversations", "newest.trajectory.json")
			d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
			d.forbid("older")
			// Without the listing, only the earlier sync can explain a reset.
			d.forbidListing.Store(true)
			var logs bytes.Buffer
			w := authWatcher(t, root, authClient(t, d, proxied), &logs)

			for poll := 1; poll <= 4; poll++ {
				if err := os.Remove(newest); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				assertTick(t, w, &logs, "active poll", false, 0)
				if _, err := os.Stat(newest); err != nil {
					t.Fatalf("poll %d did not sync the active conversation: %v", poll, err)
				}
			}
			if !proxied {
				for poll := 1; poll <= 5; poll++ {
					assertTick(t, w, &logs, "quiet poll", false, 0)
				}
				return
			}
			assertTick(t, w, &logs, "quiet poll 1", false, 1)
			assertTick(t, w, &logs, "quiet poll 2", false, 2)
			assertTick(t, w, &logs, "quiet poll 3", true, 3)
		})
	}
}

// agy-reader#gzk1: a fetch that succeeds is daemon contact even when saving
// its sidecar fails, so a refusal later in the same poll does not count.
func TestWatchFailedSaveAfterFetchStillResetsStreak(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 sidecar")
	}
	for _, proxied := range []bool{false, true} {
		name := map[bool]string{false: "direct", true: "proxied"}[proxied]
		t.Run(name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root := t.TempDir()
			now := time.Now()
			seedPB(t, root, "conversations", "newer", now)
			seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
			sidecar := filepath.Join(root, "conversations", "newer.trajectory.json")
			if err := os.WriteFile(sidecar, []byte("{}"), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(sidecar, 0o600) })
			d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
			d.forbid("older")
			d.forbidListing.Store(true)
			var logs bytes.Buffer
			w := authWatcher(t, root, authClient(t, d, proxied), &logs)

			for poll := 1; poll <= 4; poll++ {
				assertTick(t, w, &logs, "poll", false, 0)
			}
			if !strings.Contains(logs.String(), "write sidecar") {
				t.Fatalf("fixture did not make the save fail:\n%s", logs.String())
			}
		})
	}
}

// agy-reader#dhnk: through a forward proxy, a refusal for one conversation does
// not stop the watch while the listing RPC still answers with the credential,
// and a new conversation is still synced afterwards.
func TestWatchProxiedConversationRefusalKeepsWatchingWhileListingPasses(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newest", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("older")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, true), &logs)

	for poll := 1; poll <= 5; poll++ {
		assertTick(t, w, &logs, "poll", false, 0)
	}
	seedPB(t, root, "conversations", "brand-new", now)
	assertTick(t, w, &logs, "poll after a new conversation", false, 0)
	if _, err := os.Stat(filepath.Join(root, "conversations", "brand-new.trajectory.json")); err != nil {
		t.Fatalf("watch stopped syncing new conversations: %v", err)
	}
	d.forbidListing.Store(true)
	assertTick(t, w, &logs, "listing refused 1", false, 1)
	assertTick(t, w, &logs, "listing refused 2", false, 2)
	assertTick(t, w, &logs, "listing refused 3", true, 3)
}

// agy-reader#k4e4: once a fetch is rejected, a later transient error does not
// clear the block, and a poll with nothing to fetch, where only a TCP dial is
// made, keeps counting toward the idle timeout.
func TestWatchAuthBlockSurvivesTransientErrorAndDialOnlyPolls(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	pb := seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	assertTick(t, w, &logs, "rejected poll", false, 1)
	d.failStatus.Store(http.StatusServiceUnavailable)
	assertTick(t, w, &logs, "503 poll", false, 2)
	if !w.AuthBlocked {
		t.Fatal("HTTP 503 cleared the authentication block")
	}
	if err := os.Remove(pb); err != nil {
		t.Fatal(err)
	}
	before := d.requests.Load()
	assertTick(t, w, &logs, "dial-only poll", true, 3)
	if !w.AuthBlocked {
		t.Fatal("a TCP dial cleared the authentication block")
	}
	if n := d.requests.Load() - before; n != 0 {
		t.Fatalf("a poll with nothing to fetch sent %d HTTP requests", n)
	}
}

// agy-reader#qfzv: a new credential clears the block without any probe, so a
// watch whose conversations need no fetch survives token recovery however
// slow the daemon's listing is (no listing is sent).
func TestWatchTokenRecoveryWithoutFetchDoesNotExpire(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	pb := seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	assertTick(t, w, &logs, "rejected poll", false, 1)
	if err := os.Remove(pb); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fresh-token")
	for poll := 1; poll <= 5; poll++ {
		assertTick(t, w, &logs, "poll with the new token", false, 0)
		if w.AuthBlocked {
			t.Fatal("the block survived a credential change")
		}
	}
	if n := d.listings.Load(); n != 0 {
		t.Fatalf("sent %d listing probes", n)
	}
}

// agy-reader#ws47 and agy-reader#1t78: a reverse proxy that forwards fetches
// but forbids the listing keeps an up-to-date watch alive, including a watch
// restarted on an already synced store. No listing is ever sent.
func TestWatchReverseProxyForbiddingListingKeepsUpToDateWatch(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbidListing.Store(true)

	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	for poll := 1; poll <= 5; poll++ {
		assertTick(t, w, &logs, "first watch", false, 0)
	}
	if _, err := os.Stat(filepath.Join(root, "conversations", "aaa.trajectory.json")); err != nil {
		t.Fatal(err)
	}
	restarted := authWatcher(t, root, authClient(t, d, false), &logs)
	for poll := 1; poll <= 5; poll++ {
		assertTick(t, restarted, &logs, "restarted watch", false, 0)
	}
	if n := d.listings.Load(); n != 0 {
		t.Fatalf("sent %d listing requests through the reverse proxy", n)
	}
}

// agy-reader#eet5: an empty store whose stale cli.log names a port another
// HTTP service now holds gets only TCP dials, never an HTTP request carrying
// the configured credential, whether or not the watch is blocked.
func TestWatchEmptyStoreSendsNoRequestToLoggedPort(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "configured-token")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	unrelated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(unrelated.Close)
	advertiseCLIDaemon(t, root, unrelated.URL)

	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{}, false, log.New(&logs, "", 0), 10*time.Millisecond, 30*time.Millisecond, nil)
	for poll := 1; poll <= 4; poll++ {
		assertTick(t, w, &logs, "unblocked poll", false, 0)
	}
	w.AuthBlocked = true
	assertTick(t, w, &logs, "blocked poll 1", false, 1)
	assertTick(t, w, &logs, "blocked poll 2", false, 2)
	assertTick(t, w, &logs, "blocked poll 3", true, 3)
	if n := requests.Load(); n != 0 {
		t.Fatalf("the service on the logged port received %d HTTP requests", n)
	}
}

// agy-reader#ca64: while the store lock is read-only, the idle check only dials
// the daemon. It sends no credential, so losing a token the tool exposed
// cannot turn a live daemon into an idle exit.
func TestWatchReadOnlyLockIdleCheckSendsNoRequest(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	d := newAuthDaemon(t, "tool-token", http.StatusUnauthorized)
	advertiseCLIDaemon(t, root, d.URL)
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{BaseURL: d.URL, Token: "tool-token"}, false, log.New(&logs, "", 0), 10*time.Millisecond, 30*time.Millisecond, nil)
	for poll := 1; poll <= 5; poll++ {
		if w.idleWhileLockUnwritable() {
			t.Fatalf("poll %d: a reachable daemon expired the read-only store\n%s", poll, logs.String())
		}
	}
	if n := d.requests.Load(); n != 0 {
		t.Fatalf("read-only lock idle check sent %d HTTP requests", n)
	}
}

// agy-reader#7fk4: a refusal for one conversation in a poll that also synced
// another conversation does not leave the watch blocked. Once the refused
// source is removed, polls with nothing to fetch keep the watch alive on the
// plain dial, as before.
func TestWatchConversationRefusalBesideSyncDoesNotBlock(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newer", now)
	older := seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("older")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	assertTick(t, w, &logs, "mixed poll", false, 0)
	if w.AuthBlocked {
		t.Fatal("a conversation-specific refusal blocked a daemon that accepted the credential in the same poll")
	}
	if err := os.Remove(older); err != nil {
		t.Fatal(err)
	}
	for poll := 1; poll <= 5; poll++ {
		assertTick(t, w, &logs, "poll after removing the refused source", false, 0)
	}
}

// agy-reader#xh2p: after a 401 blocks the watch, a fetch answered with a 502
// quoting a refused connection triggers the existing listing check. When that
// listing succeeds with the credential, the daemon accepts the token: the block
// clears and the poll resets the streak.
func TestWatchQuotedRefusalListingClearsAuthBlock(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	var gets, listings atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			listings.Add(1)
			if r.Header.Get(daemon.CSRFHeader) != "valid" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			if gets.Add(1) == 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			http.Error(w, "dial tcp 10.0.0.1:443: connect: connection refused", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(srv.URL), &logs)

	assertTick(t, w, &logs, "rejected poll", false, 1)
	if !w.AuthBlocked {
		t.Fatal("the 401 did not block the watch")
	}
	for poll := 1; poll <= 4; poll++ {
		assertTick(t, w, &logs, "quoted-refusal poll", false, 0)
		if w.AuthBlocked {
			t.Fatal("an authenticated listing did not clear the block")
		}
	}
	if listings.Load() == 0 {
		t.Fatal("fixture did not reach the quoted-refusal listing check")
	}
}

// agy-reader#gd1c: a refusal in a poll that also synced another conversation
// does not block the watch, but it still makes the next poll rediscover the
// daemon. When cli.log now names a replacement daemon, the refused
// conversation syncs there instead of being retried against the old one.
func TestWatchMixedPollRefusalStillRediscoversDaemon(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newer", now)
	seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	a := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	a.forbid("older")
	b := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	advertiseCLIDaemon(t, root, a.URL)

	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{BaseURL: a.URL}, false, log.New(&logs, "", 0), 10*time.Millisecond, 10*time.Millisecond, nil)
	assertTick(t, w, &logs, "mixed poll against A", false, 0)
	if w.AuthBlocked {
		t.Fatal("a mixed poll blocked the watch")
	}
	advertiseCLIDaemon(t, root, b.URL)
	assertTick(t, w, &logs, "poll after cli.log names B", false, 0)
	if w.BaseURL != b.URL {
		t.Fatalf("watch stayed on %s instead of rediscovering %s\n%s", w.BaseURL, b.URL, logs.String())
	}
	if _, err := os.Stat(filepath.Join(root, "conversations", "older.trajectory.json")); err != nil {
		t.Fatalf("refused conversation did not sync on the replacement daemon: %v\n%s", err, logs.String())
	}
}

// agy-reader#t807 and agy-reader#jqbm Option 2: the newest conversation is
// always refused with HTTP 403 and an older one is served. The refusal does not
// end the poll, so the older conversation syncs in the first poll and the
// refused one becomes forbidden-only. Once the older conversation is up to
// date, each poll fetches only the refused one; the watch keeps polling, as
// main did, and syncs the older conversation when it changes.
func TestWatchForbiddenOnlyConversationKeepsWatchWhileOtherSyncs(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "denied", now)
	seedPB(t, root, "conversations", "allowed", now.Add(-time.Hour))
	allowedSidecar := filepath.Join(root, "conversations", "allowed.trajectory.json")
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("denied")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	assertTick(t, w, &logs, "poll led by the refused conversation", false, 0)
	if w.AuthBlocked {
		t.Fatal("the watch was blocked although the daemon served the other conversation")
	}
	if _, err := os.Stat(allowedSidecar); err != nil {
		t.Fatalf("the older conversation did not sync in the first poll: %v\n%s", err, logs.String())
	}
	// Only the refused conversation is left to fetch: ten polls, more than
	// three times the idle timeout.
	for poll := 1; poll <= 10; poll++ {
		assertTick(t, w, &logs, "quiet poll with only the forbidden-only conversation", false, 0)
		if w.AuthBlocked || w.IdleTicks != 0 {
			t.Fatalf("quiet poll %d: blocked=%v idle=%d\n%s", poll, w.AuthBlocked, w.IdleTicks, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "refused for this conversation only") {
		t.Fatalf("quiet polls did not fetch the forbidden-only conversation:\n%s", logs.String())
	}

	if err := os.Remove(allowedSidecar); err != nil {
		t.Fatal(err)
	}
	seedPB(t, root, "conversations", "allowed", now.Add(time.Minute))
	assertTick(t, w, &logs, "poll after the older conversation changes", false, 0)
	if _, err := os.Stat(allowedSidecar); err != nil {
		t.Fatalf("the changed conversation did not sync: %v\n%s", err, logs.String())
	}
}

// agy-reader#t807, the verifier's process-level scenario at test speed: with
// `denied` always refused and `allowed` served, the watch loop syncs `allowed`
// and keeps running well past its idle timeout, then syncs `allowed` again
// when it changes. Round 3 exited a few polls after the first sync.
func TestRunLoopKeepsWatchingWhileOnlyForbiddenConversationIsPending(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "denied", now)
	seedPB(t, root, "conversations", "allowed", now.Add(-time.Hour))
	allowedSidecar := filepath.Join(root, "conversations", "allowed.trajectory.json")
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("denied")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", d.URL)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunLoop(ctx, []string{root}, 10*time.Millisecond, 30*time.Millisecond) }()
	waitForSidecar := func(label string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			if _, err := os.Stat(allowedSidecar); err == nil {
				return
			}
			select {
			case err := <-done:
				t.Fatalf("%s: the watch exited (%v) before syncing allowed", label, err)
			case <-deadline:
				t.Fatalf("%s: allowed did not sync within 5 s", label)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	waitForSidecar("first sync")
	select {
	case err := <-done:
		t.Fatalf("the watch exited (%v) while allowed stayed syncable and denied stayed forbidden-only", err)
	case <-time.After(600 * time.Millisecond): // 20 idle timeouts
	}
	if err := os.Remove(allowedSidecar); err != nil {
		t.Fatal(err)
	}
	seedPB(t, root, "conversations", "allowed", now.Add(time.Minute))
	waitForSidecar("sync after allowed changed")
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunLoop: %v", err)
	}
}

// agy-reader#htds: the newest conversation is refused once and then served,
// while an older one stays refused. The poll after access returns retries the
// newest conversation before it counts anything toward the idle timeout, so a
// watch that exits after two idle polls syncs it instead of exiting.
func TestWatchRetriesConversationWhoseAccessReturnsBeforeCountingIdle(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newer", now)
	seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("newer", "older")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	w.IdleTimeout = 2 * w.Interval

	assertTick(t, w, &logs, "poll with both conversations refused", false, 1)
	if !w.AuthBlocked {
		t.Fatal("refusals with nothing served did not block the watch")
	}
	d.forbid("older")
	assertTick(t, w, &logs, "poll after access to newer returns", false, 0)
	if w.AuthBlocked {
		t.Fatal("the watch stayed blocked after the daemon served newer")
	}
	if _, err := os.Stat(filepath.Join(root, "conversations", "newer.trajectory.json")); err != nil {
		t.Fatalf("newer was not retried before the idle count rose: %v\n%s", err, logs.String())
	}
	// older is now forbidden-only.
	for poll := 1; poll <= 4; poll++ {
		assertTick(t, w, &logs, "quiet poll", false, 0)
	}
}

// establishForbiddenOnly runs the first poll of a store with `denied` (always
// refused) and `allowed` (served), then one quiet poll, which must not count
// toward the idle timeout because `denied` is forbidden-only.
func establishForbiddenOnly(t *testing.T, w *Watcher, logs *bytes.Buffer) {
	t.Helper()
	assertTick(t, w, logs, "poll that syncs allowed", false, 0)
	assertTick(t, w, logs, "quiet poll with denied forbidden-only", false, 0)
	if w.AuthBlocked {
		t.Fatalf("forbidden-only refusal blocked the watch\n%s", logs.String())
	}
}

func forbiddenOnlyStore(t *testing.T) (root, denied string) {
	t.Helper()
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root = t.TempDir()
	now := time.Now()
	denied = seedPB(t, root, "conversations", "denied", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "allowed", now.Add(-time.Hour))
	return root, denied
}

// agy-reader#jqbm Option 2, release on a clean fetch: once the forbidden-only
// conversation is served, a later refusal of it in a poll that serves nothing
// else counts toward the idle timeout again.
func TestWatchForbiddenOnlyReleasedWhenConversationFetches(t *testing.T) {
	root, _ := forbiddenOnlyStore(t)
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("denied")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	establishForbiddenOnly(t, w, &logs)

	d.forbid()
	assertTick(t, w, &logs, "poll that serves denied", false, 0)
	if _, err := os.Stat(filepath.Join(root, "conversations", "denied.trajectory.json")); err != nil {
		t.Fatalf("denied did not sync once allowed: %v\n%s", err, logs.String())
	}
	d.forbid("denied")
	seedPB(t, root, "conversations", "denied", time.Now())
	assertTick(t, w, &logs, "refusal after the release", false, 1)
	if !w.AuthBlocked {
		t.Fatal("a refusal with nothing else served did not block the watch after the release")
	}
}

// agy-reader#jqbm Option 2, release on a credential change: the state belongs
// to the endpoint and credential that refused the conversation.
func TestWatchForbiddenOnlyReleasedWhenTokenChanges(t *testing.T) {
	root, _ := forbiddenOnlyStore(t)
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("denied")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	establishForbiddenOnly(t, w, &logs)

	rotated := "rotated"
	d.token.Store(&rotated)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", rotated)
	assertTick(t, w, &logs, "refusal under the new token", false, 1)
	if w.Client.CSRFToken != rotated {
		t.Fatalf("fixture did not change the token: %q", w.Client.CSRFToken)
	}
	if !w.AuthBlocked {
		t.Fatal("a refusal under a new token kept the old forbidden-only state")
	}
}

// agy-reader#jqbm Option 2, release on an endpoint change: an unpinned watcher
// that rediscovers a replacement daemon judges the conversation afresh there.
func TestWatchForbiddenOnlyReleasedWhenEndpointChanges(t *testing.T) {
	root, _ := forbiddenOnlyStore(t)
	a := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	a.forbid("denied")
	b := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	b.forbid("denied")
	advertiseCLIDaemon(t, root, a.URL)
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, discovery.Connection{BaseURL: a.URL}, false, log.New(&logs, "", 0), 10*time.Millisecond, 30*time.Millisecond, nil)
	establishForbiddenOnly(t, w, &logs)
	for poll := 1; poll <= 3; poll++ {
		assertTick(t, w, &logs, "quiet poll on the unpinned watcher", false, 0)
	}

	advertiseCLIDaemon(t, root, b.URL)
	assertTick(t, w, &logs, "refusal on the replacement daemon", false, 1)
	if w.BaseURL != b.URL {
		t.Fatalf("watch stayed on %s instead of rediscovering %s\n%s", w.BaseURL, b.URL, logs.String())
	}
	if !w.AuthBlocked {
		t.Fatal("a refusal on a new endpoint kept the old forbidden-only state")
	}
}

// agy-reader#jqbm Option 2, release when no longer listed: a conversation that
// disappears and comes back at the same path is judged afresh.
func TestWatchForbiddenOnlyReleasedWhenNoLongerListed(t *testing.T) {
	root, denied := forbiddenOnlyStore(t)
	d := newAuthDaemon(t, "valid", http.StatusUnauthorized)
	d.forbid("denied")
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)
	establishForbiddenOnly(t, w, &logs)

	if err := os.Remove(denied); err != nil {
		t.Fatal(err)
	}
	assertTick(t, w, &logs, "poll without denied", false, 0)
	seedPB(t, root, "conversations", "denied", time.Now())
	assertTick(t, w, &logs, "refusal after denied is listed again", false, 1)
	if !w.AuthBlocked {
		t.Fatal("a conversation listed again kept its old forbidden-only state")
	}
}

// agy-reader#ct49: the daemon returns the trajectory, so it accepted the
// credential, and only the follow-up request for the remaining steps is
// refused. That refusal does not count toward the idle timeout, and once the
// follow-up is allowed the conversation syncs.
func TestWatchRefusedStepPageAfterTrajectoryKeepsWatching(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		name := map[bool]string{false: "direct", true: "proxied"}[proxied]
		t.Run(name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
			root := t.TempDir()
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			var pagesAllowed atomic.Bool
			var pageRefusals, listings atomic.Int32
			step := daemon.Step{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(daemon.CSRFHeader) != "valid" {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
					listings.Add(1)
					// A reverse proxy that forbids the listing: only the
					// trajectory response can show the credential works.
					http.Error(w, "forbidden by reverse proxy", http.StatusForbidden)
				case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
					_, _ = io.WriteString(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
					_, _ = io.WriteString(w, `{"trajectory":{"cascadeId":"aaa","steps":[],"metadata":{}},"numTotalSteps":1}`)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
					if !pagesAllowed.Load() {
						pageRefusals.Add(1)
						http.Error(w, "forbidden by reverse proxy", http.StatusForbidden)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"steps": []daemon.Step{step}})
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			client := daemon.NewClient(srv.URL)
			if proxied {
				proxyURL, err := url.Parse(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
				t.Cleanup(transport.CloseIdleConnections)
				client = daemon.NewClient("http://daemon.invalid:41234")
				client.HTTP.Transport = transport
			}
			var logs bytes.Buffer
			w := authWatcher(t, root, client, &logs)

			for poll := 1; poll <= 4; poll++ {
				assertTick(t, w, &logs, "poll with the step page refused", false, 0)
				if w.AuthBlocked {
					t.Fatal("a refused step page blocked a daemon that had just returned the trajectory")
				}
			}
			if pageRefusals.Load() == 0 {
				t.Fatalf("fixture never refused the step page\n%s", logs.String())
			}
			pagesAllowed.Store(true)
			assertTick(t, w, &logs, "poll with the step page allowed", false, 0)
			if _, err := os.Stat(filepath.Join(root, "conversations", "aaa.trajectory.json")); err != nil {
				t.Fatalf("conversation did not sync once the step page was allowed: %v\n%s", err, logs.String())
			}
		})
	}
}

// agy-reader#ct49: the same holds when the daemon returns the presentation
// trajectory and refuses only the second, full-verbosity trajectory request.
func TestWatchRefusedFullTrajectoryAfterPresentationKeepsWatching(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	var fullAllowed atomic.Bool
	var fullRefusals atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != "valid" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			if bytes.Contains(body, []byte("CLIENT_TRAJECTORY_VERBOSITY_FULL")) && !fullAllowed.Load() {
				fullRefusals.Add(1)
				http.Error(w, "forbidden by reverse proxy", http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(daemon.GetCascadeTrajectoryResponse{
				Trajectory: daemon.Trajectory{
					CascadeID: "aaa",
					Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(srv.URL), &logs)

	for poll := 1; poll <= 4; poll++ {
		assertTick(t, w, &logs, "poll with the full trajectory refused", false, 0)
		if w.AuthBlocked {
			t.Fatal("a refused full trajectory blocked a daemon that had just returned the presentation")
		}
	}
	if fullRefusals.Load() == 0 {
		t.Fatalf("fixture never refused the full trajectory\n%s", logs.String())
	}
	fullAllowed.Store(true)
	assertTick(t, w, &logs, "poll with the full trajectory allowed", false, 0)
	if _, err := os.Stat(filepath.Join(root, "conversations", "aaa.trajectory.json")); err != nil {
		t.Fatalf("conversation did not sync once the full trajectory was allowed: %v\n%s", err, logs.String())
	}
}

// agy-reader#jqbm: with every conversation refused, a poll tries each pending
// conversation once (so a refused conversation cannot hide one the daemon
// serves), logs one authentication failure, and the watch still expires at its
// idle timeout.
func TestWatchEveryConversationRefusedTriesEachOncePerPoll(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	now := time.Now()
	for i, id := range []string{"a", "b", "c"} {
		seedPB(t, root, "conversations", id, now.Add(-time.Duration(i)*time.Minute))
	}
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	for poll, want := range []bool{false, false, true} {
		before := d.rejects.Load()
		logs.Reset()
		assertTick(t, w, &logs, "rejected poll", want, poll+1)
		if n := d.rejects.Load() - before; n != 3 {
			t.Fatalf("poll %d sent %d rejected requests, want one per conversation (3)", poll+1, n)
		}
		if n := strings.Count(logs.String(), "authentication failed; sync blocked"); n != 1 {
			t.Fatalf("poll %d logged %d authentication failures, want 1:\n%s", poll+1, n, logs.String())
		}
	}
}

// agy-reader#04v7: through a forward proxy, an empty reply is not a trajectory.
// The presentation request answers 200 `{}` (or an envelope with only a step
// count), but the follow-up request and the listing reject the credential. The
// daemon never returned a conversation with this credential, so the refusal
// counts toward the idle timeout and the watch expires.
func TestWatchProxiedEmptyReplyBeforeRefusalExpiresIdle(t *testing.T) {
	for _, tc := range []struct{ name, presentation string }{
		{"empty envelope then full refused", `{}`},
		{"step count only then page refused", `{"numTotalSteps":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateTestHome(t)
			t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "rejected")
			root := t.TempDir()
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			var listings, refusals atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				switch {
				case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
					listings.Add(1)
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
					_, _ = io.WriteString(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
					if bytes.Contains(body, []byte("CLIENT_TRAJECTORY_VERBOSITY_FULL")) {
						refusals.Add(1)
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					_, _ = io.WriteString(w, tc.presentation)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
					refusals.Add(1)
					http.Error(w, "unauthorized", http.StatusUnauthorized)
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
			w := authWatcher(t, root, client, &logs)

			for poll, want := range []bool{false, false, true} {
				assertTick(t, w, &logs, "poll with an empty reply before the refusal", want, poll+1)
				if !w.AuthBlocked {
					t.Fatalf("poll %d: an empty reply before a refusal counted as the daemon serving the conversation\n%s", poll+1, logs.String())
				}
			}
			if refusals.Load() == 0 || listings.Load() == 0 {
				t.Fatalf("fixture refusals=%d listings=%d, want both sent\n%s", refusals.Load(), listings.Load(), logs.String())
			}
		})
	}
}

// proxiedClient reaches handler through itself acting as a forward proxy for
// a daemon URL that does not resolve.
func proxiedClient(t *testing.T, handler http.HandlerFunc) *daemon.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	proxyURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	client := daemon.NewClient("http://daemon.invalid:41234")
	client.HTTP.Transport = transport
	return client
}

// agy-reader#vefv: the first reply carries only a step count, but the first
// step page returns a real step, so the daemon served conversation data with
// the credential. The refused second page and listing do not count toward the
// idle timeout, even one interval long.
func TestWatchPageRefusalAfterServedStepKeepsWatching(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	step := daemon.Step{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}}
	raw, err := json.Marshal(daemon.Trajectory{CascadeID: "aaa", Steps: []daemon.Step{step, step}})
	if err != nil {
		t.Fatal(err)
	}
	testfixture.LegacySource(t, filepath.Join(dir, "aaa.pb"), raw)
	var pages atomic.Int32
	client := proxiedClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			StepOffset int `json:"stepOffset"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			http.Error(w, "forbidden", http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			_, _ = io.WriteString(w, `{"numTotalSteps":2}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			pages.Add(1)
			if req.StepOffset == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{"steps": []daemon.Step{step}})
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	})
	var logs bytes.Buffer
	w := authWatcher(t, root, client, &logs)
	w.IdleTimeout = w.Interval
	assertTick(t, w, &logs, "poll with the second step page refused", false, 0)
	if w.AuthBlocked || pages.Load() < 2 {
		t.Fatalf("blocked=%v pages=%d: a refused page after a served step blocked the credential\n%s", w.AuthBlocked, pages.Load(), logs.String())
	}
}

// agy-reader#14mp: a reverse proxy answers 200 {} to every request for
// `empty` and 401 for `denied`. Two empty replies are not a trajectory, so
// `denied` is not forbidden-only and the watch expires at its idle timeout.
func TestWatchEmptyRepliesDoNotExcuseRefusal(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "empty", now.Add(-time.Hour))
	seedPB(t, root, "conversations", "denied", now.Add(-2*time.Hour))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CascadeID string `json:"cascadeId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.CascadeID == "denied" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := authWatcher(t, root, daemon.NewClient(srv.URL), &logs)
	for poll, want := range []bool{false, false, true} {
		assertTick(t, w, &logs, "poll with empty replies beside a refusal", want, poll+1)
	}
	if len(w.forbiddenOnly) != 0 {
		t.Fatalf("empty replies marked a refusal forbidden-only: %v\n%s", w.forbiddenOnly, logs.String())
	}
}

// agy-reader#3qj2: the compact binary reply has an empty trajectory field
// whose record totals match the source. It carries no identity and no step,
// so the refused step page counts as a rejected credential through the proxy
// and the watch expires at its idle timeout.
func TestWatchEmptyBinaryTranscriptBeforeRefusalExpiresIdle(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, _, db := unsupportedProjectionFixture(t)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	var binary, refusals atomic.Int32
	client := proxiedClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get("Content-Type") == "application/proto":
			binary.Add(1)
			_, _ = w.Write([]byte{0x0a, 0x00, 0x18, 0x01, 0x28, 0x01})
		default:
			refusals.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	})
	var logs bytes.Buffer
	w := authWatcher(t, root, client, &logs)
	for poll, want := range []bool{false, false, true} {
		assertTick(t, w, &logs, "poll with an empty binary transcript before the refusal", want, poll+1)
	}
	if binary.Load() == 0 || refusals.Load() == 0 {
		t.Fatalf("fixture binary=%d refusals=%d, want both\n%s", binary.Load(), refusals.Load(), logs.String())
	}
}

// agy-reader#qv0r: through a forward proxy, a listing that answers without
// checking the token does not prove the token works (Matt, 2026-12-08: "reset
// the failure count only when an authenticated fetch returns a conversation").
// With an expired token, an open listing and HTTP 401 on every fetch, the
// rejection counts toward the idle timeout and the watch expires.
func TestWatchProxiedOpenListingDoesNotExcuseRejectedFetches(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newer", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	d.openListing.Store(true)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, true), &logs)

	for poll, want := range []bool{false, false, true} {
		assertTick(t, w, &logs, "proxied poll with an open listing and refused fetches", want, poll+1)
		if !w.AuthBlocked {
			t.Fatalf("poll %d: an open listing cleared the authentication block\n%s", poll+1, logs.String())
		}
	}
	if d.listings.Load() == 0 || d.rejects.Load() == 0 {
		t.Fatalf("fixture listings=%d rejects=%d, want the open listing answered and the fetches refused\n%s", d.listings.Load(), d.rejects.Load(), logs.String())
	}
	if !strings.Contains(logs.String(), "daemon rejected authentication for ~30ms; root is idle") {
		t.Fatalf("idle line does not name the rejection:\n%s", logs.String())
	}
}

// agy-reader#qv0r: a proxied poll with nothing to fetch sends the listing to
// check reachability, but a listing alone does not clear a rejection from an
// earlier poll. The poll keeps counting toward the idle timeout.
func TestWatchProxiedNoFetchListingKeepsAuthBlock(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	pb := seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	d.openListing.Store(true)
	// The rejected poll's own listing is refused, so only the next poll's
	// listing could clear the block.
	d.forbidListing.Store(true)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, true), &logs)

	assertTick(t, w, &logs, "rejected poll", false, 1)
	if !w.AuthBlocked {
		t.Fatal("a rejected fetch did not mark the watch authentication-blocked")
	}
	if err := os.Remove(pb); err != nil {
		t.Fatal(err)
	}
	d.forbidListing.Store(false)
	before := d.listings.Load()
	assertTick(t, w, &logs, "proxied poll with nothing to fetch", false, 2)
	if !w.AuthBlocked {
		t.Fatalf("a proxied listing cleared the authentication block\n%s", logs.String())
	}
	if d.listings.Load() == before {
		t.Fatalf("the poll with nothing to fetch sent no listing through the proxy\n%s", logs.String())
	}
	assertTick(t, w, &logs, "second proxied poll with nothing to fetch", true, 3)
}

// agy-reader#qv0r: through a forward proxy, a fetch that returns a conversation
// with the credential still clears the rejection and the failure streak.
func TestWatchProxiedServedFetchClearsAuthBlock(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "expired-token")
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	d := newAuthDaemon(t, "fresh-token", http.StatusUnauthorized)
	d.openListing.Store(true)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, true), &logs)

	assertTick(t, w, &logs, "rejected poll 1", false, 1)
	assertTick(t, w, &logs, "rejected poll 2", false, 2)
	// The daemon accepts the watcher's token again: the next fetch returns
	// the conversation.
	accepted := "expired-token"
	d.token.Store(&accepted)
	assertTick(t, w, &logs, "served poll", false, 0)
	if w.AuthBlocked {
		t.Fatalf("a served fetch left the watch authentication-blocked\n%s", logs.String())
	}
	if _, err := os.Stat(filepath.Join(root, "conversations", "aaa.trajectory.json")); err != nil {
		t.Fatalf("the served fetch did not sync: %v\n%s", err, logs.String())
	}
	assertTick(t, w, &logs, "up-to-date poll", false, 0)
}
