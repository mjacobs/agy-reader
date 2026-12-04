//go:build linux

package vcache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	_ "modernc.org/sqlite"
)

func openSQLiteRW(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func unwrapFixtureTrajectory(t *testing.T, raw []byte) []byte {
	t.Helper()
	var wrap struct {
		Trajectory json.RawMessage `json:"trajectory"`
	}
	if json.Unmarshal(raw, &wrap) == nil && len(wrap.Trajectory) > 0 {
		return wrap.Trajectory
	}
	return raw
}

func assertSnapshotReadsMatch(t *testing.T, path string, now time.Time, expectMode string) {
	t.Helper()
	var gotMode string
	privReader := func(ctx context.Context, p string) (*completeness.Snapshot, error) {
		snap, mode, err := ReadSnapshot(ctx, p, now, PrivateSnapshotMax)
		gotMode = mode
		return snap, err
	}
	privSnap, privErr := privReader(t.Context(), path)
	if gotMode != expectMode {
		t.Fatalf("%s: private reader mode = %q, want %q (err=%v)", path, gotMode, expectMode, privErr)
	}
	s := discovery.Session{
		PBPath:      path,
		SidecarPath: strings.TrimSuffix(path, ".db") + ".trajectory.json",
	}
	privRes, privClass := session.CompletenessClassifiedWith(s, privReader)
	if gotMode != expectMode {
		t.Fatalf("%s: classified private reader mode = %q, want %q", path, gotMode, expectMode)
	}
	liveSnap, liveErr := completeness.ReadSyncSnapshot(t.Context(), path)

	if (privErr == nil) != (liveErr == nil) {
		t.Fatalf("%s: error presence mismatch: priv=%v, live=%v", path, privErr, liveErr)
	}
	if completeness.IsUnsupported(privErr) != completeness.IsUnsupported(liveErr) {
		t.Fatalf("%s: IsUnsupported mismatch: priv=%v (%v), live=%v (%v)",
			path, completeness.IsUnsupported(privErr), privErr, completeness.IsUnsupported(liveErr), liveErr)
	}
	if privSnap != nil || liveSnap != nil {
		if privSnap == nil || liveSnap == nil {
			t.Fatalf("%s: nil snapshot mismatch: priv=%v, live=%v", path, privSnap != nil, liveSnap != nil)
		}
		if privSnap.Digest != liveSnap.Digest {
			t.Fatalf("%s: Digest mismatch: priv=%s, live=%s", path, privSnap.Digest, liveSnap.Digest)
		}
		if privSnap.OmittedExecutors != liveSnap.OmittedExecutors {
			t.Fatalf("%s: OmittedExecutors mismatch: priv=%d, live=%d", path, privSnap.OmittedExecutors, liveSnap.OmittedExecutors)
		}
		if privSnap.StepCount != liveSnap.StepCount {
			t.Fatalf("%s: StepCount mismatch: priv=%d, live=%d", path, privSnap.StepCount, liveSnap.StepCount)
		}
		pr, lr := privSnap.Refusal(), liveSnap.Refusal()
		if (pr == nil) != (lr == nil) || completeness.IsUnsupported(pr) != completeness.IsUnsupported(lr) {
			t.Fatalf("%s: Refusal mismatch: priv=%v, live=%v", path, pr, lr)
		}
	}

	liveRes, liveClass := session.CompletenessClassified(s)
	if privClass != liveClass {
		t.Fatalf("%s: SourceClass mismatch: priv=%v, live=%v (privRes=%+v liveRes=%+v)", path, privClass, liveClass, privRes, liveRes)
	}
	if privRes.State != liveRes.State {
		t.Fatalf("%s: Result.State mismatch: priv=%+v, live=%+v", path, privRes, liveRes)
	}
	// If the snapshot error itself came from SQLite (e.g. corrupt/truncated),
	// check exact reason equality too unless error message includes DB filename;
	// for both paths, refuse/UnsupportedError and Refusal() reasons match identically.
	if privClass == session.SourceUnsupported && privRes.Reason != liveRes.Reason {
		t.Fatalf("%s: unsupported Reason mismatch: priv=%q, live=%q", path, privRes.Reason, liveRes.Reason)
	}
}

// Test 8: Equivalence across every *.json fixture in internal/completeness/testdata/
// and generated refusal sources in both WAL and rollback formats.
func TestPrivateVsLiveEquivalence(t *testing.T) {
	testdataRoot := filepath.Join("..", "completeness", "testdata")
	var jsonFiles []string
	err := filepath.WalkDir(testdataRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			jsonFiles = append(jsonFiles, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", testdataRoot, err)
	}
	sort.Strings(jsonFiles)
	if len(jsonFiles) == 0 {
		t.Fatalf("no *.json fixtures found under %s", testdataRoot)
	}

	built := 0
	for _, jsonPath := range jsonFiles {
		rel, err := filepath.Rel(testdataRoot, jsonPath)
		if err != nil {
			t.Fatal(err)
		}
		rawBytes, err := os.ReadFile(jsonPath)
		if err != nil {
			t.Fatalf("read %s: %v", jsonPath, err)
		}
		trajBytes := unwrapFixtureTrajectory(t, rawBytes)

		t.Run(rel, func(t *testing.T) {
			dir := t.TempDir()
			rbPath := filepath.Join(dir, "rollback.db")
			rbDB := testfixture.Source(t, rbPath, trajBytes)
			if err := rbDB.Close(); err != nil {
				t.Fatalf("close rollback %s: %v", rel, err)
			}
			settled := time.Now().Add(SettleWindow + time.Second)
			if _, out := QuietImage(rbPath, settled, PrivateSnapshotMax); out != NotEligible {
				t.Fatalf("%s rollback QuietImage = %v, want NotEligible", rel, out)
			}
			assertSnapshotReadsMatch(t, rbPath, settled, "live")

			walPath := filepath.Join(dir, "wal.db")
			walDB := testfixture.Source(t, walPath, trajBytes)
			testfixture.Exec(t, walDB, "PRAGMA journal_mode=WAL")
			if err := walDB.Close(); err != nil {
				t.Fatalf("close WAL %s: %v", rel, err)
			}
			for _, side := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(walPath + side); !os.IsNotExist(err) {
					t.Fatalf("%s: unexpected %s file after clean close: %v", rel, side, err)
				}
			}
			settled = time.Now().Add(SettleWindow + time.Second)
			if img, out := QuietImage(walPath, settled, PrivateSnapshotMax); out != Private || len(img) == 0 {
				t.Fatalf("%s WAL QuietImage = (%v, len=%d), want Private", rel, out, len(img))
			}
			assertSnapshotReadsMatch(t, walPath, settled, "private")
		})
		built++
	}
	if built != len(jsonFiles) {
		t.Fatalf("built %d fixtures, want %d", built, len(jsonFiles))
	}

	// Generated refusal sources in both WAL and rollback formats.
	buildPair := func(t *testing.T, mutate func(t *testing.T, path string, wal bool)) (rbPath, walPath string) {
		t.Helper()
		dir := t.TempDir()
		rbPath = filepath.Join(dir, "rb.db")
		rbDB := testfixture.Source(t, rbPath, privateTestPayload("refusal-base"))
		if err := rbDB.Close(); err != nil {
			t.Fatal(err)
		}
		mutate(t, rbPath, false)

		walPath = filepath.Join(dir, "wal.db")
		walDB := testfixture.Source(t, walPath, privateTestPayload("refusal-base"))
		testfixture.Exec(t, walDB, "PRAGMA journal_mode=WAL")
		if err := walDB.Close(); err != nil {
			t.Fatal(err)
		}
		mutate(t, walPath, true)
		return rbPath, walPath
	}

	t.Run("refusal/wrong-user-version", func(t *testing.T) {
		rb, wal := buildPair(t, func(t *testing.T, path string, _ bool) {
			db := openSQLiteRW(t, path)
			testfixture.Exec(t, db, "PRAGMA user_version=2")
			_ = db.Close()
		})
		settled := time.Now().Add(SettleWindow + time.Second)
		assertSnapshotReadsMatch(t, rb, settled, "live")
		assertSnapshotReadsMatch(t, wal, settled, "private")
	})

	t.Run("refusal/dropped-table", func(t *testing.T) {
		rb, wal := buildPair(t, func(t *testing.T, path string, _ bool) {
			db := openSQLiteRW(t, path)
			testfixture.Exec(t, db, "DROP TABLE battle_mode_infos")
			_ = db.Close()
		})
		settled := time.Now().Add(SettleWindow + time.Second)
		assertSnapshotReadsMatch(t, rb, settled, "live")
		assertSnapshotReadsMatch(t, wal, settled, "private")
	})

	t.Run("refusal/corrupt-page", func(t *testing.T) {
		rb, wal := buildPair(t, func(t *testing.T, path string, _ bool) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(raw) < 8192 {
				t.Fatalf("expected >= 2 pages in %s, got %d", path, len(raw))
			}
			for i := 4096; i < 8192; i++ {
				raw[i] = 0xff
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		})
		settled := time.Now().Add(SettleWindow + time.Second)
		assertSnapshotReadsMatch(t, rb, settled, "live")
		assertSnapshotReadsMatch(t, wal, settled, "private")
	})

	t.Run("refusal/non-database-bytes", func(t *testing.T) {
		for _, size := range []int{24, 512} {
			p := filepath.Join(t.TempDir(), "non.db")
			b := make([]byte, size)
			copy(b, "not a sqlite database")
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
			settled := time.Now().Add(SettleWindow + time.Second)
			if _, out := QuietImage(p, settled, PrivateSnapshotMax); out != NotEligible {
				t.Fatalf("non-db size=%d QuietImage = %v, want NotEligible", size, out)
			}
			assertSnapshotReadsMatch(t, p, settled, "live")
		}
	})

	t.Run("refusal/truncated-file", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			size       int
			expectMode string
		}{
			{"short-header-50B", 50, "live"},
			{"mid-file-6000B", 6000, "private"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rb, wal := buildPair(t, func(t *testing.T, path string, _ bool) {
					if err := os.Truncate(path, int64(tc.size)); err != nil {
						t.Fatal(err)
					}
				})
				settled := time.Now().Add(SettleWindow + time.Second)
				assertSnapshotReadsMatch(t, rb, settled, "live")
				assertSnapshotReadsMatch(t, wal, settled, tc.expectMode)
			})
		}
	})

	// Also confirm ReadPrivateSyncSnapshot refuses non-WAL directly with ErrPrivateOpen.
	rbPath, _ := buildPair(t, func(*testing.T, string, bool) {})
	rbBytes, err := os.ReadFile(rbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := completeness.ReadPrivateSyncSnapshot(t.Context(), rbBytes); !errors.Is(err, completeness.ErrPrivateOpen) {
		t.Fatalf("ReadPrivateSyncSnapshot on rollback = %v, want ErrPrivateOpen", err)
	}
}
