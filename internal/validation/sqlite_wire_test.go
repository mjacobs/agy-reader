package validation_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

func TestDiscoveryReadSQLiteCascadeIDAndWAL(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "session.db")
	initialID := "10000000-0000-4000-8000-000000000301"
	updatedID := "10000000-0000-4000-8000-000000000302"
	raw := `{"cascadeId":"` + initialID + `","metadata":{}}`

	db := testfixture.Source(t, dbPath, []byte(raw))
	defer db.Close()

	// 1. Standard page-2 b-tree layout.
	got, err := discovery.ReadSQLiteCascadeID(dbPath)
	if err != nil || got != initialID {
		t.Fatalf("page-2 cascade_id = (%q, %v), want (%q, nil)", got, err, initialID)
	}

	// 2. Uncheckpointed WAL frame overrides page 2.
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
	testfixture.Exec(t, db, "UPDATE trajectory_meta SET cascade_id=?1", updatedID)

	got, err = discovery.ReadSQLiteCascadeID(dbPath)
	if err != nil || got != updatedID {
		t.Fatalf("WAL cascade_id = (%q, %v), want (%q, nil)", got, err, updatedID)
	}

	// 3. Corrupted frame payload checksum must be refused (falls back to main page 2).
	walCopyDir := t.TempDir()
	corruptFrameDB := filepath.Join(walCopyDir, "corrupt-frame.db")
	copyFile(t, dbPath, corruptFrameDB)
	walBytes, err := os.ReadFile(dbPath + "-wal")
	if err != nil || len(walBytes) <= 32+24 {
		t.Fatalf("expected nonempty WAL, len=%d err=%v", len(walBytes), err)
	}
	corruptFrameWAL := append([]byte(nil), walBytes...)
	idx := bytes.LastIndex(corruptFrameWAL, []byte(updatedID))
	if idx < 0 {
		t.Fatalf("expected updatedID %q in WAL frames", updatedID)
	}
	corruptFrameWAL[idx+len(updatedID)-1] = '9'
	if err := os.WriteFile(corruptFrameDB+"-wal", corruptFrameWAL, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = discovery.ReadSQLiteCascadeID(corruptFrameDB)
	if err != nil || got != initialID {
		t.Fatalf("corrupt frame WAL cascade_id = (%q, %v), want fallback (%q, nil)", got, err, initialID)
	}

	// 4. Corrupted WAL header checksum must be refused (falls back to main page 2).
	corruptHdrDB := filepath.Join(walCopyDir, "corrupt-hdr.db")
	copyFile(t, dbPath, corruptHdrDB)
	corruptHdrWAL := append([]byte(nil), walBytes...)
	binary.BigEndian.PutUint32(corruptHdrWAL[24:28], binary.BigEndian.Uint32(corruptHdrWAL[24:28])^0x1)
	if err := os.WriteFile(corruptHdrDB+"-wal", corruptHdrWAL, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = discovery.ReadSQLiteCascadeID(corruptHdrDB)
	if err != nil || got != initialID {
		t.Fatalf("corrupt header WAL cascade_id = (%q, %v), want fallback (%q, nil)", got, err, initialID)
	}

	// 5. Non-SQLite file returns empty string with nil error.
	nonSQLite := filepath.Join(walCopyDir, "plain.db")
	if err := os.WriteFile(nonSQLite, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = discovery.ReadSQLiteCascadeID(nonSQLite)
	if err != nil || got != "" {
		t.Fatalf("non-SQLite cascade_id = (%q, %v), want (\"\", nil)", got, err)
	}
}

func TestReadPrivateSyncSnapshotLeavesQuietWALUntouched(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "quiet-wal.db")
	id := "10000000-0000-4000-8000-000000000303"
	raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"quiet wal fixture"}}]}`)

	db := testfixture.Source(t, dbPath, raw)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + suffix); !os.IsNotExist(err) {
			if err := os.Remove(dbPath + suffix); err != nil {
				t.Fatal(err)
			}
		}
	}

	image, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(image) < 100 || image[18] != 2 || image[19] != 2 {
		t.Fatalf("expected WAL header bytes 18-19 = (2,2), got (%d,%d)", image[18], image[19])
	}

	before := testfixture.SnapshotTree(t, dir)
	privSnap, err := completeness.ReadPrivateSyncSnapshot(t.Context(), image)
	if err != nil {
		t.Fatalf("ReadPrivateSyncSnapshot failed: %v", err)
	}
	after := testfixture.SnapshotTree(t, dir)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("directory changed during ReadPrivateSyncSnapshot:\nbefore=%+v\nafter=%+v", before, after)
	}
	if image[18] != 2 || image[19] != 2 {
		t.Fatalf("ReadPrivateSyncSnapshot mutated caller image header bytes to (%d,%d)", image[18], image[19])
	}

	// Non-WAL rollback-mode image must return ErrPrivateOpen.
	rollbackImage := append([]byte(nil), image...)
	rollbackImage[18], rollbackImage[19] = 1, 1
	if _, err := completeness.ReadPrivateSyncSnapshot(t.Context(), rollbackImage); !errors.Is(err, completeness.ErrPrivateOpen) {
		t.Fatalf("expected ErrPrivateOpen for rollback header, got %v", err)
	}

	liveSnap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("ReadSyncSnapshot failed: %v", err)
	}
	if privSnap.Profile != liveSnap.Profile || privSnap.Digest != liveSnap.Digest || privSnap.StepCount != liveSnap.StepCount || privSnap.CascadeID() != liveSnap.CascadeID() {
		t.Fatalf("private vs live mismatch: priv=(%s,%s,%d,%s) live=(%s,%s,%d,%s)",
			privSnap.Profile, privSnap.Digest, privSnap.StepCount, privSnap.CascadeID(),
			liveSnap.Profile, liveSnap.Digest, liveSnap.StepCount, liveSnap.CascadeID())
	}
	if att, res := privSnap.VerifyResponses(raw, raw); res.State != completeness.Verified || att == nil {
		t.Fatalf("private snapshot VerifyResponses failed: state=%s reason=%q", res.State, res.Reason)
	}
}

func TestCheckMovedArchiveCleanAndWAL(t *testing.T) {
	for _, mode := range []string{"clean", "wal"} {
		t.Run(mode, func(t *testing.T) {
			store := t.TempDir()
			id := "10000000-0000-4000-8000-000000000304"
			raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"archive fixture"}}]}`)
			live := filepath.Join(store, "conversations", id+".db")
			archiveDir := filepath.Join(store, "archive")
			archived := filepath.Join(archiveDir, id+".db")
			if err := os.MkdirAll(archiveDir, 0o700); err != nil {
				t.Fatal(err)
			}

			db := testfixture.Source(t, live, raw)
			if mode == "wal" {
				testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
				testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
				testfixture.Exec(t, db, "PRAGMA application_id=1")
			} else {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}

			snap, err := completeness.ReadSyncSnapshot(t.Context(), live)
			if err != nil {
				t.Fatalf("ReadSyncSnapshot: %v", err)
			}
			att, res := snap.VerifyResponses(raw, raw)
			if res.State != completeness.Verified || att == nil {
				t.Fatalf("VerifyResponses: state=%s reason=%q", res.State, res.Reason)
			}

			if mode == "wal" {
				testfixture.FreezeForMove(t, db, live)
			}
			origInfo, err := storepath.Identity(live)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(live, archived); err != nil {
				t.Fatal(err)
			}
			if mode == "wal" {
				if err := os.Rename(live+"-wal", archived+"-wal"); err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(live + "-shm")
				_ = db.Close()
			}

			before := testfixture.SnapshotTree(t, archiveDir)
			if err := completeness.CheckMovedArchive(t.Context(), live, origInfo, raw, att); err != nil {
				t.Fatalf("CheckMovedArchive(%s) failed: %v", mode, err)
			}
			after := testfixture.SnapshotTree(t, archiveDir)
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("CheckMovedArchive(%s) modified archive dir:\nbefore=%+v\nafter=%+v", mode, before, after)
			}

			tampered := bytes.ReplaceAll(raw, []byte("archive fixture"), []byte("tampered archive"))
			if err := completeness.CheckMovedArchive(t.Context(), live, origInfo, tampered, att); err == nil {
				t.Fatalf("CheckMovedArchive(%s) accepted tampered presentation", mode)
			}

			// Reoccupying the live path must fail closed.
			if err := os.WriteFile(live, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := completeness.CheckMovedArchive(t.Context(), live, origInfo, raw, att); err == nil {
				t.Fatalf("CheckMovedArchive(%s) accepted reused live path", mode)
			}
		})
	}
}

func TestDBShadowsPB(t *testing.T) {
	store := t.TempDir()
	id := "10000000-0000-4000-8000-000000000305"
	dbRaw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"from db"}}]}`)
	pbRaw := []byte(`{"cascadeId":"10000000-0000-4000-8000-000000000399","metadata":{}}`)

	dbPath := filepath.Join(store, "conversations", id+".db")
	pbPath := filepath.Join(store, "conversations", id+".pb")
	db := testfixture.Source(t, dbPath, dbRaw)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	testfixture.LegacySourceDeterministic(t, pbPath, pbRaw, testfixture.FixedTestNonce)

	sessions, err := discovery.ListSessions(store)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected 1 shadowed session, got %d: %+v", len(sessions), sessions)
	}
	if sessions[0].PBPath != dbPath {
		t.Fatalf("expected .db %q to shadow .pb %q, got %q", dbPath, pbPath, sessions[0].PBPath)
	}
	if _, err := completeness.ReadSyncSnapshot(t.Context(), pbPath); err == nil {
		t.Fatalf("expected ReadSyncSnapshot on shadowed .pb to fail")
	}
}

func TestOversizedExecutorVerifiedTranscriptV1(t *testing.T) {
	dir := t.TempDir()
	id := "10000000-0000-4000-8000-000000000306"
	raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z"},"userInput":{"userResponse":"transcript only"}}]}`)
	dbPath := filepath.Join(dir, id+".db")

	db := testfixture.Source(t, dbPath, raw)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Strict full-source read must still refuse >64 MiB executor metadata.
	if _, err := completeness.ReadSnapshot(t.Context(), dbPath); err == nil {
		t.Fatal("ReadSnapshot unexpectedly accepted >64 MiB executor metadata")
	}

	snap, err := completeness.ReadSyncSnapshot(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("ReadSyncSnapshot failed: %v", err)
	}
	if snap.OmittedExecutors != 1 {
		t.Fatalf("OmittedExecutors = %d, want 1", snap.OmittedExecutors)
	}
	wantSuffix := "/" + completeness.TranscriptRepresentation
	if !strings.HasSuffix(snap.Profile, wantSuffix) {
		t.Fatalf("Profile = %q, want suffix %q", snap.Profile, wantSuffix)
	}

	att, res := snap.VerifyResponses(raw, raw)
	if res.State != completeness.Verified || att == nil {
		t.Fatalf("VerifyResponses failed: state=%s reason=%q", res.State, res.Reason)
	}
	if att.OmittedExecutors != 1 || att.Representation != completeness.TranscriptRepresentation || res.Reason != completeness.TranscriptReason {
		t.Fatalf("unexpected transcript attestation: att=%+v res=%+v", att, res)
	}

	offline, err := snap.OfflineJSON()
	if err != nil {
		t.Fatalf("OfflineJSON failed: %v", err)
	}
	var doc struct {
		AgyReader struct {
			Offline struct {
				Profile                string `json:"profile"`
				OmittedExecutorRecords int    `json:"omittedExecutorRecords"`
			} `json:"offline"`
		} `json:"agyReader"`
	}
	if err := json.Unmarshal(offline, &doc); err != nil {
		t.Fatalf("parse OfflineJSON: %v", err)
	}
	if doc.AgyReader.Offline.OmittedExecutorRecords != 1 {
		t.Fatalf("omittedExecutorRecords = %d, want 1", doc.AgyReader.Offline.OmittedExecutorRecords)
	}
	if !strings.HasSuffix(doc.AgyReader.Offline.Profile, wantSuffix) {
		t.Fatalf("offline profile = %q, want suffix %q", doc.AgyReader.Offline.Profile, wantSuffix)
	}
}
