package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
)

const sweepTestID = "11111111-1111-1111-1111-111111111111"

func sweepFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	seedPB(t, root, "conversations", sweepTestID, time.Now().Add(-time.Hour))
	// Implicit sessions must never enter a corpus of syncable conversations.
	seedPB(t, root, "implicit", "22222222-2222-2222-2222-222222222222", time.Now())
	sidecar := filepath.Join(root, "conversations", sweepTestID+".trajectory.json")
	writeFileT(t, sidecar, []byte(`{"cascadeId":"`+sweepTestID+`","steps":[],"old":true}`))
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")
	return root, filepath.Join(t.TempDir(), "sweep"), sidecar
}

func readSweepManifest(t *testing.T, dest string) SweepManifest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dest, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m SweepManifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("fixture-secret")) {
		t.Fatal("token leaked into manifest")
	}
	return m
}

func TestAuditSweepFreshRawCorpus(t *testing.T) {
	root, dest, sidecar := sweepFixture(t)
	before, _ := os.ReadFile(sidecar)
	stat, _ := os.Stat(sidecar)
	raw := `{"cascadeId":"` + sweepTestID + `","future":{"integer":9007199254740993123456789},"steps":[{"type":"FUTURE_STEP","future":{"kept":true}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-codeium-csrf-token") != "fixture-secret" {
			t.Error("missing token")
		}
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"trajectory":` + raw + `}`))
	}))
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	var out bytes.Buffer
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &out); err != nil {
		t.Fatal(err)
	}
	m := readSweepManifest(t, dest)
	if !m.Complete || m.Selected != 1 || len(m.Sessions) != 1 || m.Sessions[0].Steps != 1 {
		t.Fatalf("bad manifest: %+v", m)
	}
	b, err := os.ReadFile(filepath.Join(dest, "corpus", sweepTestID+".trajectory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != raw {
		t.Fatalf("payload changed: %s", b)
	}
	after, _ := os.ReadFile(sidecar)
	now, _ := os.Stat(sidecar)
	if !bytes.Equal(before, after) || !stat.ModTime().Equal(now.ModTime()) {
		t.Fatal("live sidecar changed")
	}
	for _, path := range []string{dest, filepath.Join(dest, "corpus"), filepath.Join(dest, "manifest.json"), filepath.Join(dest, "corpus", sweepTestID+".trajectory.json")} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("non-private output %s", path)
		}
	}
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &out); err == nil {
		t.Fatal("reused output directory")
	}
}

func TestAuditSweepNeverUsesCacheOnFailure(t *testing.T) {
	for _, mode := range []string{"auth", "server", "empty", "malformed", "cancel", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			root, dest, _ := sweepFixture(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "timeout":
					<-time.After(300 * time.Millisecond)
				case "auth":
					http.Error(w, "fixture-secret", http.StatusUnauthorized)
				case "server":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				default:
					if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
						_, _ = w.Write([]byte(`{}`))
						return
					}
					if mode == "malformed" {
						_, _ = w.Write([]byte(`{"trajectory":`))
						return
					}
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			defer srv.Close()
			t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
			ctx := t.Context()
			if mode == "cancel" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			var out bytes.Buffer
			err := RunAuditSweepTo(ctx, []string{"--root", root, "--out", dest, "--timeout", "100ms"}, &out)
			if err == nil {
				t.Fatal("accepted failed fetch despite cached sidecar")
			}
			if mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected deadline, got %v", err)
			}
			if strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("token leaked")
			}
			m := readSweepManifest(t, dest)
			if m.Complete || len(m.Sessions) != 0 || m.FailedID != sweepTestID {
				t.Fatalf("bad failure manifest: %+v", m)
			}
			files, _ := os.ReadDir(filepath.Join(dest, "corpus"))
			if len(files) != 0 {
				t.Fatal("cached or invalid payload in corpus")
			}
		})
	}
}

func TestAuditSweepRejectsEmptySelection(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(t.TempDir(), "out")
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted empty selection")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("created output for invalid selection")
	}
}

func TestAuditSweepFetchesForkedConversationOnceFromItsDB(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "conversations", sweepTestID+".db")
	db := testfixture.Source(t, path, qualifyPayload(sweepTestID))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	seedPB(t, root, "conversations", sweepTestID, time.Now().Add(-time.Hour))
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")
	sweepIdentityDaemon(t, sweepTestID)
	dest := filepath.Join(t.TempDir(), "sweep")
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{}); err != nil {
		t.Fatalf("sweep refused a store with a forked conversation: %v", err)
	}
	m := readSweepManifest(t, dest)
	if !m.Complete || m.Selected != 1 || len(m.Sessions) != 1 {
		t.Fatalf("fork not swept exactly once: %+v", m)
	}
	if got := m.Sessions[0]; got.FileID != sweepTestID || got.Source != SourceSQLite {
		t.Fatalf("fork swept from the wrong source: %+v", got)
	}
}

func TestAuditSweepRetainsIncompleteManifestAfterPartialSuccess(t *testing.T) {
	root, dest, _ := sweepFixture(t)
	second := "22222222-2222-2222-2222-222222222222"
	seedPB(t, root, "conversations", second, time.Now().Add(-2*time.Hour))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CascadeID string `json:"cascadeId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.CascadeID == second {
			http.Error(w, "unavailable", 500)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"trajectory":{"cascadeId":"` + sweepTestID + `","steps":[]}}`))
	}))
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{}); err == nil {
		t.Fatal("partial corpus accepted")
	}
	m := readSweepManifest(t, dest)
	if m.Complete || m.Selected != 2 || len(m.Sessions) != 1 || m.FailedID != second {
		t.Fatalf("incorrect partial manifest: %+v", m)
	}
}

func sweepIdentityDaemon(t *testing.T, answer string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"trajectory":{"cascadeId":"` + answer + `","steps":[]}}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
}

func assertSweepRefusedIdentity(t *testing.T, err error, dest, failedID, want string, fetched int) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("sweep accepted a trajectory for another conversation: %v", err)
	}
	m := readSweepManifest(t, dest)
	if m.Complete || len(m.Sessions) != fetched || m.FailedID != failedID {
		t.Fatalf("bad failure manifest: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dest, "corpus", failedID+".trajectory.json")); !os.IsNotExist(err) {
		t.Fatalf("corpus kept the other conversation's payload: %v", err)
	}
}

func TestAuditSweepRejectsAnotherConversationsTrajectory(t *testing.T) {
	root, dest, _ := sweepFixture(t)
	sweepIdentityDaemon(t, "99999999-9999-4999-8999-999999999999")
	err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{})
	assertSweepRefusedIdentity(t, err, dest, sweepTestID, "not the selected conversation", 0)
}

func TestAuditSweepRejectsRepeatedReturnedIdentity(t *testing.T) {
	root, dest, _ := sweepFixture(t)
	other := "55555555-5555-4555-8555-555555555555"
	path := filepath.Join(root, "conversations", other+".db")
	db := testfixture.Source(t, path, qualifyPayload(sweepTestID))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	sweepIdentityDaemon(t, sweepTestID)
	err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{})
	assertSweepRefusedIdentity(t, err, dest, other, "already fetched for "+sweepTestID, 1)
}

func TestAuditSweepAcceptsStoredIdentityDiscoveryCannotRead(t *testing.T) {
	root := t.TempDir()
	stored := "22222222-2222-4222-8222-222222222222"
	path := filepath.Join(root, "conversations", sweepTestID+".db")
	lines := strings.Split(testfixture.Schema, "\n")
	lines[1], lines[2] = lines[2], lines[1] // steps before trajectory_meta
	db := testfixture.SourceWithSchema(t, path, qualifyPayload(stored), strings.Join(lines, "\n"))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if id, err := discovery.ReadSQLiteCascadeID(path); err != nil || id != "" {
		t.Fatalf("fixture does not exercise the fallback: discovery read internal ID %q, %v", id, err)
	}
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")
	sweepIdentityDaemon(t, stored)
	dest := filepath.Join(t.TempDir(), "sweep")
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &bytes.Buffer{}); err != nil {
		t.Fatalf("sweep refused the conversation's stored identity: %v", err)
	}
	m := readSweepManifest(t, dest)
	if !m.Complete || len(m.Sessions) != 1 || m.Sessions[0].FileID != sweepTestID || m.Sessions[0].CascadeID != stored {
		t.Fatalf("bad manifest: %+v", m)
	}
}

func TestSweepPublishesOversizedTranscriptWithoutQualifyingFullSource(t *testing.T) {
	root, dest, _ := sweepFixture(t)
	raw := "{\"cascadeId\":\"" + sweepTestID + "\",\"metadata\":{}}"
	db := testfixture.Source(t, filepath.Join(root, "conversations", sweepTestID+".db"), []byte(raw))
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	header := protowire.AppendString(protowire.AppendTag(nil, 6, protowire.BytesType), sweepTestID)
	header = protowire.AppendBytes(protowire.AppendTag(header, 7, protowire.BytesType), nil)
	envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), header)
	envelope = protowire.AppendVarint(protowire.AppendTag(envelope, 5, protowire.VarintType), 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") {
			if r.Header.Get("Content-Type") == "application/proto" {
				_, _ = w.Write(envelope)
				return
			}
			_, _ = w.Write([]byte(`{"trajectory":` + raw + `,"numTotalExecutorMetadata":1}`))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
	var out bytes.Buffer
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest}, &out); err != nil {
		t.Fatal(err)
	}
	m := readSweepManifest(t, dest)
	if !m.Complete || len(m.Sessions) != 1 || m.Sessions[0].ReaderSync != "transcript-only" || m.ReaderSync.Verified != 0 {
		t.Fatal(m)
	}
}

// agy-reader#k5sd: canceling ctx while audit-sweep is waiting on a slow ACP
// daemon listing must abort promptly without creating --out.
func TestAuditSweepCanceledDuringSlowACPListingDoesNotCreateOut(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	root := t.TempDir()
	seedPB(t, root, "conversations", sweepTestID, time.Now())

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

	dest := filepath.Join(t.TempDir(), "sweep-out")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunAuditSweepTo(ctx, []string{"--root", root, "--out", dest}, &bytes.Buffer{})
	}()

	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("ACP probe never started")
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunAuditSweepTo err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunAuditSweepTo did not abort promptly after cancel")
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("canceled audit-sweep created --out %s (stat err=%v)", dest, statErr)
	}
}

func TestAuditSweepSaveFull(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "conversations", sweepTestID+".db")
	db := testfixture.Source(t, dbPath, qualifyPayload(sweepTestID))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	fullJSON := qualifyPayload(sweepTestID)
	defaultJSON := []byte(`{"cascadeId":"` + sweepTestID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"fixture ` + sweepTestID[:8] + `"}}]}`)
	d := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID:   sweepTestID,
		FullJSON:    fullJSON,
		DefaultJSON: defaultJSON,
	})
	d.CSRFToken = "fixture-secret"
	t.Setenv("ANTIGRAVITY_DAEMON_URL", d.BaseURL)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")

	dest := filepath.Join(t.TempDir(), "sweep-full")
	var out bytes.Buffer
	if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest, "--save-full"}, &out); err != nil {
		t.Fatal(err)
	}
	m := readSweepManifest(t, dest)
	if !m.Complete || m.Version != SweepManifestVersion || len(m.Sessions) != 1 || m.ReaderSync.Verified != 1 {
		t.Fatalf("bad manifest: %+v", m)
	}
	gotFull, err := os.ReadFile(filepath.Join(dest, "full", sweepTestID+".full.json"))
	if err != nil {
		t.Fatalf("read saved full response: %v", err)
	}
	if !bytes.Equal(gotFull, fullJSON) {
		t.Fatalf("saved full response = %s, want %s", gotFull, fullJSON)
	}
	gotDefault, err := os.ReadFile(filepath.Join(dest, "corpus", sweepTestID+".trajectory.json"))
	if err != nil {
		t.Fatalf("read saved default response: %v", err)
	}
	if !bytes.Equal(gotDefault, defaultJSON) {
		t.Fatalf("saved default response = %s, want %s", gotDefault, defaultJSON)
	}
	info, err := os.Stat(filepath.Join(dest, "full"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("non-private full/ dir mode %o", info.Mode().Perm())
	}
	if d.Count("GetCascadeTrajectory:full") < 2 {
		t.Fatalf("expected full RPC for both --save-full and qualification, got %d", d.Count("GetCascadeTrajectory:full"))
	}
}

func TestAuditSweepSaveFullRejectsEmptyOrOversizedFull(t *testing.T) {
	t.Run("empty full response", func(t *testing.T) {
		root := t.TempDir()
		dbPath := filepath.Join(root, "conversations", sweepTestID+".db")
		db := testfixture.Source(t, dbPath, qualifyPayload(sweepTestID))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		fullJSON := qualifyPayload(sweepTestID)
		firstFull := true
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			var req struct {
				Verbosity string `json:"trajectoryVerbosity"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Verbosity == "CLIENT_TRAJECTORY_VERBOSITY_FULL" && firstFull {
				firstFull = false
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_, _ = w.Write([]byte(`{"trajectory":` + string(fullJSON) + `}`))
		}))
		defer srv.Close()
		t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
		t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")

		dest := filepath.Join(t.TempDir(), "sweep-empty-full")
		err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest, "--save-full"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "mismatched trajectory identity") {
			t.Fatalf("expected empty full response refusal, got %v", err)
		}
		m := readSweepManifest(t, dest)
		if m.Complete || len(m.Sessions) != 0 {
			t.Fatalf("expected incomplete manifest, got %+v", m)
		}
		if _, statErr := os.Stat(filepath.Join(dest, "full", sweepTestID+".full.json")); !os.IsNotExist(statErr) {
			t.Fatalf("wrote invalid empty full.json: stat err=%v", statErr)
		}
	})

	t.Run("oversized transcript-only session", func(t *testing.T) {
		root, dest, _ := sweepFixture(t)
		raw := `{"cascadeId":"` + sweepTestID + `","metadata":{}}`
		db := testfixture.Source(t, filepath.Join(root, "conversations", sweepTestID+".db"), []byte(raw))
		testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
		header := protowire.AppendString(protowire.AppendTag(nil, 6, protowire.BytesType), sweepTestID)
		header = protowire.AppendBytes(protowire.AppendTag(header, 7, protowire.BytesType), nil)
		envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), header)
		envelope = protowire.AppendVarint(protowire.AppendTag(envelope, 5, protowire.VarintType), 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") {
				if r.Header.Get("Content-Type") == "application/proto" {
					_, _ = w.Write(envelope)
					return
				}
				var req struct {
					Verbosity string `json:"trajectoryVerbosity"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Verbosity == "CLIENT_TRAJECTORY_VERBOSITY_FULL" {
					_, _ = w.Write([]byte(`{"trajectory":` + raw + `,"numTotalExecutorMetadata":1}`))
					return
				}
				_, _ = w.Write([]byte(`{"trajectory":` + raw + `,"numTotalExecutorMetadata":1}`))
				return
			}
			_, _ = w.Write([]byte("{}"))
		}))
		defer srv.Close()
		t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)
		err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest, "--save-full"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "cannot save a full response for transcript-only session") {
			t.Fatalf("expected --save-full refusal for oversized session, got %v", err)
		}
		m := readSweepManifest(t, dest)
		if m.Complete {
			t.Fatalf("expected incomplete manifest, got %+v", m)
		}
	})
}

// The sweep fetches each representation once to save it and again to qualify the
// session, and a daemon may answer the two differently.
func TestAuditSweepSaveFullNeverKeepsAMismatchedPair(t *testing.T) {
	good := qualifyPayload(sweepTestID)
	changed := bytes.Replace(good, []byte("fixture "+sweepTestID[:8]), []byte("earlier reply"), 1)
	if bytes.Equal(changed, good) {
		t.Fatal("failed to construct a changed payload")
	}
	plain := []byte(`{"cascadeId":"` + sweepTestID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"fixture ` + sweepTestID[:8] + `"}}]}`)
	changedPlain := bytes.Replace(plain, []byte("fixture "+sweepTestID[:8]), []byte("earlier reply"), 1)
	for _, tc := range []struct {
		name                  string
		firstFull, firstPlain []byte
	}{
		{"full response differs", changed, plain},
		{"ordinary response differs", good, changedPlain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			db := testfixture.Source(t, filepath.Join(root, "conversations", sweepTestID+".db"), good)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			var fulls, plains atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				var req struct {
					Verbosity string `json:"trajectoryVerbosity"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				body := plain
				if req.Verbosity != "" {
					body = good
					if fulls.Add(1) == 1 {
						body = tc.firstFull
					}
				} else if plains.Add(1) == 1 {
					body = tc.firstPlain
				}
				_, _ = w.Write([]byte(`{"trajectory":` + string(body) + `}`))
			}))
			defer srv.Close()
			t.Setenv("ANTIGRAVITY_DAEMON_URL", srv.URL)

			dest := filepath.Join(t.TempDir(), "sweep")
			if err := RunAuditSweepTo(t.Context(), []string{"--root", root, "--out", dest, "--save-full"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			m := readSweepManifest(t, dest)
			if !m.Complete || len(m.Sessions) != 1 || m.ReaderSync.Verified != 0 || m.ReaderSync.NotVerified != 1 {
				t.Fatalf("mismatched pair counted as verified: %+v", m)
			}
			if got := m.Sessions[0]; got.ReaderSync == ReaderSyncVerified || got.SourceDigest != "" ||
				!strings.HasPrefix(got.ReaderSyncReason, "saved responses failed verification") {
				t.Fatalf("mismatched pair not recorded as such: %+v", got)
			}
			if _, err := os.Stat(filepath.Join(dest, "full", sweepTestID+".full.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("mismatched pair kept: %v", err)
			}
		})
	}
}

// Two refusals of checkSavedPair that a changed daemon response cannot reach.
// The saved responses match the source, so only the branch under test refuses them.
func TestCheckSavedPairRefuses(t *testing.T) {
	good := qualifyPayload(sweepTestID)
	for _, tc := range []struct {
		name   string
		change func(full, presentation *daemon.Trajectory, entry *SweepSession)
		state  completeness.State
		reason string
	}{
		{"nothing changed", func(*daemon.Trajectory, *daemon.Trajectory, *SweepSession) {}, completeness.Verified, ""},
		{"source digest changed", func(_, _ *daemon.Trajectory, e *SweepSession) { e.SourceDigest = "an earlier digest" },
			completeness.Incomplete, "persisted source changed"},
		{"full with reader metadata", func(f, _ *daemon.Trajectory, _ *SweepSession) { f.AgyReader = &daemon.ReaderMetadata{} },
			completeness.Unknown, "reader-only"},
		{"full with compaction info", func(f, _ *daemon.Trajectory, _ *SweepSession) { f.CompactionInfo = &daemon.CompactionInfo{} },
			completeness.Unknown, "reader-only"},
		{"ordinary with reader metadata", func(_, p *daemon.Trajectory, _ *SweepSession) { p.AgyReader = &daemon.ReaderMetadata{} },
			completeness.Unknown, "reader-only"},
		{"ordinary with compaction info", func(_, p *daemon.Trajectory, _ *SweepSession) { p.CompactionInfo = &daemon.CompactionInfo{} },
			completeness.Unknown, "reader-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, sweepTestID+".db")
			if err := testfixture.Source(t, dbPath, good).Close(); err != nil {
				t.Fatal(err)
			}
			snap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			fullPath := filepath.Join(dir, "full.json")
			if err := os.WriteFile(fullPath, good, 0o600); err != nil {
				t.Fatal(err)
			}
			full, presentation := &daemon.Trajectory{RawJSON: good}, &daemon.Trajectory{RawJSON: good}
			entry := SweepSession{ReaderSync: ReaderSyncVerified, SourceDigest: snap.Digest}
			tc.change(full, presentation, &entry)
			s := discovery.Session{CascadeID: sweepTestID, PBPath: dbPath}
			if err := checkSavedPair(t.Context(), s, time.Minute, full, presentation, fullPath, &entry); err != nil {
				t.Fatal(err)
			}
			_, statErr := os.Stat(fullPath)
			if tc.state == completeness.Verified {
				if entry.ReaderSync != ReaderSyncVerified || statErr != nil {
					t.Fatalf("good pair refused: %+v, %v", entry, statErr)
				}
				return
			}
			if entry.ReaderSync != string(tc.state) || !strings.Contains(entry.ReaderSyncReason, tc.reason) || entry.SourceDigest != "" {
				t.Fatalf("entry = %+v", entry)
			}
			if !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("full response kept: %v", statErr)
			}
		})
	}
}
