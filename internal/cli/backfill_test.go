package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/cache"
)

func TestBackfillParentLinksCommand(t *testing.T) {
	const (
		parent = "11111111-1111-1111-1111-111111111111"
		child  = "22222222-2222-2222-2222-222222222222"
	)
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(dir, parent+".trajectory.json"), []byte(`{"cascadeId":"`+parent+`","steps":[]}`))
	writeFileT(t, filepath.Join(dir, child+".trajectory.json"), []byte(`{
  "cascadeId":"`+child+`",
  "executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///x/brain/`+parent+`/.agents/agents/child"}}}}],
  "steps":[]
}`))

	var out bytes.Buffer
	if err := RunBackfillParentLinksTo([]string{"--root", root}, &out); err != nil {
		t.Fatalf("RunBackfillParentLinksTo: %v", err)
	}
	if !strings.Contains(out.String(), "stamped=1") {
		t.Fatalf("missing stamped summary:\n%s", out.String())
	}
	traj, err := cache.Read(filepath.Join(dir, child+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := traj.ParentCascadeID(); got != parent {
		t.Errorf("parent = %q, want %q", got, parent)
	}

	out.Reset()
	if err := RunBackfillParentLinksTo([]string{"--root", root}, &out); err != nil {
		t.Fatalf("second RunBackfillParentLinksTo: %v", err)
	}
	if !strings.Contains(out.String(), "stamped=0") {
		t.Fatalf("second run was not a no-op:\n%s", out.String())
	}
}

func TestBackfillParentLinksRepairCommand(t *testing.T) {
	const parent = "11111111-1111-1111-1111-111111111111"
	const child = "22222222-2222-2222-2222-222222222222"
	root := t.TempDir()
	dir := filepath.Join(root, "conversations")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(dir, parent+".trajectory.json"), []byte(`{"cascadeId":"`+parent+`","agyReader":{"parentCascadeId":"`+child+`"},"steps":[]}`))
	writeFileT(t, filepath.Join(dir, child+".trajectory.json"), []byte(`{"cascadeId":"`+child+`","metadata":{"parentConversationId":"`+parent+`"},"agyReader":{"parentCascadeId":"`+parent+`"},"steps":[]}`))
	var out bytes.Buffer
	if err := RunBackfillParentLinksTo([]string{"--repair", "--root", root}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "cleared=1") {
		t.Fatalf("repair output: %s", out.String())
	}
	traj, err := cache.Read(filepath.Join(dir, parent+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if traj.StampedParentCascadeID() != "" {
		t.Fatal("coordinator still has a parent")
	}
	traj, err = cache.Read(filepath.Join(dir, child+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if traj.StampedParentCascadeID() != parent {
		t.Fatal("worker lost correct parent")
	}
}

// agy-reader#ee2j: `agy-reader backfill-parent-links` on default roots must
// warn and skip an unreadable T3 Code instance (`aaaa` mode 000) ahead of a
// readable one (`bbbb`), while explicit `--root` and `ANTIGRAVITY_CLI_ROOT`
// keep failing.
func TestBackfillParentLinksDefaultRootsWarnsAndSkipsUnreadableStore(t *testing.T) {
	const (
		parent = "11111111-1111-1111-1111-111111111111"
		child  = "22222222-2222-2222-2222-222222222222"
	)

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")

	unreadableDir := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "aaaa")
	unreadableRoot := filepath.Join(unreadableDir, "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(unreadableRoot, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadableDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadableDir, 0o755) })
	if _, err := os.Stat(unreadableRoot); err == nil {
		t.Skip("the current account can stat through a mode-000 directory")
	}

	readableRoot := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "bbbb", "antigravity-acp")
	dir := filepath.Join(readableRoot, "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(dir, parent+".trajectory.json"), []byte(`{"cascadeId":"`+parent+`","steps":[]}`))
	writeFileT(t, filepath.Join(dir, child+".trajectory.json"), []byte(`{
  "cascadeId":"`+child+`",
  "executorMetadatas":[{"cascadeConfig":{"plannerConfig":{"customizationConfig":{"agentPath":"file:///x/brain/`+parent+`/.agents/agents/child"}}}}],
  "steps":[]
}`))

	var out bytes.Buffer
	if err := RunBackfillParentLinksTo([]string{}, &out); err != nil {
		t.Fatalf("bare RunBackfillParentLinksTo failed on unreadable default store: %v\noutput:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "warning:") || !strings.Contains(out.String(), unreadableRoot) {
		t.Fatalf("missing warning for unreadable store %s:\n%s", unreadableRoot, out.String())
	}
	if !strings.Contains(out.String(), "stamped=1") {
		t.Fatalf("readable store bbbb was not backfilled:\n%s", out.String())
	}
	traj, err := cache.Read(filepath.Join(dir, child+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := traj.ParentCascadeID(); got != parent {
		t.Errorf("parent = %q, want %q", got, parent)
	}

	for _, pin := range []string{"--root", "ANTIGRAVITY_CLI_ROOT"} {
		t.Run(pin, func(t *testing.T) {
			var pinOut bytes.Buffer
			var args []string
			if pin == "--root" {
				args = []string{"--root", unreadableRoot, "--root", readableRoot}
			} else {
				t.Setenv(pin, unreadableRoot)
			}
			err := RunBackfillParentLinksTo(args, &pinOut)
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("explicit %s backfill error = %v, want permission denied", pin, err)
			}
		})
	}
}

// rv-cz1a.6: when every default store is unreadable (warnings emitted, 0
// stores scanned), RunBackfillParentLinksTo must return an error instead of
// exiting 0.
func TestBackfillParentLinksDefaultRootsErrorsWhenAllStoresUnreadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")

	unreadableDir := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "aaaa")
	unreadableRoot := filepath.Join(unreadableDir, "antigravity-acp")
	if err := os.MkdirAll(filepath.Join(unreadableRoot, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadableDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadableDir, 0o755) })
	if _, err := os.Stat(unreadableRoot); err == nil {
		t.Skip("the current account can stat through a mode-000 directory")
	}

	var out bytes.Buffer
	err := RunBackfillParentLinksTo([]string{}, &out)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("RunBackfillParentLinksTo err = %v, want permission denied", err)
	}
	if !strings.Contains(err.Error(), "no readable stores found") {
		t.Fatalf("err = %v, want 'no readable stores found'", err)
	}
	if !strings.Contains(out.String(), "warning:") || !strings.Contains(out.String(), unreadableRoot) {
		t.Fatalf("missing warning for unreadable store %s:\n%s", unreadableRoot, out.String())
	}
}
