package completeness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestReadPrivateSyncSnapshotWALAndRollback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "conv.db")
	db := testfixture.Source(t, p, []byte(syntheticRaw))
	liveRollback, err := ReadSyncSnapshot(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	rollbackBytes, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivateSyncSnapshot(t.Context(), rollbackBytes); !errors.Is(err, ErrPrivateOpen) {
		t.Fatalf("rollback-format image err = %v, want ErrPrivateOpen", err)
	}
	if rollbackBytes[18] != 1 || rollbackBytes[19] != 1 {
		t.Fatalf("rollback header mutated: %d %d", rollbackBytes[18], rollbackBytes[19])
	}

	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	walBytes, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ReadPrivateSyncSnapshot(t.Context(), walBytes)
	if err != nil {
		t.Fatalf("ReadPrivateSyncSnapshot failed: %v", err)
	}
	if walBytes[18] != 2 || walBytes[19] != 2 {
		t.Fatalf("WAL header mutated on caller slice: %d %d", walBytes[18], walBytes[19])
	}
	if priv.Digest != liveRollback.Digest || priv.OmittedExecutors != liveRollback.OmittedExecutors || priv.StepCount != liveRollback.StepCount {
		t.Fatalf("private snapshot mismatch: got (%s, omitted=%d, steps=%d), want (%s, omitted=%d, steps=%d)",
			priv.Digest, priv.OmittedExecutors, priv.StepCount,
			liveRollback.Digest, liveRollback.OmittedExecutors, liveRollback.StepCount)
	}
	liveWAL, err := ReadSyncSnapshot(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if priv.Digest != liveWAL.Digest {
		t.Fatalf("private digest %s != live WAL digest %s", priv.Digest, liveWAL.Digest)
	}

	for _, bad := range [][]byte{
		nil,
		[]byte("short"),
		make([]byte, 100),
		[]byte("not a sqlite database even when padded past one hundred bytes 0123456789012345678901234567890123456789"),
	} {
		if _, err := ReadPrivateSyncSnapshot(t.Context(), bad); !errors.Is(err, ErrPrivateOpen) {
			t.Fatalf("invalid buffer %q: got %v, want ErrPrivateOpen", bad, err)
		}
	}
}

func readProcVmHWM(t *testing.T) int64 {
	t.Helper()
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			var kb int64
			if _, err := fmt.Sscanf(strings.TrimPrefix(line, "VmHWM:"), "%d kB", &kb); err == nil {
				return kb * 1024
			}
		}
	}
	return 0
}

func TestReadPrivateSyncSnapshotDoesNotDuplicateLargeImage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "large.db")
	db := testfixture.Source(t, p, []byte(syntheticRaw))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata(idx, data) VALUES (0, zeroblob(115343360))")
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}

	walBytes, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	liveSnap, err := ReadSyncSnapshot(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p + "-wal")
	_ = os.Remove(p + "-shm")

	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	hwm0 := readProcVmHWM(t)

	privSnap, err := ReadPrivateSyncSnapshot(t.Context(), walBytes)
	if err != nil {
		t.Fatalf("ReadPrivateSyncSnapshot failed: %v", err)
	}
	hwm1 := readProcVmHWM(t)
	runtime.ReadMemStats(&m1)

	if walBytes[18] != 2 || walBytes[19] != 2 {
		t.Fatalf("caller slice header mutated: %d %d", walBytes[18], walBytes[19])
	}
	if privSnap.Digest != liveSnap.Digest || privSnap.OmittedExecutors != 1 || privSnap.StepCount != liveSnap.StepCount {
		t.Fatalf("snapshot mismatch: got (%s, omitted=%d, steps=%d), want (%s, omitted=1, steps=%d)",
			privSnap.Digest, privSnap.OmittedExecutors, privSnap.StepCount, liveSnap.Digest, liveSnap.StepCount)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("private read created %s: %v", side, err)
		}
	}
	if allocDelta := m1.TotalAlloc - m0.TotalAlloc; allocDelta >= 32<<20 {
		t.Fatalf("ReadPrivateSyncSnapshot allocated %d MiB on Go heap, want < 32 MiB", allocDelta>>20)
	}
	if runtime.GOOS == "linux" && hwm0 > 0 && hwm1-hwm0 >= 64<<20 {
		t.Fatalf("ReadPrivateSyncSnapshot raised VmHWM by %d MiB (%d -> %d MiB), want < 64 MiB",
			(hwm1-hwm0)>>20, hwm0>>20, hwm1>>20)
	}
}

func TestReadPrivateSyncSnapshotLargeUnindexedSort(t *testing.T) {
	type userInput struct {
		UserResponse string `json:"userResponse"`
	}
	type step struct {
		Type      string    `json:"type"`
		UserInput userInput `json:"userInput"`
	}
	type traj struct {
		CascadeID string         `json:"cascadeId"`
		Metadata  map[string]any `json:"metadata"`
		Steps     []step         `json:"steps"`
	}
	steps := make([]step, 80)
	pad := strings.Repeat("x", 64<<10)
	for i := range steps {
		steps[i] = step{
			Type:      "CORTEX_STEP_TYPE_USER_INPUT",
			UserInput: userInput{UserResponse: fmt.Sprintf("%02d-%s", i, pad)},
		}
	}
	raw, err := json.Marshal(traj{
		CascadeID: "11111111-1111-4111-8111-111111111111",
		Metadata:  map[string]any{},
		Steps:     steps,
	})
	if err != nil {
		t.Fatal(err)
	}

	p := filepath.Join(t.TempDir(), "large-sort.db")
	db := testfixture.Source(t, p, raw)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}

	walBytes, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	liveSnap, err := ReadSyncSnapshot(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p + "-wal")
	_ = os.Remove(p + "-shm")

	privSnap, err := ReadPrivateSyncSnapshot(t.Context(), walBytes)
	if err != nil {
		t.Fatalf("ReadPrivateSyncSnapshot failed: %v", err)
	}
	if privSnap.Digest != liveSnap.Digest || privSnap.StepCount != 80 || liveSnap.StepCount != 80 {
		t.Fatalf("snapshot mismatch: got (%s, steps=%d), want (%s, steps=80)",
			privSnap.Digest, privSnap.StepCount, liveSnap.Digest)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("private read created %s: %v", side, err)
		}
	}
}
