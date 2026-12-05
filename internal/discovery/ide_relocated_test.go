package discovery_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

func TestDetectSurfaceCLIAliasForRelocatedIDEStore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target func(ide string) string
	}{
		{"relative", func(ide string) string { return filepath.Base(ide) }},
		{"relative with trailing slash", func(ide string) string { return filepath.Base(ide) + string(filepath.Separator) }},
		{"absolute with trailing slash", func(ide string) string { return ide + string(filepath.Separator) }},
		{"relative ending in dot", func(ide string) string {
			return filepath.Join(filepath.Base(ide), "x", "..") + string(filepath.Separator) + "."
		}},
		{"absolute ending in dot", func(ide string) string { return ide + string(filepath.Separator) + "." }},
	} {
		t.Run(tc.name, func(t *testing.T) { checkCLIAliasForRelocatedIDEStore(t, tc.target) })
	}
}

func checkCLIAliasForRelocatedIDEStore(t *testing.T, target func(ide string) string) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	ide := filepath.Join(home, discovery.DefaultIDERootSubpath)
	cli := filepath.Join(home, discovery.DefaultRootSubpath)
	if err := os.MkdirAll(filepath.Dir(ide), 0o755); err != nil {
		t.Fatal(err)
	}
	relocated := t.TempDir()
	if err := os.Symlink(relocated, ide); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if err := os.Symlink(target(ide), cli); err != nil {
		t.Fatal(err)
	}

	if got := discovery.DetectSurface(cli); got != discovery.SurfaceIDE {
		t.Errorf("DetectSurface(%q) = %q, want %q", cli, got, discovery.SurfaceIDE)
	}
}

// A ".." in a link target is resolved physically: here it leaves the linked
// folder for the directory that holds the link's target, not for .gemini, so
// the store is not the default IDE location even though the path's spelling
// cleans to it.
func TestDetectSurfaceDotDotThroughLinkIsNotTheIDEStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	gemini := filepath.Dir(filepath.Join(home, discovery.DefaultIDERootSubpath))
	if err := os.MkdirAll(gemini, 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	for _, dir := range []string{"active", filepath.Base(discovery.DefaultIDERootSubpath)} {
		if err := os.Mkdir(filepath.Join(work, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(work, "active"), filepath.Join(gemini, "active")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	cli := filepath.Join(home, discovery.DefaultRootSubpath)
	sep := string(filepath.Separator)
	target := "active" + sep + ".." + sep + filepath.Base(discovery.DefaultIDERootSubpath) + sep + "."
	if err := os.Symlink(target, cli); err != nil {
		t.Fatal(err)
	}

	if got := discovery.DetectSurface(cli); got != discovery.SurfaceCLI {
		t.Errorf("DetectSurface(%q) = %q, want %q", cli, got, discovery.SurfaceCLI)
	}
}
