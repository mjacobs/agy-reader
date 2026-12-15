package cli

import (
	"fmt"
	"os"
	"testing"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// TestRelativeHome covers the layouts that earlier attempts at one rule for
// relative paths got wrong. Each names its issue or review finding.
func TestRelativeHome(t *testing.T) {
	t.Run("HOME=.. with a linked .gemini (agy-reader#v3zs)", func(t *testing.T) {
		p := newStorePaths(t)
		p.store("srv/gemini/antigravity", ideStoreID)
		p.link("antigravity", "srv/gemini/antigravity-cli")
		p.mkdir("home/work")
		p.link(p.at("srv/gemini"), "home/.gemini")
		daemon := p.ideDaemon("home")
		t.Chdir(p.at("home/work"))
		t.Setenv("HOME", "..")
		checkStore(t, "../.gemini/antigravity-cli", ideStoreID, discovery.SurfaceIDE, daemon)
	})
	t.Run("HOME=.. from a linked working directory (agy-reader#4ng2)", func(t *testing.T) {
		p := newStorePaths(t)
		p.store("real/.gemini/antigravity", ideStoreID)
		p.link("antigravity", "real/.gemini/antigravity-cli")
		p.mkdir("real/work")
		p.link(p.at("real/work"), "launch/work")
		daemon := p.ideDaemon("real")
		t.Chdir(p.at("launch/work"))
		t.Setenv("HOME", "..")
		checkStore(t, "../.gemini/antigravity-cli", ideStoreID, discovery.SurfaceIDE, daemon)
	})
	t.Run("a link before .. in HOME (agy-reader#txa0x)", func(t *testing.T) {
		p := newStorePaths(t)
		p.store("profile/.gemini/antigravity", ideStoreID)
		p.mkdir("profile/child", "work")
		p.link(p.at("profile/child"), "work/home-link")
		daemon := p.ideDaemon("profile")
		t.Chdir(p.at("work"))
		t.Setenv("HOME", "home-link/..")
		checkStore(t, p.at("profile/.gemini/antigravity"), ideStoreID, discovery.SurfaceIDE, daemon)

		// A run with no --root finds the same store.
		roots, err := ResolveRoots(nil)
		if err != nil || len(roots) != 1 {
			t.Fatalf("ResolveRoots(nil) = %q, %v; want the IDE store in profile", roots, err)
		}
		got, err := os.Stat(roots[0])
		want, wantErr := os.Stat(p.at("profile/.gemini/antigravity"))
		if err != nil || wantErr != nil || !os.SameFile(got, want) {
			t.Errorf("ResolveRoots(nil) = %q, want the IDE store in profile", roots)
		}
	})
	t.Run("a CLI store beside the spelling in $PWD (verifier own-1)", func(t *testing.T) {
		// Read from $PWD, HOME=.. would be launch, whose default IDE entry
		// links to the CLI store.
		p := newStorePaths(t)
		p.store("real/.gemini/antigravity-cli", otherStoreID)
		p.mkdir("real/work")
		p.link(p.at("real/work"), "launch/work")
		p.link(p.at("real/.gemini/antigravity-cli"), "launch/.gemini/antigravity")
		p.ideDaemon("real")
		t.Chdir(p.at("launch/work"))
		t.Setenv("HOME", "..")
		checkStore(t, p.at("launch/.gemini/antigravity"), otherStoreID, discovery.SurfaceCLI, "")
		checkStore(t, "../.gemini/antigravity-cli", otherStoreID, discovery.SurfaceCLI, "")
	})
	t.Run("a T3 Code --root from a linked working directory (rv-c5at.1)", func(t *testing.T) {
		// Read from $PWD, --root ../store would be launch/store, a link to the
		// IDE store.
		p := newStorePaths(t)
		p.store("real/.gemini/antigravity", ideStoreID)
		p.store("real/store", t3StoreID)
		p.mkdir("real/work")
		p.link(p.at("real/work"), "launch/work")
		p.link(p.at("real/.gemini/antigravity"), "launch/store")
		p.ideDaemon("real")
		daemon := p.t3Daemon("real/store")
		t.Chdir(p.at("launch/work"))
		for _, home := range []string{"..", p.at("real")} {
			t.Setenv("HOME", home)
			checkStore(t, "../store", t3StoreID, discovery.SurfaceCLI, daemon)
		}
	})
}

// TestRootInsideMovedStore pins a result of the rule: from inside a moved IDE
// store, --root . is the store by its new place. The process cannot tell which
// link it was entered through, and $PWD is not asked.
func TestRootInsideMovedStore(t *testing.T) {
	p := newStorePaths(t)
	p.store("srv/store", ideStoreID)
	p.link(p.at("srv/store"), "home/.gemini/antigravity")
	t.Setenv("HOME", p.at("home"))
	for _, dir := range []string{"srv/store", "home/.gemini/antigravity"} {
		t.Chdir(p.at(dir))
		checkStoreOpened(t, ".", ideStoreID, discovery.SurfaceCLI)
		checkStoreOpened(t, p.at("home/.gemini/antigravity"), ideStoreID, discovery.SurfaceIDE)
	}
}

// TestStorePathForms varies how HOME, --root and the working directory are
// spelled. Every spelling below opens real/home, or a store in real, so the
// conversation listed and the surface, which selects the daemon, must not change. Where a path
// read as text, or read from $PWD, names another folder, that folder exists and
// presents the wrong store.
func TestStorePathForms(t *testing.T) {
	p := newStorePaths(t)
	p.store("real/home/.gemini/antigravity", ideStoreID)
	p.link("antigravity", "real/home/.gemini/antigravity-cli")
	p.mkdir("real/home/.gemini/antigravity/live", "real/home/other", "real/home/work/sub")
	p.link("live", "real/home/.gemini/antigravity/inner")
	p.store("real/t3", t3StoreID)
	// From work, jump/.. is real/home and tjump/.. is the T3 Code store. As
	// text, both are work.
	p.link("../other", "real/home/work/jump")
	p.link("../../t3/conversations", "real/home/work/tjump")
	// The working directory through a link, and through a link and then "..".
	p.link(p.at("real/home/work"), "launch/work")
	p.link(p.at("real/home/work/sub"), "launch/sub")
	p.link(p.at("real/home"), "launch/home")
	// The wrong stores: each default IDE path here is the T3 Code store, and
	// each T3 Code path is the IDE store.
	for _, dir := range []string{"launch", "real/home/work"} {
		p.link(p.at("real/t3"), dir+"/.gemini/antigravity")
		p.link(p.at("real/t3"), dir+"/.gemini/antigravity-cli")
	}
	p.link(p.at("real/home/.gemini/antigravity"), "t3")
	p.link(p.at("real/home/.gemini/antigravity"), "launch/t3")

	homes := []string{
		p.at("real/home"),
		p.at("launch/home"),
		p.at("launch/work/.."),
		"..",
		"../work/..",
		"jump/..",
		"./sub/../..",
	}
	ideRoots := []string{
		p.at("real/home/.gemini/antigravity"),
		p.at("real/home/.gemini/antigravity-cli"),
		p.at("launch/home/.gemini/antigravity"),
		p.at("launch/work/../.gemini/antigravity"),
		p.at("real/home/.gemini/antigravity/inner/.."),
		"../.gemini/antigravity",
		"../.gemini/antigravity-cli/",
		"../.gemini/antigravity/inner/..",
		"jump/../.gemini/antigravity",
		"sub/../../.gemini/antigravity-cli",
	}
	t3Roots := []string{
		p.at("real/t3"),
		p.at("launch/work/../../t3"),
		"../../t3",
		"tjump/..",
		"jump/../../t3",
		"../work/../../t3",
	}
	for _, dir := range []string{"real/home/work", "launch/work", "launch/sub/.."} {
		for _, home := range homes {
			t.Run(fmt.Sprintf("from %s with HOME=%s", dir, home), func(t *testing.T) {
				t.Chdir(p.at(dir))
				t.Setenv("HOME", home)
				for _, root := range ideRoots {
					checkStoreOpened(t, root, ideStoreID, discovery.SurfaceIDE)
				}
				for _, root := range t3Roots {
					checkStoreOpened(t, root, t3StoreID, discovery.SurfaceCLI)
				}
			})
		}
	}
}
