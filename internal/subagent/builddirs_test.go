package subagent_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mjacobs/agy-reader/internal/subagent"
)

func writeStamped(t *testing.T, path, cascade, parent string) {
	t.Helper()
	meta := ""
	if parent != "" {
		meta = `"agyReader":{"parentCascadeId":"` + parent + `"},`
	}
	body := `{"cascadeId":"` + cascade + `",` + meta + `"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"x"}}]}`
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Within one directory, an unlinked backup of a child that sorts first does
// not hide the child's linked sidecar.
func TestBuildKeepsLinkedChildBesideUnlinkedBackup(t *testing.T) {
	dir := t.TempDir()
	writeStamped(t, filepath.Join(dir, rootID+".trajectory.json"), rootID, "")
	writeStamped(t, filepath.Join(dir, childID+".trajectory.json"), childID, rootID)
	writeStamped(t, filepath.Join(dir, "000-backup.trajectory.json"), childID, "")

	r, err := subagent.Build(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Children(rootID); len(got) != 1 || got[0].CascadeID != childID {
		t.Fatalf("Children(root) = %d children, want the linked child", len(got))
	}
}

// Across directories, a cascade's sidecar in an earlier directory wins over
// one in a later directory, parent link included.
func TestBuildDirsEarlierDirectoryWins(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	writeStamped(t, filepath.Join(first, childID+".trajectory.json"), childID, grandchildID)
	writeStamped(t, filepath.Join(second, childID+".trajectory.json"), childID, rootID)

	r, err := subagent.BuildDirs([]string{first, second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Children(rootID); len(got) != 0 {
		t.Fatalf("Children(root) = %d, want none: the later directory's link must not apply", len(got))
	}
	if got := r.Children(grandchildID); len(got) != 1 {
		t.Fatalf("Children(grandchild) = %d, want the first directory's child", len(got))
	}
}

// A stale parent link on an older copy of the parent does not apply when the
// earlier directory has the parent unlinked, so no cycle hides its child.
func TestBuildDirsStaleLaterLinkOnParentIsIgnored(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	writeStamped(t, filepath.Join(first, rootID+".trajectory.json"), rootID, "")
	writeStamped(t, filepath.Join(first, childID+".trajectory.json"), childID, rootID)
	writeStamped(t, filepath.Join(second, rootID+".trajectory.json"), rootID, childID)

	r, err := subagent.BuildDirs([]string{first, second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Children(rootID); len(got) != 1 || got[0].CascadeID != childID {
		t.Fatalf("Children(root) = %d, want the child", len(got))
	}
}

// A stale link on an ancestor known only to a later directory does not close
// a cycle that removes the earlier directory's child.
func TestBuildDirsLaterAncestorLinkDoesNotDropChild(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	writeStamped(t, filepath.Join(first, rootID+".trajectory.json"), rootID, unrelatedID)
	writeStamped(t, filepath.Join(first, childID+".trajectory.json"), childID, rootID)
	writeStamped(t, filepath.Join(second, unrelatedID+".trajectory.json"), unrelatedID, childID)

	r, err := subagent.BuildDirs([]string{first, second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Children(rootID); len(got) != 1 || got[0].CascadeID != childID {
		t.Fatalf("Children(root) = %d, want the child", len(got))
	}
}
