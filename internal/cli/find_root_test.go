package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	_ "modernc.org/sqlite"
)

// Fetching by id with multiple roots must resolve against the root that
// actually holds the session, searching in root order.
func TestFindSessionRootSearchesRootsInOrder(t *testing.T) {
	cliRoot := t.TempDir()
	ideRoot := t.TempDir()
	seedPB(t, ideRoot, "conversations", "ide-only", time.Now())

	root, s, found, err := FindSessionRoot([]string{cliRoot, ideRoot}, "ide-only")
	if err != nil {
		t.Fatalf("FindSessionRoot: %v", err)
	}
	if !found {
		t.Fatal("expected the session to be found in the second root")
	}
	if root != ideRoot {
		t.Errorf("got root %q, want the ide root %q", root, ideRoot)
	}
	want := filepath.Join(ideRoot, "conversations", "ide-only.trajectory.json")
	if s.SidecarPath != want {
		t.Errorf("sidecar path %q, want %q", s.SidecarPath, want)
	}
}

// When the same id exists in more than one root, the earlier root wins —
// root order is the documented tie-break.
func TestFindSessionRootFirstRootWinsOnTie(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	seedPB(t, rootA, "conversations", "both", time.Now())
	seedPB(t, rootB, "conversations", "both", time.Now())

	root, _, found, err := FindSessionRoot([]string{rootA, rootB}, "both")
	if err != nil {
		t.Fatalf("FindSessionRoot: %v", err)
	}
	if !found || root != rootA {
		t.Fatalf("expected first root %q to win, got found=%v root=%q", rootA, found, root)
	}
}

// An id on no root's disk is probed against each root's daemon in order —
// daemon-only sessions living behind a later root's daemon must still be
// fetched, not bound to the first root up front.
func TestFetchByIDProbesLaterRootsForDaemonOnlySessions(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	rootA := t.TempDir() // no cli.log: daemon undiscoverable
	rootB := t.TempDir()
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, rootB, srv.URL)

	traj, sidecarPath, err := FetchByID(t.Context(), []string{rootA, rootB}, "daemon-only")
	if err != nil {
		t.Fatalf("FetchByID should have probed rootB's daemon: %v", err)
	}
	if traj == nil || traj.CascadeID != "daemon-only" {
		t.Fatalf("unexpected trajectory: %+v", traj)
	}
	if sidecarPath != "" {
		t.Errorf("a daemon-only session has no sidecar location, got %q", sidecarPath)
	}
}

// With no root able to serve the id, FetchByID errors instead of silently
// succeeding.
func TestFetchByIDErrorsWhenNoRootServes(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	rootA := t.TempDir()
	rootB := t.TempDir()

	if _, _, err := FetchByID(context.Background(), []string{rootA, rootB}, "nowhere"); err == nil {
		t.Fatal("expected an error when no root's daemon serves the id")
	}
}

// An id found on disk binds the fetch to its root: daemon, CSRF config, and
// sidecar location all follow that root.
func TestFetchByIDUsesOwningRootForOnDiskSessions(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	rootA := t.TempDir()
	rootB := t.TempDir()
	seedPB(t, rootB, "conversations", "on-disk", time.Now())
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, rootB, srv.URL)

	traj, sidecarPath, err := FetchByID(t.Context(), []string{rootA, rootB}, "on-disk")
	if err != nil {
		t.Fatalf("FetchByID: %v", err)
	}
	if traj == nil || traj.CascadeID != "on-disk" {
		t.Fatalf("unexpected trajectory: %+v", traj)
	}
	want := filepath.Join(rootB, "conversations", "on-disk.trajectory.json")
	if sidecarPath != want {
		t.Errorf("sidecar path %q, want %q", sidecarPath, want)
	}
}

func seedSQLite(t *testing.T, root, id, text string) {
	t.Helper()
	raw, err := json.Marshal(daemon.Trajectory{
		CascadeID: id,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: text}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, filepath.Join(root, "conversations", id+".db"), raw)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeACPLog(t *testing.T, root, name, srvURL string, modTime time.Time) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srvURL, "http://"))
	if err != nil {
		t.Fatalf("parse url %q: %v", srvURL, err)
	}
	path := filepath.Join(root, "log", name)
	writeFileT(t, path, []byte("Language server listening on random port at "+port+" for HTTP\n"))
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// agy-reader#ht7h: a rejected T3 Code daemon probe must not block reading an
// already-saved .trajectory.json sidecar, and must not leak CSRF credentials.
func TestFetchByIDUsesSavedSidecarWhenACPDaemonProbeRejected(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "secret-token")

	root := t.TempDir()
	const id = "ht7h-saved-session"
	seedSQLite(t, root, id, "saved transcript")
	sidecar := filepath.Join(root, "conversations", id+".trajectory.json")
	writeFileT(t, sidecar, []byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved transcript"}}]}`))

	var tokenSeen atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(daemon.CSRFHeader) != "" {
			tokenSeen.Store(true)
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, id)
	if err != nil {
		t.Fatalf("FetchByID should fall back to saved sidecar: %v", err)
	}
	if sidecarPath != sidecar {
		t.Fatalf("sidecarPath = %q, want %q", sidecarPath, sidecar)
	}
	if traj == nil || !traj.FromCache || traj.CascadeID != id || len(traj.Steps) != 1 {
		t.Fatalf("unexpected cached trajectory: %+v", traj)
	}
	if tokenSeen.Load() {
		t.Fatal("CSRF token was sent to an unverified daemon port")
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, id}, &out, &errBuf); err != nil {
		t.Fatalf("Run with saved sidecar and rejected ACP probe failed: %v", err)
	}
	if !strings.Contains(out.String(), "saved transcript") {
		t.Fatalf("rendered output missing saved transcript:\n%s", out.String())
	}
}

// Negative control for agy-reader#mywr Option 3: without a saved sidecar, a
// 401/403/404 on the newest ACP log refuses with the port and log, never falls
// back to an older log, and never sends ANTIGRAVITY_CSRF_TOKEN.
func TestFetchByIDPreservesMYWRTokenRefusalWhenNoSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "secret-token")

	var olderProbes atomic.Int32
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		olderProbes.Add(1)
		_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
	}))
	defer older.Close()

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			root := t.TempDir()
			const id = "mywr-no-sidecar"
			seedSQLite(t, root, id, "hi")

			var tokenSeen atomic.Bool
			newest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(daemon.CSRFHeader) != "" {
					tokenSeen.Store(true)
				}
				w.WriteHeader(status)
			}))
			defer newest.Close()

			now := time.Now()
			writeACPLog(t, root, "acp-server-20260101_000000-111.log", older.URL, now.Add(-time.Hour))
			newLog := writeACPLog(t, root, "acp-server-20260102_000000-222.log", newest.URL, now)
			newPort := strconv.Itoa(newest.Listener.Addr().(*net.TCPAddr).Port)

			_, _, err := FetchByID(t.Context(), []string{root}, id)
			if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
				t.Fatalf("FetchByID error = %v, want ErrUnverifiedACPDaemon", err)
			}
			if !strings.Contains(err.Error(), newLog) || !strings.Contains(err.Error(), newPort) {
				t.Fatalf("refusal %q must name newest log %q and port %s", err, newLog, newPort)
			}
			if tokenSeen.Load() {
				t.Fatalf("HTTP %d authorized sending CSRF token", status)
			}
			if olderProbes.Load() != 0 {
				t.Fatalf("fell back to older ACP log (%d probes)", olderProbes.Load())
			}
		})
	}
}

// agy-reader#1vnn: a slow >2s GetAllCascadeTrajectories listing on a live ACP
// daemon must not block fetching a session whose LoadTrajectory and
// GetCascadeTrajectory RPCs respond normally.
func TestFetchByIDSucceedsWhenACPDaemonListingIsSlow(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	root := t.TempDir()
	const id = "slow-listing-session"
	seedSQLite(t, root, id, "hi")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetAllCascadeTrajectories"):
			select {
			case <-time.After(3 * time.Second):
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			var req daemon.GetCascadeTrajectoryRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			resp := daemon.GetCascadeTrajectoryResponse{
				Trajectory: daemon.Trajectory{
					CascadeID: req.CascadeID,
					Steps: []daemon.Step{
						{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "hi"}},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, id)
	if err != nil {
		t.Fatalf("FetchByID failed with slow listing: %v", err)
	}
	if traj == nil || traj.CascadeID != id || traj.FromCache {
		t.Fatalf("unexpected trajectory: %+v", traj)
	}
	if want := filepath.Join(root, "conversations", id+".trajectory.json"); sidecarPath != want {
		t.Fatalf("sidecarPath = %q, want %q", sidecarPath, want)
	}
}

// agy-reader#g3re: canceling the caller context while waiting on a slow ACP
// daemon probe must fail with context.Canceled and must NOT fall back to an
// older saved .trajectory.json sidecar.
func TestFetchByIDCanceledDuringSlowACPProbeDoesNotUseSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	root := t.TempDir()
	const id = "g3re-canceled-session"
	seedSQLite(t, root, id, "saved transcript")
	sidecar := filepath.Join(root, "conversations", id+".trajectory.json")
	writeFileT(t, sidecar, []byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved transcript"}}]}`))

	probeStarted := make(chan struct{})
	srvDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-probeStarted:
		default:
			close(probeStarted)
		}
		select {
		case <-srvDone:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(srvDone)
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	type result struct {
		traj    *daemon.Trajectory
		sidecar string
		err     error
	}
	resCh := make(chan result, 1)
	go func() {
		traj, sidecarPath, err := FetchByID(ctx, []string{root}, id)
		resCh <- result{traj, sidecarPath, err}
	}()

	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("ACP probe never started")
	}
	cancel()

	select {
	case res := <-resCh:
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("FetchByID err = %v, want context.Canceled", res.err)
		}
		if res.traj != nil || res.sidecar != "" {
			t.Fatalf("canceled FetchByID must not return saved sidecar, got traj=%+v sidecar=%q", res.traj, res.sidecar)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FetchByID did not return promptly after cancel")
	}
}

// agy-reader#xctv: when a restored .db with cascadeId <restored-id> sits at
// <old-id>.db beside an older <old-id>.trajectory.json whose cascadeId is
// <old-id>, offline fallback must reject the mismatched sidecar and return the
// discovery error instead of exporting <old-id>.
func TestFetchByIDRejectsMismatchedSidecarForRestoredDB(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	root := t.TempDir()
	raw, err := json.Marshal(daemon.Trajectory{
		CascadeID: restoredID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, filepath.Join(root, "conversations", oldID+".db"), raw)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(root, "conversations", oldID+".trajectory.json"), []byte(`{"cascadeId":"`+oldID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"old transcript"}}]}`))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, restoredID)
	if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		t.Fatalf("FetchByID err = %v, want ErrUnverifiedACPDaemon", err)
	}
	if traj != nil || sidecarPath != "" {
		t.Fatalf("mismatched sidecar must not be returned, got traj=%+v sidecar=%q", traj, sidecarPath)
	}
}

// agy-reader#fya5: when requesting the listed filename <oldID> for a restored
// database whose internal cascadeId is <restoredID>, offline fallback must
// reject a stale <oldID> sidecar, accept a valid <restoredID> sidecar, and
// match UUIDs case-insensitively.
func TestFetchByIDRestoredDBByFilenameIDAndCaseInsensitiveUUID(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-aaaa-4222-bbbb-222222222222"
	)

	setup := func(t *testing.T, sidecarCascadeID string) (string, string) {
		t.Helper()
		root := t.TempDir()
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: restoredID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored transcript"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		db := testfixture.Source(t, filepath.Join(root, "conversations", oldID+".db"), raw)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		sidecar := filepath.Join(root, "conversations", oldID+".trajectory.json")
		writeFileT(t, sidecar, []byte(`{"cascadeId":"`+sidecarCascadeID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"sidecar transcript"}}]}`))

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())
		return root, sidecar
	}

	t.Run("rejects stale oldID sidecar when requesting oldID", func(t *testing.T) {
		root, _ := setup(t, oldID)
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
			t.Fatalf("FetchByID err = %v, want ErrUnverifiedACPDaemon", err)
		}
		if traj != nil || sidecarPath != "" {
			t.Fatalf("stale oldID sidecar must not be returned, got traj=%+v sidecar=%q", traj, sidecarPath)
		}
	})

	t.Run("accepts valid restoredID sidecar when requesting oldID", func(t *testing.T) {
		root, sidecar := setup(t, restoredID)
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if err != nil {
			t.Fatalf("FetchByID rejected valid restoredID sidecar: %v", err)
		}
		if sidecarPath != sidecar || traj == nil || !traj.FromCache || traj.CascadeID != restoredID {
			t.Fatalf("unexpected fallback: traj=%+v sidecarPath=%q want=%q", traj, sidecarPath, sidecar)
		}
	})

	t.Run("case-insensitive UUID match on sidecar fallback", func(t *testing.T) {
		root, sidecar := setup(t, strings.ToUpper(restoredID))
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if err != nil {
			t.Fatalf("FetchByID rejected uppercase-UUID sidecar: %v", err)
		}
		if sidecarPath != sidecar || traj == nil || !traj.FromCache || !strings.EqualFold(traj.CascadeID, restoredID) {
			t.Fatalf("unexpected fallback: traj=%+v sidecarPath=%q want=%q", traj, sidecarPath, sidecar)
		}
	})
}

// agy-reader#ee2j: bare `agy-reader <id>` on default roots must warn and skip
// an unreadable T3 Code instance (`aaaa` mode 000) ahead of a readable one
// (`bbbb`), while explicit `--root` and `ANTIGRAVITY_CLI_ROOT` still fail.
func TestRunFetchByIDDefaultRootsWarnsAndSkipsUnreadableStoreBeforeReadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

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

	const id = "ee2j-readable-session"
	readableRoot := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "bbbb", "antigravity-acp")
	seedSQLite(t, readableRoot, id, "from readable bbbb")
	writeFileT(t, filepath.Join(readableRoot, "conversations", id+".trajectory.json"),
		[]byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"from readable bbbb"}}]}`))

	var out, errBuf bytes.Buffer
	if err := Run([]string{id}, &out, &errBuf); err != nil {
		t.Fatalf("bare Run(%s) failed on unreadable default store: %v\nstderr:\n%s", id, err, errBuf.String())
	}
	if !strings.Contains(out.String(), "from readable bbbb") {
		t.Fatalf("stdout missing transcript from readable store bbbb:\n%s", out.String())
	}
	if !strings.Contains(errBuf.String(), "warning:") || !strings.Contains(errBuf.String(), unreadableRoot) {
		t.Fatalf("stderr missing warning for unreadable store %s:\n%s", unreadableRoot, errBuf.String())
	}

	for _, pin := range []string{"--root", "ANTIGRAVITY_CLI_ROOT"} {
		t.Run(pin, func(t *testing.T) {
			var pinOut, pinErr bytes.Buffer
			args := []string{}
			if pin == "--root" {
				args = append(args, "--root", unreadableRoot, "--root", readableRoot, id)
			} else {
				t.Setenv(pin, unreadableRoot)
				args = append(args, id)
			}
			err := Run(args, &pinOut, &pinErr)
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("explicit %s Run error = %v, want permission denied", pin, err)
			}
		})
	}
}

// agy-reader#qk5h: when a restored <oldID>.db has `steps` created before
// `trajectory_meta` (so discovery's fast reader leaves InternalCascadeID empty),
// offline fallback must still reject a stale <oldID> sidecar and accept a
// valid <restoredID> sidecar.
func TestFetchByIDRestoredDBWithStepsBeforeTrajectoryMeta(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	setup := func(t *testing.T, sidecarCascadeID string) (string, string) {
		t.Helper()
		root := t.TempDir()
		dbPath := filepath.Join(root, "conversations", oldID+".db")
		lines := strings.Split(testfixture.Schema, "\n")
		lines[1], lines[2] = lines[2], lines[1] // steps before trajectory_meta
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: restoredID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored transcript"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		db := testfixture.SourceWithSchema(t, dbPath, raw, strings.Join(lines, "\n"))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if id, err := discovery.ReadSQLiteCascadeID(dbPath); err != nil || id != "" {
			t.Fatalf("fixture did not bypass discovery fast reader: id=%q err=%v", id, err)
		}
		sidecar := filepath.Join(root, "conversations", oldID+".trajectory.json")
		writeFileT(t, sidecar, []byte(`{"cascadeId":"`+sidecarCascadeID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"sidecar transcript"}}]}`))

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())
		return root, sidecar
	}

	t.Run("rejects stale oldID sidecar", func(t *testing.T) {
		root, _ := setup(t, oldID)
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
			t.Fatalf("FetchByID err = %v, want ErrUnverifiedACPDaemon", err)
		}
		if traj != nil || sidecarPath != "" {
			t.Fatalf("stale oldID sidecar must not be returned, got traj=%+v sidecar=%q", traj, sidecarPath)
		}
	})

	t.Run("accepts valid restoredID sidecar", func(t *testing.T) {
		root, sidecar := setup(t, restoredID)
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if err != nil {
			t.Fatalf("FetchByID rejected valid restoredID sidecar: %v", err)
		}
		if sidecarPath != sidecar || traj == nil || !traj.FromCache || traj.CascadeID != restoredID {
			t.Fatalf("unexpected fallback: traj=%+v sidecarPath=%q want=%q", traj, sidecarPath, sidecar)
		}
	})
}

// agy-reader#pxpp: when the default CLI store has a readable
// conversations/<id>.db + sidecar and an unreadable implicit/ directory (mode
// 000) ahead of a T3 Code store holding an older copy of <id>, bare
// `agy-reader <id>` must return the CLI store's session rather than skipping
// the CLI store.
func TestRunFetchByIDUsesReadableConversationsWhenImplicitUnreadableAheadOfSecondStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const id = "pxpp-shared-session"
	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	seedSQLite(t, cliRoot, id, "newer from cli")
	writeFileT(t, filepath.Join(cliRoot, "conversations", id+".trajectory.json"),
		[]byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"newer from cli"}}]}`))
	impDir := filepath.Join(cliRoot, "implicit")
	if err := os.MkdirAll(impDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(impDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(impDir, 0o755) })
	if _, err := os.ReadDir(impDir); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}

	t3Root := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "abcd", "antigravity-acp")
	seedSQLite(t, t3Root, id, "older from t3")
	writeFileT(t, filepath.Join(t3Root, "conversations", id+".trajectory.json"),
		[]byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"older from t3"}}]}`))

	var out, errBuf bytes.Buffer
	if err := Run([]string{id}, &out, &errBuf); err != nil {
		t.Fatalf("bare Run(%s) failed: %v\nstderr:\n%s", id, err, errBuf.String())
	}
	if !strings.Contains(out.String(), "newer from cli") || strings.Contains(out.String(), "older from t3") {
		t.Fatalf("expected newer copy from CLI store, got:\n%s\nstderr:\n%s", out.String(), errBuf.String())
	}
}

// agy-reader#s7fh: a damaged <id>.trajectory.json containing `null` must not
// cause FetchByIDPolicy or `agy-reader --format json <id>` to exit 0 with
// `null`; offline fallback must reject it and return the daemon/discovery error.
func TestFetchByIDRejectsNullSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	root := t.TempDir()
	const id = "s7fh-null-sidecar"
	seedSQLite(t, root, id, "hi")
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), []byte("null\n"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	traj, sidecarPath, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		t.Fatalf("FetchByIDPolicy err = %v, want ErrUnverifiedACPDaemon", err)
	}
	if traj != nil || sidecarPath != "" {
		t.Fatalf("damaged null sidecar must not be returned, got traj=%+v sidecar=%q", traj, sidecarPath)
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		t.Fatalf("Run(--format json) err = %v, want ErrUnverifiedACPDaemon (stdout=%q)", err, out.String())
	}
	if out.Len() != 0 {
		t.Fatalf("expected empty stdout on failure, got %q", out.String())
	}
}

// agy-reader#sy5y: when a restored <oldID>.db cannot be read because SQLite
// holds BEGIN EXCLUSIVE in rollback-journal mode or file permissions block
// reading, offline fallback must fail closed instead of returning the old
// <oldID>.trajectory.json sidecar.
func TestFetchByIDRejectsOldSidecarWhenRestoredDBLockedOrUnreadable(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	setup := func(t *testing.T) (string, string, *atomic.Int64) {
		t.Helper()
		root := t.TempDir()
		dbPath := filepath.Join(root, "conversations", oldID+".db")
		lines := strings.Split(testfixture.Schema, "\n")
		lines[1], lines[2] = lines[2], lines[1] // steps before trajectory_meta
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: restoredID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored transcript"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		db := testfixture.SourceWithSchema(t, dbPath, raw, strings.Join(lines, "\n"))
		testfixture.Exec(t, db, "PRAGMA journal_mode=DELETE")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if id, err := discovery.ReadSQLiteCascadeID(dbPath); err != nil || id != "" {
			t.Fatalf("fixture did not bypass discovery fast reader: id=%q err=%v", id, err)
		}

		sidecar := filepath.Join(root, "conversations", oldID+".trajectory.json")
		writeFileT(t, sidecar, []byte(`{"cascadeId":"`+oldID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"old transcript"}}]}`))

		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())
		return root, dbPath, &requests
	}

	assertRejected := func(t *testing.T, root string, wantErr error) {
		t.Helper()
		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
		if !errors.Is(err, wantErr) {
			t.Fatalf("FetchByID err = %v, want %v", err, wantErr)
		}
		if traj != nil || sidecarPath != "" {
			t.Fatalf("old sidecar must not be returned, got traj=%+v sidecar=%q", traj, sidecarPath)
		}

		var out, errBuf bytes.Buffer
		if err := Run([]string{"--root", root, "--format", "json", oldID}, &out, &errBuf); !errors.Is(err, wantErr) {
			t.Fatalf("Run(--format json) err = %v, want %v (stdout=%q)", err, wantErr, out.String())
		}
		if out.Len() != 0 {
			t.Fatalf("expected empty stdout on failure, got %q", out.String())
		}
	}

	t.Run("BEGIN EXCLUSIVE in DELETE journal mode", func(t *testing.T) {
		root, dbPath, _ := setup(t)
		lockDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer lockDB.Close()
		conn, err := lockDB.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

		assertRejected(t, root, discovery.ErrUnverifiedACPDaemon)
	})

	t.Run("restricted file permissions", func(t *testing.T) {
		root, dbPath, requests := setup(t)
		if err := os.Chmod(dbPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dbPath, 0o600) })
		if f, err := os.Open(dbPath); err == nil {
			_ = f.Close()
			t.Skip("current account can read mode-000 file")
		}

		assertRejected(t, root, os.ErrPermission)
		if n := requests.Load(); n != 0 {
			t.Fatalf("unreadable source reached daemon %d times", n)
		}
	})
}

// agy-reader#qe9r: renaming a legacy .pb conversation and its matching
// .trajectory.json sidecar under a new filename must still allow offline
// fallback when the daemon cannot serve it, while rejecting mismatched or
// unreadable/corrupt .pb files.
func TestFetchByIDRenamedLegacyPBWithMatchingSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		originalID   = "11111111-aaaa-4111-8111-111111111111"
		restoredName = "renamed-legacy-session"
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", deadURL)

	setup := func(t *testing.T, sidecarCascadeID string) (string, string, string) {
		t.Helper()
		root := t.TempDir()
		origPB := seedPB(t, root, "conversations", originalID, time.Now())
		origSidecar := filepath.Join(root, "conversations", originalID+".trajectory.json")
		writeFileT(t, origSidecar, []byte(`{"cascadeId":"`+sidecarCascadeID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved legacy transcript"}}]}`))

		renamedPB := filepath.Join(root, "conversations", restoredName+".pb")
		renamedSidecar := filepath.Join(root, "conversations", restoredName+".trajectory.json")
		if err := os.Rename(origPB, renamedPB); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(origSidecar, renamedSidecar); err != nil {
			t.Fatal(err)
		}
		return root, renamedPB, renamedSidecar
	}

	t.Run("accepts matching persisted cascadeId sidecar", func(t *testing.T) {
		root, _, renamedSidecar := setup(t, originalID)

		traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, restoredName)
		if err != nil {
			t.Fatalf("FetchByID failed for renamed legacy .pb: %v", err)
		}
		if sidecarPath != renamedSidecar || traj == nil || !traj.FromCache || traj.CascadeID != originalID {
			t.Fatalf("unexpected fallback: traj=%+v sidecarPath=%q want=%q", traj, sidecarPath, renamedSidecar)
		}

		var out, errBuf bytes.Buffer
		if err := Run([]string{"--root", root, "--format", "json", restoredName}, &out, &errBuf); err != nil {
			t.Fatalf("Run(--format json) failed for renamed legacy .pb: %v\nstderr:\n%s", err, errBuf.String())
		}
		var parsed daemon.Trajectory
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatalf("invalid JSON output %q: %v", out.String(), err)
		}
		if parsed.CascadeID != originalID || !strings.Contains(out.String(), "saved legacy transcript") {
			t.Fatalf("unexpected JSON output: %s", out.String())
		}
	})

	t.Run("rejects sidecar carrying only renamed filename", func(t *testing.T) {
		root, _, _ := setup(t, restoredName)

		var out, errBuf bytes.Buffer
		err := Run([]string{"--root", root, "--format", "json", restoredName}, &out, &errBuf)
		if err == nil {
			t.Fatalf("Run(--format json) succeeded with mismatched filename sidecar: stdout=%s", out.String())
		}
		if out.Len() != 0 {
			t.Fatalf("expected empty stdout on failure, got %q", out.String())
		}
	})

	t.Run("fails closed when renamed pb cannot be decoded", func(t *testing.T) {
		for _, sidecarID := range []string{originalID, restoredName} {
			t.Run(sidecarID, func(t *testing.T) {
				root, renamedPB, _ := setup(t, sidecarID)
				if err := os.WriteFile(renamedPB, []byte("corrupt"), 0o600); err != nil {
					t.Fatal(err)
				}

				var out, errBuf bytes.Buffer
				err := Run([]string{"--root", root, "--format", "json", restoredName}, &out, &errBuf)
				if err == nil {
					t.Fatalf("Run(--format json) succeeded with corrupt .pb: stdout=%s", out.String())
				}
				if out.Len() != 0 {
					t.Fatalf("expected empty stdout on failure, got %q", out.String())
				}
			})
		}
	})
}

// agy-reader#exp5: when a WAL-mode restored database has a newer committed
// cascade_id in its -wal file and the -wal file is unreadable (mode 000),
// offline export must fail closed instead of returning the old sidecar
// matching the stale ID in the main .db file.
func TestFetchByIDRejectsOldSidecarWhenWALUnreadable(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", "restored-copy.db")
	raw, err := json.Marshal(daemon.Trajectory{
		CascadeID: oldID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "old transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, dbPath, raw)
	defer db.Close()
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)")
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET cascade_id = ?", restoredID)

	sidecar := filepath.Join(root, "conversations", "restored-copy.trajectory.json")
	writeFileT(t, sidecar, raw)

	walPath := dbPath + "-wal"
	if err := os.Chmod(walPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(walPath, 0o600) })
	if f, err := os.Open(walPath); err == nil {
		_ = f.Close()
		t.Skip("current account can read mode-000 file")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	writeACPLog(t, root, "acp-server-20260101_000000-111.log", srv.URL, time.Now())

	traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, "restored-copy")
	if !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		t.Fatalf("FetchByID err = %v, want ErrUnverifiedACPDaemon", err)
	}
	if traj != nil || sidecarPath != "" {
		t.Fatalf("old sidecar must not be returned when WAL is unreadable, got traj=%+v sidecar=%q", traj, sidecarPath)
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", "restored-copy"}, &out, &errBuf); !errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		t.Fatalf("Run(--format json) err = %v, want ErrUnverifiedACPDaemon (stdout=%q)", err, out.String())
	}
	if out.Len() != 0 {
		t.Fatalf("expected empty stdout on failure, got %q", out.String())
	}
}

// rv-88cv.2: an empty directory named <id>.db alongside <id>.pb and
// <id>.trajectory.json must not block offline export of the legacy session.
func TestFetchByIDLegacyPBWithDirectoryNamedLikeDB(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const id = "11111111-bbbb-4111-8111-111111111111"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", deadURL)

	root := t.TempDir()
	seedPB(t, root, "conversations", id, time.Now())
	sidecar := filepath.Join(root, "conversations", id+".trajectory.json")
	writeFileT(t, sidecar, []byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved legacy transcript"}}]}`))
	if err := os.Mkdir(filepath.Join(root, "conversations", id+".db"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); err != nil {
		t.Fatalf("Run(--format json) failed with directory named like .db: %v\nstderr:\n%s", err, errBuf.String())
	}
	var parsed daemon.Trajectory
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out.String(), err)
	}
	if parsed.CascadeID != id || !strings.Contains(out.String(), "saved legacy transcript") {
		t.Fatalf("unexpected JSON output: %s", out.String())
	}
}

// agy-reader#q651: when a symlinked WAL-mode DB has OLD_ID in its main file
// and NEW_ID in its WAL, discovery matches the symlinked DB by OLD_ID while
// ExpectedCascadeID reads NEW_ID via the symlink target's WAL. Requesting
// OLD_ID must never return the NEW_ID sidecar.
func TestFetchByIDRejectsWrongConversationFromSymlinkedWAL(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		oldID = "11111111-1111-4111-8111-111111111111"
		newID = "22222222-2222-4222-8222-222222222222"
	)

	targetDir := t.TempDir()
	targetDB := filepath.Join(targetDir, "orig.db")
	oldRaw, err := json.Marshal(daemon.Trajectory{
		CascadeID: oldID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "old transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, targetDB, oldRaw)
	defer db.Close()
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)")
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET cascade_id = ?", newID)

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDB := filepath.Join(convDir, "restored-copy.db")
	if err := os.Symlink(targetDB, linkDB); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	newRaw, err := json.Marshal(daemon.Trajectory{
		CascadeID: newID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "new transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(convDir, "restored-copy.trajectory.json"), newRaw)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	for _, tc := range []struct {
		name      string
		daemonURL string
	}{
		{name: "no daemon", daemonURL: ""},
		{name: "dead daemon", daemonURL: deadURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTIGRAVITY_DAEMON_URL", tc.daemonURL)

			traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, oldID)
			if err == nil || traj != nil || sidecarPath != "" {
				t.Fatalf("FetchByID(%q) = (traj=%+v, sidecar=%q, err=%v), want rejection", oldID, traj, sidecarPath, err)
			}

			var out, errBuf bytes.Buffer
			if err := Run([]string{"--root", root, "--format", "json", oldID}, &out, &errBuf); err == nil {
				t.Fatalf("Run(--format json %q) unexpectedly succeeded: stdout=%s", oldID, out.String())
			}
			if out.Len() != 0 {
				t.Fatalf("expected empty stdout on rejection, got %q", out.String())
			}
		})
	}
}

// agy-reader#18yb: a cleanly closed WAL-mode .db (no -wal or -shm files) in a
// mode-0555 conversations/ directory with a matching .trajectory.json must
// succeed during offline export.
func TestFetchByIDReadOnlyArchiveWALWithoutSidecarFiles(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const id = "11111111-2222-4333-8444-555555555555"

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	dbPath := filepath.Join(convDir, id+".db")
	raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"read-only archive transcript"}}]}`)
	db := testfixture.Source(t, dbPath, raw)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_checkpoint(TRUNCATE)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(convDir, id+".trajectory.json"), raw)

	if err := os.Chmod(convDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(convDir, 0o755) })
	probe := filepath.Join(convDir, "write-probe")
	if f, err := os.Create(probe); err == nil {
		_ = f.Close()
		_ = os.Remove(probe)
		t.Skip("current account can create files in mode-0555 directory")
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); err != nil {
		t.Fatalf("Run(--format json) failed in 0555 conversations dir: %v\nstderr:\n%s", err, errBuf.String())
	}
	var parsed daemon.Trajectory
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out.String(), err)
	}
	if parsed.CascadeID != id || !strings.Contains(out.String(), "read-only archive transcript") {
		t.Fatalf("unexpected JSON output: %s", out.String())
	}
}

// rv-kv1y.3: a symlink named <id>.db pointing to a directory alongside <id>.pb
// and <id>.trajectory.json must not hide the valid legacy conversation.
func TestFetchByIDLegacyPBWithSymlinkToDirectoryNamedLikeDB(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const id = "11111111-cccc-4111-8111-111111111111"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", deadURL)

	root := t.TempDir()
	seedPB(t, root, "conversations", id, time.Now())
	sidecar := filepath.Join(root, "conversations", id+".trajectory.json")
	writeFileT(t, sidecar, []byte(`{"cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"saved legacy symlink transcript"}}]}`))

	emptyDir := filepath.Join(t.TempDir(), "empty-dir")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(emptyDir, filepath.Join(root, "conversations", id+".db")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); err != nil {
		t.Fatalf("Run(--format json) failed with symlink to dir named like .db: %v\nstderr:\n%s", err, errBuf.String())
	}
	var parsed daemon.Trajectory
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out.String(), err)
	}
	if parsed.CascadeID != id || !strings.Contains(out.String(), "saved legacy symlink transcript") {
		t.Fatalf("unexpected JSON output: %s", out.String())
	}
}

// rv-kv1y.4: FetchByIDPolicy must return ctx.Err() rather than a cached
// sidecar when ctx is canceled before or during sidecar fallback.
func TestFetchByIDReturnsContextErrWhenCanceledBeforeSidecarFallback(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const id = "11111111-dddd-4111-8111-111111111111"

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", id+".db")
	raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"cached transcript"}}]}`)
	db := testfixture.Source(t, dbPath, raw)
	defer db.Close()
	testfixture.Exec(t, db, "PRAGMA journal_mode=DELETE")
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), raw)

	// Hold an exclusive lock on the DB while ctx expires during busy_timeout,
	// and write an ACP log pointing at a slow/unreachable server so
	// RequireDaemonConnectionContext fails before sidecar fallback.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	var warn bytes.Buffer
	traj, sidecarPath, err := FetchByIDPolicy(ctx, []string{root}, id, false, &warn)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("FetchByIDPolicy err = %v, want context.DeadlineExceeded", err)
	}
	if traj != nil || sidecarPath != "" {
		t.Fatalf("FetchByIDPolicy = (traj=%+v, sidecar=%q), want nil/empty on canceled context", traj, sidecarPath)
	}
}

// agy-reader#87mh: when a symlinked WAL-mode DB is named with a lowercase UUID
// stem, has an uppercase variant of that same UUID checkpointed in its main
// file, and has a different restored conversation ID in its WAL, requesting the
// uppercase ID must not resolve to the restored conversation.
func TestFetchByIDRejectsUppercaseIDFromSymlinkedWAL(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	const (
		stemID     = "11111111-aaaa-4111-8111-111111111111"
		upperID    = "11111111-AAAA-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	targetDir := t.TempDir()
	targetDB := filepath.Join(targetDir, "orig.db")
	upperRaw, err := json.Marshal(daemon.Trajectory{
		CascadeID: upperID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "checkpointed transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, targetDB, upperRaw)
	defer db.Close()
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)")
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET cascade_id = ?", restoredID)

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDB := filepath.Join(convDir, stemID+".db")
	if err := os.Symlink(targetDB, linkDB); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	restoredRaw, err := json.Marshal(daemon.Trajectory{
		CascadeID: restoredID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored transcript"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(convDir, stemID+".trajectory.json"), restoredRaw)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	for _, tc := range []struct {
		name      string
		daemonURL string
	}{
		{name: "no daemon", daemonURL: ""},
		{name: "dead daemon", daemonURL: deadURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTIGRAVITY_DAEMON_URL", tc.daemonURL)

			traj, sidecarPath, err := FetchByID(t.Context(), []string{root}, upperID)
			if err == nil || traj != nil || sidecarPath != "" {
				t.Fatalf("FetchByID(%q) = (traj=%+v, sidecar=%q, err=%v), want rejection", upperID, traj, sidecarPath, err)
			}

			var out, errBuf bytes.Buffer
			if err := Run([]string{"--root", root, "--format", "json", upperID}, &out, &errBuf); err == nil {
				t.Fatalf("Run(--format json %q) unexpectedly succeeded: stdout=%s", upperID, out.String())
			}
			if out.Len() != 0 {
				t.Fatalf("expected empty stdout on rejection, got %q", out.String())
			}
		})
	}
}
