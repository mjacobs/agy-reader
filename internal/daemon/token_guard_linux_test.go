package daemon_test

import (
	"github.com/mjacobs/agy-reader/internal/daemon"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A daemon that closes every connection keeps its token, and the next service at its
// address does not get it.
func TestGuardTokenDaemonThatClosesConnections(t *testing.T) {
	srv := newGuardedService(t, "", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		answerAsDaemon(w, r)
	})
	c := guardedClient(srv.URL, nil)
	for range 3 {
		if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
			t.Fatal(err)
		}
	}
	if got := srv.requests(); len(got) != 4 || strings.Contains(got[0], guardToken) {
		t.Fatalf("want one listing and three requests, got %q", got)
	}
	addr := srv.Listener.Addr().String()
	srv.Close()
	other := newGuardedService(t, addr, http.NotFound)
	loadUntilUnidentified(t, c)
	if other.gotToken() {
		t.Fatalf("the next service got the token: %q", other.requests())
	}
}

// agy-reader#2d69: a listing that stalls later must not hold up a reconnect to the
// daemon that was identified before.
func TestGuardTokenReconnectsWhileListingStalls(t *testing.T) {
	var stall atomic.Bool
	srv := newGuardedService(t, "", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if stall.Load() && strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
			<-r.Context().Done()
			return
		}
		answerAsDaemon(w, r)
	})
	c := guardedClient(srv.URL, nil)
	c.HTTP.Timeout = 5 * time.Second
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatal(err)
	}
	stall.Store(true)
	c.HTTP.CloseIdleConnections()
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatalf("the reconnect waited for the listing: %v", err)
	}
	got := srv.requests()
	if len(got) != 3 || strings.Fields(got[2])[0] == strings.Fields(got[1])[0] {
		t.Fatalf("want a second connection without a listing, got %q", got)
	}
}

// Process discovery recognizes the server at startup. By the first fetch its
// log no longer names the port and it requires a token even for a listing.
func TestGuardTokenRemembersOwnedListenerBeforeFirstFetch(t *testing.T) {
	srv := newGuardedService(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != guardToken {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		answerAsDaemon(w, r)
	})
	var visible atomic.Bool
	visible.Store(true)
	c := guardedClient(srv.URL, visible.Load)
	visible.Store(false)
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatalf("first fetch after log truncation: %v", err)
	}
}
