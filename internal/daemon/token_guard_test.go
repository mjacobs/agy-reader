package daemon_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

const guardToken = "made-up-token"

// guardedService records, for each request, its connection, RPC and token.
type guardedService struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func newGuardedService(t *testing.T, addr string, handle http.HandlerFunc) *guardedService {
	t.Helper()
	s := &guardedService{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		s.mu.Lock()
		s.seen = append(s.seen, r.RemoteAddr+" "+method+" "+r.Header.Get(daemon.CSRFHeader))
		s.mu.Unlock()
		handle(w, r)
	}))
	if addr != "" {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Listener.Close()
		s.Listener = ln
	}
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func (s *guardedService) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

func (s *guardedService) gotToken() bool {
	return strings.Contains(strings.Join(s.requests(), "\n"), guardToken)
}

func answerAsDaemon(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories") {
		_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		return
	}
	_, _ = io.WriteString(w, `{}`)
}

func guardedClient(base string, owned func() bool) *daemon.Client {
	c := daemon.NewClient(base)
	c.CSRFToken = guardToken
	c.GuardToken(owned)
	return c
}

// loadUntilUnidentified sends requests until one gets ErrUnidentified. The first can
// fail with EOF, when the client has not yet seen that its old connection closed.
func loadUntilUnidentified(t *testing.T, c *daemon.Client) {
	t.Helper()
	var err error
	for range 3 {
		if err = c.LoadTrajectory(t.Context(), "aaa"); err == nil {
			t.Fatal("another service was accepted as the daemon")
		}
		if errors.Is(err, daemon.ErrUnidentified) {
			break
		}
	}
	if !errors.Is(err, daemon.ErrUnidentified) || strings.Contains(err.Error(), guardToken) {
		t.Fatalf("got %v, want ErrUnidentified without the token", err)
	}
}

func TestGuardTokenIdentifiesTheConnectionThatGetsTheToken(t *testing.T) {
	srv := newGuardedService(t, "", answerAsDaemon)
	c := guardedClient(srv.URL, nil)
	for range 2 {
		if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
			t.Fatal(err)
		}
	}
	got := srv.requests()
	if len(got) != 3 {
		t.Fatalf("want one listing and two requests, got %q", got)
	}
	peer, _, _ := strings.Cut(got[0], " ")
	want := []string{peer + " GetAllCascadeTrajectories ", peer + " LoadTrajectory " + guardToken, peer + " LoadTrajectory " + guardToken}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("request %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

// The token stays here even though the client has used the address before.
func TestGuardTokenAfterAnotherServiceTakesThePort(t *testing.T) {
	first := newGuardedService(t, "", answerAsDaemon)
	c := guardedClient(first.URL, nil)
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatal(err)
	}
	addr := first.Listener.Addr().String()
	first.Close()
	other := newGuardedService(t, addr, http.NotFound)
	loadUntilUnidentified(t, c)
	loadUntilUnidentified(t, c)
	if len(other.requests()) != 2 || other.gotToken() {
		t.Fatalf("want two listings without a token, got %q", other.requests())
	}
}

func TestGuardTokenRefusesOtherAnswers(t *testing.T) {
	listing := `{"trajectorySummaries":{}}`
	for name, answer := range map[string]http.HandlerFunc{
		"empty object": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) },
		"other JSON":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"status":"ok"}`) },
		"unauthorized": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, listing, http.StatusUnauthorized) },
		"dropped":      func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"redirect to a listing": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		},
		"closes the connection": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Connection", "close")
			_, _ = io.WriteString(w, listing)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newGuardedService(t, "", answer)
			err := guardedClient(srv.URL, nil).LoadTrajectory(t.Context(), "aaa")
			if !errors.Is(err, daemon.ErrUnidentified) || srv.gotToken() {
				t.Fatalf("got %v and requests %q, want ErrUnidentified and no token", err, srv.requests())
			}
		})
	}
}

// A redirect of the daemon to another port does not take the token along, and one to
// its own address stays on an identified connection.
func TestGuardTokenRedirects(t *testing.T) {
	other := newGuardedService(t, "", answerAsDaemon)
	for name, target := range map[string]string{"same address": "", "other port": other.URL} {
		t.Run(name, func(t *testing.T) {
			srv := newGuardedService(t, "", func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
					http.Redirect(w, r, target+"/moved", http.StatusTemporaryRedirect)
					return
				}
				answerAsDaemon(w, r)
			})
			_ = guardedClient(srv.URL, nil).LoadTrajectory(t.Context(), "aaa")
			listed := map[string]bool{}
			for _, r := range srv.requests() {
				f := strings.Fields(r)
				if len(f) == 3 && !listed[f[0]] {
					t.Fatalf("token on a connection that was not identified: %q", srv.requests())
				}
				listed[f[0]] = true
			}
			if other.gotToken() {
				t.Fatalf("another port got the token: %q", other.requests())
			}
		})
	}
}

func TestGuardTokenKnownProcessNeedsNoListing(t *testing.T) {
	srv := newGuardedService(t, "", answerAsDaemon)
	owned := true
	c := guardedClient(srv.URL, func() bool { return owned })
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatal(err)
	}
	if got := srv.requests(); len(got) != 1 || !srv.gotToken() {
		t.Fatalf("got %q, want only the request with the token", got)
	}
	addr := srv.Listener.Addr().String()
	srv.Close()
	owned = false
	other := newGuardedService(t, addr, http.NotFound)
	loadUntilUnidentified(t, c)
	if other.gotToken() {
		t.Fatalf("got requests %q, want no token", other.requests())
	}
}

// A token that is set later must not travel on a connection opened without one.
func TestGuardTokenSetAfterFirstRequest(t *testing.T) {
	srv := newGuardedService(t, "", answerAsDaemon)
	c := daemon.NewClient(srv.URL)
	c.GuardToken(nil)
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatal(err)
	}
	c.CSRFToken = guardToken
	if err := c.LoadTrajectory(t.Context(), "aaa"); err != nil {
		t.Fatal(err)
	}
	got := srv.requests()
	if len(got) != 3 || !strings.HasSuffix(got[1], " GetAllCascadeTrajectories ") || strings.Fields(got[0])[0] == strings.Fields(got[2])[0] {
		t.Fatalf("want a request, a listing and the request with the token on a new connection, got %q", got)
	}
}
