package watcher

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
	_ "modernc.org/sqlite"
)

func TestPrivateSnapshotHelperProcess(t *testing.T) {
	mode := os.Getenv("AGY_PRIVATE_TEST_MODE")
	if mode == "" {
		return
	}
	dbPath := os.Getenv("AGY_PRIVATE_TEST_DB")
	stepText := os.Getenv("AGY_PRIVATE_TEST_TEXT")
	if stepText == "" {
		stepText = "updated"
	}

	updateStep := func(tx *sql.Tx, text string) {
		m := testfixture.Message(t, "gemini_coder.Trajectory", completePayload(text)).ProtoReflect()
		steps := m.Get(m.Descriptor().Fields().ByName("steps")).List()
		if _, err := tx.Exec("UPDATE steps SET step_payload=? WHERE idx=0", testfixture.Binary(t, steps.Get(0).Message())); err != nil {
			t.Fatal(err)
		}
	}

	openDB := func(dsn string) *sql.DB {
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		return db
	}

	waitStdin := func() string {
		sc := bufio.NewScanner(os.Stdin)
		if sc.Scan() {
			return sc.Text()
		}
		return ""
	}

	switch mode {
	case "commit-hold":
		db := openDB(dbPath)
		defer db.Close()
		testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		updateStep(tx, stepText)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
		waitStdin()
		_ = db.Close()
	case "commit-close":
		db := openDB(dbPath)
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		updateStep(tx, stepText)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
	case "rw-reader":
		db := openDB(dbPath)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM steps").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
	case "ro-reader":
		db := openDB("file:" + dbPath + "?mode=ro&cache=private")
		var n int
		if err := db.QueryRow("SELECT count(*) FROM steps").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
	case "spill-rollback-memory", "spill-rollback-off", "spill-wal", "switch-from-wal-spill":
		db := openDB(dbPath)
		defer db.Close()
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		execConn := func(q string, args ...any) {
			t.Helper()
			if _, err := conn.ExecContext(t.Context(), q, args...); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		switch mode {
		case "spill-rollback-memory", "switch-from-wal-spill":
			execConn("PRAGMA journal_mode=MEMORY")
		case "spill-rollback-off":
			execConn("PRAGMA journal_mode=OFF")
		case "spill-wal":
			execConn("PRAGMA wal_autocheckpoint=0")
		}
		execConn("PRAGMA cache_size=5")
		execConn("BEGIN EXCLUSIVE")
		execConn("UPDATE trajectory_meta SET trajectory_id='spilled-uncommitted'")
		origInfo, err := os.Stat(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 200; i++ {
			execConn("INSERT INTO battle_mode_infos(idx, data) VALUES(?, zeroblob(1024))", i)
		}
		switch mode {
		case "spill-wal":
			walInfo, err := os.Stat(dbPath + "-wal")
			if err != nil || walInfo.Size() == 0 {
				t.Fatalf("expected spilled WAL frames, got %v %v", walInfo, err)
			}
		default:
			newInfo, err := os.Stat(dbPath)
			if err != nil || newInfo.Size() <= origInfo.Size() {
				t.Fatalf("expected uncommitted spill into %s (before=%d after=%v err=%v)", dbPath, origInfo.Size(), newInfo, err)
			}
		}
		fmt.Println("ready")
		cmd := waitStdin()
		if cmd == "rollback" && mode != "spill-rollback-off" {
			execConn("ROLLBACK")
		}
		_ = conn.Close()
		_ = db.Close()
		fmt.Println("done")
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
}

type helperHandle struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
}

func startHelper(t *testing.T, mode, dbPath, text string) *helperHandle {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPrivateSnapshotHelperProcess$")
	cmd.Env = append(os.Environ(),
		"AGY_PRIVATE_TEST_MODE="+mode,
		"AGY_PRIVATE_TEST_DB="+dbPath,
		"AGY_PRIVATE_TEST_TEXT="+text,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &helperHandle{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewScanner(stdoutPipe),
	}
	t.Cleanup(func() {
		_ = h.stdin.Close()
		if h.cmd.ProcessState == nil {
			_ = h.cmd.Process.Kill()
			_ = h.cmd.Wait()
		}
	})
	if !h.stdout.Scan() || h.stdout.Text() != "ready" {
		t.Fatalf("helper %s failed to reach ready (text=%q, err=%v)", mode, h.stdout.Text(), h.stdout.Err())
	}
	return h
}

func (h *helperHandle) release(t *testing.T, msg string) {
	t.Helper()
	if msg != "" {
		_, _ = io.WriteString(h.stdin, msg+"\n")
	}
	_ = h.stdin.Close()
	if err := h.cmd.Wait(); err != nil {
		t.Fatalf("helper exit error: %v", err)
	}
}

func runHelperSync(t *testing.T, mode, dbPath, text string) {
	t.Helper()
	h := startHelper(t, mode, dbPath, text)
	h.release(t, "")
}

func setupExpiredWALWatcher(t *testing.T, text string) (string, discovery.Session, *payloadDaemon, *Watcher, time.Time) {
	t.Helper()
	root, s, _ := walFixtureWithSidecar(t, text)
	d := newPayloadDaemon(t, completePayload(text))
	w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick() // Warm cache.
	now = now.Add(vcache.MaxLifetime)
	return root, s, d, w, now
}

// Test 3: Racing writer, commit and hold.
func TestRacingWriterCommitAndHold(t *testing.T) {
	_, s, d, w, now := setupExpiredWALWatcher(t, "current")
	var writer *helperHandle
	w.Verification.SetPrivateReadHooks(func(path string) {
		if path == s.PBPath {
			writer = startHelper(t, "commit-hold", path, "updated")
		}
	}, nil)

	callsBefore := d.calls.Load()
	w.Tick()
	if writer == nil {
		t.Fatal("first seam was not invoked")
	}
	if d.calls.Load() != callsBefore {
		t.Fatalf("deferred tick contacted daemon (%d -> %d)", callsBefore, d.calls.Load())
	}
	reused, checked, priv, def := w.Verification.DetailedStats()
	if reused != 0 || checked != 0 || priv != 0 || def != 1 {
		t.Fatalf("raced commit-hold stats = (%d,%d,%d,%d), want (0,0,0,1)", reused, checked, priv, def)
	}

	// Release writer, advance clock past SettleWindow, update daemon, tick -> syncs.
	w.Verification.SetPrivateReadHooks(nil, nil)
	writer.release(t, "release")
	d.serve(completePayload("updated"), completePayload("updated"))
	now = now.Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick()

	if d.calls.Load() == callsBefore {
		t.Fatal("settled post-race tick did not fetch updated content")
	}
	got, err := cache.Read(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].UserInput.UserResponse != "updated" {
		t.Fatalf("sidecar did not sync updated content: %+v", got.Steps)
	}
}

// Test 4: Racing writer, commit and close.
func TestRacingWriterCommitAndClose(t *testing.T) {
	_, s, d, w, now := setupExpiredWALWatcher(t, "current")
	hookRan := false
	w.Verification.SetPrivateReadHooks(func(path string) {
		if path == s.PBPath {
			hookRan = true
			runHelperSync(t, "commit-close", path, "updated")
		}
	}, nil)

	callsBefore := d.calls.Load()
	w.Tick()
	if !hookRan {
		t.Fatal("first seam was not invoked")
	}
	if d.calls.Load() != callsBefore {
		t.Fatalf("deferred tick contacted daemon")
	}
	if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 0 || priv != 0 || def != 1 {
		t.Fatalf("raced commit-close stats = (%d,%d,%d,%d), want (0,0,0,1)", reused, checked, priv, def)
	}

	// Advance clock past SettleWindow: WAL is absent again and settled, so the
	// check takes the private path, reports stale without creating -wal/-shm
	// itself, and then Fetch syncs the new content.
	w.Verification.SetPrivateReadHooks(nil, nil)
	now = now.Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })

	d.serve(completePayload("updated"), completePayload("updated"))
	w.Tick()
	if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 1 || def != 0 {
		t.Fatalf("settled post-commit-close stats = (%d,%d,%d,%d), want (0,1,1,0)", reused, checked, priv, def)
	}
	got, err := cache.Read(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].UserInput.UserResponse != "updated" {
		t.Fatalf("sidecar did not sync updated content: %+v", got.Steps)
	}
	// Also confirm Check itself creates no -wal or -shm on a settled stale DB.
	root2, s2, _ := walFixtureWithSidecar(t, "current")
	runHelperSync(t, "commit-close", s2.PBPath, "updated")
	c2 := vcache.Open(root2, t.TempDir(), "test-boot")
	c2.SetNow(func() time.Time { return time.Now().Add(vcache.SettleWindow + time.Second) })
	if st, _ := c2.Check(s2, session.IsStaleWith); st != vcache.CheckStale {
		t.Fatalf("check-only stale = %v, want CheckStale", st)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s2.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("private stale check created %s: %v", side, err)
		}
	}
}

// Test 5: Racing readers (rw reader accepted privately; ro reader defers then
// private on next settled tick).
func TestRacingReaders(t *testing.T) {
	t.Run("rw-reader-accepted", func(t *testing.T) {
		_, s, d, w, _ := setupExpiredWALWatcher(t, "current")
		w.Verification.SetPrivateReadHooks(func(path string) {
			if path == s.PBPath {
				runHelperSync(t, "rw-reader", path, "")
			}
		}, nil)
		callsBefore := d.calls.Load()
		w.Tick()
		if d.calls.Load() != callsBefore {
			t.Fatal("rw reader race triggered daemon fetch")
		}
		if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 1 || def != 0 {
			t.Fatalf("rw-reader stats = (%d,%d,%d,%d), want (0,1,1,0)", reused, checked, priv, def)
		}
	})

	t.Run("ro-reader-defers-once-then-private", func(t *testing.T) {
		_, s, d, w, now := setupExpiredWALWatcher(t, "current")
		seamCalls := 0
		w.Verification.SetPrivateReadHooks(func(path string) {
			if path == s.PBPath {
				seamCalls++
				if seamCalls == 1 {
					runHelperSync(t, "ro-reader", path, "")
				}
			}
		}, nil)
		callsBefore := d.calls.Load()
		w.Tick()
		if seamCalls != 1 {
			t.Fatalf("ro reader race retried within same poll (%d seam calls)", seamCalls)
		}
		if d.calls.Load() != callsBefore {
			t.Fatal("deferred ro-reader tick fetched from daemon")
		}
		if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 0 || priv != 0 || def != 1 {
			t.Fatalf("ro-reader race stats = (%d,%d,%d,%d), want (0,0,0,1)", reused, checked, priv, def)
		}

		// Advance clock past SettleWindow: empty -wal/-shm are now settled; next
		// tick verifies privately with zero create/modify events.
		w.Verification.SetPrivateReadHooks(nil, nil)
		now = now.Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return now })
		fd := addDirWatch(t, filepath.Dir(s.PBPath), dirWatchMask)
		w.Tick()

		base := filepath.Base(s.PBPath)
		for _, ev := range drainInotify(t, fd) {
			if strings.HasPrefix(ev.name, base) {
				t.Fatalf("unexpected event after ro-reader settled: %+v", ev)
			}
		}
		if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 1 || def != 0 {
			t.Fatalf("post-ro-reader settled stats = (%d,%d,%d,%d), want (0,1,1,0)", reused, checked, priv, def)
		}
	})
}

// Test 6: Write after the read, before the second sample.
func TestWriteAfterReadBeforeSecondSampleRejected(t *testing.T) {
	_, s, d, w, now := setupExpiredWALWatcher(t, "current")
	w.Verification.SetPrivateReadHooks(nil, func(path string) {
		if path == s.PBPath {
			runHelperSync(t, "commit-close", path, "updated")
		}
	})

	callsBefore := d.calls.Load()
	w.Tick()
	if d.calls.Load() != callsBefore {
		t.Fatal("second-seam race accepted stale copy or fetched")
	}
	if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 0 || priv != 0 || def != 1 {
		t.Fatalf("second-seam race stats = (%d,%d,%d,%d), want (0,0,0,1)", reused, checked, priv, def)
	}

	// Settle and verify updated content syncs on next tick.
	w.Verification.SetPrivateReadHooks(nil, nil)
	d.serve(completePayload("updated"), completePayload("updated"))
	now = now.Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick()
	got, err := cache.Read(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].UserInput.UserResponse != "updated" {
		t.Fatalf("sidecar did not sync after second-seam race cleared: %+v", got.Steps)
	}
}

// Test 7: Sources that never take the private path.
func TestSourcesNeverTakingPrivatePath(t *testing.T) {
	// 7(i) Held-lock uncommitted spill, rollback format (MEMORY and OFF).
	for _, tc := range []struct {
		name     string
		mode     string
		rollback bool
	}{
		{"rollback-memory", "spill-rollback-memory", true},
		{"rollback-off", "spill-rollback-off", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, s, db := completeFixture(t)
			d := newPayloadDaemon(t, completePayload("current"))
			w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
			w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
			w.Tick() // Write verified sidecar.
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			// Warm cache.
			now := time.Now().Add(vcache.SettleWindow + time.Second)
			w.Verification.SetNow(func() time.Time { return now })
			w.Tick()

			writer := startHelper(t, tc.mode, s.PBPath, "")
			// Advance clock past MaxLifetime + SettleWindow relative to real ctime.
			now = time.Now().Add(vcache.MaxLifetime + vcache.SettleWindow + time.Second)
			w.Verification.SetNow(func() time.Time { return now })

			if _, out := vcache.QuietImage(s.PBPath, now, vcache.PrivateSnapshotMax); out != vcache.NotEligible {
				t.Fatalf("%s QuietImage = %v, want NotEligible", tc.name, out)
			}
			callsBefore := d.calls.Load()
			w.Tick()
			if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 0 || def != 0 {
				t.Fatalf("%s stats = (%d,%d,%d,%d), want (0,1,0,0)", tc.name, reused, checked, priv, def)
			}
			// Must not verify or cache the uncommitted spill (live read gets SQLITE_BUSY).
			if d.calls.Load() != callsBefore {
				t.Fatalf("%s reached daemon while writer held exclusive lock", tc.name)
			}
			// Re-verify next tick while still held cannot hit cache.
			w.Tick()
			if reused, _, priv, _ := w.Verification.DetailedStats(); reused != 0 || priv != 0 {
				t.Fatalf("%s cached or read privately while held: reused=%d priv=%d", tc.name, reused, priv)
			}

			if tc.rollback {
				writer.release(t, "rollback")
				now = time.Now().Add(vcache.SettleWindow + time.Second)
				w.Verification.SetNow(func() time.Time { return now })
				w.Tick()
				if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 0 || def != 0 {
					t.Fatalf("%s post-rollback stats = (%d,%d,%d,%d), want (0,1,0,0)", tc.name, reused, checked, priv, def)
				}
				if res := session.Completeness(s); res.State != completeness.Verified {
					t.Fatalf("%s committed content not verified after rollback: %+v", tc.name, res)
				}
			} else {
				writer.release(t, "done")
			}
		})
	}

	// 7(ii) Held-lock spill, WAL format.
	t.Run("wal-spill", func(t *testing.T) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")

		writer := startHelper(t, "spill-wal", s.PBPath, "")
		now := time.Now().Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return now })
		if _, out := vcache.QuietImage(s.PBPath, now, vcache.PrivateSnapshotMax); out != vcache.NotEligible {
			t.Fatalf("wal-spill QuietImage = %v, want NotEligible", out)
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("wal-spill stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
		writer.release(t, "rollback")
	})

	// 7(iii) WAL database switched out of WAL mode with held spill.
	t.Run("switched-from-wal", func(t *testing.T) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")

		writer := startHelper(t, "switch-from-wal-spill", s.PBPath, "")
		rawHdr := make([]byte, 100)
		f, err := os.Open(s.PBPath)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadFull(f, rawHdr)
		_ = f.Close()
		if rawHdr[18] != 1 || rawHdr[19] != 1 {
			t.Fatalf("expected header bytes 18/19 to be 1,1 after switch, got %d,%d", rawHdr[18], rawHdr[19])
		}
		now := time.Now().Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return now })
		if _, out := vcache.QuietImage(s.PBPath, now, vcache.PrivateSnapshotMax); out != vcache.NotEligible {
			t.Fatalf("switched-from-wal QuietImage = %v, want NotEligible", out)
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("switched-from-wal stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
		writer.release(t, "rollback")
	})

	// 7(iv) Unsettled source (changed within SettleWindow): deferred.
	t.Run("unsettled-deferred", func(t *testing.T) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		files, _ := vcache.SourceFingerprint(s.PBPath)
		unsettled := time.Unix(0, files.Source.Ctime)
		w.Verification.SetNow(func() time.Time { return unsettled })
		w.Tick()
		if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 0 || priv != 0 || def != 1 {
			t.Fatalf("unsettled stats = (%d,%d,%d,%d), want (0,0,0,1)", reused, checked, priv, def)
		}
	})

	// 7(v) Over cap, WAL with content, rollback journal with content.
	t.Run("cap-wal-journal", func(t *testing.T) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		now := time.Now().Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return now })

		// Over small cap.
		w.Verification.SetPrivateSnapshotMax(512)
		if _, out := vcache.QuietImage(s.PBPath, now, 512); out != vcache.NotEligible {
			t.Fatalf("over-cap QuietImage = %v, want NotEligible", out)
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("over-cap stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
		_ = os.Remove(s.PBPath + "-wal")
		_ = os.Remove(s.PBPath + "-shm")
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		w.Verification.SetNow(func() time.Time { return now })

		// Rollback journal with content.
		if err := os.WriteFile(s.PBPath+"-journal", []byte("journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, out := vcache.QuietImage(s.PBPath, now, vcache.PrivateSnapshotMax); out != vcache.NotEligible {
			t.Fatalf("journal QuietImage = %v, want NotEligible", out)
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("journal stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
		_ = os.Remove(s.PBPath + "-journal")
		_ = os.Remove(s.PBPath + "-wal")
		_ = os.Remove(s.PBPath + "-shm")

		// Non-empty WAL.
		if err := os.WriteFile(s.PBPath+"-wal", make([]byte, 32), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, out := vcache.QuietImage(s.PBPath, now, vcache.PrivateSnapshotMax); out != vcache.NotEligible {
			t.Fatalf("wal-content QuietImage = %v, want NotEligible", out)
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("wal-content stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
	})

	// 7(vi) Three consecutive deferrals -> 4th uses live read and resets;
	// Private outcome resets; held-refusal re-read + expired check in same poll adds 1.
	t.Run("three-deferrals-and-shared-poll-limit", func(t *testing.T) {
		root, s, _ := walFixtureWithSidecar(t, "current")
		d := newPayloadDaemon(t, completePayload("current"))
		w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		files, _ := vcache.SourceFingerprint(s.PBPath)
		unsettled := time.Unix(0, files.Source.Ctime)
		w.Verification.SetNow(func() time.Time { return unsettled })

		for i := 1; i <= 3; i++ {
			w.Tick()
			if _, checked, priv, def := w.Verification.DetailedStats(); checked != 0 || priv != 0 || def != 1 {
				t.Fatalf("deferral %d stats checked=%d priv=%d def=%d, want 0,0,1", i, checked, priv, def)
			}
		}
		// 4th poll uses live read and resets count.
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("4th poll stats checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
		_ = os.Remove(s.PBPath + "-wal")
		_ = os.Remove(s.PBPath + "-shm")

		// Two deferrals, then Private reset, then takes 3 more deferrals before live.
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		w.Verification.SetNow(func() time.Time { return unsettled })
		for range 2 {
			w.Tick()
		}
		settled := unsettled.Add(vcache.SettleWindow + time.Second)
		w.Verification.SetNow(func() time.Time { return settled })
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 1 || def != 0 {
			t.Fatalf("private reset stats checked=%d priv=%d def=%d, want 1,1,0", checked, priv, def)
		}
		// Expire and go unsettled again: must defer 3 full polls, not 1.
		now := settled.Add(vcache.MaxLifetime)
		if err := os.Chtimes(s.PBPath, now, now); err != nil {
			t.Fatal(err)
		}
		files, _ = vcache.SourceFingerprint(s.PBPath)
		w.Verification.SetNow(func() time.Time { return time.Unix(0, files.Source.Ctime) })
		for i := 1; i <= 3; i++ {
			w.Tick()
			if _, checked, _, def := w.Verification.DetailedStats(); checked != 0 || def != 1 {
				t.Fatalf("after reset deferral %d: checked=%d def=%d, want 0,1", i, checked, def)
			}
		}
		// 4th poll uses live read and resets count, then a held-refusal re-read
		// and expired check in the same poll add only one deferral.
		w.Tick()
		_ = os.Remove(s.PBPath + "-wal")
		_ = os.Remove(s.PBPath + "-shm")
		w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
		files, _ = vcache.SourceFingerprint(s.PBPath)
		w.Verification.SetNow(func() time.Time { return time.Unix(0, files.Source.Ctime) })
		w.Verification.ResetStats()
		poll := w.Verification.BeginPoll()
		if _, err := poll.ReadSourceDigest(s.PBPath); err == nil {
			t.Fatal("expected deferred held re-read")
		}
		if st, _ := poll.Check(s, session.IsStaleWith); st != vcache.CheckDeferred {
			t.Fatalf("expected deferred check in same poll, got %v", st)
		}
		if _, checked, _, def := w.Verification.DetailedStats(); checked != 0 || def != 1 {
			t.Fatalf("same-poll held+check stats: checked=%d def=%d, want 0,1", checked, def)
		}
		// Needs two more polls (not one) before the live read on the fourth.
		for i := 2; i <= 3; i++ {
			w.Tick()
			if _, checked, _, def := w.Verification.DetailedStats(); checked != 0 || def != 1 {
				t.Fatalf("same-poll follow-up %d: checked=%d def=%d, want 0,1", i, checked, def)
			}
		}
		w.Tick()
		if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
			t.Fatalf("4th poll after same-poll start: checked=%d priv=%d def=%d, want 1,0,0", checked, priv, def)
		}
	})
}

// Test 9: Held refusals on WAL-format sources.
func TestHeldRefusalsWALPrivateAndDeferred(t *testing.T) {
	root, s, db := unsupportedProjectionFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}

	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")

	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = time.Now })

	w.Tick() // Fetch, refuse, hold (Fetch leaves -wal/-shm; remove them to simulate clean close).
	_ = os.Remove(s.PBPath + "-wal")
	_ = os.Remove(s.PBPath + "-shm")
	if _, ok := w.Held[s.PBPath]; !ok {
		t.Fatal("unsupported WAL source was not held")
	}

	// Re-read after expiry through heldSourceDigest directly creates no files
	// and matches ReadSyncSnapshot.
	now = time.Now().Add(vcache.SettleWindow + time.Second)
	privDigest, err := heldSourceDigest(s.PBPath)
	if err != nil {
		t.Fatalf("heldSourceDigest error: %v", err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("heldSourceDigest created %s: %v", side, err)
		}
	}
	liveSnap, err := completeness.ReadSyncSnapshot(t.Context(), s.PBPath)
	if err != nil {
		t.Fatal(err)
	}
	if privDigest != liveSnap.Digest {
		t.Fatalf("heldSourceDigest %s != live %s", privDigest, liveSnap.Digest)
	}
	_ = os.Remove(s.PBPath + "-wal")
	_ = os.Remove(s.PBPath + "-shm")

	// Expire hold via w.Tick() privately (first record DigestMatchedAt, then expire).
	now = time.Now().Add(vcache.SettleWindow + time.Second)
	w.Tick()
	matchedAt := w.Held[s.PBPath].DigestMatchedAt
	if matchedAt.IsZero() {
		t.Fatal("DigestMatchedAt not recorded on settled private held re-read")
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("held re-read created %s: %v", side, err)
		}
	}

	// Advance past MaxLifetime and test deferred re-read keeps hold without
	// updating DigestMatchedAt.
	now = matchedAt.Add(vcache.MaxLifetime)
	callsBefore := d.calls.Load()
	w.Verification.SetPrivateReadHooks(func(path string) {
		if path == s.PBPath {
			runHelperSync(t, "ro-reader", path, "")
		}
	}, nil)
	w.Tick()
	if d.calls.Load() != callsBefore {
		t.Fatal("deferred held re-read contacted daemon")
	}
	heldAfterDefer, ok := w.Held[s.PBPath]
	if !ok {
		t.Fatal("deferred held re-read dropped the hold")
	}
	if !heldAfterDefer.DigestMatchedAt.Equal(matchedAt) {
		t.Fatalf("deferred held re-read modified DigestMatchedAt: got %v, want %v", heldAfterDefer.DigestMatchedAt, matchedAt)
	}
	if _, _, _, def := w.Verification.DetailedStats(); def != 1 {
		t.Fatalf("deferred held re-read stat = %d, want 1", def)
	}

	// Advance past SettleWindow and clear hook -> re-read succeeds privately and updates DigestMatchedAt.
	w.Verification.SetPrivateReadHooks(nil, nil)
	now = time.Now().Add(vcache.SettleWindow + time.Second)
	fd := addDirWatch(t, filepath.Dir(s.PBPath), dirWatchMask)
	w.Tick()
	base := filepath.Base(s.PBPath)
	for _, ev := range drainInotify(t, fd) {
		if strings.HasPrefix(ev.name, base) {
			t.Fatalf("unexpected event during settled held re-read: %+v", ev)
		}
	}
	if !w.Held[s.PBPath].DigestMatchedAt.Equal(now) {
		t.Fatalf("settled held re-read did not update DigestMatchedAt: got %v, want %v", w.Held[s.PBPath].DigestMatchedAt, now)
	}
	if _, _, priv, def := w.Verification.DetailedStats(); priv != 1 || def != 0 {
		t.Fatalf("settled held re-read stats priv=%d def=%d, want 1,0", priv, def)
	}
}

// Regression test for agy-reader#gp4w: a symlinked conversation DB whose target
// has committed uncheckpointed changes in <actual>/<id>.db-wal must not be
// treated as quiet or verified against the stale main file.
func TestSymlinkedWALWithUncheckpointedChangesNotStale(t *testing.T) {
	actualDir := t.TempDir()
	actualDB := filepath.Join(actualDir, completeID+".db")
	adb := testfixture.Source(t, actualDB, completePayload("current"))
	snap, err := completeness.ReadSnapshot(t.Context(), actualDB)
	if err != nil {
		t.Fatal(err)
	}
	raw := completePayload("current")
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses: %+v", res)
	}
	testfixture.Exec(t, adb, "PRAGMA journal_mode=WAL")
	if err := adb.Close(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDB := filepath.Join(convDir, completeID+".db")
	if err := os.Symlink(actualDB, linkDB); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	sidecarPath := filepath.Join(convDir, completeID+".trajectory.json")
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: linkDB, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}

	writer := startHelper(t, "commit-hold", actualDB, "updated")
	d := newPayloadDaemon(t, completePayload("updated"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })

	w.Tick()
	if !strings.Contains(logs.String(), "tick: 1 synced, 0 skipped, 0 up-to-date, 0 failed") {
		t.Fatalf("expected stale symlinked DB to sync updated WAL content:\n%s", logs.String())
	}
	if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 0 || def != 0 {
		t.Fatalf("symlinked WAL stats = (%d,%d,%d), want (1,0,0)", checked, priv, def)
	}
	got, err := cache.Read(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].UserInput.UserResponse != "updated" {
		t.Fatalf("sidecar did not update from symlink target WAL: %+v", got.Steps)
	}

	// Release writer so SQLite checkpoints and deletes actualDB-wal/-shm.
	writer.release(t, "release")
	now = now.Add(vcache.SettleWindow + time.Second + vcache.MaxLifetime)
	w.Verification.SetNow(func() time.Time { return now })
	logs.Reset()
	w.Tick()
	if !strings.Contains(logs.String(), "tick: 0 synced, 0 skipped, 1 up-to-date, 0 failed") {
		t.Fatalf("expected settled symlinked DB to verify up-to-date:\n%s", logs.String())
	}
	if _, checked, priv, def := w.Verification.DetailedStats(); checked != 1 || priv != 1 || def != 0 {
		t.Fatalf("settled symlinked WAL stats = (%d,%d,%d), want (1,1,0)", checked, priv, def)
	}
	for _, base := range []string{linkDB, actualDB} {
		for _, side := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(base + side); !os.IsNotExist(err) {
				t.Fatalf("unexpected %s%s created during private symlink check: %v", base, side, err)
			}
		}
	}
}

// Regression test for agy-reader#xp9v: a read-only conversations directory
// under a writable store root must not repeat the live-open refusal log or
// re-decode an unchanged missing-sidecar WAL DB on every poll.
func TestReadOnlyConversationsDirSuppressesDuplicateRefusal(t *testing.T) {
	root, s, db := completeFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}

	convDir := filepath.Dir(s.PBPath)
	if err := os.Chmod(convDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(convDir, 0o755) })
	if probe, err := os.CreateTemp(convDir, "probe"); err == nil {
		probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("process can write mode-0555 directory")
	}

	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = time.Now })

	// Poll 1: private check sees missing sidecar; live Fetch fails on 0555 dir
	// and holds the refusal, logging it once.
	w.Tick()
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("poll 1 refusal lines = %d, want 1:\n%s", got, logs.String())
	}
	if d.calls.Load() != 0 {
		t.Fatalf("poll 1 contacted daemon %d times before live open failed", d.calls.Load())
	}
	if !w.Held[s.PBPath].LiveOpenFailed {
		t.Fatalf("expected LiveOpenFailed hold after 0555 live open failure: %+v", w.Held[s.PBPath])
	}

	// Polls 2-4: unchanged 0555 directory must not repeat refusal log, Fetch, or
	// private snapshot decodes.
	for poll := 2; poll <= 4; poll++ {
		now = now.Add(time.Minute)
		logs.Reset()
		w.Tick()
		if got := refusalLines(&logs); got != 0 {
			t.Fatalf("poll %d repeated refusal log:\n%s", poll, logs.String())
		}
		if d.calls.Load() != 0 {
			t.Fatalf("poll %d contacted daemon (%d calls)", poll, d.calls.Load())
		}
		if !strings.Contains(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 0 failed") {
			t.Fatalf("poll %d unexpected tick summary:\n%s", poll, logs.String())
		}
		if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 0 || priv != 0 || def != 0 {
			t.Fatalf("poll %d stats = (%d,%d,%d,%d), want (0,0,0,0)", poll, reused, checked, priv, def)
		}
	}

	// Restoring directory write permission releases the hold and syncs immediately.
	if err := os.Chmod(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	logs.Reset()
	w.Tick()
	if !strings.Contains(logs.String(), "tick: 1 synced, 0 skipped, 0 up-to-date, 0 failed") {
		t.Fatalf("expected immediate recovery after chmod 0755:\n%s", logs.String())
	}
	if result := session.Completeness(s); result.State != completeness.Verified {
		t.Fatalf("recovered sidecar completeness = %+v", result)
	}
}

// Regression test for agy-reader#9k36: a quiet WAL-format conversation whose
// unindexed ORDER BY idx exceeds SQLite's in-memory sorter threshold must verify
// privately without opening a temporary file, cache the verified result, and
// not re-fetch on settled polls.
func TestLargeUnindexedSortVerifiesPrivatelyAndCaches(t *testing.T) {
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
	pad := strings.Repeat("s", 64<<10)
	for i := range steps {
		steps[i] = step{
			Type:      "CORTEX_STEP_TYPE_USER_INPUT",
			UserInput: userInput{UserResponse: fmt.Sprintf("%02d-%s", i, pad)},
		}
	}
	raw, err := json.Marshal(traj{
		CascadeID: completeID,
		Metadata:  map[string]any{},
		Steps:     steps,
	})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", completeID+".db")
	sidecarPath := strings.TrimSuffix(dbPath, ".db") + ".trajectory.json"
	db := testfixture.Source(t, dbPath, raw)
	snap, err := completeness.ReadSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified {
		t.Fatalf("VerifyResponses: %+v", res)
	}
	if err := cache.Write(sidecarPath, &daemon.Trajectory{SourcePath: dbPath, RawJSON: raw, Verification: att}); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}

	d := newPayloadDaemon(t, raw)
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })

	// Poll 1: empty cache must verify privately as fresh without fetching.
	w.Tick()
	if !strings.Contains(logs.String(), "tick: 0 synced, 0 skipped, 1 up-to-date, 0 failed") {
		t.Fatalf("poll 1 unexpected tick summary:\n%s", logs.String())
	}
	if d.calls.Load() != 0 {
		t.Fatalf("poll 1 contacted daemon %d times, want 0", d.calls.Load())
	}
	if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 0 || checked != 1 || priv != 1 || def != 0 {
		t.Fatalf("poll 1 stats = (%d,%d,%d,%d), want (0,1,1,0)", reused, checked, priv, def)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + side); !os.IsNotExist(err) {
			t.Fatalf("poll 1 created %s: %v", side, err)
		}
	}

	// Poll 2: cached verification entry must reuse without re-reading or fetching.
	logs.Reset()
	w.Tick()
	if !strings.Contains(logs.String(), "tick: 0 synced, 0 skipped, 1 up-to-date, 0 failed") {
		t.Fatalf("poll 2 unexpected tick summary:\n%s", logs.String())
	}
	if d.calls.Load() != 0 {
		t.Fatalf("poll 2 contacted daemon %d times, want 0", d.calls.Load())
	}
	if reused, checked, priv, def := w.Verification.DetailedStats(); reused != 1 || checked != 0 || priv != 0 || def != 0 {
		t.Fatalf("poll 2 stats = (%d,%d,%d,%d), want (1,0,0,0)", reused, checked, priv, def)
	}
}

// Regression test for rv-6tak.2: restoring write permission on a held
// read-only conversations directory must sync on the very first poll under
// the real wall clock, not defer for an extra poll because the live probe
// created an empty WAL.
func TestReadOnlyConversationsDirRecoversImmediatelyRealClock(t *testing.T) {
	root, s, db := completeFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(s.PBPath + side); !os.IsNotExist(err) {
			t.Fatalf("expected no %s after close: %v", side, err)
		}
	}
	// Wait past SettleWindow using the real wall clock.
	time.Sleep(vcache.SettleWindow + 100*time.Millisecond)

	convDir := filepath.Dir(s.PBPath)
	if err := os.Chmod(convDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(convDir, 0o755) })
	if probe, err := os.CreateTemp(convDir, "probe"); err == nil {
		probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("process can write mode-0555 directory")
	}

	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")

	// Poll 1: private check succeeds, live Fetch fails on 0555 dir and records LiveOpenFailed hold.
	w.Tick()
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("poll 1 refusal lines = %d, want 1:\n%s", got, logs.String())
	}
	if !w.Held[s.PBPath].LiveOpenFailed {
		t.Fatalf("expected LiveOpenFailed hold after 0555 live open failure: %+v", w.Held[s.PBPath])
	}

	// Poll 2: unchanged 0555 directory stays held without repeating logs or private decodes.
	logs.Reset()
	w.Tick()
	if got := refusalLines(&logs); got != 0 {
		t.Fatalf("poll 2 repeated refusal log:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 0 failed") {
		t.Fatalf("poll 2 unexpected tick summary:\n%s", logs.String())
	}

	// Restoring directory write permission must sync on the very next poll under the real clock.
	if err := os.Chmod(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	w.Tick()
	if !strings.Contains(logs.String(), "tick: 1 synced, 0 skipped, 0 up-to-date, 0 failed") {
		t.Fatalf("expected immediate recovery after chmod 0755:\n%s", logs.String())
	}
	if _, _, _, def := w.Verification.DetailedStats(); def != 0 {
		t.Fatalf("recovery poll deferred = %d, want 0", def)
	}
	if d.calls.Load() == 0 {
		t.Fatal("recovery poll did not contact daemon")
	}
	if result := session.Completeness(s); result.State != completeness.Verified {
		t.Fatalf("recovered sidecar completeness = %+v", result)
	}
}
