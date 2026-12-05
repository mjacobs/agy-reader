package session

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
)

// fetchWithDaemon serves traj for GetCascadeTrajectory and page for every
// GetCascadeTrajectorySteps request, then fetches the fixture session.
func fetchWithDaemon(t *testing.T, traj, page string) (string, bool, error) {
	t.Helper()
	_, s, _ := testFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_, _ = w.Write([]byte(page))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			_, _ = w.Write([]byte(traj))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	tr, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err != nil {
		return "", false, err
	}
	var buf bytes.Buffer
	if _, err := render.Markdown(&buf, tr, time.Now()); err != nil {
		t.Fatal(err)
	}
	return buf.String(), tr.Verification != nil, nil
}

// A key that matches a trajectory field only after case folding is refused,
// so a transcript never verifies while showing a different user message
// (agy-reader#5n6c). The fixture stores the single user message "current".
func TestFetchRefusesCaseFoldedTrajectoryKeys(t *testing.T) {
	user := func(text string) string {
		return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":%q}}`, text)
	}
	paged := fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"numTotalSteps":1}`, testCascadeID)
	for _, tc := range []struct{ name, traj, page string }{
		{"paged user field", paged,
			`{"Steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current","UserResponse":"stale"}}]}`},
		{"trajectory Steps", fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[%s],"Steps":[%s]}}`, testCascadeID, user("current"), user("stale")), `{}`},
		{"trajectory STEPS", fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[%s],"STEPS":[%s]}}`, testCascadeID, user("current"), user("stale")), `{}`},
		{"paged trajectory Steps", fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[],"Steps":[%s]},"numTotalSteps":1}`, testCascadeID, user("stale")),
			`{"steps":[` + user("current") + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, verified, err := fetchWithDaemon(t, tc.traj, tc.page)
			if err == nil {
				t.Fatalf("fetch succeeded (verified=%v, shows stale=%v), want a refusal", verified, strings.Contains(md, "stale"))
			}
		})
	}
}

// The paging envelope's capitalized Steps and NumTotalSteps keys still work.
func TestFetchKeepsCapitalizedEnvelopeKeys(t *testing.T) {
	step := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}`
	for _, tc := range []struct{ name, traj, page string }{
		{"Steps page", fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"numTotalSteps":1}`, testCascadeID), `{"Steps":[` + step + `]}`},
		{"NumTotalSteps envelope", fmt.Sprintf(`{"trajectory":{"cascadeId":%q,"metadata":{},"steps":[]},"NumTotalSteps":1}`, testCascadeID), `{"steps":[` + step + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md, verified, err := fetchWithDaemon(t, tc.traj, tc.page)
			if err != nil {
				t.Fatal(err)
			}
			if !verified || !strings.Contains(md, "current") {
				t.Fatalf("verified=%v, shows current=%v", verified, strings.Contains(md, "current"))
			}
		})
	}
}
