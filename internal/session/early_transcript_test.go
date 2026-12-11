package session

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
)

// A daemon slow to page out its own early copy must not hold up the fetch:
// past the budget the refusal is returned unlabelled, as before agy-reader#mez7.
// Only a caller that supplies a budget (watch) runs the check at all.
func TestEarlyTranscriptCheckIsBounded(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	step := `{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}`
	p := filepath.Join(t.TempDir(), "conversations", id+".db")
	db := testfixture.Source(t, p, []byte(`{"cascadeId":"`+id+`","metadata":{},"steps":[`+step+`,`+step+`]}`))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	header := testfixture.Binary(t, testfixture.Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+id+`","metadata":{}}`)).ProtoReflect())
	release := make(chan struct{})
	var pages atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			env := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), header)
			env = protowire.AppendVarint(protowire.AppendTag(env, 3, protowire.VarintType), 1)
			_, _ = w.Write(env)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			pages.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	// Cleanups run last first: release the held step page before Close waits for it.
	t.Cleanup(func() { close(release) })
	old := earlyCopyCheckTimeout
	earlyCopyCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { earlyCopyCheckTimeout = old })
	s := discovery.Session{CascadeID: id, PBPath: p, SidecarPath: strings.TrimSuffix(p, ".db") + ".trajectory.json"}
	// Without a budget (a one-shot read) there is no check at all.
	if _, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s); !errors.Is(err, daemon.ErrTranscriptTotalsMismatch) || pages.Load() != 0 {
		t.Fatalf("a fetch without a budget checked the early copy: %v, %d step pages", err, pages.Load())
	}
	start := time.Now()
	_, err := Fetch(WithEarlyCopyBudget(t.Context(), NewEarlyCopyBudget(time.Hour)), daemon.NewClient(srv.URL), s)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("fetch waited %s for the early-copy check", elapsed)
	}
	var labelled *StaleTranscriptError
	if !errors.Is(err, daemon.ErrTranscriptTotalsMismatch) || errors.As(err, &labelled) {
		t.Fatalf("got %v, want the unlabelled totals refusal", err)
	}

	// A poll whose shared budget is spent makes no further check at all.
	before := pages.Load()
	spent := WithEarlyCopyBudget(t.Context(), NewEarlyCopyBudget(0))
	if _, err := Fetch(spent, daemon.NewClient(srv.URL), s); !errors.Is(err, daemon.ErrTranscriptTotalsMismatch) || errors.As(err, &labelled) {
		t.Fatalf("got %v, want the unlabelled totals refusal", err)
	}
	if pages.Load() != before {
		t.Fatal("a spent budget still fetched the daemon's steps")
	}
}

func TestEarlyCopyBudgetIsShared(t *testing.T) {
	b := NewEarlyCopyBudget(3 * time.Second)
	if got := b.take(2 * time.Second); got != 2*time.Second {
		t.Fatalf("first take %s", got)
	}
	if got := b.take(2 * time.Second); got != time.Second {
		t.Fatalf("second take %s, want what was left", got)
	}
	b.refund(500 * time.Millisecond)
	b.refund(-time.Second)
	if got := b.take(2 * time.Second); got != 500*time.Millisecond {
		t.Fatalf("take after refund %s", got)
	}
}
