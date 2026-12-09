package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/watcher"
)

// heldRefusalDaemon answers the trajectory RPCs with the unsupported projection
// payload, so the watcher holds the source after its first fetch, and answers
// the read-only GetAllCascadeTrajectories RPC that probes it. rpcs counts the
// trajectory RPCs, probes the probe. Other paths get 404. With token set, a
// request without that CSRF token gets 403. Once gone is set, every request
// gets 502, as from a proxy whose daemon has disappeared.
type heldRefusalDaemon struct {
	token  string
	rpcs   atomic.Int64
	probes atomic.Int64
	gone   atomic.Bool
}

func (d *heldRefusalDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.gone.Load() {
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return
	}
	if d.token != "" && r.Header.Get(daemon.CSRFHeader) != d.token {
		http.Error(w, "missing CSRF token", http.StatusForbidden)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
		d.rpcs.Add(1)
		io.WriteString(w, `{}`)
	case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
		d.rpcs.Add(1)
		w.Write(append(append([]byte(`{"trajectory":`), unsupportedProjectionPayload("first")...), '}'))
	case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
		d.probes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"trajectorySummaries":{}}`)
	default:
		http.NotFound(w, r)
	}
}

// lockedBuffer collects a child process's stderr while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startProxiedWatch runs the real watch command in a child process (the test
// binary in CLI mode), so Go's default transport reads HTTP_PROXY fresh. The
// daemon host does not resolve; only the proxy reaches it. extraEnv is added
// to the child's environment.
func startProxiedWatch(t *testing.T, root, proxyURL string, extraEnv ...string) (logs *lockedBuffer, exited <-chan struct{}) {
	t.Helper()
	return startWatchCLI(t, proxiedWatchEnv(proxyURL, extraEnv...), "--root", root, "--watch-interval=1s", "--watch-idle-timeout=2s")
}

// proxiedWatchEnv is startProxiedWatch's child environment, for a test that
// passes its own watch flags to startWatchCLI.
func proxiedWatchEnv(proxyURL string, extraEnv ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "REQUEST_METHOD",
			"ANTIGRAVITY_DAEMON_URL", "ANTIGRAVITY_CSRF_TOKEN", "ANTIGRAVITY_CLI_ROOT":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"AGY_READER_TEST_AS_CLI=1",
		"ANTIGRAVITY_DAEMON_URL=http://daemon.invalid:41234",
		"HTTP_PROXY="+proxyURL,
		"NO_PROXY=",
	)
	return append(env, extraEnv...)
}

func startWatchCLI(t *testing.T, env []string, args ...string) (logs *lockedBuffer, exited <-chan struct{}) {
	t.Helper()
	_, logs, exited = startWatchProcess(t, env, args...)
	return logs, exited
}

// startWatchProcess is startWatchCLI, also returning the child so a test can
// stop it before starting another watcher on the same store.
func startWatchProcess(t *testing.T, env []string, args ...string) (cmd *exec.Cmd, logs *lockedBuffer, exited <-chan struct{}) {
	t.Helper()
	cmd = exec.Command(os.Args[0], append([]string{"--watch"}, args...)...)
	cmd.Env = env
	logs = &lockedBuffer{}
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-done
	})
	return cmd, logs, done
}

// waitForLog waits until logs satisfy ok, failing if the child exits first or
// the deadline passes.
func waitForLog(t *testing.T, logs *lockedBuffer, exited <-chan struct{}, what string, ok func(string) bool) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for !ok(logs.String()) {
		select {
		case <-exited:
			if ok(logs.String()) {
				return
			}
			t.Fatalf("watcher exited before %s:\n%s", what, logs.String())
		case <-deadline:
			t.Fatalf("timed out waiting for %s:\n%s", what, logs.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// A daemon reachable only through HTTP_PROXY keeps the watcher alive after its
// one source is held. The held ticks make no RPC, so the reachability check
// must go the way the RPC client does; a direct dial of the unresolvable
// daemon host counted each held tick as idle and exited after the 2s timeout
// (review finding rv-bgjm.1).
func TestWatchHeldRefusalKeepsProxyReachableDaemonAlive(t *testing.T) {
	t.Parallel()
	root, _, _ := unsupportedProjectionFixture(t)
	d := &heldRefusalDaemon{}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	logs, exited := startProxiedWatch(t, root, proxy.URL)
	waitForLog(t, logs, exited, "the refusal to be held", func(s string) bool {
		return strings.Contains(s, "not retrying until its source or the daemon endpoint changes")
	})
	held := d.rpcs.Load()
	if held == 0 {
		t.Fatalf("source was not fetched through the proxy:\n%s", logs.String())
	}
	// The initial tick plus three held ones: past the 2s idle timeout.
	waitForLog(t, logs, exited, "three held ticks", func(s string) bool {
		return strings.Count(s, "tick: ") >= 4
	})
	select {
	case <-exited:
		t.Fatalf("watcher exited while the daemon was reachable through the proxy:\n%s", logs.String())
	default:
	}
	if s := logs.String(); strings.Contains(s, "unreachable") || strings.Contains(s, "exiting") {
		t.Fatalf("proxy-reachable daemon reported unreachable:\n%s", s)
	}
	if got := d.rpcs.Load(); got != held {
		t.Fatalf("held source fetched again through the proxy: %d RPCs, want %d", got, held)
	}
	if d.probes.Load() == 0 {
		t.Fatalf("held ticks did not probe the daemon through the proxy:\n%s", logs.String())
	}
}

// A daemon that requires its CSRF token stays reachable on held ticks when the
// token is configured: the probe carries the token like the RPCs do. A
// tokenless probe got 403 and the watcher exited on its idle timeout (review
// finding rv-rc1b.2).
func TestWatchHeldRefusalKeepsCSRFDaemonBehindProxyAlive(t *testing.T) {
	t.Parallel()
	root, _, _ := unsupportedProjectionFixture(t)
	d := &heldRefusalDaemon{token: "test-csrf-token"}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	logs, exited := startProxiedWatch(t, root, proxy.URL, "ANTIGRAVITY_CSRF_TOKEN="+d.token)
	waitForLog(t, logs, exited, "the refusal to be held", func(s string) bool {
		return strings.Contains(s, "not retrying until its source or the daemon endpoint changes")
	})
	held := d.rpcs.Load()
	if held == 0 {
		t.Fatalf("source was not fetched through the proxy:\n%s", logs.String())
	}
	waitForLog(t, logs, exited, "three held ticks", func(s string) bool {
		return strings.Count(s, "tick: ") >= 4
	})
	select {
	case <-exited:
		t.Fatalf("watcher exited while the daemon accepted its token through the proxy:\n%s", logs.String())
	default:
	}
	if s := logs.String(); strings.Contains(s, "unreachable") || strings.Contains(s, "exiting") {
		t.Fatalf("daemon accepting the configured token reported unreachable:\n%s", s)
	}
	if got := d.rpcs.Load(); got != held {
		t.Fatalf("held source fetched again through the proxy: %d RPCs, want %d", got, held)
	}
	if d.probes.Load() == 0 {
		t.Fatalf("held ticks did not probe the daemon through the proxy:\n%s", logs.String())
	}
}

// When the proxy can no longer reach the daemon behind it, held ticks count as
// idle again and the watcher exits on its idle timeout.
func TestWatchHeldRefusalExitsWhenDaemonBehindProxyIsGone(t *testing.T) {
	t.Parallel()
	root, _, _ := unsupportedProjectionFixture(t)
	d := &heldRefusalDaemon{}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	logs, exited := startProxiedWatch(t, root, proxy.URL)
	waitForLog(t, logs, exited, "the refusal to be held", func(s string) bool {
		return strings.Contains(s, "not retrying until its source or the daemon endpoint changes")
	})
	d.gone.Store(true)
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("watcher kept running with the daemon behind the proxy gone:\n%s", logs.String())
	}
	if s := logs.String(); !strings.Contains(s, "daemon error 502") || !strings.Contains(s, "all roots idle") {
		t.Fatalf("exit not caused by the unreachable daemon:\n%s", s)
	}
}

// A proxy that answers the probe itself and never forwards it says nothing
// about the daemon, whatever its status code. With a source refused before any
// RPC, that probe is the only contact, and the watcher must exit on its idle
// timeout rather than run forever: a 407 asking for the proxy's credentials
// (review finding rv-by1c.1), a 200 login page (review finding rv-rc1b.1),
// a 200 JSON object that is not the RPC's response (review finding rv-8grd.1),
// or a 401 or 403 of the proxy's own, which looks the same as the daemon
// refusing the token (agy-reader#c8vx).
func TestWatchUnreadableSourceExitsWhenOnlyProxyAnswers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer  http.HandlerFunc
		wantLog string
	}{
		"proxy authentication": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Proxy-Authenticate", `Basic realm="proxy"`)
				http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
			},
			wantLog: "daemon error 407",
		},
		"proxy policy refusal": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "access denied by proxy policy", http.StatusForbidden)
			},
			wantLog: "HTTP 403",
		},
		"proxy login required": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="gateway"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			},
			wantLog: "HTTP 401",
		},
		"login page": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, "<html><body>Sign in to continue</body></html>")
			},
			wantLog: "unmarshal GetAllCascadeTrajectories response",
		},
		"unrelated json object": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"error":"upstream unavailable"}`)
			},
			wantLog: "not a GetAllCascadeTrajectories response",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, _, db := completeFixture(t)
			testfixture.Exec(t, db, "PRAGMA user_version=2")
			var probes atomic.Int64
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				probes.Add(1)
				tc.answer(w, r)
			}))
			t.Cleanup(proxy.Close)

			logs, exited := startProxiedWatch(t, root, proxy.URL)
			select {
			case <-exited:
			case <-time.After(15 * time.Second):
				t.Fatalf("watcher kept running while only the proxy answered:\n%s", logs.String())
			}
			if probes.Load() == 0 {
				t.Fatalf("reachability probe did not go through the proxy:\n%s", logs.String())
			}
			if s := logs.String(); !strings.Contains(s, tc.wantLog) || !strings.Contains(s, "all roots idle") {
				t.Fatalf("exit not caused by the proxy's own answer:\n%s", s)
			}
		})
	}
}

// A proxied probe counts as reachable only when the daemon's read-only RPC
// succeeds with a response message, sent with the client's CSRF token. Any
// answer the proxy gives on its own fails, whatever its status: an error, a
// login page served as 200, a redirect to one (not followed), or a body that
// is not the RPC's response.
func TestClientReachesDaemonThroughProxyNeedsRPCResponse(t *testing.T) {
	t.Parallel()
	const token = "test-csrf-token"
	rpc := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"trajectorySummaries":{}}`)
	}
	status := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Error(w, body, code) }
	}
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		token  string
		want   bool
	}{
		"rpc response":       {answer: rpc, want: true},
		"empty rpc response": {answer: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) }, want: true},
		"rpc response with sessions": {answer: func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"trajectorySummaries":{"c1":{"summary":"s"}},"newerField":1}`)
		}, want: true},
		"rpc response with token": {answer: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(daemon.CSRFHeader) != token {
				http.Error(w, "missing CSRF token", http.StatusForbidden)
				return
			}
			rpc(w, r)
		}, token: token, want: true},
		"login page as 200": {answer: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html><body>Sign in to continue</body></html>")
		}},
		"redirect to login page": {answer: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/login" {
				rpc(w, r)
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
		}},
		"unrelated json object": {answer: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"error":"upstream unavailable"}`)
		}},
		"null summaries":        {answer: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"trajectorySummaries":null}`) }},
		"null body":             {answer: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `null`) }},
		"json array":            {answer: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) }},
		"empty body":            {answer: func(w http.ResponseWriter, r *http.Request) {}},
		"missing token":         {answer: status(http.StatusForbidden, "missing CSRF token")},
		"daemon auth":           {answer: status(http.StatusUnauthorized, "missing CSRF token")},
		"not found":             {answer: status(http.StatusNotFound, "404 page not found")},
		"proxy authentication":  {answer: status(http.StatusProxyAuthRequired, "proxy authentication required")},
		"proxy bad gateway":     {answer: status(http.StatusBadGateway, "upstream unreachable")},
		"proxy gateway timeout": {answer: status(http.StatusGatewayTimeout, "upstream timed out")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proxy := httptest.NewServer(tc.answer)
			t.Cleanup(proxy.Close)
			proxyURL, err := url.Parse(proxy.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
			t.Cleanup(transport.CloseIdleConnections)
			client := daemon.NewClient("http://daemon.invalid:41234")
			client.HTTP.Transport = transport
			client.CSRFToken = tc.token
			err = daemon.ReachesDaemon(t.Context(), client)
			if got := err == nil; got != tc.want {
				t.Fatalf("reachable=%v (err %v), want %v", got, err, tc.want)
			}
		})
	}
}

// A held source does not hide a directly reachable daemon that has died: the
// held tick's dial fails and counts toward the idle timeout.
func TestWatchHeldRefusalDoesNotHideDeadDaemon(t *testing.T) {
	root, _, _ := unsupportedProjectionFixture(t)
	srv := httptest.NewServer(&heldRefusalDaemon{})
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.IdleTimeout = time.Second

	if w.Tick() || w.ConsecutiveFailures != 0 {
		t.Fatalf("reachable daemon treated as idle on the refused fetch:\n%s", logs.String())
	}
	if w.Tick() || w.ConsecutiveFailures != 0 {
		t.Fatalf("reachable daemon treated as idle on a held tick:\n%s", logs.String())
	}
	srv.Close()
	// The idle timeout equals the interval, so a root expires on its second
	// counted poll (agy-reader#kgvv). An earlier counted poll makes this one
	// the expiring poll.
	w.IdleTicks = 1
	if !w.Tick() || w.ConsecutiveFailures != 1 {
		t.Fatalf("held source hid a dead daemon (failures=%d):\n%s", w.ConsecutiveFailures, logs.String())
	}
}

// A held tick's probe refused with 403 through a proxy counts toward the idle
// timeout, even when the daemon behind the proxy is alive and has only rotated
// its CSRF token. Nothing known about the daemon's own refusal tells it apart
// from a proxy answering 401 or 403 on its own, and treating that answer as a
// live daemon would keep an absent daemon's watcher running forever (see
// TestWatchUnreadableSourceExitsWhenOnlyProxyAnswers). So the watcher exits,
// and a relaunch with the current token reaches the daemon again. Review
// finding rv-8grd.2 asked for the watcher to stay alive; this documents why it
// does not.
func TestWatchHeldRefusalProbeAuthFailureExpiresAndRelaunchRecovers(t *testing.T) {
	t.Parallel()
	root, _, _ := unsupportedProjectionFixture(t)
	d := &heldRefusalDaemon{}
	var token atomic.Pointer[string]
	oldToken, newToken := "old-token", "new-token"
	token.Store(&oldToken)
	var rejected atomic.Int64
	// The daemon checks its current token; the proxy forwards everything.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != *token.Load() {
			rejected.Add(1)
			http.Error(w, "missing CSRF token", http.StatusForbidden)
			return
		}
		d.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)

	logs, exited := startProxiedWatch(t, root, proxy.URL, "ANTIGRAVITY_CSRF_TOKEN="+oldToken)
	waitForLog(t, logs, exited, "the refusal to be held", func(s string) bool {
		return strings.Contains(s, "not retrying until its source or the daemon endpoint changes")
	})
	held := d.rpcs.Load()
	token.Store(&newToken)
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("watcher kept running on a probe refused with 403 through a proxy:\n%s", logs.String())
	}
	s := logs.String()
	if !strings.Contains(s, "HTTP 403") || !strings.Contains(s, "all roots idle") {
		t.Fatalf("exit not caused by the refused probe:\n%s", s)
	}
	if strings.Contains(s, "authentication failed; sync blocked") {
		t.Fatalf("refused probe handled as a live daemon's authentication failure:\n%s", s)
	}
	if rejected.Load() == 0 {
		t.Fatalf("held ticks did not probe the daemon after the token rotation:\n%s", s)
	}
	if got := d.rpcs.Load(); got != held {
		t.Fatalf("held source fetched again: %d RPCs, want %d", got, held)
	}

	// A relaunch with the current token reaches the daemon and holds the
	// source again, so it fetches it once more.
	relogs, reexited := startProxiedWatch(t, root, proxy.URL, "ANTIGRAVITY_CSRF_TOKEN="+newToken)
	waitForLog(t, relogs, reexited, "the relaunched watcher to hold the refusal", func(s string) bool {
		return strings.Contains(s, "not retrying until its source or the daemon endpoint changes")
	})
	if got := d.rpcs.Load(); got <= held {
		t.Fatalf("relaunched watcher did not reach the daemon: %d RPCs, want more than %d\n%s", got, held, relogs.String())
	}
	if s := relogs.String(); strings.Contains(s, "HTTP 403") {
		t.Fatalf("relaunched watcher refused with the current token:\n%s", s)
	}
}

// A proxy that answers every fetch itself, with no daemon behind it, keeps
// nothing alive. The source is an ordinary stale .pb, so the watcher sends the
// trajectory RPCs rather than only the held-tick probe. The proxy's answer
// says nothing about the daemon, so the fetch does not count as contact; the
// tick probes the daemon through the proxy, the probe fails, and the watcher
// exits on its idle timeout. Before agy-reader#s2w1, a 401 or 403 was handled
// as a live daemon's authentication failure and a 407 (agy-reader#7s4a) or
// 502 as a daemon's refusal, and each kept the watcher running forever. So did
// a 502 whose body the proxy cut short (review finding rv-b9d6.1) and a login
// page served as 200.
func TestWatchFetchExitsWhenOnlyProxyAnswers(t *testing.T) {
	t.Parallel()
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if code == http.StatusProxyAuthRequired {
				w.Header().Set("Proxy-Authenticate", `Basic realm="proxy"`)
			}
			http.Error(w, "answered by the proxy", code)
		}
	}
	for name, tc := range map[string]struct {
		answer  http.HandlerFunc
		wantLog string
	}{
		"proxy login required 401": {answer: status(http.StatusUnauthorized), wantLog: "HTTP 401 on LoadTrajectory"},
		"proxy policy refusal 403": {answer: status(http.StatusForbidden), wantLog: "HTTP 403 on LoadTrajectory"},
		"proxy authentication 407": {answer: status(http.StatusProxyAuthRequired), wantLog: "daemon error 407 on LoadTrajectory"},
		"proxy bad gateway 502":    {answer: status(http.StatusBadGateway), wantLog: "daemon error 502 on LoadTrajectory"},
		"proxy cuts a 502 short": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "100")
				w.Header().Set("Connection", "close")
				w.WriteHeader(http.StatusBadGateway)
				io.WriteString(w, "upstream unreachable")
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				conn, _, err := http.NewResponseController(w).Hijack()
				if err == nil {
					conn.Close()
				}
			},
			wantLog: "daemon error 502 on LoadTrajectory: upstream unreachable (response body cut short",
		},
		"proxy login page 200": {
			answer: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, "<html><body>Sign in to continue</body></html>")
			},
			wantLog: "unmarshal LoadTrajectory response",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			var fetches, probes atomic.Int64
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
					probes.Add(1)
				} else {
					fetches.Add(1)
				}
				tc.answer(w, r)
			}))
			t.Cleanup(proxy.Close)

			start := time.Now()
			logs, exited := startProxiedWatch(t, root, proxy.URL)
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
				t.Fatalf("watcher kept running 10s after start with a 2s idle timeout while only the proxy answered:\n%s", logs.String())
			}
			s := logs.String()
			if fetches.Load() == 0 || probes.Load() == 0 {
				t.Fatalf("expected the fetch and the probe to go through the proxy: fetches=%d probes=%d\n%s", fetches.Load(), probes.Load(), s)
			}
			if !strings.Contains(s, tc.wantLog) || !strings.Contains(s, "all roots idle") {
				t.Fatalf("exit not caused by the proxy's own answer to the fetch:\n%s", s)
			}
			t.Logf("exited %.1fs after start", time.Since(start).Seconds())
		})
	}
}

// A daemon reachable only through a proxy keeps the watcher alive while it
// answers RPCs, even when it refuses or fails the fetch itself: the fetch's
// status does not count as contact through a proxy, but the probe that
// follows reaches the daemon, so the tick is not idle.
func TestWatchFetchStatusKeepsProxiedDaemonAlive(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		load, get func(w http.ResponseWriter)
		wantLog   string
		wantProbe bool
	}{
		"daemon serves the fetch": {
			load:    func(w http.ResponseWriter) { io.WriteString(w, `{}`) },
			get:     func(w http.ResponseWriter) { io.WriteString(w, `{"trajectory":{"cascadeId":"aaa"}}`) },
			wantLog: "synced aaa",
		},
		"daemon refuses the load": {
			load: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"code":"not_found","message":"cascade not found"}`)
			},
			get:       func(w http.ResponseWriter) { io.WriteString(w, `{}`) },
			wantLog:   "daemon error 404 on LoadTrajectory: cascade not found",
			wantProbe: true,
		},
		"daemon's error quotes a refused connection": {
			load: func(w http.ResponseWriter) { io.WriteString(w, `{}`) },
			get: func(w http.ResponseWriter) {
				http.Error(w, "dial tcp 10.0.0.1:443: connect: connection refused", http.StatusBadGateway)
			},
			wantLog:   "daemon error 502 on GetCascadeTrajectory: dial tcp 10.0.0.1:443: connect: connection refused",
			wantProbe: true,
		},
		"daemon fails the get": {
			load:      func(w http.ResponseWriter) { io.WriteString(w, `{}`) },
			get:       func(w http.ResponseWriter) { http.Error(w, "internal error", http.StatusInternalServerError) },
			wantLog:   "daemon error 500 on GetCascadeTrajectory",
			wantProbe: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
			var probes atomic.Int64
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
					tc.load(w)
				case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
					tc.get(w)
				case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
					probes.Add(1)
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"trajectorySummaries":{}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(proxy.Close)

			logs, exited := startProxiedWatch(t, root, proxy.URL)
			waitForLog(t, logs, exited, "the fetch's outcome", func(s string) bool {
				return strings.Contains(s, tc.wantLog)
			})
			// The initial tick plus three more: past the 2s idle timeout.
			waitForLog(t, logs, exited, "four ticks", func(s string) bool {
				return strings.Count(s, "tick: ") >= 4
			})
			select {
			case <-exited:
				t.Fatalf("watcher exited while the daemon answered RPCs through the proxy:\n%s", logs.String())
			default:
			}
			if s := logs.String(); strings.Contains(s, "unreachable") || strings.Contains(s, "not confirmed") || strings.Contains(s, "exiting") {
				t.Fatalf("daemon answering RPCs through the proxy reported unreachable:\n%s", s)
			}
			if tc.wantProbe && probes.Load() == 0 {
				t.Fatalf("the fetch's status was counted as contact instead of probing the daemon:\n%s", logs.String())
			}
		})
	}
}

// Through a proxy, only a success or a refusal of the daemon's accepted
// answers counts as contact. A direct (loopback) connection's failed answer can
// only come from the daemon, so it counts as before; a source refused before
// any RPC never does.
func TestFetchContactedDaemon(t *testing.T) {
	t.Parallel()
	status := func(code int) error {
		return fmt.Errorf("LoadTrajectory: %w", &daemon.StatusError{Method: "LoadTrajectory", StatusCode: code})
	}
	readErr := errors.New("LoadTrajectory: read response: unexpected EOF")
	unmarshalErr := errors.New("LoadTrajectory: unmarshal LoadTrajectory response: invalid character '<'")
	beforeRPC := &session.CompletenessError{BeforeRPC: true}
	afterRPC := &session.CompletenessError{}
	for _, tc := range []struct {
		name    string
		err     error
		proxied bool
		want    bool
	}{
		{"success direct", nil, false, true},
		{"success proxied", nil, true, true},
		{"401 direct", status(http.StatusUnauthorized), false, true},
		{"403 direct", status(http.StatusForbidden), false, true},
		{"502 direct", status(http.StatusBadGateway), false, true},
		{"401 proxied", status(http.StatusUnauthorized), true, false},
		{"403 proxied", status(http.StatusForbidden), true, false},
		{"407 proxied", status(http.StatusProxyAuthRequired), true, false},
		{"502 proxied", status(http.StatusBadGateway), true, false},
		{"cut-short body direct", readErr, false, true},
		{"cut-short body proxied", readErr, true, false},
		{"login page direct", unmarshalErr, false, true},
		{"login page proxied", unmarshalErr, true, false},
		{"content refusal before RPC", beforeRPC, false, false},
		{"content refusal before RPC proxied", beforeRPC, true, false},
		{"content refusal after RPC", afterRPC, false, true},
		{"content refusal after RPC proxied", afterRPC, true, true},
	} {
		if got := watcher.FetchContactedDaemon(tc.err, tc.proxied); got != tc.want {
			t.Errorf("%s: fetchContactedDaemon = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Through a forward proxy, an HTTP answer is not a refused connection, even
// when its message quotes one, so it reaches the reachability probe instead of
// counting the daemon as down. Over a direct connection it still counts, as
// before: a reverse proxy pinned as the daemon URL reports its stopped daemon
// that way (review finding rv-b3ad.1); the watcher then asks the daemon's
// listing RPC before counting an outage (see answerQuotesRefusal). A typed
// refusal wrapped beside it, as from a fallback fetch, and an untyped
// transport error count either way.
func TestIsConnRefusedThroughProxyIgnoresHTTPAnswers(t *testing.T) {
	t.Parallel()
	quoted := &daemon.StatusError{Method: "GetCascadeTrajectory", StatusCode: http.StatusBadGateway, Message: "dial tcp 10.0.0.1:443: connect: connection refused"}
	unknownHost := &daemon.StatusError{Method: "LoadTrajectory", StatusCode: http.StatusBadGateway, Message: "lookup upstream: no such host"}
	beside := fmt.Errorf("%w (fallback also failed: %w)", quoted, syscall.ECONNREFUSED)
	untyped := errors.New("call LoadTrajectory: dial tcp 127.0.0.1:1: connect: connection refused")
	for _, tc := range []struct {
		name    string
		err     error
		proxied bool
		want    bool
	}{
		{"proxied status quoting a refused connection", quoted, true, false},
		{"proxied status quoting an unknown host", unknownHost, true, false},
		{"direct status quoting a refused connection", quoted, false, true},
		{"direct status quoting an unknown host", unknownHost, false, true},
		{"proxied status beside a typed refusal", beside, true, true},
		{"untyped transport error proxied", untyped, true, true},
		{"untyped transport error direct", untyped, false, true},
	} {
		if got := watcher.IsConnRefused(tc.err, tc.proxied); got != tc.want {
			t.Errorf("%s: isConnRefused = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Over a direct connection, a 502 that quotes a refused connection still
// counts the daemon as down, as before: that is how a reverse proxy pinned as
// the daemon URL reports its stopped daemon, and the watcher must still idle
// out behind it (review finding rv-b3ad.1).
func TestWatchDirectReverseProxyReportingRefusedDaemonIsIdle(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "dial tcp 127.0.0.1:41235: connect: connection refused", http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	w := heldWatcher(t, root, srv.URL, &logs)
	w.IdleTimeout = time.Second
	// The idle timeout equals the interval, so a root expires on its second
	// counted poll (agy-reader#kgvv). An earlier counted poll makes this one
	// the expiring poll.
	w.IdleTicks = 1
	if !w.Tick() || w.ConsecutiveFailures != 1 {
		t.Fatalf("reverse proxy reporting a refused daemon not counted as idle (failures=%d):\n%s", w.ConsecutiveFailures, logs.String())
	}
	if !strings.Contains(logs.String(), "daemon unreachable") {
		t.Fatalf("missing unreachable diagnostic:\n%s", logs.String())
	}
}

// quotedRefusalDaemon is a daemon reached directly that answers its RPCs
// normally, except that GetCascadeTrajectory for each id in refuse answers 502
// with a message quoting a refused connection, as a relayed upstream error
// would. probes counts the listing RPC GetAllCascadeTrajectories.
type quotedRefusalDaemon struct {
	*httptest.Server
	refuse map[string]bool
	probes atomic.Int64
	mu     sync.Mutex
	loaded []string
}

func newQuotedRefusalDaemon(t *testing.T, refuse ...string) *quotedRefusalDaemon {
	t.Helper()
	d := &quotedRefusalDaemon{refuse: map[string]bool{}}
	for _, id := range refuse {
		d.refuse[id] = true
	}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CascadeID string `json:"cascadeId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			d.probes.Add(1)
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			d.mu.Lock()
			d.loaded = append(d.loaded, req.CascadeID)
			d.mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			if d.refuse[req.CascadeID] {
				http.Error(w, "dial tcp 10.0.0.1:443: connect: connection refused", http.StatusBadGateway)
				return
			}
			_, _ = fmt.Fprintf(w, `{"trajectory":{"cascadeId":%q}}`, req.CascadeID)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *quotedRefusalDaemon) loadedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.loaded...)
}

// A daemon reached directly that answers one conversation's fetch with a 502
// quoting a refused connection, while its own listing RPC still answers, is
// alive: that conversation is skipped on its own, the older conversation
// behind it still syncs, and the root does not idle out (agy-reader#1q4a,
// review finding rv-nsnx.1).
func TestWatchDirectDaemonQuotingRefusalForOneConversationKeepsSyncing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Minute))
	older := seedPB(t, root, "conversations", "bbb", time.Now().Add(-time.Hour))
	d := newQuotedRefusalDaemon(t, "aaa")
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.IdleTimeout = 2 * time.Second
	for i := 1; i <= 2; i++ {
		if w.Tick() {
			t.Fatalf("tick %d: root idled out while the daemon answers:\n%s", i, logs.String())
		}
		if w.ConsecutiveFailures != 0 || w.IdleTicks != 0 {
			t.Fatalf("tick %d: daemon contact not counted (failures=%d, idle ticks=%d):\n%s", i, w.ConsecutiveFailures, w.IdleTicks, logs.String())
		}
	}
	if _, err := os.Stat(strings.TrimSuffix(older, ".pb") + ".trajectory.json"); err != nil {
		t.Fatalf("older conversation not synced behind the failing one (loaded %v): %v\n%s", d.loadedIDs(), err, logs.String())
	}
	if strings.Contains(logs.String(), "daemon unreachable") {
		t.Fatalf("a live daemon was reported unreachable:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "watch: skip aaa") {
		t.Fatalf("failing conversation not reported as skipped:\n%s", logs.String())
	}
}

// Several conversations refused the same way in one tick cost one listing-RPC
// probe, whose answer is reused for the rest of that tick; the next tick asks
// again. The conversation behind them still syncs.
func TestWatchDirectQuotedRefusalsProbeDaemonOncePerTick(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "aaa", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "bbb", now.Add(-2*time.Minute))
	seedPB(t, root, "conversations", "ccc", now.Add(-3*time.Minute))
	last := seedPB(t, root, "conversations", "ddd", now.Add(-time.Hour))
	d := newQuotedRefusalDaemon(t, "aaa", "bbb", "ccc")
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.IdleTimeout = time.Second
	for i := int64(1); i <= 2; i++ {
		if w.Tick() || w.ConsecutiveFailures != 0 {
			t.Fatalf("tick %d: live daemon counted as down (failures=%d):\n%s", i, w.ConsecutiveFailures, logs.String())
		}
		if got := d.probes.Load(); got != i {
			t.Fatalf("after tick %d: %d listing-RPC probes, want %d:\n%s", i, got, i, logs.String())
		}
	}
	if _, err := os.Stat(strings.TrimSuffix(last, ".pb") + ".trajectory.json"); err != nil {
		t.Fatalf("conversation behind the refused ones not synced (loaded %v): %v\n%s", d.loadedIDs(), err, logs.String())
	}
	if got := strings.Count(logs.String(), "watch: skip "); got != 6 {
		t.Fatalf("%d skip lines over two ticks, want 6 (three per tick):\n%s", got, logs.String())
	}
}

// answerQuotesRefusal picks out a direct HTTP answer that only quotes a
// refused connection or unknown host. A transport failure anywhere in the
// error, or any answer through a forward proxy, is not one.
func TestAnswerQuotesRefusalClassification(t *testing.T) {
	t.Parallel()
	quoted := &daemon.StatusError{Method: "GetCascadeTrajectory", StatusCode: http.StatusBadGateway, Message: "dial tcp 10.0.0.1:443: connect: connection refused"}
	unknownHost := &daemon.StatusError{Method: "LoadTrajectory", StatusCode: http.StatusBadGateway, Message: "lookup upstream: no such host"}
	dialErr := &url.Error{Op: "Post", URL: "http://127.0.0.1:1/x", Err: errors.New("dial tcp 127.0.0.1:1: connect: connection timed out")}
	for _, tc := range []struct {
		name    string
		err     error
		proxied bool
		want    bool
	}{
		{"direct status quoting a refused connection", quoted, false, true},
		{"direct status quoting an unknown host", unknownHost, false, true},
		{"direct status wrapped by the fetch", fmt.Errorf("LoadTrajectory: %w", quoted), false, true},
		{"direct status beside a quoting fallback status", fmt.Errorf("%w (fallback also failed: %w)", quoted, unknownHost), false, true},
		{"proxied status quoting a refused connection", quoted, true, false},
		{"direct status beside a typed refusal", fmt.Errorf("%w (fallback also failed: %w)", quoted, syscall.ECONNREFUSED), false, false},
		{"direct status beside a transport error", fmt.Errorf("%w (fallback also failed: %w)", quoted, dialErr), false, false},
		{"direct status beside a DNS error", fmt.Errorf("%w (fallback also failed: %w)", quoted, &net.DNSError{Err: "no such host", Name: "x"}), false, false},
		{"untyped transport error direct", errors.New("call LoadTrajectory: dial tcp 127.0.0.1:1: connect: connection refused"), false, false},
	} {
		if got := watcher.AnswerQuotesRefusal(tc.err, tc.proxied); got != tc.want {
			t.Errorf("%s: answerQuotesRefusal = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// tokenDaemon answers LoadTrajectory and GetCascadeTrajectory only for its
// token, and refuses the ids in refuse with HTTP 401 whatever the token. With
// openListing, it answers the GetAllCascadeTrajectories listing without
// checking the token; otherwise the listing needs the token too.
//
// rejectFirstLoads refuses that many LoadTrajectory requests, counted across
// all conversations, with HTTP 401 whatever the token, and then serves as
// usual: a daemon whose token is accepted again after a quick start-up refusal.
type tokenDaemon struct {
	token            string
	openListing      bool
	refuse           []string
	rejectFirstLoads int64
	listings         atomic.Int64
	refusals         atomic.Int64
	loads            atomic.Int64
}

func (d *tokenDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	listing := strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories")
	if listing {
		d.listings.Add(1)
	}
	var req struct {
		CascadeID string `json:"cascadeId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	checkToken := !listing || !d.openListing
	earlyRefusal := strings.HasSuffix(r.URL.Path, "/LoadTrajectory") && d.loads.Add(1) <= d.rejectFirstLoads
	if checkToken && r.Header.Get(daemon.CSRFHeader) != d.token || slices.Contains(d.refuse, req.CascadeID) || earlyRefusal {
		d.refusals.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch {
	case listing:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"trajectorySummaries":{}}`)
	case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
		io.WriteString(w, `{}`)
	case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
		fmt.Fprintf(w, `{"trajectory":{"cascadeId":%q}}`, req.CascadeID)
	default:
		http.NotFound(w, r)
	}
}

// agy-reader#qv0r, the review's scenario: an expired token, a non-loopback
// daemon reached through HTTP_PROXY, a listing that answers without checking
// the token, and HTTP 401 on every LoadTrajectory. A listing alone does not
// show the token was accepted (Matt, 2026-12-08), so the watch exits after
// its 3s idle timeout instead of retrying forever.
func TestWatchProxiedOpenListingExitsWhenEveryFetchIsRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "newer", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "older", now.Add(-time.Hour))
	d := &tokenDaemon{token: "fresh-token", openListing: true}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	start := time.Now()
	logs, exited := startWatchCLI(t, proxiedWatchEnv(proxy.URL, "ANTIGRAVITY_CSRF_TOKEN=expired-token"),
		"--root", root, "--watch-interval=1s", "--watch-idle-timeout=3s")
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("watcher kept running 15s after start with a 3s idle timeout while every fetch was rejected:\n%s", logs.String())
	}
	elapsed := time.Since(start)
	s := logs.String()
	if !strings.Contains(s, "HTTP 401 on LoadTrajectory") || !strings.Contains(s, "daemon rejected authentication for ~3s") || !strings.Contains(s, "all roots idle for ~3s") {
		t.Fatalf("exit not caused by the rejected credential at the idle timeout:\n%s", s)
	}
	if d.listings.Load() == 0 || d.refusals.Load() == 0 {
		t.Fatalf("fixture listings=%d refusals=%d, want the open listing answered and the fetches refused:\n%s", d.listings.Load(), d.refusals.Load(), s)
	}
	// Three rejected polls, one interval apart, make the 3s of idle time.
	if n := strings.Count(s, "authentication failed; sync blocked"); n != 3 {
		t.Fatalf("watcher exited after %d rejected polls, want 3:\n%s", n, s)
	}
	t.Logf("exited %.1fs after start", elapsed.Seconds())
}

// agy-reader#kgvv, the review's scenario at a smaller scale (1s for the
// review's 30s): one supported conversation, a pinned daemon and token reached
// through HTTP_PROXY, a listing that answers at once, and one quick HTTP 401 on
// the first LoadTrajectory before the same token is accepted. The interval
// equals the idle timeout, so the first rejected poll used to be credited the
// whole timeout and ended the watch before a second fetch. Matt's option 2: an
// interval at least as long as the timeout still gets a second poll.
func TestWatchProxiedFirstRejectionGetsSecondPollWhenIntervalReachesTimeout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedPB(t, root, "conversations", "only", time.Now().Add(-time.Minute))
	d := &tokenDaemon{token: "valid", openListing: true, rejectFirstLoads: 1}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	logs, exited := startWatchCLI(t, proxiedWatchEnv(proxy.URL, "ANTIGRAVITY_CSRF_TOKEN=valid"),
		"--root", root, "--watch-interval=1s", "--watch-idle-timeout=1s")
	waitForLog(t, logs, exited, "the second poll to sync the conversation", func(s string) bool {
		return strings.Contains(s, "synced only")
	})
	s := logs.String()
	if n := strings.Count(s, "authentication failed; sync blocked"); n != 1 {
		t.Fatalf("saw %d rejected polls before the sync, want exactly the first:\n%s", n, s)
	}
	if strings.Contains(s, "exiting") {
		t.Fatalf("watcher gave up while the daemon accepted the token again:\n%s", s)
	}
	if got := d.refusals.Load(); got != 1 {
		t.Fatalf("daemon refused %d requests, want only the first LoadTrajectory:\n%s", got, s)
	}
}

// agy-reader#kgvv: the second poll is a guarantee, not a new way to run
// forever. When every fetch keeps being rejected and the interval equals the
// idle timeout, the watch exits after exactly two rejected polls.
func TestWatchProxiedRejectedEveryPollExitsAfterTwoWhenIntervalReachesTimeout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedPB(t, root, "conversations", "only", time.Now().Add(-time.Minute))
	d := &tokenDaemon{token: "fresh-token", openListing: true}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)

	logs, exited := startWatchCLI(t, proxiedWatchEnv(proxy.URL, "ANTIGRAVITY_CSRF_TOKEN=expired-token"),
		"--root", root, "--watch-interval=1s", "--watch-idle-timeout=1s")
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("watcher kept running 15s after start with a 1s idle timeout while every fetch was rejected:\n%s", logs.String())
	}
	s := logs.String()
	if !strings.Contains(s, "daemon rejected authentication for ~1s") || !strings.Contains(s, "all roots idle for ~1s") {
		t.Fatalf("exit not caused by the rejected credential at the idle timeout:\n%s", s)
	}
	if n := strings.Count(s, "authentication failed; sync blocked"); n != 2 {
		t.Fatalf("watcher exited after %d rejected polls, want 2:\n%s", n, s)
	}
}

// agy-reader#qv0r: a conversation the daemon refuses while serving another
// is forbidden-only, and through a proxy the watch keeps running on it. The
// memory does not survive a restart: a restarted watch with only that refused
// conversation left to fetch sees nothing served, and the listing, which
// accepts the token, no longer excuses the refusal. It exits after its idle
// timeout, the same known limit as for a directly reachable daemon.
func TestWatchProxiedRestartWithOnlyRefusedConversationExits(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now()
	seedPB(t, root, "conversations", "allowed", now.Add(-time.Minute))
	seedPB(t, root, "conversations", "denied", now.Add(-time.Hour))
	d := &tokenDaemon{token: "valid", refuse: []string{"denied"}}
	proxy := httptest.NewServer(d)
	t.Cleanup(proxy.Close)
	env := proxiedWatchEnv(proxy.URL, "ANTIGRAVITY_CSRF_TOKEN=valid")
	args := []string{"--root", root, "--watch-interval=1s", "--watch-idle-timeout=2s"}

	first, logs, exited := startWatchProcess(t, env, args...)
	waitForLog(t, logs, exited, "four ticks with denied forbidden-only", func(s string) bool {
		return strings.Contains(s, "synced allowed") && strings.Count(s, "tick: ") >= 4
	})
	select {
	case <-exited:
		t.Fatalf("watcher exited while denied was forbidden-only:\n%s", logs.String())
	default:
	}
	if s := logs.String(); !strings.Contains(s, "refused for this conversation only") {
		t.Fatalf("denied was not remembered as forbidden-only:\n%s", s)
	}
	// Stop the first watcher so the restarted one takes the store lock.
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-exited

	relogs, reexited := startWatchCLI(t, env, args...)
	select {
	case <-reexited:
	case <-time.After(15 * time.Second):
		t.Fatalf("restarted watcher kept running with only a refused conversation to fetch:\n%s", relogs.String())
	}
	if s := relogs.String(); !strings.Contains(s, "daemon rejected authentication") || !strings.Contains(s, "all roots idle") {
		t.Fatalf("restarted watcher's exit not caused by the refusal:\n%s", s)
	}
}
