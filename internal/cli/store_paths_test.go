package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// Conversation ids naming the store they are in.
const (
	ideStoreID   = "11111111-1111-4111-8111-aaaaaaaaaaaa"
	t3StoreID    = "22222222-2222-4222-8222-bbbbbbbbbbbb"
	otherStoreID = "33333333-3333-4333-8333-cccccccccccc"
)

// storePaths lays out stores and links for the tests of how a path to a store
// is read (agy-reader#8623).
type storePaths struct {
	t    *testing.T
	base string // without links
}

func newStorePaths(t *testing.T) storePaths {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ANTIGRAVITY_CLI_ROOT", "XDG_CONFIG_HOME"} {
		t.Setenv(name, "")
	}
	return storePaths{t: t, base: base}
}

// at spells a path under base without cleaning it.
func (p storePaths) at(path string) string { return p.base + "/" + path }

func (p storePaths) mkdir(paths ...string) {
	p.t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(p.at(path), 0o755); err != nil {
			p.t.Fatal(err)
		}
	}
}

// link makes path a link to target, which is used as written.
func (p storePaths) link(target, path string) {
	p.t.Helper()
	p.mkdir(filepath.Dir(path))
	if err := os.Symlink(target, p.at(path)); err != nil {
		p.t.Skipf("symlinks unavailable: %v", err)
	}
}

// store makes a store with no marker file, holding one conversation.
func (p storePaths) store(path, id string) {
	p.t.Helper()
	p.mkdir(path)
	seedPB(p.t, p.at(path), "conversations", id, time.Date(2026, 7, 8, 12, 0, 0, 0, time.UTC))
}

// ideDaemon publishes a listening port in the IDE log of the given home.
func (p storePaths) ideDaemon(home string) string {
	p.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { listener.Close() })
	p.t.Setenv("HOME", p.at(home))
	logs, err := discovery.IDELogsDir()
	if err != nil {
		p.t.Fatal(err)
	}
	p.writePort(filepath.Join(logs, "language_server.log"), listener.Addr().String())
	return "http://" + listener.Addr().String()
}

// t3Daemon runs a server for the T3 Code store at path and publishes its port.
func (p storePaths) t3Daemon(path string) string {
	p.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"trajectorySummaries":{}}`)
	}))
	p.t.Cleanup(server.Close)
	p.writePort(p.at(path+"/log/acp-server-20260102_000000-222.log"), server.Listener.Addr().String())
	return server.URL
}

func (p storePaths) writePort(log, address string) {
	p.t.Helper()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		p.t.Fatal(err)
	}
	text := "I0702 22:12:11.358803 32171 server.go:522] Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(log, []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// checkStoreOpened resolves one --root and checks the conversation it lists and
// the surface it is taken for. It returns the resolved root.
func checkStoreOpened(t *testing.T, root, wantID string, wantSurface discovery.Surface) string {
	t.Helper()
	roots, err := ResolveRoots([]string{root})
	if err != nil || len(roots) != 1 {
		t.Fatalf("ResolveRoots(%q) = %q, %v", root, roots, err)
	}
	var got []string
	sessions, err := discovery.ListSessions(roots[0])
	if err != nil {
		t.Errorf("ListSessions(%q): %v", roots[0], err)
	}
	for _, s := range sessions {
		got = append(got, s.CascadeID)
	}
	if len(got) != 1 || got[0] != wantID {
		t.Errorf("--root %s lists %q, want %s", root, got, wantID)
	}
	if got := discovery.DetectSurface(roots[0]); got != wantSurface {
		t.Errorf("--root %s is %q, want %q", root, got, wantSurface)
	}
	return roots[0]
}

// checkStore is checkStoreOpened plus the daemon found for the store.
func checkStore(t *testing.T, root, wantID string, wantSurface discovery.Surface, wantDaemon string) {
	t.Helper()
	resolved := checkStoreOpened(t, root, wantID, wantSurface)
	if got, err := discovery.DiscoverDaemonURL(resolved); got != wantDaemon {
		t.Errorf("--root %s uses daemon %q (%v), want %q", root, got, err, wantDaemon)
	}
}

// TestRootParentAfterLink is agy-reader#cysh: conversations links to a folder
// elsewhere, so conversations/.. opens the folder that holds its target.
func TestRootParentAfterLink(t *testing.T) {
	p := newStorePaths(t)
	p.mkdir("home/.gemini/antigravity")
	p.store("home/archive", otherStoreID)
	p.mkdir("home/archive/live")
	p.link(p.at("home/archive/live"), "home/.gemini/antigravity/conversations")
	t.Setenv("HOME", p.at("home"))
	root := p.at("home/.gemini/antigravity/conversations/..")

	list := func(args ...string) string {
		t.Helper()
		var out, msg bytes.Buffer
		if err := Run(append(args, "--list"), &out, &msg); err != nil {
			t.Fatalf("Run(%q): %v", args, err)
		}
		return out.String()
	}
	want := list("--root", p.at("home/archive"))
	if !strings.Contains(want, otherStoreID) {
		t.Fatalf("the archive does not list its conversation: %q", want)
	}
	if got := list("--root", root); got != want {
		t.Errorf("--root %s lists %q, want %q", root, got, want)
	}
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	if got := list(); got != want {
		t.Errorf("ANTIGRAVITY_CLI_ROOT=%s lists %q, want %q", root, got, want)
	}
}

// TestUnopenablePath is agy-reader#a597: a path the operating system cannot open
// must not read the store that its text, or the folder of a link's target,
// names. It is no error to resolve, so a watch on it can start.
func TestUnopenablePath(t *testing.T) {
	p := newStorePaths(t)
	p.store("archive", otherStoreID)
	p.store("launch", otherStoreID)
	for _, dir := range []string{"archive", "launch"} {
		p.store(dir+"/.gemini/antigravity-cli", otherStoreID)
		p.store(dir+"/store", otherStoreID)
	}
	if err := os.WriteFile(p.at("archive/file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.link(p.at("archive/file"), "launch/filelink")
	p.link(p.at("archive/missing"), "launch/dangling")
	p.link("loop", "launch/loop")
	t.Chdir(p.at("launch"))
	check := func(what string, explicit []string) {
		t.Helper()
		roots, err := ResolveRoots(explicit)
		if err != nil {
			t.Errorf("%s: ResolveRoots: %v", what, err)
		}
		for _, root := range roots {
			if sessions, _ := discovery.ListSessions(root); len(sessions) != 0 {
				t.Errorf("%s lists %s from %s", what, sessions[0].CascadeID, sessions[0].PBPath)
			}
		}
	}
	for _, name := range []string{"filelink", "dangling", "loop", "missing", "store/../filelink"} {
		for _, prefix := range []string{"", p.at("launch/")} {
			up := prefix + name + "/.."
			if _, err := os.Stat(up); err == nil {
				t.Fatalf("%s opens", up)
			}
			t.Setenv("HOME", p.at("home"))
			t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
			check("--root "+up, []string{up})
			check("--root "+up+"/store", []string{up + "/store"})
			t.Setenv("ANTIGRAVITY_CLI_ROOT", up)
			check("ANTIGRAVITY_CLI_ROOT="+up, nil)
			t.Setenv("ANTIGRAVITY_CLI_ROOT", up+"/store")
			check("ANTIGRAVITY_CLI_ROOT="+up+"/store", nil)
			t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
			t.Setenv("HOME", up)
			check("HOME="+up, nil)
		}
	}

	// The command still fails as the lookup does.
	t.Setenv("ANTIGRAVITY_CLI_ROOT", p.at("launch/filelink/.."))
	var out, msg bytes.Buffer
	if err := Run([]string{"--list"}, &out, &msg); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("--list through a file: %v, want %v", err, syscall.ENOTDIR)
	}
}

// TestWatchRoots is agy-reader#2es1: watch gets the path of a root it cannot open
// yet as it was given, and every other root as the other commands do.
func TestWatchRoots(t *testing.T) {
	p := newStorePaths(t)
	t.Setenv("HOME", p.at("home"))
	p.mkdir("store")
	open, closed := p.at("store/../store/"), p.at("missing/../store")
	check := func(what string, explicit, want []string) {
		t.Helper()
		found, err := ResolveRoots(explicit)
		if err != nil {
			t.Fatal(err)
		}
		if got := watchRoots(explicit, found); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("--root", []string{open, closed, p.at("store"), closed}, []string{p.at("store"), closed})
	p.link("loop", "loop")
	p.link("loop", "far")
	check("--root over the link limit", []string{p.at("store/../far"), p.at("far")}, []string{p.at("store/../far")})
	check("--root over the link limit without ..", []string{p.at("far")}, []string{p.at("far")})
	check("default roots", nil, []string{p.at("home/" + discovery.DefaultRootSubpath)})
	t.Setenv("ANTIGRAVITY_CLI_ROOT", closed)
	check("ANTIGRAVITY_CLI_ROOT", nil, []string{closed})
	t.Setenv("ANTIGRAVITY_CLI_ROOT", open)
	check("ANTIGRAVITY_CLI_ROOT", nil, []string{p.at("store")})
}

// TestListRootBeyondLinkLimit is agy-reader#hb6q: the root needs 41 links, which
// Linux refuses, although each ".." in it opens on its own.
func TestListRootBeyondLinkLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limit of 40 links is Linux's")
	}
	p := newStorePaths(t)
	p.store("archive", otherStoreID)
	p.mkdir("archive/live", "launch/live")
	p.link("live", "launch/hop01")
	for i := 2; i <= 40; i++ {
		p.link(fmt.Sprintf("hop%02d", i-1), fmt.Sprintf("launch/hop%02d", i))
	}
	p.link(p.at("archive/live"), "launch/jump")
	// A chain of 20 links that ends outside "launch", so that each link counts.
	p.link("../archive/live", "launch/out01")
	for i := 2; i <= 20; i++ {
		p.link(fmt.Sprintf("out%02d", i-1), fmt.Sprintf("launch/out%02d", i))
	}
	t.Setenv("HOME", p.at("home"))
	// listWithNotice also returns what was written to stderr.
	listWithNotice := func(root string) (string, string, error) {
		t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
		var out, msg bytes.Buffer
		err := Run([]string{"--list"}, &out, &msg)
		return out.String(), msg.String(), err
	}
	list := func(root string) (string, error) {
		got, _, err := listWithNotice(root)
		return got, err
	}
	// refused is the kernel's refusal of the root, in either of the ways the
	// listing shows it: the error for too many links, or no sessions under a
	// path that is marked as one that does not open.
	refused := func(got, notice string, err error) bool {
		return got == "" && (errors.Is(err, syscall.ELOOP) ||
			(err == nil && strings.Contains(notice, "no sessions found under ") && strings.Contains(notice, "(cannot be opened)")))
	}
	if got, err := list(p.at("launch/hop19/../jump/..")); err != nil || !strings.Contains(got, otherStoreID) {
		t.Errorf("a root of 20 links lists %q (%v), want the archive", got, err)
	}
	if got, err := list(p.at("launch/out20/..")); err != nil || !strings.Contains(got, otherStoreID) {
		t.Errorf("a root of 20 links out of the folder lists %q (%v), want the archive", got, err)
	}
	// From 21 links up, Linux itself sometimes refuses a path within its 40
	// links (agy-reader#pwn4, see TestResolveLinkBudget): the archive or the
	// refusal, and nothing else. Above 40 links it is always the refusal.
	got, notice, err := listWithNotice(p.at("launch/hop39/../jump/.."))
	if (err != nil || !strings.Contains(got, otherStoreID)) && !refused(got, notice, err) {
		t.Errorf("a root of 40 links lists %q (%v, %q), want the archive or a refusal", got, err, notice)
	}
	got, notice, err = listWithNotice(p.at("launch/hop40/../jump/.."))
	if !refused(got, notice, err) {
		t.Errorf("a root of 41 links lists %q (%v, %q), want a refusal", got, err, notice)
	}
	// The refusal has to name its cause (agy-reader#trs1). These are 41 links
	// with at most 20 before any "..", so the kernel cannot hide it (see
	// storepath.TestResolveSaysTooManyLinks).
	tooMany := p.at("launch/hop20/../hop20/../hop01/..")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	for _, args := range [][]string{{"--list", "--root", tooMany}, {"--list"}} {
		if len(args) == 1 {
			t.Setenv("ANTIGRAVITY_CLI_ROOT", tooMany)
		}
		var out, msg bytes.Buffer
		err := Run(args, &out, &msg)
		said := msg.String()
		if err != nil {
			said += err.Error()
		}
		if out.Len() != 0 || !strings.Contains(said, "too many ") {
			t.Errorf("%q of 41 links lists %q and says %q, want nothing and too many links", args, out.String(), said)
		}
	}
}

// TestRootFromLinkedWorkingDirectory is agy-reader#7pjq: the shell entered a
// folder of a T3 Code store through a link in the IDE store and runs with
// --root .. there.
func TestRootFromLinkedWorkingDirectory(t *testing.T) {
	p := newStorePaths(t)
	p.store("home/.gemini/antigravity", ideStoreID)
	p.store("t3", t3StoreID)
	p.mkdir("t3/work")
	p.link(p.at("t3/work"), "home/.gemini/antigravity/work")
	p.ideDaemon("home")
	daemon := p.t3Daemon("t3")
	t.Setenv("HOME", p.at("home"))
	t.Chdir(p.at("home/.gemini/antigravity/work"))
	checkStore(t, "..", t3StoreID, discovery.SurfaceCLI, daemon)
}

// TestRootThroughMovedStore is agy-reader#jfcc: the default IDE entry links to a
// store that has moved and has no marker file, so the store is the IDE's by the
// name it is reached by. A root that goes through that name, then "..", and back
// into the store keeps the name.
func TestRootThroughMovedStore(t *testing.T) {
	p := newStorePaths(t)
	p.store("moved/antigravity", ideStoreID)
	p.mkdir("moved/antigravity/live", "home/work")
	p.link(p.at("moved/antigravity/live"), "moved/antigravity/alink")
	p.link(p.at("moved/antigravity"), "home/.gemini/antigravity")
	daemon := p.ideDaemon("home")
	t.Chdir(p.at("home/work"))
	for _, root := range []string{
		p.at("home/.gemini/antigravity/../antigravity"),
		p.at("home/.gemini/antigravity/alink/.."),
		"../.gemini/antigravity/../antigravity",
		"../.gemini/antigravity/alink/../../antigravity",
	} {
		checkStore(t, root, ideStoreID, discovery.SurfaceIDE, daemon)
	}
	// Reached by its new place, it is a store of its own, as before.
	checkStore(t, p.at("moved/antigravity"), ideStoreID, discovery.SurfaceCLI, "")
}

// TestRootFromNeighboringLinkAndRelativeHome is agy-reader#0690: when a root
// goes up from a neighboring link into a T3 Code store that the default IDE
// link also points to, it reaches the store by its own name and finds the T3
// Code daemon rather than the IDE daemon, even with HOME=.. .
func TestRootFromNeighboringLinkAndRelativeHome(t *testing.T) {
	p := newStorePaths(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	p.mkdir("home/work", "archive/live")
	p.store("archive/antigravity", t3StoreID)
	daemon := p.t3Daemon("archive/antigravity")
	p.link(p.at("archive/antigravity"), "home/.gemini/antigravity")
	p.link(p.at("archive/live"), "home/.gemini/jump")
	t.Setenv("HOME", "..")
	t.Chdir(p.at("home/work"))

	checkStore(t, p.at("home/.gemini/jump/../antigravity"), t3StoreID, discovery.SurfaceCLI, daemon)
	checkStore(t, "../.gemini/jump/../antigravity", t3StoreID, discovery.SurfaceCLI, daemon)
	checkStore(t, p.at("archive/antigravity"), t3StoreID, discovery.SurfaceCLI, daemon)
}

// TestUsageHomeBeyondLinkLimit is agy-reader#tn6j: HOME needs 41 links, which Linux
// refuses, although each ".." in it opens on its own. The report must say so, not
// show zero calls as if the store had no activity. A usable HOME reads the same store.
func TestUsageHomeBeyondLinkLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limit of 40 links is Linux's")
	}
	p := newStorePaths(t)
	p.mkdir("archive/live", "launch/live")
	p.mkdir("archive/.gemini/antigravity-cli/conversations")
	sidecar := filepath.Join(p.at("archive/.gemini/antigravity-cli/conversations"), "11111111-2222-3333-4444-555555555555.trajectory.json")
	if err := os.WriteFile(sidecar, []byte(usageFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	p.link("live", "launch/hop01")
	for i := 2; i <= 40; i++ {
		p.link(fmt.Sprintf("hop%02d", i-1), fmt.Sprintf("launch/hop%02d", i))
	}
	p.link(p.at("archive/live"), "launch/jump")
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	usageWithHome := func(home string) (string, string, error) {
		t.Setenv("HOME", home)
		var out, msg bytes.Buffer
		err := Run([]string{"usage", "--since=1970-01-01", "--format=json"}, &out, &msg)
		return out.String(), msg.String(), err
	}
	if got, msg, err := usageWithHome(p.at("archive")); err != nil || !strings.Contains(got, `"sidecars": 1`) {
		t.Fatalf("a usable HOME reports %q (%v, %q), want 1 sidecar", got, err, msg)
	}
	got, msg, err := usageWithHome(p.at("launch/hop40/../jump/.."))
	if err == nil || strings.Contains(got, `"sidecars"`) {
		t.Fatalf("a HOME of 41 links reports %q (%q), want a failure", got, msg)
	}
	if !strings.Contains(err.Error()+msg, "too many levels of symbolic links") {
		t.Errorf("the failure %v (%q) does not name the link limit", err, msg)
	}
}
