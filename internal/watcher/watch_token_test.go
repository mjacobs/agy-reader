package watcher

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
)

// takePort ends srv and starts another service at its address.
func takePort(t *testing.T, srv *httptest.Server, token string) (requests, tokens *atomic.Int32) {
	t.Helper()
	srv.Close()
	return serveOther(t, srv.Listener.Addr().String(), token)
}

// serveOther starts a service at addr that answers 404. It counts the requests and
// the ones that carry token.
func serveOther(t *testing.T, addr, token string) (requests, tokens *atomic.Int32) {
	t.Helper()
	requests, tokens = &atomic.Int32{}, &atomic.Int32{}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	other := &httptest.Server{Listener: ln, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if body, _ := io.ReadAll(r.Body); r.Header.Get(daemon.CSRFHeader) != "" || strings.Contains(string(body), token) {
			tokens.Add(1)
		}
		http.NotFound(w, r)
	})}}
	other.Start()
	t.Cleanup(other.Close)
	return requests, tokens
}

// agy-reader#cry0: a poll used to send the configured token to whatever listened at
// the address where T3 Code had been found, for as long as the port stayed open.
func TestWatchSendsNoTokenToServiceThatTakesT3Port(t *testing.T) {
	const token = "made-up-token"
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", token)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	first := acpDaemon(t)
	advertiseACPLog(t, root, first.URL)
	seedPB(t, root, "conversations", "aaa", time.Now().Add(-time.Hour))
	saved := func(id string) bool {
		_, err := os.Stat(filepath.Join(root, "conversations", id+".trajectory.json"))
		return err == nil
	}

	conn, err := discovery.DiscoverConnection(root)
	if err != nil || conn.Token != token {
		t.Fatalf("daemon not discovered with its token: %v", err)
	}
	var logs bytes.Buffer
	w := NewWatcher(t.Context(), root, conn, false, log.New(&logs, "", 0), time.Second, 0, nil)
	w.Tick()
	if !saved("aaa") {
		t.Fatalf("not synced from the identified daemon: %s", logs.String())
	}

	// Another service takes the port between two polls.
	requests, tokens := takePort(t, first, token)
	seedPB(t, root, "conversations", "bbb", time.Now().Add(-time.Hour))
	seedPB(t, root, "conversations", "ccc", time.Now().Add(-time.Hour))
	w.Tick()
	if got := requests.Load(); got != 1 {
		t.Errorf("the service got %d requests in the first poll, want one listing", got)
	}
	w.Tick()
	if tokens.Load() != 0 {
		t.Fatalf("the service that took the port got the token %d time(s)", tokens.Load())
	}
	if w.BaseURL != "" {
		t.Fatalf("kept the address %s of a service that is not T3 Code", w.BaseURL)
	}
	if strings.Contains(logs.String(), token) || !strings.Contains(logs.String(), "no token was sent") {
		t.Fatalf("want a log line that says why, without the token: %s", logs.String())
	}

	// T3 Code starts again on another port.
	second := acpDaemon(t)
	advertiseACPLog(t, root, second.URL)
	w.Tick()
	if !saved("bbb") || !saved("ccc") {
		t.Fatalf("not synced after T3 Code came back: %s", logs.String())
	}
}

// otherWords is an error whose text does not say what it wraps. Windows words a
// refused connection in its own way.
type otherWords struct{ error }

func (otherWords) Error() string   { return "the target machine said no" }
func (e otherWords) Unwrap() error { return e.error }

// A closed port and another service at the address both mean that the daemon is
// gone. Windows reports the closed port with a code of its own (refusedSocket).
func TestClosedPortAndOtherServiceBothMeanDaemonGone(t *testing.T) {
	const token = "made-up-token"
	srv := acpDaemon(t)
	c := daemon.NewClient(srv.URL)
	c.CSRFToken = token
	c.GuardToken(nil)
	srv.Close()
	for name, client := range map[string]*daemon.Client{"guarded": c, "plain": daemon.NewClient(srv.URL)} {
		err := client.LoadTrajectory(t.Context(), "aaa")
		if err == nil || errors.Is(err, daemon.ErrUnidentified) || !IsConnRefused(otherWords{err}, false) {
			t.Errorf("%s client, closed port: %v is not a refusal", name, err)
		}
	}
	_, tokens := serveOther(t, srv.Listener.Addr().String(), token)
	err := c.LoadTrajectory(t.Context(), "aaa")
	if !errors.Is(err, daemon.ErrUnidentified) || !IsConnRefused(err, false) || tokens.Load() != 0 {
		t.Errorf("other service: %v, %d requests with the token", err, tokens.Load())
	}
}
