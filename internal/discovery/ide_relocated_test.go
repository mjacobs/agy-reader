package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ideLayout is one home directory for a DetectSurface walk case. Each case
// creates the default IDE entry (ide, .gemini/antigravity) and CLI entry (cli,
// .gemini/antigravity-cli) it needs; ext is a directory outside .gemini.
type ideLayout struct {
	t                      *testing.T
	home, gemini, ide, cli string
	ext                    string
	sep                    string
	// foldsCase is true when home and ext are on a case-insensitive volume,
	// real or simulated, where a name differing only in case opens the
	// existing entry.
	foldsCase bool
	// simulateFold makes mkdir and link create entries as a case-insensitive
	// volume would, so a case-sensitive host reproduces such a volume.
	simulateFold bool
}

// create returns where path is created: on a simulated case-insensitive
// volume, an existing entry whose name differs only in case.
func (l ideLayout) create(path string) string {
	if !l.simulateFold {
		return path
	}
	return foldCase(path, l.home, l.ext)
}

func (l ideLayout) mkdir(path string) string {
	l.t.Helper()
	if err := os.MkdirAll(l.create(path), 0o755); err != nil {
		l.t.Fatal(err)
	}
	return path
}

func (l ideLayout) link(target, path string) string {
	l.t.Helper()
	if err := os.MkdirAll(l.create(filepath.Dir(path)), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.Symlink(target, l.create(path)); err != nil {
		l.t.Skipf("directory symlinks unavailable: %v", err)
	}
	return path
}

// caseSibling makes path, whose name differs only in case from an existing
// entry of its directory, a directory of its own. A case-sensitive volume
// holds both entries; on a case-insensitive one the name opens the existing
// entry, so there path is presented to the walk as a separate directory
// created under another name (agy-reader#kd3h).
func (l ideLayout) caseSibling(path string) string {
	l.t.Helper()
	if !l.foldsCase {
		return l.mkdir(path)
	}
	twin := l.mkdir(filepath.Join(l.ext, "case-sibling-"+filepath.Base(path)))
	presentPath(l.t, path, twin)
	return path
}

// relocate makes the default IDE entry an absolute link to a real store
// outside .gemini and returns that store.
func (l ideLayout) relocate() string {
	store := l.mkdir(filepath.Join(l.ext, "antigravity"))
	l.link(store, l.ide)
	return store
}

// TestDetectSurfaceIDEStoreLinkWalk checks every spelling that has reached the
// default IDE store through links (agy-reader#g2nk, #6ej4, #az0y, #tzjc and
// review finding rv-j7d4.1), and the layouts that must stay CLI stores.
func TestDetectSurfaceIDEStoreLinkWalk(t *testing.T) {
	for _, tc := range []struct {
		name string
		// caseFold presents the home and ext trees as a case-insensitive
		// volume (such as macOS APFS) would.
		caseFold bool
		root     func(l ideLayout) string
		want     Surface
	}{
		// agy-reader#g2nk: a CLI alias to a relocated IDE store.
		{"g2nk relative", false, func(l ideLayout) string {
			l.relocate()
			return l.link("antigravity", l.cli)
		}, SurfaceIDE},
		{"g2nk relative with trailing slash", false, func(l ideLayout) string {
			l.relocate()
			return l.link("antigravity"+l.sep, l.cli)
		}, SurfaceIDE},
		{"g2nk absolute with trailing slash", false, func(l ideLayout) string {
			l.relocate()
			return l.link(l.ide+l.sep, l.cli)
		}, SurfaceIDE},
		{"g2nk relative ending in dot", false, func(l ideLayout) string {
			l.relocate()
			return l.link("antigravity"+l.sep+".", l.cli)
		}, SurfaceIDE},
		{"g2nk absolute ending in dot", false, func(l ideLayout) string {
			l.relocate()
			return l.link(l.ide+l.sep+".", l.cli)
		}, SurfaceIDE},
		// A ".." in a link target is resolved physically: here it leaves the
		// linked folder for the directory that holds the link's target, not
		// for .gemini, so the store is not the default IDE location even
		// though the target's spelling cleans to it.
		{"g2nk dot-dot through a link is not the IDE store", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.ext, "antigravity"))
			l.link(l.mkdir(filepath.Join(l.ext, "active")), filepath.Join(l.gemini, "active"))
			return l.link(strings.Join([]string{"active", "..", "antigravity", "."}, l.sep), l.cli)
		}, SurfaceCLI},

		// agy-reader#6ej4: the link enters the relocated store through the
		// default entry, visits a subfolder and returns with "..".
		{"6ej4 subfolder and back", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.relocate(), "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceIDE},
		// rv-j7d4.1: the link enters the relocated store, goes up to the
		// directory that holds it and comes back by the store's own name.
		{"rv-j7d4.1 up to the store's parent and back", false, func(l ideLayout) string {
			l.relocate()
			return l.link(strings.Join([]string{"antigravity", "..", "antigravity", "."}, l.sep), l.cli)
		}, SurfaceIDE},

		// agy-reader#d6nc: the link enters the relocated store through the
		// default entry, follows a link inside the store and returns with
		// "..". A link whose target is relative continues from where the link
		// is, as the real folder it names would; one whose target is absolute
		// restarts at the root of the filesystem.
		{"d6nc conversations linked to a folder of the store", false, func(l ideLayout) string {
			store := l.relocate()
			l.mkdir(filepath.Join(store, "live"))
			l.link("live", filepath.Join(store, "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceIDE},
		{"d6nc conversations linked through two links", false, func(l ideLayout) string {
			store := l.relocate()
			l.mkdir(filepath.Join(store, "live"))
			l.link("live", filepath.Join(store, "mid"))
			l.link("mid", filepath.Join(store, "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceIDE},
		{"d6nc relative link inside the relocated store back to it", false, func(l ideLayout) string {
			store := l.relocate()
			l.link("..", filepath.Join(store, "conversations", "back"))
			return l.link(strings.Join([]string{"antigravity", "conversations", "back"}, l.sep), l.cli)
		}, SurfaceIDE},
		{"d6nc relative link in the store to the CLI store by its own name", false, func(l ideLayout) string {
			l.mkdir(l.cli)
			l.link("antigravity-cli", l.ide)
			l.link(strings.Join([]string{"..", "antigravity-cli"}, l.sep), filepath.Join(l.cli, "out"))
			return l.link(filepath.Join(l.ide, "out"), filepath.Join(l.ext, "root"))
		}, SurfaceCLI},

		// agy-reader#ygvp: the entry links to a folder beside it, and a link
		// inside the store leaves with ".." and names that folder again.
		{"ygvp conversations linked back through .gemini", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.gemini, "moved", "live"))
			l.link("moved", l.ide)
			l.link(strings.Join([]string{"..", "moved", "live"}, l.sep), filepath.Join(l.gemini, "moved", "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceIDE},
		{"ygvp same folder by its own name, not through the entry", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.gemini, "moved", "live"))
			l.link("moved", l.ide)
			return l.link("moved", l.cli)
		}, SurfaceCLI},
		{"ygvp link out of the store to another folder of .gemini", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.gemini, "moved", "live"))
			l.mkdir(filepath.Join(l.gemini, "other", "live"))
			l.link("moved", l.ide)
			l.link(strings.Join([]string{"..", "other", "live"}, l.sep), filepath.Join(l.gemini, "moved", "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceCLI},

		// agy-reader#0rda: each lookup has its own budget of links. The entry
		// resolves through 20 links and the CLI alias through 21 (itself and
		// the 20), which the operating system opens; their sum is not one
		// lookup's.
		{"0rda alias to an entry behind a chain of 20 links", false, func(l ideLayout) string {
			store := l.mkdir(filepath.Join(l.ext, "antigravity"))
			const hops = 19
			target := store
			for i := hops; i >= 1; i-- {
				target = l.link(target, filepath.Join(l.gemini, fmt.Sprintf("hop%02d", i)))
				target = filepath.Base(target)
			}
			l.link(target, l.ide)
			return l.link("antigravity", l.cli)
		}, SurfaceIDE},

		// agy-reader#az0y: different capitalization on a case-insensitive
		// volume names the same entry.
		{"az0y capitalized link to the IDE store", true, func(l ideLayout) string {
			l.mkdir(l.ide)
			return l.link("Antigravity", l.cli)
		}, SurfaceIDE},
		{"az0y capitalized link to a relocated IDE store", true, func(l ideLayout) string {
			l.relocate()
			return l.link("Antigravity", l.cli)
		}, SurfaceIDE},
		{"az0y capitalized .gemini in an absolute link", true, func(l ideLayout) string {
			l.relocate()
			return l.link(filepath.Join(l.home, ".GEMINI", "antigravity"), l.cli)
		}, SurfaceIDE},
		// On a case-sensitive volume a differently capitalized name is
		// another directory. caseSibling presents one on every volume.
		{"capitalized name of another directory", false, func(l ideLayout) string {
			l.relocate()
			l.caseSibling(filepath.Join(l.gemini, "Antigravity"))
			return l.link("Antigravity", l.cli)
		}, SurfaceCLI},

		// agy-reader#tzjc: a T3 Code store moved to the default IDE directory
		// with a link left at its original path. The walk classifies it as
		// the default IDE store, as main did; whether such a root should be
		// left to T3 Code discovery is an open decision in that issue.
		{"tzjc T3 Code store moved to the IDE directory (unchanged)", false, func(l ideLayout) string {
			l.mkdir(l.ide)
			return l.link(l.ide, filepath.Join(l.home, ".t3", "userdata", "providers", "antigravity", "instance", "antigravity-acp"))
		}, SurfaceIDE},

		// Layouts main already classified, which the walk must keep.
		{"v4rw CLI alias to the real IDE store", false, func(l ideLayout) string {
			l.mkdir(l.ide)
			return l.link("antigravity", l.cli)
		}, SurfaceIDE},
		{"missing default IDE path by its literal spelling", false, func(l ideLayout) string {
			return l.ide
		}, SurfaceIDE},
		{"physical spelling of the IDE store behind a linked .gemini", false, func(l ideLayout) string {
			moved := l.mkdir(filepath.Join(l.ext, "gemini"))
			l.mkdir(filepath.Join(moved, "antigravity"))
			if err := os.Remove(l.gemini); err != nil {
				l.t.Fatal(err)
			}
			l.link(moved, l.gemini)
			return filepath.Join(moved, "antigravity")
		}, SurfaceIDE},
		{"subfolder and back in a real IDE store", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.ide, "conversations"))
			return l.link(strings.Join([]string{"antigravity", "conversations", ".."}, l.sep), l.cli)
		}, SurfaceIDE},
		{"CLI store behind a linked IDE path", false, func(l ideLayout) string {
			l.mkdir(l.cli)
			l.link("antigravity-cli", l.ide)
			return l.cli
		}, SurfaceCLI},
		{"CLI store reached through the IDE entry and back by its own name", false, func(l ideLayout) string {
			l.mkdir(l.cli)
			l.link("antigravity-cli", l.ide)
			return l.link(strings.Join([]string{l.ide, "..", "antigravity-cli"}, l.sep), filepath.Join(l.ext, "root"))
		}, SurfaceCLI},
		// agy-reader#g4en: the same walk names the entry, leaves it with "..",
		// names the CLI store by its own name and returns from a subfolder of
		// that store. Naming the store by its own name does not make it the
		// IDE store, however the path then moves inside it; stateBack is for
		// a link that sits in the store.
		{"g4en CLI store by its own name, subfolder and back, after the entry", false, func(l ideLayout) string {
			l.mkdir(filepath.Join(l.cli, "conversations"))
			l.link("antigravity-cli", l.ide)
			return l.link(strings.Join([]string{"antigravity", "..", "antigravity-cli", "conversations", ".."}, l.sep), filepath.Join(l.gemini, "cli-alias"))
		}, SurfaceCLI},
		{"another link inside the relocated store back to it", false, func(l ideLayout) string {
			store := l.relocate()
			l.link(store, filepath.Join(store, "conversations", "back"))
			return l.link(strings.Join([]string{"antigravity", "conversations", "back"}, l.sep), l.cli)
		}, SurfaceCLI},
		{"link cycle", false, func(l ideLayout) string {
			l.link("antigravity-cli", l.ide)
			return l.link("antigravity", l.cli)
		}, SurfaceCLI},
		{"relocated store missing", false, func(l ideLayout) string {
			l.link(filepath.Join(l.ext, "gone"), l.ide)
			return l.link("antigravity", l.cli)
		}, SurfaceCLI},
	} {
		// Each case runs on the test's own temporary volume, and again as
		// the macOS test volume presents itself: case-insensitive (rv-qcva.4)
		// and reached through a link, as /var links to /private/var
		// (rv-qcva.5). Those are simulated on volumes that differ.
		for _, vol := range []struct {
			name             string
			linked, simulate bool
		}{
			{"native", false, false},
			{"temp dir through a link", true, false},
			{"simulated case-insensitive volume", false, true},
			{"simulated case-insensitive volume through a link", true, true},
		} {
			t.Run(tc.name+"/"+vol.name, func(t *testing.T) {
				base := t.TempDir()
				if vol.linked {
					physical := filepath.Join(t.TempDir(), "physical")
					if err := os.Mkdir(physical, 0o755); err != nil {
						t.Fatal(err)
					}
					base = filepath.Join(base, "link")
					if err := os.Symlink(physical, base); err != nil {
						t.Skipf("directory symlinks unavailable: %v", err)
					}
				}
				home, ext := filepath.Join(base, "home"), filepath.Join(base, "ext")
				for _, dir := range []string{home, ext} {
					if err := os.Mkdir(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
				gemini := filepath.Join(home, ".gemini")
				l := ideLayout{
					t:            t,
					home:         home,
					gemini:       gemini,
					ide:          filepath.Join(home, DefaultIDERootSubpath),
					cli:          filepath.Join(home, DefaultRootSubpath),
					ext:          ext,
					sep:          string(filepath.Separator),
					foldsCase:    vol.simulate || volumeFoldsCase(t, ext),
					simulateFold: vol.simulate,
				}
				l.mkdir(gemini)
				// The view is in place before the case builds its layout, so
				// any path the case presents itself (caseSibling) is resolved
				// before the view folds names.
				if tc.caseFold || vol.simulate {
					caseInsensitiveView(t, home, l.ext)
				}
				root := tc.root(l)
				if got := DetectSurface(root); got != tc.want {
					t.Errorf("DetectSurface(%q) = %q, want %q", root, got, tc.want)
				}
			})
		}
	}
}

// volumeFoldsCase reports whether dir is on a case-insensitive volume.
func volumeFoldsCase(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "case-probe")
	if err := os.WriteFile(probe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	_, err := os.Lstat(filepath.Join(dir, "CASE-PROBE"))
	return err == nil
}

// physicalSpellings returns dir and, when it differs, the spelling with its
// links resolved, which is the one the walk reaches.
func physicalSpellings(t *testing.T, dirs ...string) []string {
	t.Helper()
	out := append([]string(nil), dirs...)
	for _, dir := range dirs {
		phys, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		if phys != dir {
			out = append(out, phys)
		}
	}
	return out
}

// presentPath makes the walk open target for exactly the name in alias.
// Compare the parent by identity. On Windows, EvalSymlinks can expand a
// short directory name that the walk still sees in a link target.
func presentPath(t *testing.T, alias, target string) {
	t.Helper()
	parent, err := os.Stat(filepath.Dir(alias))
	if err != nil {
		t.Fatal(err)
	}
	present := func(p string) string {
		if filepath.Base(p) == filepath.Base(alias) {
			if dir, err := os.Stat(filepath.Dir(p)); err == nil && os.SameFile(parent, dir) {
				return target
			}
		}
		return p
	}
	lstat, stat, readlink := ideLstat, ideStat, ideReadlink
	ideLstat = func(p string) (os.FileInfo, error) { return lstat(present(p)) }
	ideStat = func(p string) (os.FileInfo, error) { return stat(present(p)) }
	ideReadlink = func(p string) (string, error) { return readlink(present(p)) }
	t.Cleanup(func() { ideLstat, ideStat, ideReadlink = lstat, stat, readlink })
}

// caseInsensitiveView makes the isDefaultIDELocation walk see the trees under
// dirs, by their own spelling or with their links resolved, as a
// case-insensitive volume shows them: a name that does not exist opens the
// entry whose name differs only in case. On such a volume the operating
// system gives the walk the same answers.
func caseInsensitiveView(t *testing.T, dirs ...string) {
	t.Helper()
	dirs = physicalSpellings(t, dirs...)
	fold := func(path string) string { return foldCase(path, dirs...) }
	lstat, stat, readlink := ideLstat, ideStat, ideReadlink
	ideLstat = func(p string) (os.FileInfo, error) { return lstat(fold(p)) }
	ideStat = func(p string) (os.FileInfo, error) { return stat(fold(p)) }
	ideReadlink = func(p string) (string, error) { return readlink(fold(p)) }
	t.Cleanup(func() { ideLstat, ideStat, ideReadlink = lstat, stat, readlink })
}

// foldCase returns path with each element under the first of dirs that holds
// it replaced, when it does not exist, by an entry of its directory whose name
// differs only in case.
func foldCase(path string, dirs ...string) string {
	for _, dir := range dirs {
		rel, err := filepath.Rel(dir, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out := dir
		for _, name := range strings.Split(rel, string(filepath.Separator)) {
			next := filepath.Join(out, name)
			if _, err := os.Lstat(next); err != nil {
				entries, _ := os.ReadDir(out)
				for _, e := range entries {
					if strings.EqualFold(e.Name(), name) {
						next = filepath.Join(out, e.Name())
						break
					}
				}
			}
			out = next
		}
		return out
	}
	return path
}
