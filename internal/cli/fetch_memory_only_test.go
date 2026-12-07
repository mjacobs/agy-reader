package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// memoryOnlyStore makes first the store's shared server, as discovery would
// choose it, and lists the given servers after it.
func memoryOnlyStore(t *testing.T, first string, rest ...string) string {
	t.Helper()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	advertiseCLIDaemon(t, root, first)
	oldConns, oldShared, oldTimeout := rootConnections, isSharedServer, fallbackFetchTimeout
	rootConnections = func(context.Context, string) []discovery.Connection {
		conns := []discovery.Connection{{BaseURL: first}}
		for _, u := range rest {
			conns = append(conns, discovery.Connection{BaseURL: u})
		}
		return conns
	}
	isSharedServer = func(_ string, c discovery.Connection) bool { return c.BaseURL == first }
	fallbackFetchTimeout = 300 * time.Millisecond
	t.Cleanup(func() { rootConnections, isSharedServer, fallbackFetchTimeout = oldConns, oldShared, oldTimeout })
	return root
}

// A conversation on no disk is held only by the server running it. When the
// shared CLI server cannot serve it, the store's standalone servers are asked,
// briefly each, and only a reply that is that conversation is accepted.
func TestFetchByIDTriesOtherServersForConversationNotOnDisk(t *testing.T) {
	shared := httptest.NewServer(http.NotFoundHandler())
	defer shared.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer empty.Close()
	release := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer stalled.Close()
	defer close(release)
	var served string
	holder := fakeDaemon(t, func(id string) { served = id })
	defer holder.Close()
	root := memoryOnlyStore(t, shared.URL, empty.URL, stalled.URL, holder.URL)

	const id = "memory-only-conversation"
	start := time.Now()
	traj, _, err := FetchByID(t.Context(), []string{root}, id)
	if err != nil || traj == nil || traj.CascadeID != id || served != id {
		t.Fatalf("FetchByID = %+v, %v (holder served %q)", traj, err, served)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("a stalled server held the fetch for %v", elapsed)
	}

	// A pinned address is never second-guessed.
	served = ""
	t.Setenv("ANTIGRAVITY_DAEMON_URL", shared.URL)
	if _, _, err := FetchByID(t.Context(), []string{root}, id); err == nil || served != "" {
		t.Fatalf("pinned fetch fell back: err=%v served=%q", err, served)
	}
}

// Without a shared server the first server found was the only candidate
// before, and stays so.
func TestFetchByIDKeepsSingleServerWithoutSharedServer(t *testing.T) {
	first := httptest.NewServer(http.NotFoundHandler())
	defer first.Close()
	var served string
	other := fakeDaemon(t, func(id string) { served = id })
	defer other.Close()
	root := memoryOnlyStore(t, first.URL, other.URL)
	isSharedServer = func(string, discovery.Connection) bool { return false }
	if _, _, err := FetchByID(t.Context(), []string{root}, "memory-only-conversation"); err == nil || served != "" {
		t.Fatalf("fell back without a shared server: err=%v served=%q", err, served)
	}
}

// A shared server that answers without the conversation, or that stops
// during the fetch, does not end the search.
func TestFetchByIDFallsBackFromEmptyOrStoppedSharedServer(t *testing.T) {
	const id = "memory-only-conversation"
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		stops   bool
	}{
		{"empty reply", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }, false},
		{"stops mid-fetch", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "gone", http.StatusBadGateway) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shared := httptest.NewServer(tc.handler)
			defer shared.Close()
			var served string
			holder := fakeDaemon(t, func(got string) { served = got })
			defer holder.Close()
			root := memoryOnlyStore(t, shared.URL, holder.URL)
			if tc.stops {
				calls := 0
				isSharedServer = func(_ string, c discovery.Connection) bool { calls++; return calls == 1 && c.BaseURL == shared.URL }
			}
			traj, _, err := FetchByID(t.Context(), []string{root}, id)
			if err != nil || traj == nil || traj.CascadeID != id || served != id {
				t.Fatalf("FetchByID = %+v, %v (holder served %q)", traj, err, served)
			}
		})
	}
}

// With no disk copy, an empty reply is not the conversation, even from a
// pinned server.
func TestFetchByIDRefusesEmptyReplyForConversationNotOnDisk(t *testing.T) {
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer empty.Close()
	root := memoryOnlyStore(t, empty.URL)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", empty.URL)
	if traj, _, err := FetchByID(t.Context(), []string{root}, "memory-only-conversation"); err == nil {
		t.Fatalf("accepted an empty reply: %+v", traj)
	}
}
