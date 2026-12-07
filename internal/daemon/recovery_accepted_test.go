package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// agy-reader#ct49: a refused page request after the trajectory response is
// marked as coming after an accepted credential, keeps its message and still
// matches ErrAuthentication and ErrRecovery. A refused first request is not
// marked.
func TestRefusedPageAfterTrajectoryIsMarkedCredentialAccepted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			if r.Header.Get(CSRFHeader) != "valid" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"trajectory":{"cascadeId":"aaa","steps":[]},"numTotalSteps":1}`)
		default:
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL)
	client.CSRFToken = "valid"

	_, err := client.GetCascadeTrajectory(context.Background(), "aaa")
	if !errors.Is(err, ErrCredentialAccepted) || !errors.Is(err, ErrAuthentication) || !errors.Is(err, ErrRecovery) {
		t.Fatalf("page refusal = %v; want ErrCredentialAccepted, ErrAuthentication and ErrRecovery", err)
	}
	var status *StatusError
	if !errors.As(err, &status) || status.Method != "GetCascadeTrajectorySteps" {
		t.Fatalf("page refusal does not carry the page's status: %v", err)
	}
	if want := "trajectory recovery failed: " + status.Error(); err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}

	client.CSRFToken = "wrong"
	_, err = client.GetCascadeTrajectory(context.Background(), "aaa")
	if !errors.Is(err, ErrAuthentication) || errors.Is(err, ErrCredentialAccepted) {
		t.Fatalf("first-request refusal = %v; want ErrAuthentication only", err)
	}
}
