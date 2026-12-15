package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// storePathLayout is one kind of default IDE store for the kernel comparison.
type storePathLayout struct {
	name string
	// target is the link at ~/.gemini/antigravity, or "" for a real folder.
	// A leading "/" stands for the sandbox.
	target string
	// store is where the IDE store really is, and marker a file in it.
	store, marker string
}

var storePathLayouts = []storePathLayout{
	{"in place", "", "real/home/.gemini/antigravity", ""},
	{"in place with the IDE marker", "", "real/home/.gemini/antigravity", "antigravity_state.pbtxt"},
	{"in place with a cli.log", "", "real/home/.gemini/antigravity", "cli.log"},
	{"moved", "/moved/store", "moved/store", ""},
	{"moved, relative link", "../../../moved/store", "moved/store", ""},
	{"moved, same folder name", "/moved/antigravity", "moved/antigravity", ""},
	{"moved with the IDE marker", "/moved/antigravity", "moved/antigravity", "antigravity_state.pbtxt"},
}

// storePathCase is one way to start agy-reader. The process is in dir, with HOME
// and PWD set, when a case is visited. Root is the value of --root.
type storePathCase struct {
	layout               storePathLayout
	dir, pwd, home, root string
}

func (c storePathCase) String() string {
	return fmt.Sprintf("%s: cd %s; PWD=%s HOME=%s --root %s", c.layout.name, c.dir, c.pwd, c.home, c.root)
}

// visitStorePaths lays out each kind of store and visits every combination of
// working directory, $PWD, HOME and --root. It does not say what is right.
// Wrong stores sit where a path read as text, or from $PWD, would land.
func visitStorePaths(t *testing.T, visit func(p storePaths, c storePathCase)) {
	for _, layout := range storePathLayouts {
		p := newStorePaths(t)
		p.store(layout.store, ideStoreID)
		p.mkdir(layout.store+"/live", "real/home/work/sub", "real/home/other", "real/home/.config")
		if layout.target != "" {
			target := layout.target
			if rest, ok := strings.CutPrefix(target, "/"); ok {
				target = p.at(rest)
			}
			p.link(target, "real/home/.gemini/antigravity")
		}
		if layout.marker != "" {
			if err := os.WriteFile(p.at(layout.store+"/"+layout.marker), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p.link("live", layout.store+"/inner")
		p.link(p.at(layout.store+"/live"), layout.store+"/alink")
		p.store("real/t3", t3StoreID)
		p.store("real/home/.gemini/antigravity-cli", otherStoreID)
		p.link("../other", "real/home/work/jump")
		p.link(p.at("real/t3/conversations"), "real/home/work/tjump")
		p.link(p.at("real/home"), "launch/home")
		p.link(p.at("real/home/work"), "launch/work")
		p.link(p.at("real/home/work/sub"), "launch/sub")
		if err := os.WriteFile(p.at("real/file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		p.link(p.at("real/file"), "real/home/work/filelink")
		for _, dir := range []string{"launch", "real/home/work"} {
			p.link(p.at("real/t3"), dir+"/.gemini/antigravity")
			p.link(p.at("real/t3"), dir+"/.gemini/antigravity-cli")
			p.link(p.at(layout.store), dir+"/t3")
		}

		homes := []string{
			p.at("real/home"), p.at("launch/home"), p.at("launch/work/.."),
			"..", "jump/..", "./sub/../..", "filelink/..", "missing/..",
		}
		var roots []string
		for _, home := range []string{
			p.at("real/home"), p.at("launch/home"), p.at("launch/work/.."),
			"..", "jump/..", "sub/../..", "filelink/..", "missing/../..",
		} {
			for _, path := range []string{
				".gemini/antigravity", ".gemini/antigravity/", ".gemini/antigravity/../antigravity",
				".gemini/antigravity/inner/..", ".gemini/antigravity/alink/..", ".gemini/antigravity/conversations/..",
				".gemini/antigravity/alink/../../antigravity", ".gemini/antigravity/../store",
				".gemini/antigravity/missing/..", ".gemini/antigravity-cli", "../t3",
			} {
				roots = append(roots, home+"/"+path)
			}
		}
		roots = append(roots, ".", "..", "../antigravity", "./live/..", "alink/..", "filelink/..", "tjump/..",
			p.at("real/t3"), p.at(layout.store), p.at(layout.store+"/alink/.."), p.at("real/file/../t3"))

		t.Chdir(p.base)
		for _, dir := range []string{
			"real/home/work", "launch/work", "launch/sub/..", "real/home/.gemini/antigravity", layout.store,
		} {
			if err := os.Chdir(p.at(dir)); err != nil {
				t.Fatal(err)
			}
			physical, err := filepath.EvalSymlinks(p.at(dir))
			if err != nil {
				t.Fatal(err)
			}
			for _, pwd := range []string{p.at(dir), physical} {
				t.Setenv("PWD", pwd)
				for _, home := range homes {
					t.Setenv("HOME", home)
					for _, root := range roots {
						visit(p, storePathCase{layout, dir, pwd, home, root})
					}
				}
				if pwd == physical {
					break
				}
			}
		}
	}
}

func sameOpenFolder(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && ai.IsDir() && os.SameFile(ai, bi)
}

// TestStorePathsMatchTheKernel compares how agy-reader reads --root and HOME with
// what the operating system opens at the values as given, by device and inode.
// The store must be the same folder, and where the system opens nothing,
// agy-reader must not open a folder either. The surface follows from the store
// and from the default path.
func TestStorePathsMatchTheKernel(t *testing.T) {
	cases, unopenable, moved := 0, 0, 0
	failed := 0
	visitStorePaths(t, func(p storePaths, c storePathCase) {
		fail := func(format string, args ...any) {
			t.Helper()
			if failed++; failed <= 20 {
				t.Errorf("%s: %s", c, fmt.Sprintf(format, args...))
			}
		}
		cases++
		roots, err := ResolveRoots([]string{c.root})
		if err != nil || len(roots) != 1 {
			fail("ResolveRoots = %q, %v", roots, err)
			return
		}
		root := roots[0]
		defaultPath := c.home + "/" + discovery.DefaultIDERootSubpath

		// Every default root that opens is a default path of HOME as given.
		defaults, err := discovery.DefaultStoreRoots()
		if err != nil {
			fail("DefaultStoreRoots: %v", err)
		}
		found := false
		for _, r := range defaults {
			if _, err := os.Stat(r); err == nil && !sameOpenFolder(r, defaultPath) && !sameOpenFolder(r, c.home+"/"+discovery.DefaultRootSubpath) {
				fail("default root %s is not under HOME", r)
			}
			found = found || sameOpenFolder(r, defaultPath)
		}
		if _, err := os.Stat(defaultPath); (err == nil) != found {
			fail("default roots %q; the IDE store opens: %v", defaults, err)
		}

		if _, err := os.Stat(c.root); err != nil {
			unopenable++
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				fail("does not open, but agy-reader opens %s", root)
			}
			return
		}
		if !sameOpenFolder(c.root, root) {
			fail("agy-reader opens another folder, %s", root)
			return
		}
		want := discovery.SurfaceCLI
		isIDE := sameOpenFolder(root, p.at(c.layout.store))
		switch {
		case isIDE && c.layout.marker == "cli.log":
		case isIDE && c.layout.marker != "":
			want = discovery.SurfaceIDE
		case !sameOpenFolder(c.root, defaultPath):
		case c.layout.target == "":
			want = discovery.SurfaceIDE
		default:
			// A moved store with no marker is the IDE's by the name
			// ~/.gemini/antigravity. The root has that name when its text does
			// and the text opens the store.
			text := filepath.Clean(c.root)
			named := filepath.Base(text) == "antigravity" && sameOpenFolder(filepath.Dir(text), c.home+"/.gemini")
			switch {
			case named && sameOpenFolder(text, c.root):
				want = discovery.SurfaceIDE
			case c.root == "." || c.root == p.at(c.layout.store):
				// The store by its new place.
			default:
				return // reached by neither name alone
			}
			moved++
		}
		if got := discovery.DetectSurface(root); got != want {
			fail("%s is %q, want %q", root, got, want)
		}
	})
	if failed > 20 {
		t.Errorf("%d failures in all", failed)
	}
	if unopenable < cases/20 || moved < cases/50 {
		t.Errorf("%d cases, %d that do not open, %d of a moved store: the table no longer covers these", cases, unopenable, moved)
	}
	t.Logf("%d cases, %d that do not open, %d of a moved store with no marker", cases, unopenable, moved)
}
