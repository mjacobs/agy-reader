package testfixture

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceVariantsAndLegacyDeterministic(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`{"cascadeId":"10000000-0000-4000-8000-000000000001","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"hello"}}]}`)

	walPath := filepath.Join(dir, "wal.db")
	walDB := SourceWAL(t, walPath, raw)
	defer walDB.Close()
	if info, err := os.Stat(walPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("expected nonempty WAL file, got info=%v err=%v", info, err)
	}

	nullPath := filepath.Join(dir, "null158.db")
	nullDB := SourceNullRedundant158(t, nullPath, raw)
	defer nullDB.Close()
	var size int
	if err := nullDB.QueryRow("SELECT size FROM gen_metadata WHERE idx=0").Scan(&size); err != nil || size != 0 {
		t.Fatalf("expected gen_metadata.size=0, got %d err=%v", size, err)
	}
	var perms, render []byte
	if err := nullDB.QueryRow("SELECT permissions, render_info FROM steps WHERE idx=0").Scan(&perms, &render); err != nil || perms != nil || render != nil {
		t.Fatalf("expected NULL permissions/render_info, got perms=%v render=%v err=%v", perms, render, err)
	}

	p50Path := filepath.Join(dir, "planner50.db")
	p50DB := SourceWithPlanner50(t, p50Path, raw)
	defer p50DB.Close()
	var p50Data []byte
	if err := p50DB.QueryRow("SELECT data FROM gen_metadata WHERE idx=0").Scan(&p50Data); err != nil || len(p50Data) == 0 {
		t.Fatalf("expected gen_metadata row 0, got len=%d err=%v", len(p50Data), err)
	}

	unkPath := filepath.Join(dir, "unknown.db")
	unkDB := SourceWithUnknownField(t, unkPath, raw)
	defer unkDB.Close()
	var unkData []byte
	if err := unkDB.QueryRow("SELECT data FROM executor_metadata WHERE idx=0").Scan(&unkData); err != nil || !bytes.Equal(unkData, []byte{0xc2, 0x3e, 0x00}) {
		t.Fatalf("expected unknown executor bytes, got %x err=%v", unkData, err)
	}

	pb1 := filepath.Join(dir, "a.pb")
	pb2 := filepath.Join(dir, "b.pb")
	LegacySourceDeterministic(t, pb1, raw, FixedTestNonce)
	LegacySourceDeterministic(t, pb2, raw, FixedTestNonce)
	b1, _ := os.ReadFile(pb1)
	b2, _ := os.ReadFile(pb2)
	if !bytes.Equal(b1, b2) {
		t.Fatal("LegacySourceDeterministic produced different bytes for identical input")
	}

	imp1 := filepath.Join(dir, "implicit", "a.pb")
	imp2 := filepath.Join(dir, "implicit", "b.pb")
	ImplicitSourceDeterministic(t, imp1, raw, []byte{0x1a, 0x05, 't', 'o', 'p', 'i', 'c'}, FixedTestNonce)
	ImplicitSourceDeterministic(t, imp2, raw, []byte{0x1a, 0x05, 't', 'o', 'p', 'i', 'c'}, FixedTestNonce)
	i1, _ := os.ReadFile(imp1)
	i2, _ := os.ReadFile(imp2)
	if !bytes.Equal(i1, i2) {
		t.Fatal("ImplicitSourceDeterministic produced different bytes for identical input")
	}
}

func TestReplayDaemonAndCorpusLoader(t *testing.T) {
	id := "10000000-0000-4000-8000-000000000002"
	full := []byte(`{"cascadeId":"` + id + `","kind":"full"}`)
	def := []byte(`{"cascadeId":"` + id + `","kind":"default"}`)
	stale := []byte(`{"cascadeId":"` + id + `","kind":"stale"}`)
	d := NewReplayDaemon(t, ReplayEntry{
		CascadeID:        id,
		FullJSON:         full,
		DefaultJSON:      def,
		StaleDefaultJSON: stale,
		StaleFullJSON:    stale,
	})
	d.CSRFToken = "tok"

	post := func(path, tok, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, d.BaseURL+"/exa.language_server_pb.LanguageServerService/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("x-codeium-csrf-token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, _ := post("GetAllCascadeTrajectories", "bad", `{}`); code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", code)
	}
	if code, body := post("GetCascadeTrajectory", "tok", `{"cascadeId":"`+id+`"}`); code != 200 || !strings.Contains(body, `"default"`) {
		t.Fatalf("default fetch = %d %s", code, body)
	}
	if code, body := post("GetCascadeTrajectory", "tok", `{"cascadeId":"`+id+`","trajectoryVerbosity":"CLIENT_TRAJECTORY_VERBOSITY_FULL","disableRehydration":true}`); code != 200 || !strings.Contains(body, `"full"`) {
		t.Fatalf("full fetch = %d %s", code, body)
	}
	d.SetStale(id, true)
	if code, body := post("GetCascadeTrajectory", "tok", `{"cascadeId":"`+id+`"}`); code != 200 || !strings.Contains(body, `"stale"`) {
		t.Fatalf("stale fetch = %d %s", code, body)
	}
	if d.Count("GetCascadeTrajectory:default") != 2 || d.Count("GetCascadeTrajectory:full") != 1 {
		t.Fatalf("unexpected counts: default=%d full=%d", d.Count("GetCascadeTrajectory:default"), d.Count("GetCascadeTrajectory:full"))
	}

	corpusDir := t.TempDir()
	caseFull := `{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"hi"}}]}`
	if err := os.WriteFile(filepath.Join(corpusDir, "full.json"), []byte(caseFull), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := CorpusManifest{
		Version:    1,
		AgyVersion: "1.6.4",
		Cases: []CorpusCase{{
			ID:              id,
			Slug:            "smoke",
			Surface:         "cli",
			Storage:         "sqlite-shadowed-pb",
			Origin:          "synthetic",
			ExpectedVerdict: "verified",
			FullFile:        "full.json",
			DefaultFile:     "full.json",
		}},
	}
	mb, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(corpusDir, "manifest.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadCorpus(t, corpusDir)
	store := t.TempDir()
	mc := MaterializeCase(t, corpusDir, store, loaded.Cases[0])
	if _, err := os.Stat(mc.SourcePath); err != nil {
		t.Fatalf("missing materialized db: %v", err)
	}
	if _, err := os.Stat(mc.ShadowPath); err != nil {
		t.Fatalf("missing shadowed pb: %v", err)
	}

	snap1 := SnapshotTree(t, store)
	snap2 := SnapshotTree(t, store)
	if len(snap1) != len(snap2) || snap1[filepath.Join("conversations", id+".db")] != snap2[filepath.Join("conversations", id+".db")] {
		t.Fatal("SnapshotTree not deterministic")
	}
	WriteFakeAgy(t, t.TempDir(), "1.6.4", "1.6.4:\n- test\n")
}
