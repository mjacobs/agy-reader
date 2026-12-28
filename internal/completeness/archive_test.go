package completeness

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// The WAL can follow the database after Watch has inspected the live path
// but before it opens the log for its private copy.
func TestMovedArchiveLogFollowsDatabase(t *testing.T) {
	for _, change := range []string{"rename", "replace", "modify"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			live, archive := filepath.Join(dir, "live.db"), filepath.Join(dir, "archived.db")
			raw := []byte(syntheticRaw)
			db := testfixture.Source(t, live, raw)
			testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
			testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
			testfixture.Exec(t, db, "PRAGMA application_id=1")
			s, err := ReadSyncSnapshot(t.Context(), live)
			if err != nil {
				t.Fatal(err)
			}
			presentation := []byte(syntheticPresentation)
			att, result := s.VerifyResponses(raw, presentation)
			if result.State != Verified {
				t.Fatal(result)
			}
			testfixture.FreezeForMove(t, db, live)
			info, err := storepath.Identity(live)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(live, archive); err != nil {
				t.Fatal(err)
			}
			before, err := inspectArchive(live, archive, info)
			if err != nil || before.log == nil {
				t.Fatalf("expected the original WAL: %v", err)
			}
			moved := archive + "-wal"
			if err := os.Rename(live+"-wal", moved); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "replace":
				data, err := os.ReadFile(moved)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(moved, moved+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(moved, data, 0600); err != nil {
					t.Fatal(err)
				}
				stamp := before.log.ModTime()
				if err := os.Chtimes(moved, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			case "modify":
				stamp := before.log.ModTime().Add(time.Minute)
				if err := os.Chtimes(moved, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			err = before.verify(t.Context(), live, archive, presentation, att)
			if (err == nil) != (change == "rename") {
				t.Fatalf("unexpected verification result: %v", err)
			}
		})
	}
}
