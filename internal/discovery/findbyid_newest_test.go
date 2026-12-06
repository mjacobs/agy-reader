package discovery_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// A daemon resolves an id under conversations/, so FindByID keeps that copy
// even when a restored implicit/ copy of the same id is newer.
func TestFindByIDPrefersConversationsOverNewerImplicit(t *testing.T) {
	root := t.TempDir()
	const id = "duplicate-id"
	conv := filepath.Join(root, "conversations", id+".pb")
	imp := filepath.Join(root, "implicit", id+".pb")
	mtime := time.Unix(1700000000, 0)
	writeFile(t, conv, "older", mtime)
	writeFile(t, imp, "newer", mtime.Add(time.Hour))

	got, found, err := discovery.FindByID(root, id)
	if err != nil || !found {
		t.Fatalf("FindByID(%q) returned found=%v, err=%v", id, found, err)
	}
	if got.PBPath != conv {
		t.Errorf("FindByID(%q) returned %q, want %q", id, got.PBPath, conv)
	}
}

func TestExactMatchesByIDNewestFirst(t *testing.T) {
	const id = "duplicate-id"
	base := time.Unix(1700000000, 0)
	cases := []struct {
		name            string
		convAt, impAt   time.Time
		wantImplicitFst bool
	}{
		{"implicit newer", base, base.Add(time.Hour), true},
		{"tie keeps conversations first", base, base, false},
		{"conversations newer", base.Add(time.Hour), base, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			conv := filepath.Join(root, "conversations", id+".pb")
			imp := filepath.Join(root, "implicit", id+".pb")
			writeFile(t, conv, "c", tc.convAt)
			writeFile(t, imp, "i", tc.impAt)
			writeFile(t, filepath.Join(root, "implicit", "other.pb"), "o", base.Add(2*time.Hour))

			got, err := discovery.ExactMatchesByID(root, id+".pb")
			if err != nil {
				t.Fatal(err)
			}
			want := []string{conv, imp}
			if tc.wantImplicitFst {
				want = []string{imp, conv}
			}
			if len(got) != 2 || got[0].PBPath != want[0] || got[1].PBPath != want[1] {
				t.Fatalf("ExactMatchesByID = %v, want %v", paths(got), want)
			}
		})
	}
}

func TestExactMatchesByIDKeepsConversationsWhenImplicitUnreadable(t *testing.T) {
	root := t.TempDir()
	const id = "duplicate-id"
	conv := filepath.Join(root, "conversations", id+".pb")
	writeFile(t, conv, "c", time.Unix(1700000000, 0))
	impDir := filepath.Join(root, "implicit")
	writeFile(t, filepath.Join(impDir, id+".pb"), "i", time.Unix(1700003600, 0))
	if err := os.Chmod(impDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(impDir, 0o755) })
	if _, err := os.ReadDir(impDir); err == nil {
		t.Skip("the current account can read a mode-000 directory")
	}

	got, err := discovery.ExactMatchesByID(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PBPath != conv {
		t.Fatalf("ExactMatchesByID = %v, want [%s]", paths(got), conv)
	}
}

func paths(ss []discovery.Session) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.PBPath
	}
	return out
}
