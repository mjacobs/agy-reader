package daemon

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDaemonDialAddrDefaultsThePort(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1":        "127.0.0.1:80",
		"https://daemon.example":  "daemon.example:443",
		"http://127.0.0.1:41234":  "127.0.0.1:41234",
		"http://[::1]":            "[::1]:80",
		"https://[::1]:8443/path": "[::1]:8443",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := DaemonDialAddr(u); got != want {
			t.Errorf("DaemonDialAddr(%q) = %q, want %q", raw, got, want)
		}
	}
}

// A URL with no scheme is refused even when something listens at its
// address, so the test fails if the scheme check is removed: dialing the
// listener would otherwise succeed.
func TestDaemonReachableRefusesURLWithoutScheme(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().String()
	if err := DaemonReachable("http://" + addr); err != nil {
		t.Fatalf("listener at %s not reachable with a scheme: %v", addr, err)
	}
	if err := DaemonReachable("//" + addr); err == nil {
		t.Fatalf("a daemon URL with no scheme was reported reachable although %s was listening", addr)
	}
}

func TestAuthenticationErrorsPreserveClassificationWithoutResponseSecrets(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "sensitive-token", status)
		}))
		client := NewClient(srv.URL)
		_, err := client.FetchTrajectory(t.Context(), "aaa")
		srv.Close()
		if !errors.Is(err, ErrAuthentication) || strings.Contains(err.Error(), "sensitive-token") {
			t.Fatalf("expected sanitized, classifiable error for HTTP %d", status)
		}
	}
}

// agy-reader#1vnn: a full conversation listing slower than RPCResponds's 2s
// liveness timeout must still succeed in IdentifyDaemon, while RPCResponds
// keeps its 2s short timeout and IdentifyDaemon respects caller deadlines.
func TestIdentifyDaemonAllowsSlowListingWhileRPCRespondsKeepsShortTimeout(t *testing.T) {
	t.Run("slow listing succeeds", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(CSRFHeader) != "" {
				t.Error("IdentifyDaemon must not send CSRF credentials")
			}
			select {
			case <-time.After(2200 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		}))
		defer srv.Close()

		if err := IdentifyDaemon(t.Context(), srv.URL); err != nil {
			t.Fatalf("IdentifyDaemon rejected a slow listing: %v", err)
		}
	})

	t.Run("RPCResponds keeps 2s timeout", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2500 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		}))
		defer srv.Close()

		err := RPCResponds(t.Context(), NewClient(srv.URL))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RPCResponds error = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("IdentifyDaemon honors caller deadline", func(t *testing.T) {
		t.Parallel()
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(done)

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		err := IdentifyDaemon(ctx, srv.URL)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("IdentifyDaemon error = %v, want context.DeadlineExceeded", err)
		}
	})
}
