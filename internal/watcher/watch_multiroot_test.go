package watcher

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// One watch process drives one loop per root: a root whose daemon is up must
// keep syncing even while another root's daemon has never appeared — the
// pending root polls quietly and never takes the process down.
func TestRunWatchLoopMultiRootSyncsLiveRootWhileOtherPending(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	liveRoot := t.TempDir()
	seedPB(t, liveRoot, "conversations", "aaa", time.Now().Add(-time.Hour))
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, liveRoot, srv.URL)

	pendingRoot := t.TempDir() // no cli.log: its daemon is never found

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunLoop(ctx, []string{liveRoot, pendingRoot}, 20*time.Millisecond, 0)
	}()

	sidecar := filepath.Join(liveRoot, "conversations", "aaa.trajectory.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sidecar); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("live root's session never synced while the other root was pending")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after cancel, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not return after context cancellation")
	}
}

// An idle-expired root is not retired: while another root keeps the process
// alive, a root whose daemon was down past the idle timeout must resume
// polling — and syncing — when its daemon comes back later.
func TestRunWatchLoopIdleExpiredRootRevives(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	liveRoot := t.TempDir()
	liveSrv := fakeDaemon(t, nil)
	defer liveSrv.Close()
	advertiseCLIDaemon(t, liveRoot, liveSrv.URL)

	lateRoot := t.TempDir() // daemon absent long enough to trip the idle timeout
	seedPB(t, lateRoot, "conversations", "late-aaa", time.Now().Add(-time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunLoop(ctx, []string{liveRoot, lateRoot}, 20*time.Millisecond, 60*time.Millisecond)
	}()

	// Let the late root's idle timeout expire several times over.
	time.Sleep(200 * time.Millisecond)

	// Its daemon finally comes up. The watcher must still be polling this
	// root and sync the backlog.
	lateSrv := fakeDaemon(t, nil)
	defer lateSrv.Close()
	advertiseCLIDaemon(t, lateRoot, lateSrv.URL)

	sidecar := filepath.Join(lateRoot, "conversations", "late-aaa.trajectory.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sidecar); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("idle-expired root was retired: its session never synced after the daemon came back")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after cancel, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not return after context cancellation")
	}
}

// The idle-timeout is per-process only when every root is idle: a root whose
// daemon never appears must not shut the process down while another root's
// daemon is alive and being watched.
func TestRunWatchLoopIdleTimeoutRequiresAllRootsIdle(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	liveRoot := t.TempDir()
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, liveRoot, srv.URL)

	deadRoot := t.TempDir() // daemon never appears: idle every tick

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunLoop(ctx, []string{liveRoot, deadRoot}, 20*time.Millisecond, 60*time.Millisecond)
	}()

	// Many multiples of the idle timeout elapse; with one live root the loop
	// must still be running.
	select {
	case err := <-done:
		t.Fatalf("loop exited while one root's daemon was still alive (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after cancel, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not return after context cancellation")
	}
}

func advertiseACPLog(t *testing.T, root, srvURL string) {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srvURL, "http://"))
	if err != nil {
		t.Fatalf("parse url %q: %v", srvURL, err)
	}
	dir := filepath.Join(root, "log")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := "Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(dir, "acp-server-20260101_000000-111.log"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// agy-reader#gj7x: a stalled T3 Code ACP daemon must be bounded by the short
// per-probe timeout (2s, not 30s) so healthy roots still sync promptly, and
// context cancellation must interrupt an in-flight probe immediately.
func TestRunWatchLoopStalledACPDaemonBoundedAndCancelable(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	stalledDone := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(15 * time.Second):
		case <-stalledDone:
		case <-r.Context().Done():
		}
	}))
	defer stalled.Close()
	defer close(stalledDone)

	stalledRoot := t.TempDir()
	advertiseACPLog(t, stalledRoot, stalled.URL)

	liveRoot := t.TempDir()
	seedPB(t, liveRoot, "conversations", "aaa", time.Now().Add(-time.Hour))
	liveSrv := fakeDaemon(t, nil)
	defer liveSrv.Close()
	advertiseCLIDaemon(t, liveRoot, liveSrv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- RunLoop(ctx, []string{stalledRoot, liveRoot}, 20*time.Millisecond, 0)
	}()

	sidecar := filepath.Join(liveRoot, "conversations", "aaa.trajectory.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sidecar); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("live root never synced while another root's ACP daemon stalled (>5s)")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		cancel()
		t.Fatalf("healthy root took %s behind stalled ACP daemon, want <5s", elapsed)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after cancel, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not return after context cancellation")
	}

	t.Run("immediate context cancellation during stalled probe", func(t *testing.T) {
		probeStarted := make(chan struct{})
		hangingDone := make(chan struct{})
		hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-probeStarted:
			default:
				close(probeStarted)
			}
			select {
			case <-hangingDone:
			case <-r.Context().Done():
			}
		}))
		defer hanging.Close()
		defer close(hangingDone)

		root := t.TempDir()
		advertiseACPLog(t, root, hanging.URL)

		pCtx, pCancel := context.WithCancel(context.Background())
		pDone := make(chan error, 1)
		go func() {
			pDone <- RunLoop(pCtx, []string{root}, 20*time.Millisecond, 0)
		}()

		select {
		case <-probeStarted:
		case <-time.After(2 * time.Second):
			pCancel()
			t.Fatal("stalled ACP probe never started")
		}

		cancelAt := time.Now()
		pCancel()
		select {
		case err := <-pDone:
			if err != nil {
				t.Fatalf("expected nil after cancel, got %v", err)
			}
			if elapsed := time.Since(cancelAt); elapsed >= time.Second {
				t.Fatalf("RunLoop took %s to exit after cancel, want immediate interruption (<1s)", elapsed)
			}
		case <-time.After(time.Second):
			t.Fatal("RunLoop did not interrupt stalled ACP probe within 1s of cancel")
		}
	})

	t.Run("rediscovery bounds stalled ACP probe to 2s", func(t *testing.T) {
		root := t.TempDir()
		advertiseACPLog(t, root, stalled.URL)

		var logBuf bytes.Buffer
		start := time.Now()
		_, moved := RediscoverDaemonConnectionContext(t.Context(), root, "http://127.0.0.1:1", log.New(&logBuf, "", 0))
		elapsed := time.Since(start)
		if !moved {
			t.Fatal("expected rediscovery to discard stale endpoint on stalled ACP daemon")
		}
		if elapsed >= 5*time.Second {
			t.Fatalf("RediscoverDaemonConnectionContext took %s, want <=2s bound", elapsed)
		}
	})
}

// agy-reader#cdp1: when a T3 Code ACP daemon returns a transcript that differs
// from the saved DB, watcher triggers a recovery probe (FetchCandidatesContext
// -> discovery.ConnectionsContext). That probe must share the 2s discovery
// timeout and cancel immediately with ctx rather than stalling for 30s.
func TestRunWatchLoopStalledACPRecoveryProbeBoundedAndCancelable(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const mismatchID = "11111111-1111-4111-8111-111111111111"

	newMismatchACPRoot := func(t *testing.T, onStalledRecovery func()) string {
		t.Helper()
		var listingCount atomic.Int32
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
				// First call is startup IdentifyDaemon (quick); subsequent
				// calls are the recovery probe triggered by the content mismatch.
				if listingCount.Add(1) == 1 {
					_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
					return
				}
				if onStalledRecovery != nil {
					onStalledRecovery()
				}
				select {
				case <-time.After(15 * time.Second):
				case <-done:
				case <-r.Context().Done():
				}
			case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
				_, _ = io.WriteString(w, `{}`)
			case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
				// Return a mismatched step count so completeness.Verify
				// fails with completeness.Incomplete and triggers recovery.
				resp := daemon.GetCascadeTrajectoryResponse{
					Trajectory: daemon.Trajectory{
						CascadeID: mismatchID,
						Steps:     nil,
					},
				}
				_ = json.NewEncoder(w).Encode(resp)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(done) })

		root := t.TempDir()
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: mismatchID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "saved db step"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		db := testfixture.Source(t, filepath.Join(root, "conversations", mismatchID+".db"), raw)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		advertiseACPLog(t, root, srv.URL)
		return root
	}

	t.Run("bounds stalled recovery probe to <=2s so healthy root syncs", func(t *testing.T) {
		acpRoot := newMismatchACPRoot(t, nil)

		liveRoot := t.TempDir()
		seedPB(t, liveRoot, "conversations", "aaa", time.Now().Add(-time.Hour))
		liveSrv := fakeDaemon(t, nil)
		defer liveSrv.Close()
		advertiseCLIDaemon(t, liveRoot, liveSrv.URL)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		start := time.Now()
		go func() {
			done <- RunLoop(ctx, []string{acpRoot, liveRoot}, 20*time.Millisecond, 0)
		}()

		sidecar := filepath.Join(liveRoot, "conversations", "aaa.trajectory.json")
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(sidecar); err == nil {
				break
			}
			if time.Now().After(deadline) {
				cancel()
				t.Fatal("live root never synced behind stalled ACP recovery probe (>5s)")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if elapsed := time.Since(start); elapsed >= 5*time.Second {
			cancel()
			t.Fatalf("healthy root took %s behind stalled recovery probe, want <5s", elapsed)
		}

		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("expected nil after cancel, got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("loop did not return after context cancellation")
		}
	})

	t.Run("immediate context cancellation during stalled recovery probe", func(t *testing.T) {
		recoveryStarted := make(chan struct{})
		acpRoot := newMismatchACPRoot(t, func() {
			select {
			case <-recoveryStarted:
			default:
				close(recoveryStarted)
			}
		})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunLoop(ctx, []string{acpRoot}, 20*time.Millisecond, 0)
		}()

		select {
		case <-recoveryStarted:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("stalled ACP recovery probe never started")
		}

		cancelAt := time.Now()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("expected nil after cancel, got %v", err)
			}
			if elapsed := time.Since(cancelAt); elapsed >= time.Second {
				t.Fatalf("RunLoop took %s to exit after cancel during recovery probe, want <1s", elapsed)
			}
		case <-time.After(time.Second):
			t.Fatal("RunLoop did not interrupt stalled ACP recovery probe within 1s of cancel")
		}
	})
}
