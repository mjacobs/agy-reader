package cache

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestWatchParentStampPreservesConcurrentSync(t *testing.T) {
	const child = "11111111-1111-4111-8111-111111111111"
	const parent = "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := child + ".trajectory.json"
	path := filepath.Join(dir, name)
	old := []byte(`{"cascadeId":"` + child + `","metadata":{"parentConversationId":"` + parent + `"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"first"}}]}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Replace(old, []byte(`]`), []byte(`,{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"response":"latest reply"}}]`), 1)
	dbPath := filepath.Join(dir, child+".db")
	testfixture.Source(t, dbPath, raw)
	snap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatal(res)
	}

	// A manual sync has the directory lock. Watch's parent pass can still
	// read and stage a link for the older transcript before sync publishes.
	paused, release := make(chan struct{}), make(chan struct{})
	original := beforePublishHook
	defer func() { beforePublishHook = original }()
	var once sync.Once
	beforePublishHook = func(string) {
		once.Do(func() { close(paused); <-release })
	}
	synced := make(chan error, 1)
	go func() {
		synced <- Write(path, &daemon.Trajectory{SourcePath: dbPath, RawJSON: raw, Verification: att})
	}()
	select {
	case err := <-synced:
		t.Fatalf("sync finished before publishing: %v", err)
	case <-paused:
	}
	stamped := make(chan error, 1)
	go func() {
		_, err := StampParentCascadeIDIn(root, name, parent)
		stamped <- err
	}()
	// A writer locking before reading might never stage a second file.
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if files, _ := filepath.Glob(filepath.Join(dir, ".trajectory-*.json.tmp")); len(files) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if err := <-synced; err != nil {
		t.Fatal(err)
	}
	if err := <-stamped; err != nil {
		t.Logf("stamp declined: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("latest reply")) {
		t.Fatalf("parent stamp rolled back a successful verified sync:\n%s", got)
	}
	if check := snap.CheckAttestation(got, completeness.ReadAttestation(got)); check.State != completeness.Verified {
		t.Fatalf("parent stamp lost the sync's verification: %+v", check)
	}
}
