package discovery

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// TestIDEWalkLinksPerLookup pins the budget of links one path lookup may
// follow (agy-reader#0rda). isDefaultIDELocation resolves two lookups, as the
// operating system treats each open: the default path (the directory that
// holds the default entry, then the entry) and the root. So a root that opens
// through 21 links is not refused because resolving the entry spent 20 first.
func TestIDEWalkLinksPerLookup(t *testing.T) {
	for _, tc := range []struct {
		name string
		// entry is the number of links the default entry opens the store
		// through (0: the entry is the store); alias is the number of links
		// the root takes to reach the entry. A root lookup follows alias plus
		// entry links.
		entry, alias int
		want         bool
	}{
		{"entry through 20 links, alias through 1 (agy-reader#0rda)", 20, 1, true},
		{"entry through 20 links, alias through 20 (40 in the root lookup)", 20, 20, true},
		{"entry through 20 links, alias through 21 (41 in the root lookup)", 20, 21, false},
		{"entry through 40 links, alias through 1 (41 in the root lookup)", 40, 1, false},
		{"entry a real folder, alias through 40 links", 0, 40, true},
		{"entry a real folder, alias through 41 links", 0, 41, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			if phys, err := filepath.EvalSymlinks(base); err == nil {
				base = phys
			}
			gemini := filepath.Join(base, ".gemini")
			store := filepath.Join(base, "store")
			for _, dir := range []string{gemini, store} {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ide := filepath.Join(gemini, "antigravity")
			link := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("directory symlinks unavailable: %v", err)
				}
			}
			// A chain of n links ends at target, the first of them at first.
			chain := func(first, target, prefix string, n int) {
				t.Helper()
				path := first
				for i := 1; i < n; i++ {
					next := fmt.Sprintf("%s%02d", prefix, i)
					link(next, path)
					path = filepath.Join(gemini, next)
				}
				link(target, path)
			}
			if tc.entry == 0 {
				mustMkdir(t, ide)
			} else {
				chain(ide, store, "hop", tc.entry)
			}
			root := filepath.Join(gemini, "cli")
			chain(root, "antigravity", "alias", tc.alias)
			if tc.want {
				if _, err := os.Stat(root); err != nil {
					t.Skipf("this host does not open %d links: %v", tc.entry+tc.alias, err)
				}
			}
			if got := isDefaultIDELocation(root, ide); got != tc.want {
				t.Errorf("isDefaultIDELocation(%s) = %v, want %v", root, got, tc.want)
			}
		})
	}
}

// linkChain makes n links, the first at first, each pointing at the next, which
// are named prefix01, prefix02 and so on in dir, and the last at target.
func linkChain(t *testing.T, dir, first, target, prefix string, n int) {
	t.Helper()
	path := first
	for i := 1; i < n; i++ {
		next := fmt.Sprintf("%s%02d", prefix, i)
		mustSymlink(t, next, path)
		path = filepath.Join(dir, next)
	}
	mustSymlink(t, target, path)
}

// TestIDEWalkDefaultPathLinkBudget pins that the default IDE path, the entry
// with the directory that holds it, is one lookup for the operating system and
// so has one budget of 40 links (review finding rv-nn65.1). The root is a
// lookup of its own. Here the root names the entry by its physical spelling, so
// it follows the entry's links only, while the default path, spelled through a
// linked ~/.gemini, follows those and the parent's.
func TestIDEWalkDefaultPathLinkBudget(t *testing.T) {
	for _, tc := range []struct {
		name string
		// parent is the number of links ~/.gemini opens its folder through,
		// and entry the number the default entry opens the store through.
		parent, entry int
		want          bool
	}{
		{"parent 1 link and entry 39 links (40 in the default path)", 1, 39, true},
		{"parent 1 link and entry 40 links (41, rv-nn65.1)", 1, 40, false},
		{"parent 20 links and entry 20 links (40)", 20, 20, true},
		{"parent 20 links and entry 21 links (41)", 20, 21, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			if phys, err := filepath.EvalSymlinks(base); err == nil {
				base = phys
			}
			// ~/.gemini is a chain of parent links to the folder srv/gemini,
			// which holds the entry, itself a chain of entry links to the store.
			gemini := filepath.Join(base, "srv", "gemini")
			store := filepath.Join(base, "srv", "store")
			mustMkdir(t, gemini)
			mustMkdir(t, store)
			linkChain(t, base, filepath.Join(base, ".gemini"), filepath.Join("srv", "gemini"), "ph", tc.parent)
			ide := filepath.Join(base, ".gemini", "antigravity")
			linkChain(t, gemini, filepath.Join(gemini, "antigravity"), store, "hop", tc.entry)
			root := filepath.Join(gemini, "antigravity")
			if _, err := os.Stat(root); err != nil {
				t.Skipf("this host does not open %d links: %v", tc.entry, err)
			}
			_, err := os.Stat(ide)
			if tc.want && err != nil {
				t.Skipf("this host does not open %d links: %v", tc.parent+tc.entry, err)
			}
			if !tc.want && runtime.GOOS == "linux" && err == nil {
				t.Fatalf("the kernel opened %s through %d links", ide, tc.parent+tc.entry)
			}
			if got := isDefaultIDELocation(root, ide); got != tc.want {
				t.Errorf("isDefaultIDELocation(%s, %s) = %v, want %v", root, ide, got, tc.want)
			}
		})
	}
}

// TestDiscoverDaemonURLDefaultPathBeyondLinkBudget is the scenario of review
// finding rv-nn65.1. ~/.gemini links to srv/gemini, and srv/gemini/antigravity
// is the first of several links to a T3 Code store, so the root
// srv/gemini/antigravity opens through its own links, but the default path
// ~/.gemini/antigravity needs 41 and the kernel refuses it. The root is not the
// IDE store: discovery must read the T3 Code server's log, not the IDE's.
//
// From 21 links up, Linux itself sometimes refuses a path that is within its 40
// links (agy-reader#pwn4, see storepath.TestResolveLinkBudget). So the root of
// 40 links is read, or refused for its links, and nothing else; the root of 20
// links, with the 41 coming from a longer way into ~/.gemini, is always read.
func TestDiscoverDaemonURLDefaultPathBeyondLinkBudget(t *testing.T) {
	for _, tc := range []struct {
		name string
		// parent is the number of links ~/.gemini opens its folder through,
		// and entry the number the root opens the store through. They add up
		// to 41.
		parent, entry int
		// exact is whether the root, within 20 links, is always read.
		exact bool
	}{
		{"root of 20 links", 21, 20, true},
		{"root of 40 links", 1, 40, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandbox := t.TempDir()
			if phys, err := filepath.EvalSymlinks(sandbox); err == nil {
				sandbox = phys
			}
			home := filepath.Join(sandbox, "home")
			gemini := filepath.Join(sandbox, "srv", "gemini")
			store := filepath.Join(sandbox, "srv", "t3-store")
			mustMkdir(t, home)
			mustMkdir(t, gemini)
			mustMkdir(t, filepath.Join(store, "conversations"))
			linkChain(t, home, filepath.Join(home, ".gemini"), gemini, "up", tc.parent)
			linkChain(t, gemini, filepath.Join(gemini, "antigravity"), store, "hop", tc.entry)
			root := filepath.Join(gemini, "antigravity")
			if _, err := os.Stat(root); err != nil && tc.exact {
				t.Skipf("this host does not open %d links: %v", tc.entry, err)
			}
			// The T3 Code server: a log naming its HTTP port, and the listing a probe
			// of that port must get back.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				io.WriteString(w, `{"trajectorySummaries":{}}`)
			}))
			defer server.Close()
			_, port, err := net.SplitHostPort(server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			logContent := "Language server listening on random port at 1 for HTTPS (gRPC)\n" +
				"Language server listening on random port at " + port + " for HTTP\n"
			if err := os.MkdirAll(filepath.Join(store, "log"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(store, "log", "acp-server-20260102_000000-222.log"), []byte(logContent), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(sandbox, "config"))
			if _, err := os.Stat(filepath.Join(home, ".gemini", "antigravity")); err == nil && runtime.GOOS == "linux" {
				t.Fatal("the kernel opened the default IDE path through 41 links")
			}
			if got := DetectSurface(root); got != SurfaceCLI {
				t.Fatalf("DetectSurface(%q) = %q, want %q", root, got, SurfaceCLI)
			}
			got, err := DiscoverDaemonURL(root)
			// The refusal comes back as text of the kernel's error, not as the error.
			if !tc.exact && got == "" && err != nil && (errors.Is(err, syscall.ELOOP) || strings.Contains(err.Error(), syscall.ELOOP.Error())) {
				return
			}
			if err != nil {
				t.Fatalf("DiscoverDaemonURL(%q): %v", root, err)
			}
			if got != server.URL {
				t.Errorf("DiscoverDaemonURL(%q) = %q, want the T3 Code server %q", root, got, server.URL)
			}
		})
	}
}

// TestDiscoverDaemonURLMovedStoreWithLinkedConversations is the watcher's
// scenario in agy-reader#d6nc: the IDE store has moved, the CLI path is a link
// to antigravity/conversations/.., and the store's conversations folder is a
// link to another folder of the store. Discovery must read the IDE daemon's
// log, not look for a CLI daemon.
func TestDiscoverDaemonURLMovedStoreWithLinkedConversations(t *testing.T) {
	sandbox := t.TempDir()
	home := filepath.Join(sandbox, "home")
	store := filepath.Join(sandbox, "srv", "ide-store")
	gemini := filepath.Join(home, ".gemini")
	mustMkdir(t, gemini)
	mustMkdir(t, filepath.Join(store, "live"))
	mustSymlink(t, "live", filepath.Join(store, "conversations"))
	mustSymlink(t, store, filepath.Join(gemini, "antigravity"))
	mustSymlink(t, strings.Join([]string{"antigravity", "conversations", ".."}, string(filepath.Separator)),
		filepath.Join(gemini, "antigravity-cli"))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := filepath.Join(sandbox, "config")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	logsDir, err := IDELogsDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(logsDir, cfg) {
		t.Skipf("os.UserConfigDir ignores XDG_CONFIG_HOME on this platform (got %s)", logsDir)
	}
	mustMkdir(t, logsDir)

	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	_, port, err := net.SplitHostPort(live.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	logContent := "I0702 22:12:11.358803 32171 server.go:522] Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(logsDir, ideServerLogName), []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(gemini, "antigravity-cli")
	if got := DetectSurface(root); got != SurfaceIDE {
		t.Fatalf("DetectSurface(%q) = %q, want %q", root, got, SurfaceIDE)
	}
	got, err := DiscoverDaemonURL(root)
	if err != nil {
		t.Fatalf("DiscoverDaemonURL(%q): %v", root, err)
	}
	if want := "http://127.0.0.1:" + port; got != want {
		t.Errorf("DiscoverDaemonURL(%q) = %q, want %q", root, got, want)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
}
