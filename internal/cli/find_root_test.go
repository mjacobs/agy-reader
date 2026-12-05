package cli

import (
	"bytes"
	"context"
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
