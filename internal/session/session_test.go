package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const testCascadeID = "11111111-1111-4111-8111-111111111111"

func testPayload(text string) []byte {
	return []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":%q}}]}`, testCascadeID, text))
}

func testFixture(t *testing.T) (string, discovery.Session, *sql.DB) {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "conversations", testCascadeID+".db")
	db := testfixture.Source(t, p, testPayload("current"))
	s := discovery.Session{
		CascadeID:   testCascadeID,
		PBPath:      p,
		SidecarPath: strings.TrimSuffix(p, ".db") + ".trajectory.json",
		Bucket:      "conversations",
		ModTime:     time.Now(),
	}
	return root, s, db
}

func TestNewDaemonClientTokenWiring(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	conn := discovery.Connection{BaseURL: "http://127.0.0.1:1", Token: "scan-token"}
	if c := NewDaemonClient(root, conn); c.CSRFToken != "scan-token" {
		t.Errorf("token discovered with the endpoint was lost: got %q want %q", c.CSRFToken, "scan-token")
	}
	if c := NewDaemonClient(root, discovery.Connection{BaseURL: conn.BaseURL}); c.CSRFToken != "" {
		t.Errorf("a connection with no token should not invent one, got %q", c.CSRFToken)
	}
}

func TestLegacyRequiresAttestationDespiteNewerMtime(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "legacy.pb")
	testfixture.LegacySource(t, path, testPayload("current"))
	s := discovery.Session{CascadeID: testCascadeID, PBPath: path, SidecarPath: filepath.Join(root, "legacy.trajectory.json")}
	if stale, _ := IsStale(s); !stale {
		t.Fatal("missing sidecar was fresh")
	}
	if err := os.WriteFile(s.SidecarPath, testPayload("current"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cache.Write(s.SidecarPath, &daemon.Trajectory{RawJSON: testPayload("current")}); err == nil {
		t.Fatal("unattested legacy write accepted through path discovery")
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(s.SidecarPath, future, future); err != nil {
		t.Fatal(err)
	}
	if stale, _ := IsStale(s); !stale {
		t.Fatal("mtime replaced native verification")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			fmt.Fprint(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, testPayload("current"))
	}))
	defer srv.Close()
	traj, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err != nil {
		t.Fatal(err)
	}
	if err = cache.Write(s.SidecarPath, traj); err != nil {
		t.Fatal(err)
	}
	if stale, _ := IsStale(s); stale {
		t.Fatal("verified legacy was stale")
	}
	// Source changes with unchanged metadata must still invalidate legacy evidence.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	testfixture.LegacySource(t, path, testPayload("changed"))
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if stale, _ := IsStale(s); !stale {
		t.Fatal("changed source accepted")
	}
	if err = cache.Write(s.SidecarPath, traj); err == nil {
		t.Fatal("stale source written")
	}
}

func TestCompletenessVerificationAndClassification(t *testing.T) {
	root, s, _ := testFixture(t)
	// No sidecar
	result := Completeness(s)
	if result.State != completeness.Unknown {
		t.Fatalf("expected unknown completeness without sidecar, got %+v", result)
	}

	// Fake daemon
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, testPayload("current"))
	}))
	defer srv.Close()

	client := daemon.NewClient(srv.URL)
	traj, err := Fetch(t.Context(), client, s)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if err := cache.Write(s.SidecarPath, traj); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}

	result = Completeness(s)
	if result.State != completeness.Verified {
		t.Fatalf("expected verified completeness, got %+v", result)
	}

	res, class := CompletenessClassified(s)
	if res.State != completeness.Verified || class != SourceRepairable {
		t.Fatalf("classified: res=%+v class=%v", res, class)
	}
	_ = root
}

func TestSourceOnlyVerified(t *testing.T) {
	if SourceOnlyVerified("unknown", "") {
		t.Fatal("unknown cannot be source-only verified")
	}
	if !SourceOnlyVerified(string(completeness.Verified), completeness.SourceOnlyReason) {
		t.Fatal("expected source-only verified to be true")
	}
	traj := &daemon.Trajectory{
		Verification: &completeness.Attestation{
			Reason: completeness.SourceOnlyReason,
		},
	}
	if note := VerifiedNote(traj); !strings.Contains(note, "source-only") {
		t.Fatalf("expected source-only in note, got %q", note)
	}
}

func TestFetchRejectsPaginatedDuplicateMetadata(t *testing.T) {
	_, s, _ := testFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectorySteps"):
			_, _ = w.Write([]byte(`{"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
			var req struct {
				DisableRehydration bool `json:"disableRehydration"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if !req.DisableRehydration {
				fmt.Fprintf(w, `{"trajectory":%s}`, testPayload("current"))
				return
			}
			dup := strings.Replace(string(testPayload("current")), `"metadata":{}`, `"metadata":{"sourceMetadata":{"sidecar":{"sidecarId":"other"}}},"metadata":{}`, 1)
			dup = strings.Replace(dup, `"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"current"}}]`, `"steps":[]`, 1)
			fmt.Fprintf(w, `{"trajectory":%s,"numTotalSteps":1}`, dup)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	traj, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err == nil || traj != nil {
		t.Fatalf("Fetch = (%+v, %v); want nil trajectory and error", traj, err)
	}
}

func TestCompletenessInvalidatesPreviousProfile(t *testing.T) {
	_, s, _ := testFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		fmt.Fprintf(w, `{"trajectory":%s}`, testPayload("current"))
	}))
	defer srv.Close()

	traj, err := Fetch(t.Context(), daemon.NewClient(srv.URL), s)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if err := cache.Write(s.SidecarPath, traj); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	if res := Completeness(s); res.State != completeness.Verified {
		t.Fatalf("precondition Completeness = %+v, want Verified", res)
	}

	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	suffix := strings.LastIndexByte(completeness.Profile, '-')
	if suffix < 1 {
		t.Fatalf("missing profile revision in %q", completeness.Profile)
	}
	prevProfile := completeness.Profile[:suffix]
	rewritten := strings.Replace(string(raw), completeness.Profile, prevProfile, 1)
	if rewritten == string(raw) {
		t.Fatal("failed to replace profile in saved sidecar")
	}
	if err := os.WriteFile(s.SidecarPath, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}

	if res := Completeness(s); res.State != completeness.Unknown {
		t.Fatalf("Completeness with older profile = %+v, want Unknown", res)
	}
	if stale, _ := IsStale(s); !stale {
		t.Fatal("expected IsStale to return true for older profile")
	}
}

func TestCompletenessClassifiedWithAndIsStaleWith(t *testing.T) {
	_, s, _ := testFixture(t)
	deferredRead := func(context.Context, string) (*completeness.Snapshot, error) {
		return nil, ErrDeferred
	}
	res, class := CompletenessClassifiedWith(s, deferredRead)
	if res.State != completeness.Unknown || class != SourceUnreadable {
		t.Fatalf("deferred CompletenessClassifiedWith = (%+v, %v), want (Unknown, SourceUnreadable)", res, class)
	}
	stale, deferred, reason := IsStaleWith(s, deferredRead)
	if !deferred || stale || reason == "" {
		t.Fatalf("deferred IsStaleWith = (stale=%v, deferred=%v, reason=%q)", stale, deferred, reason)
	}

	errBoom := errors.New("custom read failure")
	stale, deferred, reason = IsStaleWith(s, func(context.Context, string) (*completeness.Snapshot, error) {
		return nil, errBoom
	})
	if deferred || !stale || reason != errBoom.Error() {
		t.Fatalf("error IsStaleWith = (stale=%v, deferred=%v, reason=%q)", stale, deferred, reason)
	}

	stale, deferred, _ = IsStaleWith(s, completeness.ReadSyncSnapshot)
	if deferred || !stale {
		t.Fatalf("live missing sidecar IsStaleWith = (stale=%v, deferred=%v)", stale, deferred)
	}
}

func TestSidecarMatchesSessionAndFetchDiskCaseInsensitiveUUID(t *testing.T) {
	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-aaaa-4222-bbbb-222222222222"
	)

	t.Run("SidecarMatchesSession", func(t *testing.T) {
		sess := discovery.Session{
			CascadeID:         oldID,
			InternalCascadeID: restoredID,
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: oldID}, sess) {
			t.Fatal("stale oldID sidecar must not match restored session")
		}
		if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredID}, sess) {
			t.Fatal("exact restoredID sidecar should match")
		}
		if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: strings.ToUpper(restoredID)}, sess) {
			t.Fatal("uppercase restoredID sidecar should match case-insensitively")
		}
	})

	t.Run("FetchDisk fallback validates expected ID case-insensitively", func(t *testing.T) {
		root := t.TempDir()
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: restoredID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(root, "conversations", oldID+".db")
		db := testfixture.Source(t, dbPath, raw)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		sidecarPath := filepath.Join(root, "conversations", oldID+".trajectory.json")
		sess := discovery.Session{
			CascadeID:         oldID,
			InternalCascadeID: restoredID,
			PBPath:            dbPath,
			SidecarPath:       sidecarPath,
			Bucket:            "conversations",
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		// Stale <oldID> sidecar must be rejected even when accessed via restored sess.
		if err := os.WriteFile(sidecarPath, []byte(`{"cascadeId":"`+oldID+`","steps":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: srv.URL}, root, sess); err == nil || traj != nil {
			t.Fatalf("FetchDisk returned stale oldID sidecar: traj=%+v err=%v", traj, err)
		}

		// Valid <RESTORED_ID> sidecar (uppercase UUID) must be accepted.
		if err := os.WriteFile(sidecarPath, []byte(`{"cascadeId":"`+strings.ToUpper(restoredID)+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"restored"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: srv.URL}, root, sess)
		if err != nil {
			t.Fatalf("FetchDisk rejected valid uppercase-UUID sidecar: %v", err)
		}
		if traj == nil || !traj.FromCache || !strings.EqualFold(traj.CascadeID, restoredID) {
			t.Fatalf("unexpected fallback trajectory: %+v", traj)
		}
	})
}

// agy-reader#47r0: an internal http.Client.Timeout expiration while the
// caller's ctx is still active (ctx.Err() == nil) must still allow fallback to
// a matching saved sidecar, while canceling ctx must block fallback.
func TestFetchDiskFallsBackOnHTTPClientTimeoutUnlessCtxCanceled(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	root, s, db := testFixture(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SidecarPath, testPayload("saved sidecar"), 0o600); err != nil {
		t.Fatal(err)
	}

	reqStarted := make(chan struct{})
	srvDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-reqStarted:
		default:
			close(reqStarted)
		}
		select {
		case <-srvDone:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(srvDone)

	t.Run("http client timeout with uncanceled ctx falls back to sidecar", func(t *testing.T) {
		client := daemon.NewClient(srv.URL)
		client.HTTP.Timeout = 30 * time.Millisecond

		traj, err := fetchDiskWithClient(t.Context(), client, root, s)
		if err != nil {
			t.Fatalf("fetchDiskWithClient should fall back on http.Client.Timeout when ctx.Err()==nil: %v", err)
		}
		if traj == nil || !traj.FromCache || traj.CascadeID != testCascadeID {
			t.Fatalf("unexpected fallback trajectory: %+v", traj)
		}
	})

	t.Run("canceled ctx blocks sidecar fallback", func(t *testing.T) {
		client := daemon.NewClient(srv.URL)
		client.HTTP.Timeout = 5 * time.Second

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		type res struct {
			traj *daemon.Trajectory
			err  error
		}
		ch := make(chan res, 1)
		go func() {
			traj, err := fetchDiskWithClient(ctx, client, root, s)
			ch <- res{traj, err}
		}()

		select {
		case <-reqStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("request never reached server")
		}
		cancel()

		select {
		case got := <-ch:
			if !errors.Is(got.err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", got.err)
			}
			if got.traj != nil {
				t.Fatalf("canceled fetch must not return saved sidecar, got %+v", got.traj)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("fetchDiskWithClient did not return promptly after cancel")
		}
	})
}

// agy-reader#qk5h: when discovery's fast reader leaves InternalCascadeID empty
// (e.g. a restored DB with steps created before trajectory_meta),
// ExpectedCascadeID and SidecarMatchesSession must still consult SQLite's
// trajectory_meta table before checking cached sidecars.
func TestSidecarMatchesSessionReadsSQLiteWhenInternalIDEmpty(t *testing.T) {
	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)
	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", oldID+".db")
	lines := strings.Split(testfixture.Schema, "\n")
	lines[1], lines[2] = lines[2], lines[1] // steps before trajectory_meta
	raw, err := json.Marshal(daemon.Trajectory{
		CascadeID: restoredID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.SourceWithSchema(t, dbPath, raw, strings.Join(lines, "\n"))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if fastID, err := discovery.ReadSQLiteCascadeID(dbPath); err != nil || fastID != "" {
		t.Fatalf("fixture should bypass fast reader, got id=%q err=%v", fastID, err)
	}

	sess := discovery.Session{
		CascadeID:         oldID,
		InternalCascadeID: "",
		PBPath:            dbPath,
		SidecarPath:       filepath.Join(root, "conversations", oldID+".trajectory.json"),
		Bucket:            "conversations",
	}
	if got := ExpectedCascadeID(sess); got != restoredID {
		t.Fatalf("ExpectedCascadeID = %q, want %q", got, restoredID)
	}
	if SidecarMatchesSession(&daemon.Trajectory{CascadeID: oldID}, sess) {
		t.Fatal("stale oldID sidecar must be rejected when SQLite stores restoredID")
	}
	if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredID}, sess) {
		t.Fatal("valid restoredID sidecar should be accepted")
	}
}

// agy-reader#s7fh: FetchDisk offline fallback must reject a damaged `null`
// sidecar and return the daemon error instead of returning a nil/empty payload.
func TestFetchDiskRejectsNullSidecar(t *testing.T) {
	root, s, db := testFixture(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SidecarPath, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if SidecarMatchesSession(&daemon.Trajectory{RawJSON: []byte("null")}, s) {
		t.Fatal("SidecarMatchesSession accepted non-object RawJSON")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: srv.URL}, root, s)
	if err == nil || traj != nil {
		t.Fatalf("FetchDisk = (%+v, %v), want error for damaged null sidecar", traj, err)
	}
}

func TestFetchDiskRejectsSidecarWithoutCascadeID(t *testing.T) {
	root, s, db := testFixture(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SidecarPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if SidecarMatchesSession(&daemon.Trajectory{RawJSON: []byte("{}")}, s) {
		t.Fatal("SidecarMatchesSession accepted a sidecar with no cascadeId")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: srv.URL}, root, s)
	if err == nil || traj != nil {
		t.Fatalf("FetchDisk = (%+v, %v), want error for a sidecar with no cascadeId", traj, err)
	}
}

// agy-reader#sy5y: when a restored .db cannot be read (locked with BEGIN
// EXCLUSIVE in DELETE journal mode, or restricted file permissions),
// ExpectedCascadeID and SidecarMatchesSession must fail closed instead of
// trusting the filename CascadeID.
func TestSidecarMatchesSessionFailsClosedOnLockedOrUnreadableDB(t *testing.T) {
	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	makeReorderedDB := func(t *testing.T) (string, discovery.Session, *sql.DB) {
		t.Helper()
		root := t.TempDir()
		dbPath := filepath.Join(root, "conversations", oldID+".db")
		lines := strings.Split(testfixture.Schema, "\n")
		lines[1], lines[2] = lines[2], lines[1] // steps before trajectory_meta
		raw, err := json.Marshal(daemon.Trajectory{
			CascadeID: restoredID,
			Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		db := testfixture.SourceWithSchema(t, dbPath, raw, strings.Join(lines, "\n"))
		testfixture.Exec(t, db, "PRAGMA journal_mode=DELETE")
		sess := discovery.Session{
			CascadeID:   oldID,
			PBPath:      dbPath,
			SidecarPath: filepath.Join(root, "conversations", oldID+".trajectory.json"),
			Bucket:      "conversations",
		}
		return dbPath, sess, db
	}

	t.Run("BEGIN EXCLUSIVE lock", func(t *testing.T) {
		_, sess, db := makeReorderedDB(t)
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

		if got := ExpectedCascadeID(sess); got != "" {
			t.Fatalf("ExpectedCascadeID under exclusive lock = %q, want empty", got)
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: oldID}, sess) {
			t.Fatal("SidecarMatchesSession trusted filename oldID while DB was locked")
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredID}, sess) {
			t.Fatal("SidecarMatchesSession matched while DB was locked")
		}
	})

	t.Run("restricted permissions", func(t *testing.T) {
		dbPath, sess, db := makeReorderedDB(t)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dbPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dbPath, 0o600) })
		if f, err := os.Open(dbPath); err == nil {
			_ = f.Close()
			t.Skip("current account can read mode-000 file")
		}

		if got := ExpectedCascadeID(sess); got != "" {
			t.Fatalf("ExpectedCascadeID with mode-000 DB = %q, want empty", got)
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: oldID}, sess) {
			t.Fatal("SidecarMatchesSession trusted filename oldID when DB was unreadable")
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredID}, sess) {
			t.Fatal("SidecarMatchesSession matched when DB was unreadable")
		}
	})
}

// agy-reader#qe9r: a renamed legacy .pb conversation must read its persisted
// cascade_id from the readable .pb rather than comparing against the renamed
// filename, while failing closed if the .pb cannot be read or decoded.
func TestSidecarMatchesSessionReadsLegacyPBAndFailsClosed(t *testing.T) {
	const (
		originalID   = "11111111-aaaa-4111-8111-111111111111"
		restoredName = "restored-legacy-name"
	)

	t.Run("renamed conversations legacy pb matches persisted ID", func(t *testing.T) {
		root := t.TempDir()
		pbPath := filepath.Join(root, "conversations", restoredName+".pb")
		sidecarPath := filepath.Join(root, "conversations", restoredName+".trajectory.json")
		raw := fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"legacy"}}]}`, originalID)
		testfixture.LegacySource(t, pbPath, []byte(raw))
		if err := os.WriteFile(sidecarPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}

		sess := discovery.Session{
			CascadeID:   restoredName,
			PBPath:      pbPath,
			SidecarPath: sidecarPath,
			Bucket:      "conversations",
		}
		if got := ExpectedCascadeID(sess); got != originalID {
			t.Fatalf("ExpectedCascadeID = %q, want %q", got, originalID)
		}
		if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: originalID}, sess) {
			t.Fatal("SidecarMatchesSession rejected matching persisted cascadeId for renamed .pb")
		}
		if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: strings.ToUpper(originalID)}, sess) {
			t.Fatal("SidecarMatchesSession rejected uppercase matching persisted cascadeId for renamed .pb")
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredName}, sess) {
			t.Fatal("SidecarMatchesSession accepted filename cascadeId instead of persisted .pb cascadeId")
		}

		// Dead loopback daemon URL: FetchDisk must return the matching saved sidecar.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		deadURL := "http://" + ln.Addr().String()
		_ = ln.Close()

		traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: deadURL}, root, sess)
		if err != nil {
			t.Fatalf("FetchDisk failed for renamed .pb with matching sidecar: %v", err)
		}
		if traj == nil || !traj.FromCache || traj.CascadeID != originalID {
			t.Fatalf("unexpected fallback trajectory: %+v", traj)
		}
	})

	t.Run("renamed implicit pb envelope matches persisted ID", func(t *testing.T) {
		root := t.TempDir()
		pbPath := filepath.Join(root, "implicit", restoredName+".pb")
		raw := fmt.Sprintf(`{"cascadeId":%q,"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"implicit"}}]}`, originalID)
		trajBytes, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(raw)))
		if err != nil {
			t.Fatal(err)
		}
		scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "topic")
		envelope := protowire.AppendBytes(protowire.AppendTag(nil, 5, protowire.BytesType), scope)
		envelope = protowire.AppendBytes(protowire.AppendTag(envelope, 1, protowire.BytesType), trajBytes)
		testfixture.LegacyBytes(t, pbPath, envelope)

		sess := discovery.Session{
			CascadeID:   restoredName,
			PBPath:      pbPath,
			SidecarPath: filepath.Join(root, "implicit", restoredName+".trajectory.json"),
			Bucket:      "implicit",
		}
		if got := ExpectedCascadeID(sess); got != originalID {
			t.Fatalf("ExpectedCascadeID = %q, want %q", got, originalID)
		}
		if !SidecarMatchesSession(&daemon.Trajectory{CascadeID: originalID}, sess) {
			t.Fatal("SidecarMatchesSession rejected matching implicit .pb cascadeId")
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredName}, sess) {
			t.Fatal("SidecarMatchesSession accepted filename cascadeId for implicit .pb")
		}
	})

	t.Run("corrupt or unreadable pb fails closed", func(t *testing.T) {
		root := t.TempDir()
		pbPath := filepath.Join(root, "conversations", restoredName+".pb")
		if err := os.MkdirAll(filepath.Dir(pbPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pbPath, []byte("not-a-valid-encrypted-pb"), 0o600); err != nil {
			t.Fatal(err)
		}
		sess := discovery.Session{
			CascadeID:   restoredName,
			PBPath:      pbPath,
			SidecarPath: filepath.Join(root, "conversations", restoredName+".trajectory.json"),
			Bucket:      "conversations",
		}
		if got := ExpectedCascadeID(sess); got != "" {
			t.Fatalf("ExpectedCascadeID for corrupt .pb = %q, want empty", got)
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredName}, sess) {
			t.Fatal("SidecarMatchesSession accepted filename cascadeId for corrupt .pb")
		}

		if err := os.Chmod(pbPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(pbPath, 0o600) })
		if f, err := os.Open(pbPath); err == nil {
			_ = f.Close()
			t.Skip("current account can read mode-000 file")
		}
		if got := ExpectedCascadeID(sess); got != "" {
			t.Fatalf("ExpectedCascadeID for unreadable .pb = %q, want empty", got)
		}
		if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredName}, sess) {
			t.Fatal("SidecarMatchesSession accepted filename cascadeId for unreadable .pb")
		}
	})
}

// agy-reader#exp5: when a WAL-mode restored database has a newer committed
// cascade_id in its -wal file and the -wal file becomes unreadable (mode 000),
// discovery's raw byte scanner falls back to the main .db page and sets
// InternalCascadeID to the old ID. ExpectedCascadeID must still consult
// completeness.ReadCascadeID for .db sources and fail closed instead of
// trusting InternalCascadeID or returning the stale sidecar.
func TestSidecarMatchesSessionFailsClosedOnUnreadableWAL(t *testing.T) {
	const (
		oldID      = "11111111-1111-4111-8111-111111111111"
		restoredID = "22222222-2222-4222-8222-222222222222"
	)

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", "restored-copy.db")
	sidecarPath := filepath.Join(root, "conversations", "restored-copy.trajectory.json")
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

	if err := os.WriteFile(sidecarPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	walPath := dbPath + "-wal"
	if err := os.Chmod(walPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(walPath, 0o600) })
	if f, err := os.Open(walPath); err == nil {
		_ = f.Close()
		t.Skip("current account can read mode-000 file")
	}

	sess, ok, err := discovery.FindByID(root, "restored-copy")
	if err != nil || !ok {
		t.Fatalf("FindByID = (ok=%v, err=%v), want found", ok, err)
	}
	if sess.InternalCascadeID != oldID {
		t.Fatalf("discovery InternalCascadeID = %q, want %q from main .db fallback", sess.InternalCascadeID, oldID)
	}

	if got := ExpectedCascadeID(sess); got != "" {
		t.Fatalf("ExpectedCascadeID with mode-000 WAL = %q, want empty", got)
	}
	if SidecarMatchesSession(&daemon.Trajectory{CascadeID: oldID}, sess) {
		t.Fatal("SidecarMatchesSession returned stale oldID sidecar when -wal was unreadable")
	}
	if SidecarMatchesSession(&daemon.Trajectory{CascadeID: restoredID}, sess) {
		t.Fatal("SidecarMatchesSession matched when -wal was unreadable")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	traj, err := FetchDisk(t.Context(), discovery.Connection{BaseURL: srv.URL}, root, sess)
	if err == nil || traj != nil {
		t.Fatalf("FetchDisk = (%+v, %v), want failure when -wal is unreadable", traj, err)
	}
}

// rv-kv1y.4: canceling caller context while waiting on a lock or before
// sidecar fallback completes must return ctx.Err() rather than a cached
// transcript.
func TestCheckSidecarSessionAndFetchDiskReturnContextErrWhenCanceled(t *testing.T) {
	const cascadeID = "11111111-1111-4111-8111-111111111111"

	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", cascadeID+".db")
	sidecarPath := filepath.Join(root, "conversations", cascadeID+".trajectory.json")
	raw, err := json.Marshal(daemon.Trajectory{
		CascadeID: cascadeID,
		Steps:     []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "cached"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := testfixture.Source(t, dbPath, raw)
	defer db.Close()
	testfixture.Exec(t, db, "PRAGMA journal_mode=DELETE")
	if err := os.WriteFile(sidecarPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	sess := discovery.Session{
		CascadeID:   cascadeID,
		PBPath:      dbPath,
		SidecarPath: sidecarPath,
		Bucket:      "conversations",
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := ExpectedCascadeIDContext(canceledCtx, sess); got != "" {
		t.Fatalf("ExpectedCascadeIDContext(canceled) = %q, want empty", got)
	}
	if _, ok := CheckSidecarSessionContext(canceledCtx, &daemon.Trajectory{CascadeID: cascadeID}, sess); ok {
		t.Fatal("CheckSidecarSessionContext(canceled) returned ok=true")
	}

	// Let the initial ReadSyncSnapshot succeed, then take the exclusive lock
	// inside LoadTrajectory before returning HTTP 500, cancel ctx during the
	// fallback identity query, and release the lock before SQLite's 250ms
	// busy_timeout expires.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var wg sync.WaitGroup
	defer wg.Wait()

	ctx, cancelFetch := context.WithCancel(t.Context())
	defer cancelFetch()

	var loadCalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			loadCalled.Store(true)
			if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
				t.Errorf("BEGIN EXCLUSIVE: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(40 * time.Millisecond)
				cancelFetch()
				time.Sleep(20 * time.Millisecond)
				_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			}()
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	traj, err := FetchDisk(ctx, discovery.Connection{BaseURL: srv.URL}, root, sess)
	if !loadCalled.Load() {
		t.Fatal("LoadTrajectory was not reached before FetchDisk failed")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FetchDisk err = %v, want context.Canceled", err)
	}
	if traj != nil {
		t.Fatalf("FetchDisk traj = %+v, want nil on canceled context", traj)
	}
}

func TestVerifiedNoteUsesConversationFilename(t *testing.T) {
	root := t.TempDir()
	tr := &daemon.Trajectory{
		CascadeID:      testCascadeID,
		SourcePath:     filepath.Join(root, "conversations", "imported.db"),
		Verification:   &completeness.Attestation{OmittedExecutors: 2},
		CheckExecutors: func(context.Context) {},
	}
	want := CheckCommand(root, "imported") + ")"
	if note := VerifiedNote(tr); !strings.HasSuffix(note, want) {
		t.Fatalf("note ends with the wrong sync command: %q, want suffix %q", note, want)
	}
}

func TestSourceUnchangedSeesLinkedDatabaseWAL(t *testing.T) {
	_, s, db := testFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
	link := filepath.Join(t.TempDir(), "imported.db")
	if err := os.Symlink(s.PBPath, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	check := sourceUnchanged(link)
	if err := check(); err != nil {
		t.Fatalf("unchanged link: %v", err)
	}
	testfixture.Exec(t, db, "INSERT INTO executor_metadata(idx,data) VALUES(75, X'00')")
	if err := check(); !errors.Is(err, completeness.ErrExecutorsChanged) {
		t.Fatalf("after commit to target WAL: got %v, want ErrExecutorsChanged", err)
	}
}
