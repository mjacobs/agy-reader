package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

func TestClientFetchTrajectoryRoundTrip(t *testing.T) {
	const cascadeID = "test-cascade-1"
	var loaded, got bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("expected JSON content type, got %q", ct)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			loaded = true
			var req daemon.LoadTrajectoryRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode load req: %v", err)
			}
			if req.CascadeID != cascadeID {
				t.Errorf("got cascadeId %q want %q", req.CascadeID, cascadeID)
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			got = true
			resp := daemon.GetCascadeTrajectoryResponse{
				Trajectory: daemon.Trajectory{
					CascadeID: cascadeID,
					Source:    "CORTEX_TRAJECTORY_SOURCE_CLI",
					Steps: []daemon.Step{
						{
							Type:      "CORTEX_STEP_TYPE_USER_INPUT",
							Status:    "COMPLETED",
							UserInput: &daemon.UserInput{UserResponse: "hello"},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &daemon.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	traj, err := c.FetchTrajectory(ctx, cascadeID)
	if err != nil {
		t.Fatalf("FetchTrajectory: %v", err)
	}
	if !loaded || !got {
		t.Fatalf("expected both endpoints to be hit (loaded=%v got=%v)", loaded, got)
	}
	if traj.CascadeID != cascadeID {
		t.Errorf("got cascadeId %q want %q", traj.CascadeID, cascadeID)
	}
	if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "hello" {
		t.Errorf("unexpected steps: %+v", traj.Steps)
	}
}

func TestClientDaemonError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"bad things"}`))
	}))
	defer srv.Close()
	c := &daemon.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	_, err := c.GetCascadeTrajectory(t.Context(), "anything")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "bad things") {
		t.Errorf("expected error message to surface, got %v", err)
	}
}

func TestClientDoesNotForwardCSRFToAnotherOrigin(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("authenticated RPC followed a cross-origin redirect")
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != "fixture" {
			t.Error("missing RPC credential at the selected origin")
		}
		w.Header().Set("Location", destination.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	client := daemon.NewClient(origin.URL)
	client.CSRFToken = "fixture"
	var status *daemon.StatusError
	if err := client.LoadTrajectory(t.Context(), "fixture"); !errors.As(err, &status) || status.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected redirect status, got %v", err)
	}
}

func TestClientRetainsRawTrajectoryJSON(t *testing.T) {
	const cascadeID = "11111111-1111-1111-1111-111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"trajectory":{"cascadeId":"` + cascadeID + `","future":{"large":900719925474099312345678901234567890},"steps":[]}}`))
	}))
	defer srv.Close()

	c := &daemon.Client{BaseURL: srv.URL, HTTP: srv.Client()}
	traj, err := c.FetchTrajectory(t.Context(), cascadeID)
	if err != nil {
		t.Fatalf("FetchTrajectory: %v", err)
	}
	for _, want := range []string{`"future"`, `900719925474099312345678901234567890`} {
		if !strings.Contains(string(traj.RawJSON), want) {
			t.Errorf("raw trajectory lost %s: %s", want, traj.RawJSON)
		}
	}
}

// The IDE daemon is launched with --csrf_token and rejects RPCs without the
// matching header; a client configured with a token must attach it to every
// request.
func TestClientCSRFHeaderAttached(t *testing.T) {
	const token = "11111111-1111-4111-8111-111111111111"
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get(daemon.CSRFHeader); got != token {
			t.Errorf("call %d: got %s %q, want %q", calls, daemon.CSRFHeader, got, token)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := &daemon.Client{BaseURL: srv.URL, HTTP: srv.Client(), CSRFToken: token}
	if _, err := c.FetchTrajectory(t.Context(), "some-cascade"); err != nil {
		t.Fatalf("FetchTrajectory: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected the header on both RPCs, got %d call(s)", calls)
	}
}

// The CLI daemon is launched WITHOUT --csrf_token and works with no header
// today. A tokenless client must not send the header at all — not even
// empty — so the CLI path cannot regress.
func TestClientNoCSRFHeaderByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if vals := r.Header.Values(daemon.CSRFHeader); len(vals) != 0 {
			t.Errorf("unexpected %s header: %q", daemon.CSRFHeader, vals)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := daemon.NewClient(srv.URL)
	c.HTTP = srv.Client()
	if _, err := c.FetchTrajectory(t.Context(), "some-cascade"); err != nil {
		t.Fatalf("FetchTrajectory: %v", err)
	}
}

func TestClientFetchTrajectoryWithFallback(t *testing.T) {
	const (
		filenameID = "filename-uuid"
		internalID = "internal-uuid"
	)
	var loadCalled, initialGetCalled, fallbackGetCalled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			loadCalled = true
			var req daemon.LoadTrajectoryRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.CascadeID != filenameID {
				t.Errorf("LoadTrajectory got cascadeID %q, want %q", req.CascadeID, filenameID)
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			var req daemon.GetCascadeTrajectoryRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.CascadeID == filenameID {
				initialGetCalled = true
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":"unknown","message":"trajectory not found"}`))
				return
			}
			if req.CascadeID == internalID {
				fallbackGetCalled = true
				resp := daemon.GetCascadeTrajectoryResponse{
					Trajectory: daemon.Trajectory{
						CascadeID: internalID,
					},
				}
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			t.Errorf("unexpected GetCascadeTrajectory cascadeID %q", req.CascadeID)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := daemon.NewClient(srv.URL)
	c.HTTP = srv.Client()

	traj, err := c.FetchTrajectoryWithFallback(t.Context(), filenameID, internalID)
	if err != nil {
		t.Fatalf("FetchTrajectoryWithFallback failed: %v", err)
	}
	if !loadCalled {
		t.Error("LoadTrajectory was not called")
	}
	if !initialGetCalled {
		t.Error("initial GetCascadeTrajectory was not called")
	}
	if !fallbackGetCalled {
		t.Error("fallback GetCascadeTrajectory was not called")
	}
	if traj.CascadeID != internalID {
		t.Errorf("got cascadeID %q, want %q", traj.CascadeID, internalID)
	}
}

// TestClientLiveDaemon is the real smoke test. Gated by AGY_READER_LIVE=1
// because it requires `agy` to be running locally. Also requires
// AGY_READER_TEST_UUID to name a session id known to the daemon.
func TestClientLiveDaemon(t *testing.T) {
	if os.Getenv("AGY_READER_LIVE") != "1" {
		t.Skip("set AGY_READER_LIVE=1 to run against the local Antigravity-CLI daemon")
	}
	uuid := os.Getenv("AGY_READER_TEST_UUID")
	if uuid == "" {
		t.Skip("set AGY_READER_TEST_UUID=<cascade-id> to run live test")
	}
	base := os.Getenv("ANTIGRAVITY_DAEMON_URL")
	if base == "" {
		t.Skip("set ANTIGRAVITY_DAEMON_URL=<base-url> to run live test")
	}
	c := daemon.NewClient(base)
	// NewClient deliberately never reads credentials from the environment, so
	// the live test supplies the token itself. It stays optional: daemons that
	// do not require a CSRF token are still valid targets.
	c.CSRFToken = os.Getenv("ANTIGRAVITY_CSRF_TOKEN")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	traj, err := c.FetchTrajectory(ctx, uuid)
	if err != nil {
		t.Fatalf("FetchTrajectory: %v", err)
	}
	if traj.CascadeID == "" {
		t.Errorf("trajectory had empty cascadeId")
	}
	if len(traj.Steps) == 0 {
		t.Errorf("trajectory had zero steps")
	}
}

// Both fetch attempts must keep their error identity: watch mode decides
// whether to block on credentials with errors.Is(err, daemon.ErrAuthentication), and
// a rejection on the fallback attempt has to reach that check too.
//
// Only the FALLBACK id is rejected for authentication here. If the primary
// attempt also returned 401, the assertion would pass on the primary error
// alone and a %v-formatted fallback cause would go unnoticed — the regression
// this test exists to catch.
func TestFetchTrajectoryWithFallbackPreservesBothErrorIdentities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		var req daemon.GetCascadeTrajectoryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if req.CascadeID == "bbb" {
			http.Error(w, "missing CSRF token", http.StatusUnauthorized)
			return
		}
		http.Error(w, "no such cascade", http.StatusNotFound)
	}))
	defer srv.Close()

	c := daemon.NewClient(srv.URL)
	c.HTTP = srv.Client()
	_, err := c.FetchTrajectoryWithFallback(context.Background(), "aaa", "bbb")
	if err == nil {
		t.Fatal("expected both attempts to fail")
	}
	if !strings.Contains(err.Error(), "daemon error 404") {
		t.Fatalf("primary cause should be the non-authentication 404, or the test proves nothing: %v", err)
	}
	if !errors.Is(err, daemon.ErrAuthentication) {
		t.Errorf("fallback failure lost its error identity: %v", err)
	}
	if !strings.Contains(err.Error(), "fallback bbb also failed") {
		t.Errorf("both causes should be reported: %v", err)
	}
}

// An RPC answered with an error status returns a StatusError carrying the
// status and method, so a caller can tell a status answer (which a proxy can
// give on its own) from a transport failure. A 401 or 403 still matches
// ErrAuthentication and keeps its body out of the error.
func TestCallReturnsTypedStatusError(t *testing.T) {
	for _, tc := range []struct {
		code     int
		body     string
		wantAuth bool
		wantMsg  string
	}{
		{code: http.StatusUnauthorized, body: "sensitive-token", wantAuth: true},
		{code: http.StatusForbidden, body: "sensitive-token", wantAuth: true},
		{code: http.StatusProxyAuthRequired, body: "proxy authentication required", wantMsg: "proxy authentication required"},
		{code: http.StatusBadGateway, body: `{"message":"upstream unreachable"}`, wantMsg: "upstream unreachable"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, tc.body, tc.code)
		}))
		c := daemon.NewClient(srv.URL)
		err := c.LoadTrajectory(context.Background(), "aaa")
		srv.Close()

		var statusErr *daemon.StatusError
		if !errors.As(err, &statusErr) {
			t.Fatalf("HTTP %d: error is not a StatusError: %v", tc.code, err)
		}
		if statusErr.StatusCode != tc.code || statusErr.Method != "LoadTrajectory" {
			t.Errorf("HTTP %d: got status %d method %q", tc.code, statusErr.StatusCode, statusErr.Method)
		}
		if got := errors.Is(err, daemon.ErrAuthentication); got != tc.wantAuth {
			t.Errorf("HTTP %d: errors.Is(ErrAuthentication) = %v, want %v", tc.code, got, tc.wantAuth)
		}
		if tc.wantAuth && strings.Contains(err.Error(), tc.body) {
			t.Errorf("HTTP %d: authentication error echoes the response body: %v", tc.code, err)
		}
		if !tc.wantAuth && !strings.Contains(err.Error(), fmt.Sprintf("daemon error %d on LoadTrajectory: %s", tc.code, tc.wantMsg)) {
			t.Errorf("HTTP %d: unexpected message: %v", tc.code, err)
		}
	}
}

// An error status whose body is cut short is still reported as that status:
// the status line is the answer (review finding rv-b9d6.1).
func TestCallReportsStatusWhenErrorBodyIsCutShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream unreachable"))
		w.(http.Flusher).Flush()
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
	}))
	defer srv.Close()
	err := daemon.NewClient(srv.URL).LoadTrajectory(context.Background(), "aaa")
	var statusErr *daemon.StatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("cut-short 502 not reported as a StatusError: %v", err)
	}
	if !strings.Contains(err.Error(), "daemon error 502 on LoadTrajectory: upstream unreachable (response body cut short") {
		t.Fatalf("unexpected message: %v", err)
	}
}
