package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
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
