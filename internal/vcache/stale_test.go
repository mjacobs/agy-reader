package vcache

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
)

func staleCheck(stale bool) func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (bool, bool, string) {
	return func(discovery.Session, func(context.Context, string) (*completeness.Snapshot, error)) (bool, bool, string) {
		return stale, false, "test"
	}
}

// agy-reader#mcfe: a stale verdict is remembered, sidecar missing or not,
// until any of the conversation's files changes or a check finds it fresh.
func TestKnownStaleFollowsFilesAndLastCheck(t *testing.T) {
	dir := t.TempDir()
	s := discovery.Session{
		CascadeID:   "a",
		PBPath:      filepath.Join(dir, "a.pb"),
		SidecarPath: filepath.Join(dir, "a.trajectory.json"),
	}
	if err := os.WriteFile(s.PBPath, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Open(dir, t.TempDir(), "test-boot")

	if c.BeginPoll().KnownStale(s) {
		t.Fatal("known stale before any check")
	}
	if status, _ := c.BeginPoll().Check(s, staleCheck(true)); status != CheckStale {
		t.Fatalf("status %v, want stale", status)
	}
	if !c.BeginPoll().KnownStale(s) {
		t.Fatal("a stale check without a sidecar was not remembered")
	}

	if err := os.WriteFile(s.SidecarPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.BeginPoll().KnownStale(s) {
		t.Fatal("a new sidecar did not invalidate the stale verdict")
	}
	c.BeginPoll().Check(s, staleCheck(true))
	if !c.BeginPoll().KnownStale(s) {
		t.Fatal("a stale check with a sidecar was not remembered")
	}
	if err := os.WriteFile(s.PBPath, []byte("source, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.BeginPoll().KnownStale(s) {
		t.Fatal("a changed source did not invalidate the stale verdict")
	}

	c.BeginPoll().Check(s, staleCheck(true))
	c.BeginPoll().Check(s, staleCheck(false))
	if c.BeginPoll().KnownStale(s) {
		t.Fatal("a fresh check left the stale verdict in place")
	}

	c.BeginPoll().Check(s, staleCheck(true))
	c.Prune(nil)
	if c.BeginPoll().KnownStale(s) {
		t.Fatal("pruning a conversation that is no longer listed kept its stale verdict")
	}
	if (*Poll)(nil).KnownStale(s) {
		t.Fatal("a nil poll reported a stale verdict")
	}
}
