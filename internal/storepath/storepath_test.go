package storepath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
}

// physicalTemp returns a temporary directory spelled without links.
func physicalTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// TestResolveOpensWhatTheSystemOpens compares Resolve and Abs with the
// operating system on every path of up to five elements over a small tree of
// folders, links and a file, relative and absolute, from a working directory that
// $PWD spells through a link. Whenever the system opens the path, its cleaned
// Resolve and its Abs must open the same folder. When it does not, neither may
// Resolve.
func TestResolveOpensWhatTheSystemOpens(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	// Names repeat at several depths so that many of the paths open.
	for _, dir := range []string{"w/d/d/d", "w/e/d", "other/d/e/d", "far/x/d/d"} {
		mkdir(t, filepath.Join(base, dir))
	}
	symlink(t, "../other/d", filepath.Join(base, "w/l"))
	symlink(t, "../../far/x", filepath.Join(base, "w/d/l"))
	symlink(t, filepath.Join(base, "far/x/d"), filepath.Join(base, "other/d/l"))
	symlink(t, "d/..", filepath.Join(base, "far/x/l"))
	symlink(t, "../../../w/l/..", filepath.Join(base, "far/x/d/l"))
	symlink(t, "e", filepath.Join(base, "w/m"))
	symlink(t, "missing/d", filepath.Join(base, "w/d/e"))
	if err := os.WriteFile(filepath.Join(base, "far/x/e"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, "l/../d", filepath.Join(base, "other/d/m"))
	symlink(t, filepath.Join(base, "w"), filepath.Join(base, "far/x/d/d/entry"))
	t.Chdir(filepath.Join(base, "far/x/d/d/entry"))

	opened := 0
	var try func(path string, depth int)
	try = func(path string, depth int) {
		for _, spelled := range []string{path, filepath.Join(base, "w") + "/" + path} {
			want, wantErr := os.Stat(spelled)
			if wantErr != nil {
				// No folder, however the result is cleaned, and the same
				// failure. (Cleaning can turn "file/." into the file.)
				got := filepath.Clean(Resolve(spelled))
				info, err := os.Stat(got)
				if err == nil && info.IsDir() || err != nil && errors.Unwrap(err) != errors.Unwrap(wantErr) {
					t.Fatalf("%q does not open (%v), but resolved to %q (%v)", spelled, wantErr, got, err)
				}
				continue
			}
			opened++
			abs, err := Abs(spelled)
			if err != nil {
				t.Fatalf("Abs(%q): %v", spelled, err)
			}
			if !filepath.IsAbs(abs) || strings.Contains(abs, "entry") {
				t.Fatalf("Abs(%q) = %q, want an absolute path that does not use $PWD", spelled, abs)
			}
			for _, got := range []string{filepath.Clean(Resolve(spelled)), abs} {
				info, err := os.Stat(got)
				if err != nil || !os.SameFile(info, want) {
					t.Fatalf("%q resolved to %q, which is not the folder the system opens (%v)", spelled, got, err)
				}
				if again := Resolve(got); again != got {
					t.Fatalf("Resolve(%q) = %q, want it unchanged", got, again)
				}
			}
		}
		if depth == 0 {
			return
		}
		for _, name := range []string{"d", "e", "l", "m", ".", ".."} {
			try(path+"/"+name, depth-1)
		}
	}
	for _, name := range []string{"d", "l", "m", ".", ".."} {
		try(name, 4)
	}
	if opened < 1000 {
		t.Fatalf("only %d paths opened; the tree no longer exercises Resolve", opened)
	}
}

func TestResolveSpelling(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "real/child"))
	mkdir(t, filepath.Join(base, "store/live"))
	symlink(t, "real/child", filepath.Join(base, "link"))
	symlink(t, "store", filepath.Join(base, "entry"))
	symlink(t, "live", filepath.Join(base, "store/conversations"))
	symlink(t, "unmounted/disk/live", filepath.Join(base, "dangling"))
	symlink(t, "loop", filepath.Join(base, "loop"))
	if err := os.WriteFile(filepath.Join(base, "store/file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, "store/file", filepath.Join(base, "file"))
	symlink(t, filepath.Join(base, "store/file"), filepath.Join(base, "filelink"))
	mkdir(t, filepath.Join(base, "linked"))
	mkdir(t, filepath.Join(base, "far/same"))
	symlink(t, filepath.Join(base, "far/same"), filepath.Join(base, "linked/same"))
	symlink(t, filepath.Join(base, "store/live"), filepath.Join(base, "store/out"))
	t.Chdir(base)
	for _, tc := range []struct{ name, path, want string }{
		{"no .. is unchanged, even uncleaned", "/a//b/./c/", "/a//b/./c/"},
		{"a name that only starts with ..", "..a/b", "..a/b"},
		{"empty", "", ""},
		{"leading ..", "../../x", "../../x"},
		{"back to the working directory", "real/..", "."},
		{"above the root", "/../..", "/"},
		{"relative link", "link/..", "real"},
		{"absolute link path", base + "/link/../child", base + "/real/child"},
		{"past the working directory", "real/../../x", "../x"},
		{"earlier links keep their names", "entry/live/..", "entry"},
		{"a link inside a linked store", "entry/conversations/..", "entry"},
		{"missing name", "/missing/../x", "/missing/" + unopenable + "/x"},
		{"dangling link", "dangling/../x", "dangling/" + unopenable + "/x"},
		{"up from a linked store and back into it", "linked/same/../same", "linked/same"},
		{"an absolute link inside a linked store", "entry/out/..", "entry"},
		{"the same, after a link that leads elsewhere", "link/../../entry/out/..", "entry"},
		{"loop of links", "loop/../x", "loop/" + unopenable + "/x"},
		{"through a file", "file/../store/../x", "file/" + unopenable + "/store/" + unopenable + "/x"},
		{"through a link to a file", "filelink/..", "filelink/" + unopenable},
		{"not there yet, but .. applies", "link/../later", "real/later"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Resolve(tc.path); got != tc.want {
				t.Errorf("Resolve(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// TestResolveFile keeps the folder of a file: a second name for the file beside
// the text reading of the path is in another folder.
func TestResolveFile(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "far/live"))
	symlink(t, "far/live", filepath.Join(base, "link"))
	file := filepath.Join(base, "far", "chat.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, file, filepath.Join(base, "chat.db"))
	if got := Resolve(base + "/link/../chat.db"); got != file {
		t.Errorf("Resolve = %q, want %q", got, file)
	}
}

// TestResolveNeighboringSymlinkParent is agy-reader#0690: when ".." leaves a
// neighboring symlink, Resolve must resolve link/.. on disk instead of
// text-cleaning into another symlink with the same target.
func TestResolveNeighboringSymlinkParent(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "home/work"))
	mkdir(t, filepath.Join(base, "home/.gemini/live"))
	mkdir(t, filepath.Join(base, "archive/antigravity/conversations"))
	mkdir(t, filepath.Join(base, "archive/live"))

	archiveStore := filepath.Join(base, "archive/antigravity")
	ideLink := filepath.Join(base, "home/.gemini/antigravity")
	symlink(t, archiveStore, ideLink)
	symlink(t, filepath.Join(base, "archive/live"), filepath.Join(base, "home/.gemini/jump"))
	symlink(t, archiveStore, filepath.Join(base, "home/.gemini/same_target"))
	symlink(t, "live", filepath.Join(base, "home/.gemini/stay"))

	t.Chdir(filepath.Join(base, "home/work"))
	for _, tc := range []struct {
		name, path, want string
	}{
		{"neighboring link + ..", base + "/home/.gemini/jump/../antigravity", archiveStore},
		{"neighboring link + .. + subfolder + ..", base + "/home/.gemini/jump/../antigravity/conversations/..", archiveStore},
		{"neighboring link + . + ..", base + "/home/.gemini/jump/./../antigravity", archiveStore},
		{"relative neighboring link + ..", "../.gemini/jump/../antigravity", archiveStore},
		{"neighboring link to same target + ..", base + "/home/.gemini/same_target/../antigravity", archiveStore},
		{"direct IDE link + .. + same name", base + "/home/.gemini/antigravity/../antigravity", ideLink},
		{"relative direct IDE link + .. + same name", "../.gemini/antigravity/../antigravity", "../.gemini/antigravity"},
		{"direct IDE link + subfolder + ..", base + "/home/.gemini/antigravity/conversations/..", ideLink},
		{"local link staying in same directory", base + "/home/.gemini/stay/../antigravity", ideLink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Resolve(tc.path); got != tc.want {
				t.Errorf("Resolve(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// TestResolveLinkBudget follows as many links as Linux does before a "..".
//
// From 21 links up, Linux itself sometimes refuses a path that is within its 40
// links (agy-reader#5k1z): when it restarts a lookup because something changed
// meanwhile, such as a mount made elsewhere, it counts the links already followed
// a second time. Up to 20 links this cannot happen, because twice 20 is still
// 40. So for 21 to 40 links the answer is either the right folder or a path that
// does not open, and nothing else. Up to 20 links, and above 40, it is exact.
func TestResolveLinkBudget(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "far/store"))
	symlink(t, "far/store", filepath.Join(base, "hop01"))
	for i := 2; i <= maxLinks+1; i++ {
		symlink(t, fmt.Sprintf("hop%02d", i-1), filepath.Join(base, fmt.Sprintf("hop%02d", i)))
	}
	if _, err := os.Stat(base + "/hop20/.."); err != nil {
		t.Skipf("this host does not open 20 links: %v", err)
	}
	want := filepath.Join(base, "far")
	for _, n := range []int{1, 2, 10, 19, 20, 21, 22, 30, 39, 40} {
		got := Resolve(fmt.Sprintf("%s/hop%02d/..", base, n))
		if got == want || (n > maxLinks/2 && Unopenable(got)) {
			continue
		}
		t.Errorf("%d links: %q, want %q", n, got, want)
	}
	if _, err := os.Stat(base + "/hop41/.."); err == nil {
		t.Skip("this host opens 41 links")
	}
	if got := Resolve(base + "/hop41/.."); !Unopenable(got) {
		t.Errorf("41 links: %q, want a path that does not open", got)
	}
}

// TestResolveLinkBudgetIsForTheWholePath is agy-reader#hb6q: hop40/.. and jump/..
// each open on their own, but the path through both needs 41 links. Nor may the
// rest of the path open when the last link is not followed by a "..".
func TestResolveLinkBudgetIsForTheWholePath(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "launch/live"))
	mkdir(t, filepath.Join(base, "archive/live"))
	launch := filepath.Join(base, "launch")
	symlink(t, "live", filepath.Join(launch, "hop01"))
	for i := 2; i <= maxLinks; i++ {
		symlink(t, fmt.Sprintf("hop%02d", i-1), filepath.Join(launch, fmt.Sprintf("hop%02d", i)))
	}
	symlink(t, filepath.Join(base, "archive/live"), filepath.Join(launch, "jump"))
	// A chain of 20 links that ends outside "launch", so that each link counts.
	symlink(t, "../archive/live", filepath.Join(launch, "out01"))
	for i := 2; i <= 20; i++ {
		symlink(t, fmt.Sprintf("out%02d", i-1), filepath.Join(launch, fmt.Sprintf("out%02d", i)))
	}
	// 19 hops and "jump" are 20 links, which Linux never refuses (see
	// TestResolveLinkBudget for why only up to 20 is exact).
	if _, err := os.Stat(launch + "/hop19/../jump/.."); err != nil {
		t.Skipf("this host does not open 20 links: %v", err)
	}
	t.Chdir(launch)
	want := filepath.Join(base, "archive")
	for _, prefix := range []string{"", launch + "/"} {
		if got := Resolve(prefix + "hop19/../jump/.."); got != want {
			t.Errorf("20 links: %q, want %q", got, want)
		}
		out := want
		if prefix == "" {
			out = "../archive" // a relative path stays relative
		}
		if got := Resolve(prefix + "out20/.."); got != out {
			t.Errorf("20 links out of the folder: %q, want %q", got, out)
		}
		// From 21 links up, the kernel may refuse a path that is within its 40
		// links (agy-reader#pwn4): the right folder or a path that does not
		// open, and nothing else.
		if got := Resolve(prefix + "hop39/../jump/.."); got != want && !Unopenable(got) {
			t.Errorf("40 links: %q, want %q or a path that does not open", got, want)
		}
		for _, path := range []string{"hop40/../jump/..", "hop40/../jump", "hop40/../jump/missing"} {
			path = prefix + path
			if _, err := os.Stat(path); !errors.Is(err, syscall.ELOOP) {
				t.Skipf("this host does not refuse 41 links: %v", err)
			}
			got := Resolve(path)
			// The kernel's refusal is certain here, but when it restarts a lookup
			// of the 40 links before the "..", Resolve can show it as a path that
			// does not open, without naming the links (agy-reader#pwn4).
			if !Unopenable(got) {
				t.Errorf("Resolve(%q) = %q, want a path that does not open for its links", path, got)
			}
			if _, err := os.Stat(got); err == nil {
				t.Errorf("Resolve(%q) = %q, which opens", path, got)
			}
			if again := Resolve(got); again != got {
				t.Errorf("Resolve(%q) = %q, want it unchanged", got, again)
			}
		}
	}
	// A path that fails the same way without the ".." keeps its names.
	symlink(t, "loop", filepath.Join(base, "loop"))
	if got := Resolve("../loop"); got != "../loop" {
		t.Errorf("Resolve(../loop) = %q, want it unchanged", got)
	}
	long := base + strings.Repeat("/launch/..", 1000)
	if _, err := os.Stat(long); errors.Is(err, syscall.ENAMETOOLONG) {
		if got := Resolve(long); !errors.Is(LimitError(got), syscall.ENAMETOOLONG) {
			t.Errorf("a path too long to open resolved to %q", got)
		}
	}
}

// TestResolveSaysTooManyLinks is agy-reader#trs1: the refusal has to name its
// cause. hop20, hop20 and hop01 are 41 links, but no ".." has more than 20 of
// them to look up, so the kernel cannot refuse one early and hide the cause (see
// TestResolveLinkBudget). The answer is therefore exact on every run.
func TestResolveSaysTooManyLinks(t *testing.T) {
	skipOnWindows(t)
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "launch/live"))
	launch := filepath.Join(base, "launch")
	symlink(t, "live", filepath.Join(launch, "hop01"))
	for i := 2; i <= maxLinks/2; i++ {
		symlink(t, fmt.Sprintf("hop%02d", i-1), filepath.Join(launch, fmt.Sprintf("hop%02d", i)))
	}
	if _, err := os.Stat(launch + "/hop20/.."); err != nil {
		t.Skipf("this host does not open 20 links: %v", err)
	}
	t.Chdir(launch)
	for _, path := range []string{"hop20/../hop20/../hop01/..", launch + "/hop20/../hop20/../hop01/.."} {
		if _, err := os.Stat(path); !errors.Is(err, syscall.ELOOP) {
			t.Skipf("this host does not refuse 41 links: %v", err)
		}
		got := Resolve(path)
		if err := LimitError(got); !errors.Is(err, syscall.ELOOP) {
			t.Errorf("Resolve(%q) = %q with limit error %v, want %v", path, got, err, syscall.ELOOP)
		}
		if _, err := os.Stat(got); err == nil {
			t.Errorf("Resolve(%q) = %q, which opens", path, got)
		}
	}
}

// TestAbsFromVeryDeepWorkingDirectory pins that a working directory whose path
// is too long for the system call is no error: a watch on a relative root starts
// there. $PWD may spell the directory through a short link, whose own parent is
// not the one "../x" means.
func TestAbsFromVeryDeepWorkingDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		// The setup names 3,000 bytes of folders in one path, more than the 1,024
		// macOS takes in a call, and the limit under test is Linux's.
		t.Skip("the 4,096-byte working directory limit is Linux's")
	}
	base := physicalTemp(t)
	mkdir(t, filepath.Join(base, "launch/x"))
	t.Chdir(base) // and back, afterwards
	name := strings.Repeat("d", 200)
	half := strings.Repeat(name+"/", 15)
	for _, dir := range []string{half, half} {
		mkdir(t, dir)
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(base, "launch/half")); err != nil {
			symlink(t, filepath.Join(base, half), filepath.Join(base, "launch/half"))
		}
	}
	if _, err := syscall.Getwd(); err == nil {
		t.Skip("this host returns a working directory of 6,000 bytes")
	}
	mkdir(t, "../x")
	symlink(t, filepath.Join("half", half), filepath.Join(base, "launch/work"))
	for _, pwd := range []string{base, filepath.Join(base, "launch/work")} {
		t.Setenv("PWD", pwd)
		for _, path := range []string{"store", "..", "../x"} {
			got, err := Abs(path)
			if err != nil {
				t.Errorf("PWD=%s: Abs(%q): %v", pwd, path, err)
				continue
			}
			info, err := os.Stat(got)
			if err != nil {
				if Unopenable(got) {
					t.Errorf("PWD=%s: Abs(%q) = %q, but the path opens", pwd, path, got)
				}
				continue // too long to open by any absolute path
			}
			if want, err := os.Stat(path); err != nil || !os.SameFile(info, want) {
				t.Errorf("PWD=%s: Abs(%q) = %q, another folder", pwd, path, got)
			}
		}
	}
}
