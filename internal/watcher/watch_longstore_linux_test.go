package watcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// Linux refuses a path of 4,096 bytes or more, whatever its parts. These tests make
// stores whose link-free path is just under that, reached through a short link.

// physicalTempDir returns a temporary folder spelled without links (TMPDIR can be a
// link), so that the length of a path below it is the length of the folder it opens.
func physicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// deepStore makes a folder below base whose path is exactly size bytes, out of names
// well under the limit of one name, and returns it. base must have no links.
func deepStore(t *testing.T, base string, size int) string {
	t.Helper()
	path := base
	for len(path) < size {
		room := size - len(path) - 1
		if room < 1 {
			t.Fatalf("a store of %d bytes cannot be made below %s", size, base)
		}
		n := min(room, 200)
		// What is left must be empty or hold a separator and a name.
		if room-n == 1 {
			n--
		}
		path = filepath.Join(path, strings.Repeat("d", n))
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// aliasOf makes a short link to store.
func aliasOf(t *testing.T, store string) string {
	t.Helper()
	alias := filepath.Join(physicalTempDir(t), "alias")
	symlinkT(t, store, alias)
	return alias
}

// repointAlias atomically points alias at target.
func repointAlias(t *testing.T, target, alias string) {
	t.Helper()
	tmp := alias + ".next"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, alias); err != nil {
		t.Fatal(err)
	}
}

const longStoreID = "11111111-2222-4333-8444-555555555555"

// lockedFolder.below reports the link-free sidecar path while it (and its temporary
// file) fit Linux's limit, and lockedFolder.replaceVerified writes cleanly through the
// pinned directory handle even when below does not fit (agy-reader#2js5, agy-reader#k7jw).
func TestLockedFolderInsideLongStore(t *testing.T) {
	for _, tc := range []struct {
		name     string
		id       string
		size     int
		expanded bool
	}{
		{"short store", "aaa", 1000, true},
		// The longest name in the folder is the temporary file's, at most 31 bytes: a
		// sidecar named "aaa.trajectory.json" has 19.
		{"temporary file just fits", "aaa", 4049, true},
		{"temporary file one byte too long", "aaa", 4050, false},
		{"a store that a sidecar cannot be written below", "aaa", 4080, false},
		{"sidecar just fits", longStoreID, 4028, true},
		{"sidecar one byte too long", longStoreID, 4029, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := deepStore(t, physicalTempDir(t), tc.size)
			alias := aliasOf(t, store)
			if err := os.MkdirAll(filepath.Join(alias, "conversations"), 0o755); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}
			sidecar := filepath.Join(alias, "conversations", tc.id+".trajectory.json")
			locked := newLockedFolder(alias, info)
			defer locked.close()

			below, ok := locked.below(sidecar)
			if ok != tc.expanded {
				t.Fatalf("below(%s) ok=%v, want %v (path=%q)", sidecar, ok, tc.expanded, below)
			}
			if tc.expanded {
				want := filepath.Join(store, "conversations", tc.id+".trajectory.json")
				if below != want {
					t.Fatalf("below(%s) = %q, want %q", sidecar, below, want)
				}
			}

			// The pinned directory handle accepts writes across all sizes, temporary file included.
			traj := &daemon.Trajectory{RawJSON: []byte(`{"cascadeId":"` + tc.id + `","steps":[]}`)}
			for i := 0; i < 20; i++ {
				if _, err := locked.replaceVerified(sidecar, traj, time.Now().Add(time.Duration(i)*time.Second)); err != nil {
					t.Fatalf("write %d: %v", i, err)
				}
			}
			if _, err := os.Stat(sidecar); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The parent-link pass only runs below the locked store's own link-free path. If any
// sidecar in the folder is too long there, insideFolder reports false instead of
// falling back to the typed root. Every sidecar that fits keeps its own locked-path
// protection beside one that does not (agy-reader#2js5, agy-reader#49zp).
func TestLockedFolderSpellsFolderForAllItsSidecars(t *testing.T) {
	store := deepStore(t, physicalTempDir(t), 4040)
	alias := aliasOf(t, store)
	info, err := os.Stat(alias)
	if err != nil {
		t.Fatal(err)
	}
	locked := newLockedFolder(alias, info)
	defer locked.close()

	folder := filepath.Join(alias, "conversations")
	short := filepath.Join(folder, "aaa.trajectory.json")
	long := filepath.Join(folder, longStoreID+".trajectory.json")
	if got, ok := locked.below(short); !ok || got != filepath.Join(store, "conversations", "aaa.trajectory.json") {
		t.Errorf("short below = (%q, %v), want (%q, true)", got, ok, filepath.Join(store, "conversations", "aaa.trajectory.json"))
	}
	if got, ok := locked.below(long); ok || got != "" {
		t.Errorf("long below = (%q, %v), want (\"\", false)", got, ok)
	}
	if got, ok := locked.insideFolder(folder, []string{short}); !ok || got != filepath.Join(store, "conversations") {
		t.Errorf("the folder of the sidecar that fits is (%q, %v), want (%q, true)", got, ok, filepath.Join(store, "conversations"))
	}
	if got, ok := locked.insideFolder(folder, []string{short, long}); ok || got != "" {
		t.Errorf("mixed folder got (%q, %v), want (\"\", false) so parent-link pass is skipped", got, ok)
	}
	var nilLocked *lockedFolder
	if got, ok := nilLocked.insideFolder(folder, []string{short, long}); !ok || got != folder {
		t.Errorf("nil lockedFolder got (%q, %v), want (%q, true)", got, ok, folder)
	}
	// When the store itself leaves no room for temp files in conversations, even an empty
	// file list is rejected for parent-link resolution.
	tooDeep := deepStore(t, physicalTempDir(t), 4080)
	tooDeepAlias := aliasOf(t, tooDeep)
	tooDeepInfo, err := os.Stat(tooDeepAlias)
	if err != nil {
		t.Fatal(err)
	}
	tooDeepLocked := newLockedFolder(tooDeepAlias, tooDeepInfo)
	defer tooDeepLocked.close()
	if got, ok := tooDeepLocked.insideFolder(filepath.Join(tooDeepAlias, "conversations"), nil); ok || got != "" {
		t.Errorf("too-deep store folder got (%q, %v), want (\"\", false)", got, ok)
	}
}

// Even when the link-free path is too long (4,040 mixed or 4,080 bytes), swapping the
// root symlink after open() and before writing never touches the other store: the write
// goes into the locked store through its pinned directory handle (agy-reader#k7jw).
func TestLockedFolderSwappedLink(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
		id   string
	}{
		{"path that fits", 3000, "aaa"},
		{"mixed folder short file keeps locked store", 4040, "aaa"},
		{"path that fits, near the limit", 4049, "aaa"},
		{"path too long", 4080, "aaa"},
		{"mixed folder long file stays in locked store", 4040, longStoreID},
		{"too-long UUID stays in locked store", 4080, longStoreID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := deepStore(t, physicalTempDir(t), tc.size)
			other := filepath.Join(physicalTempDir(t), "other")
			if err := os.MkdirAll(filepath.Join(other, "conversations"), 0o755); err != nil {
				t.Fatal(err)
			}
			alias := aliasOf(t, store)
			if err := os.MkdirAll(filepath.Join(alias, "conversations"), 0o755); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}
			locked := newLockedFolder(alias, info)
			defer locked.close()
			if !locked.open() {
				t.Fatal("the root does not lead to the locked store")
			}
			sidecar := filepath.Join(alias, "conversations", tc.id+".trajectory.json")

			// The link is swapped after open(), before the write.
			repointAlias(t, other, alias)
			if locked.open() {
				t.Fatal("the swapped link still leads to the locked store")
			}
			traj := &daemon.Trajectory{RawJSON: []byte(`{"cascadeId":"` + tc.id + `","steps":[]}`)}
			if _, err := locked.replaceVerified(sidecar, traj, time.Now()); err != nil {
				t.Fatal(err)
			}
			checkStore := aliasOf(t, store)
			_, inStore := os.Stat(filepath.Join(checkStore, "conversations", tc.id+".trajectory.json"))
			_, inOther := os.Stat(filepath.Join(other, "conversations", tc.id+".trajectory.json"))
			if inStore != nil || inOther == nil {
				t.Errorf("write escaped locked store: in store=%v, in other=%v", inStore, inOther)
			}
		})
	}
}

// agy-reader#2js5: a conversation of a store reached only through a short link is
// synced and its sidecar saved, although the store's own path is too long to hold it.
func TestTickSavesSidecarOfDeepStoreBehindShortLink(t *testing.T) {
	for _, size := range []int{3000, 4080} {
		t.Run(fmt.Sprintf("store of %d bytes", size), func(t *testing.T) {
			store := deepStore(t, physicalTempDir(t), size)
			alias := aliasOf(t, store)
			seedPB(t, alias, "conversations", longStoreID, time.Now().Add(-time.Hour))
			srv := fakeDaemon(t, nil)
			defer srv.Close()
			info, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			w := &Watcher{
				Ctx:       t.Context(),
				Root:      alias,
				BaseURL:   srv.URL,
				Client:    daemon.NewClient(srv.URL),
				Logger:    log.New(&logs, "", 0),
				Interval:  time.Second,
				UrlPinned: true,
				polled:    info,
			}
			w.Tick()
			sidecar := filepath.Join(alias, "conversations", longStoreID+".trajectory.json")
			if _, err := os.Stat(sidecar); err != nil {
				t.Fatalf("no sidecar after the poll: %v\n%s", err, logs.String())
			}
			if strings.Contains(logs.String(), "write sidecar") || strings.Contains(logs.String(), syscall.ENAMETOOLONG.Error()) {
				t.Fatalf("the poll reported a failure:\n%s", logs.String())
			}
			if size == 4080 && !strings.Contains(logs.String(), "skipping parent-link resolution") {
				t.Fatalf("expected parent-link skip log line on %d-byte store:\n%s", size, logs.String())
			}
			// Watch keeps its sidecars current on the next poll, too.
			w.Tick()
			if strings.Contains(logs.String(), syscall.ENAMETOOLONG.Error()) {
				t.Fatalf("a later poll failed on the length of a path:\n%s", logs.String())
			}
			// The case is the one it claims to be: below the store's own path, the
			// system refuses the sidecar for a store of 4,080 bytes and not of 3,000.
			_, err = os.Stat(filepath.Join(store, "conversations", longStoreID+".trajectory.json"))
			if tooLong := errors.Is(err, syscall.ENAMETOOLONG); tooLong != (size == 4080) {
				t.Fatalf("a sidecar below a store of %d bytes: %v", size, err)
			}
		})
	}
}

func snapshotDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string][]byte, len(entries))
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = data
	}
	return out
}

func assertDirUnchanged(t *testing.T, dir string, want map[string][]byte) {
	t.Helper()
	got := snapshotDir(t, dir)
	if len(got) != len(want) {
		t.Fatalf("%s entry count = %d, want %d", dir, len(got), len(want))
	}
	for name, wantBytes := range want {
		gotBytes, ok := got[name]
		if !ok {
			t.Fatalf("%s missing file %s", dir, name)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("%s/%s changed or overwritten:\ngot:  %s\nwant: %s", dir, name, gotBytes, wantBytes)
		}
	}
}

// agy-reader#49zp: when the root symlink moves after locked.open() in the deferred
// parent-link pass on a 4,029+/4,040-byte store, the parent-link pass never walks the
// typed root and nothing in the other store is changed, stamped, or overwritten.
func TestParentLinkPass49zpSwappedLinkLeavesOtherStoreUntouched(t *testing.T) {
	const (
		otherParentID = "33333333-3333-4333-8333-333333333333"
		otherChildID  = "44444444-4444-4444-8444-444444444444"
	)
	seedOtherStore := func(t *testing.T, base string) (string, map[string][]byte) {
		t.Helper()
		other := filepath.Join(base, "other")
		conv := filepath.Join(other, "conversations")
		if err := os.MkdirAll(conv, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			otherParentID + ".trajectory.json": `{"cascadeId":"` + otherParentID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"` + otherChildID + `"}]}}]}`,
			otherChildID + ".trajectory.json":  `{"cascadeId":"` + otherChildID + `","metadata":{"parentConversationId":"` + otherParentID + `"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"other-child"}}]}`,
			"aaa.trajectory.json":              `{"cascadeId":"aaa","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"other-aaa"}}]}`,
			longStoreID + ".trajectory.json":   `{"cascadeId":"` + longStoreID + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"other-long"}}]}`,
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(conv, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return other, snapshotDir(t, conv)
	}

	t.Run("insideFolder skips mixed 4040-byte store and pins fitting pass to locked store", func(t *testing.T) {
		storeA := deepStore(t, physicalTempDir(t), 4040)
		storeB, wantB := seedOtherStore(t, physicalTempDir(t))
		alias := aliasOf(t, storeA)

		convA := filepath.Join(alias, "conversations")
		if err := os.MkdirAll(convA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convA, "aaa.trajectory.json"),
			[]byte(`{"cascadeId":"aaa","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"a-aaa"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(alias)
		if err != nil {
			t.Fatal(err)
		}
		locked := newLockedFolder(alias, info)
		defer locked.close()
		if !locked.open() {
			t.Fatal("root does not open locked store A")
		}

		// Simulate the link moving to store B right after locked.open() succeeds.
		repointAlias(t, storeB, alias)

		short := filepath.Join(convA, "aaa.trajectory.json")
		long := filepath.Join(convA, longStoreID+".trajectory.json")
		if dir, ok := locked.insideFolder(convA, []string{short, long}); ok || dir != "" {
			t.Fatalf("mixed folder returned (%q, %v), want (\"\", false)", dir, ok)
		}
		assertDirUnchanged(t, filepath.Join(storeB, "conversations"), wantB)

		// When only fitting files exist in the folder, insideFolder returns A's
		// link-free path so ReconcileParentLinks stays in A after the link swap.
		dir, ok := locked.insideFolder(convA, []string{short})
		if !ok || dir != filepath.Join(storeA, "conversations") {
			t.Fatalf("short-only insideFolder = (%q, %v), want (%q, true)", dir, ok, filepath.Join(storeA, "conversations"))
		}
		if _, err := ReconcileParentLinks(dir, io.Discard); err != nil {
			t.Fatalf("ReconcileParentLinks(%s): %v", dir, err)
		}
		assertDirUnchanged(t, filepath.Join(storeB, "conversations"), wantB)

		// At 4,028 bytes UUID sidecars fit below A, so ReconcileParentLinks stamps A's
		// child using A's link-free path even after alias moves to B.
		const (
			aParentID = "55555555-5555-4555-8555-555555555555"
			aChildID  = "66666666-6666-4666-8666-666666666666"
		)
		fitA := deepStore(t, physicalTempDir(t), 4028)
		fitAlias := aliasOf(t, fitA)
		fitConv := filepath.Join(fitAlias, "conversations")
		if err := os.MkdirAll(fitConv, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fitConv, aParentID+".trajectory.json"),
			[]byte(`{"cascadeId":"`+aParentID+`","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"`+aChildID+`"}]}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fitConv, aChildID+".trajectory.json"),
			[]byte(`{"cascadeId":"`+aChildID+`","metadata":{"parentConversationId":"`+aParentID+`"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"a-child"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		fitInfo, err := os.Stat(fitAlias)
		if err != nil {
			t.Fatal(err)
		}
		fitLocked := newLockedFolder(fitAlias, fitInfo)
		defer fitLocked.close()
		repointAlias(t, storeB, fitAlias)
		fitDir, ok := fitLocked.insideFolder(fitConv, []string{
			filepath.Join(fitConv, aParentID+".trajectory.json"),
			filepath.Join(fitConv, aChildID+".trajectory.json"),
		})
		if !ok || fitDir != filepath.Join(fitA, "conversations") {
			t.Fatalf("4028-byte insideFolder = (%q, %v), want (%q, true)", fitDir, ok, filepath.Join(fitA, "conversations"))
		}
		if _, err := ReconcileParentLinks(fitDir, io.Discard); err != nil {
			t.Fatalf("ReconcileParentLinks(%s): %v", fitDir, err)
		}
		assertDirUnchanged(t, filepath.Join(storeB, "conversations"), wantB)
		stamped, err := cache.Read(filepath.Join(fitA, "conversations", aChildID+".trajectory.json"))
		if err != nil || stamped.StampedParentCascadeID() != aParentID {
			t.Fatalf("expected fitA child stamped with %s, got %q (err=%v)", aParentID, stamped.StampedParentCascadeID(), err)
		}
	})

	for _, size := range []int{4029, 4040} {
		t.Run(fmt.Sprintf("Watcher.Tick swap after open() on %d-byte store", size), func(t *testing.T) {
			storeA := deepStore(t, physicalTempDir(t), size)
			storeB, wantB := seedOtherStore(t, physicalTempDir(t))
			alias := aliasOf(t, storeA)

			seedPB(t, alias, "conversations", "aaa", time.Now().Add(-time.Hour))
			seedPB(t, alias, "conversations", longStoreID, time.Now().Add(-time.Hour))

			srv := fakeDaemon(t, nil)
			defer srv.Close()
			info, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}

			origHook := beforeParentLinkResolveHook
			t.Cleanup(func() { beforeParentLinkResolveHook = origHook })
			swapped := false
			beforeParentLinkResolveHook = func() {
				swapped = true
				repointAlias(t, storeB, alias)
			}

			var logs bytes.Buffer
			w := &Watcher{
				Ctx:       t.Context(),
				Root:      alias,
				BaseURL:   srv.URL,
				Client:    daemon.NewClient(srv.URL),
				Logger:    log.New(&logs, "", 0),
				Interval:  time.Second,
				UrlPinned: true,
				polled:    info,
			}
			w.Tick()

			if !swapped {
				t.Fatal("beforeParentLinkResolveHook did not fire")
			}
			if !strings.Contains(logs.String(), "skipping parent-link resolution") {
				t.Fatalf("expected parent-link skip log line:\n%s", logs.String())
			}
			if _, err := os.Stat(filepath.Join(storeA, "conversations", "aaa.trajectory.json")); err != nil {
				t.Fatalf("expected aaa.trajectory.json in store A: %v", err)
			}
			checkA := aliasOf(t, storeA)
			if _, err := os.Stat(filepath.Join(checkA, "conversations", longStoreID+".trajectory.json")); err != nil {
				t.Fatalf("expected %s.trajectory.json in store A: %v", longStoreID, err)
			}
			assertDirUnchanged(t, filepath.Join(storeB, "conversations"), wantB)
			childInB, err := cache.Read(filepath.Join(storeB, "conversations", otherChildID+".trajectory.json"))
			if err != nil {
				t.Fatal(err)
			}
			if got := childInB.StampedParentCascadeID(); got != "" {
				t.Fatalf("store B child was stamped with %q", got)
			}
		})
	}
}

// agy-reader#k7jw (rv-1ggd.1): when the root symlink is repointed to another store
// (even one holding its own watch lock with an existing sidecar of the same UUID) after
// locked.open()/stopped() and before cache.ReplaceVerified, a 4,040-byte or 4,080-byte
// store still writes cleanly into store A and leaves store B completely untouched.
func TestWatchTickK7jwSwappedLinkBeforeWriteLeavesOtherStoreUntouched(t *testing.T) {
	for _, size := range []int{4040, 4080} {
		t.Run(fmt.Sprintf("store of %d bytes", size), func(t *testing.T) {
			storeA := deepStore(t, physicalTempDir(t), size)
			storeB := filepath.Join(physicalTempDir(t), "other")
			convB := filepath.Join(storeB, "conversations")
			if err := os.MkdirAll(convB, 0o755); err != nil {
				t.Fatal(err)
			}
			existingB := []byte("{\"cascadeId\":\"" + longStoreID + "\",\"steps\":[{\"type\":\"CORTEX_STEP_TYPE_USER_INPUT\",\"userInput\":{\"userResponse\":\"store-b-existing\"}}]}\n")
			if err := os.WriteFile(filepath.Join(convB, longStoreID+".trajectory.json"), existingB, 0o600); err != nil {
				t.Fatal(err)
			}
			wantB := snapshotDir(t, convB)

			// Hold store B's watch lock in a separate process as in agy-reader#k7jw.
			releaseB := ownStore(t, storeB)
			defer releaseB()

			alias := aliasOf(t, storeA)
			seedPB(t, alias, "conversations", longStoreID, time.Now().Add(-time.Hour))

			srv := fakeDaemon(t, nil)
			defer srv.Close()
			info, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}

			origHook := beforeWriteSidecarHook
			t.Cleanup(func() { beforeWriteSidecarHook = origHook })
			swapped := false
			beforeWriteSidecarHook = func(string) {
				swapped = true
				repointAlias(t, storeB, alias)
			}

			var logs bytes.Buffer
			w := &Watcher{
				Ctx:       t.Context(),
				Root:      alias,
				BaseURL:   srv.URL,
				Client:    daemon.NewClient(srv.URL),
				Logger:    log.New(&logs, "", 0),
				Interval:  time.Second,
				UrlPinned: true,
				polled:    info,
			}
			w.Tick()

			if !swapped {
				t.Fatal("beforeWriteSidecarHook did not fire")
			}
			if !strings.Contains(logs.String(), "synced "+longStoreID) {
				t.Fatalf("expected sidecar sync in store A, got logs:\n%s", logs.String())
			}
			if strings.Contains(logs.String(), "write sidecar") || strings.Contains(logs.String(), syscall.ENAMETOOLONG.Error()) {
				t.Fatalf("unexpected write failure:\n%s", logs.String())
			}
			assertDirUnchanged(t, convB, wantB)

			checkA := aliasOf(t, storeA)
			trajA, err := cache.Read(filepath.Join(checkA, "conversations", longStoreID+".trajectory.json"))
			if err != nil {
				t.Fatalf("expected sidecar written in store A: %v", err)
			}
			if trajA.CascadeID != longStoreID {
				t.Fatalf("store A sidecar cascadeId = %q, want %q", trajA.CascadeID, longStoreID)
			}
		})
	}
}

// agy-reader#sb88 (rv-82x0.4), agy-reader#g3q5 (Option 1): parent-link resolution stays
// strictly inside the locked store's pinned directory handle. An external conversations
// symlink is refused, while an internal relative conversations symlink stays pinned even
// when repointed mid-pass to another locked store.
func TestParentLinkPassSb88SwappedConversationsLinkLeavesOtherStoreUntouched(t *testing.T) {
	const (
		aParentID     = "11111111-1111-4111-8111-111111111111"
		aChildID      = "22222222-2222-4222-8222-222222222222"
		otherParentID = "33333333-3333-4333-8333-333333333333"
		otherChildID  = "44444444-4444-4444-8444-444444444444"
	)

	seedUnstampedPair := func(t *testing.T, dir, parentID, childID, tag string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, parentID+".trajectory.json"),
			[]byte(`{"cascadeId":"`+parentID+`","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","invokeSubagent":{"results":[{"conversationId":"`+childID+`"}]}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, childID+".trajectory.json"),
			[]byte(`{"cascadeId":"`+childID+`","metadata":{"parentConversationId":"`+parentID+`"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"`+tag+`"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("external conversations symlink is refused", func(t *testing.T) {
		base := physicalTempDir(t)
		storeA := filepath.Join(base, "storeA")
		storeB := filepath.Join(base, "storeB")
		dataA := filepath.Join(base, "dataA")
		convB := filepath.Join(storeB, "conversations")
		for _, dir := range []string{storeA, dataA, convB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		convLinkA := filepath.Join(storeA, "conversations")
		symlinkT(t, dataA, convLinkA)

		// Seed a legacy source inside the externally linked conversations folder.
		// Option 1 refuses the external symlink, so the tick logs a write failure,
		// synced stays 0, and the parent-link pass does not run.
		seedPB(t, storeA, "conversations", longStoreID, time.Now().Add(-time.Hour))
		seedUnstampedPair(t, dataA, aParentID, aChildID, "a-child")
		wantA := snapshotDir(t, dataA)

		seedUnstampedPair(t, convB, otherParentID, otherChildID, "other-child")
		wantB := snapshotDir(t, convB)
		releaseB := ownStore(t, storeB)
		defer releaseB()

		srv := fakeDaemon(t, nil)
		defer srv.Close()
		infoA, err := os.Stat(storeA)
		if err != nil {
			t.Fatal(err)
		}

		origHook := beforeParentLinkResolveHook
		t.Cleanup(func() { beforeParentLinkResolveHook = origHook })
		swapped := false
		beforeParentLinkResolveHook = func() {
			swapped = true
			repointAlias(t, convB, convLinkA)
		}

		var logs bytes.Buffer
		w := &Watcher{
			Ctx:       t.Context(),
			Root:      storeA,
			BaseURL:   srv.URL,
			Client:    daemon.NewClient(srv.URL),
			Logger:    log.New(&logs, "", 0),
			Interval:  time.Second,
			UrlPinned: true,
			polled:    infoA,
		}
		w.Tick()

		if swapped {
			t.Fatal("expected parent-link pass not to run when external conversations symlink is refused")
		}
		if !strings.Contains(logs.String(), "write sidecar") {
			t.Fatalf("expected write sidecar failure for external symlink:\n%s", logs.String())
		}
		assertDirUnchanged(t, convB, wantB)
		assertDirUnchanged(t, dataA, wantA)
		childInB, err := cache.Read(filepath.Join(convB, otherChildID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := childInB.StampedParentCascadeID(); got != "" {
			t.Fatalf("store B child was stamped with %q", got)
		}
		childInA, err := cache.Read(filepath.Join(dataA, aChildID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := childInA.StampedParentCascadeID(); got != "" {
			t.Fatalf("dataA child was stamped with %q", got)
		}

		locked := newLockedFolder(storeA, infoA)
		defer locked.close()
		if _, err := locked.openSubdir("conversations"); err == nil {
			t.Fatal("expected openSubdir to refuse external conversations symlink")
		}
	})

	t.Run("internal conversations symlink stays pinned to locked store", func(t *testing.T) {
		base := physicalTempDir(t)
		storeA := filepath.Join(base, "storeA")
		storeB := filepath.Join(base, "storeB")
		convData := filepath.Join(storeA, "conv_data")
		convB := filepath.Join(storeB, "conversations")
		for _, dir := range []string{convData, convB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		convLinkA := filepath.Join(storeA, "conversations")
		symlinkT(t, "conv_data", convLinkA)

		seedPB(t, storeA, "conversations", longStoreID, time.Now().Add(-time.Hour))
		seedUnstampedPair(t, convData, aParentID, aChildID, "a-child")

		seedUnstampedPair(t, convB, otherParentID, otherChildID, "other-child")
		wantB := snapshotDir(t, convB)
		releaseB := ownStore(t, storeB)
		defer releaseB()

		srv := fakeDaemon(t, nil)
		defer srv.Close()
		infoA, err := os.Stat(storeA)
		if err != nil {
			t.Fatal(err)
		}

		origHook := beforeParentLinkResolveHook
		t.Cleanup(func() { beforeParentLinkResolveHook = origHook })
		swapped := false
		beforeParentLinkResolveHook = func() {
			swapped = true
			repointAlias(t, convB, convLinkA)
		}

		var logs bytes.Buffer
		w := &Watcher{
			Ctx:       t.Context(),
			Root:      storeA,
			BaseURL:   srv.URL,
			Client:    daemon.NewClient(srv.URL),
			Logger:    log.New(&logs, "", 0),
			Interval:  time.Second,
			UrlPinned: true,
			polled:    infoA,
		}
		w.Tick()

		if !swapped {
			t.Fatal("beforeParentLinkResolveHook did not fire")
		}
		if strings.Contains(logs.String(), "parent-link resolution failed") {
			t.Fatalf("unexpected parent-link failure:\n%s", logs.String())
		}
		assertDirUnchanged(t, convB, wantB)
		childInB, err := cache.Read(filepath.Join(convB, otherChildID+".trajectory.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := childInB.StampedParentCascadeID(); got != "" {
			t.Fatalf("store B child was stamped with %q", got)
		}
		childInA, err := cache.Read(filepath.Join(convData, aChildID+".trajectory.json"))
		if err != nil || childInA.StampedParentCascadeID() != aParentID {
			t.Fatalf("expected convData child stamped with %s, got %q (err=%v)", aParentID, childInA.StampedParentCascadeID(), err)
		}
	})
}

// agy-reader#z1q6 (rv-avd7.1): when a store's conversations directory is an external
// symlink, lockedFolder refuses it instead of falling back to os.OpenRoot by path, so
// repointing conversations to another locked store mid-poll cannot overwrite that store.
func TestWatchTickZ1q6SwappedConversationsLinkLeavesOtherStoreUntouched(t *testing.T) {
	for _, size := range []int{3000, 4080} {
		t.Run(fmt.Sprintf("store of %d bytes", size), func(t *testing.T) {
			storeA := deepStore(t, physicalTempDir(t), size)
			alias := aliasOf(t, storeA)
			dataA := filepath.Join(physicalTempDir(t), "dataA")
			storeB := filepath.Join(physicalTempDir(t), "other")
			convB := filepath.Join(storeB, "conversations")
			for _, dir := range []string{dataA, convB} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			convLinkA := filepath.Join(alias, "conversations")
			symlinkT(t, dataA, convLinkA)

			pbA := seedPB(t, alias, "conversations", longStoreID, time.Now().Add(-time.Hour))
			pbBytes, err := os.ReadFile(pbA)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(convB, longStoreID+".pb"), pbBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			existingB := []byte("{\"cascadeId\":\"" + longStoreID + "\",\"steps\":[{\"type\":\"CORTEX_STEP_TYPE_USER_INPUT\",\"userInput\":{\"userResponse\":\"store-b-existing\"}}]}\n")
			if err := os.WriteFile(filepath.Join(convB, longStoreID+".trajectory.json"), existingB, 0o600); err != nil {
				t.Fatal(err)
			}
			wantB := snapshotDir(t, convB)
			releaseB := ownStore(t, storeB)
			defer releaseB()

			srv := fakeDaemon(t, nil)
			defer srv.Close()
			infoA, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}

			origHook := beforeWriteSidecarHook
			t.Cleanup(func() { beforeWriteSidecarHook = origHook })
			swapped := false
			beforeWriteSidecarHook = func(string) {
				swapped = true
				repointAlias(t, convB, convLinkA)
			}

			var logs bytes.Buffer
			w := &Watcher{
				Ctx:       t.Context(),
				Root:      alias,
				BaseURL:   srv.URL,
				Client:    daemon.NewClient(srv.URL),
				Logger:    log.New(&logs, "", 0),
				Interval:  time.Second,
				UrlPinned: true,
				polled:    infoA,
			}
			w.Tick()

			if !swapped {
				t.Fatal("beforeWriteSidecarHook did not fire")
			}
			if !strings.Contains(logs.String(), "write sidecar") {
				t.Fatalf("expected write sidecar failure when conversations is an external symlink, got logs:\n%s", logs.String())
			}
			assertDirUnchanged(t, convB, wantB)
			if _, err := os.Stat(filepath.Join(dataA, longStoreID+".trajectory.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected no sidecar in dataA, got err=%v", err)
			}
		})
	}
}

type syncNotifyWriter struct {
	buf     *bytes.Buffer
	needle  string
	fired   bool
	onMatch func()
}

func (w *syncNotifyWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if !w.fired && strings.Contains(w.buf.String(), w.needle) {
		w.fired = true
		w.onMatch()
	}
	return n, err
}

// agy-reader#yf6x (rv-ryc1.1): when conversations is an internal relative symlink
// retargeted old -> new mid-poll between two syncs, openSubdir must drop its stale
// cached handle so the second sidecar is published in new rather than old.
func TestWatchTickRvRyc1RetargetedConversationsLinkPublishesToNewFolder(t *testing.T) {
	const (
		firstID  = "11111111-1111-4111-8111-111111111111"
		secondID = "22222222-2222-4222-8222-222222222222"
	)
	seedDBWithText := func(t *testing.T, dir, id, msg string, mtime time.Time) {
		t.Helper()
		dbPath := filepath.Join(dir, id+".db")
		raw := []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"` + msg + `"},"metadata":{}}],"metadata":{}}`)
		testfixture.Source(t, dbPath, raw)
		if err := os.Chtimes(dbPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	serveReplies := func(t *testing.T, replies map[string]string) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/LoadTrajectory"):
				_, _ = w.Write([]byte(`{}`))
			case strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory"):
				var req daemon.GetCascadeTrajectoryRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				msg, ok := replies[req.CascadeID]
				if !ok {
					http.NotFound(w, r)
					return
				}
				resp := daemon.GetCascadeTrajectoryResponse{
					Trajectory: daemon.Trajectory{
						CascadeID: req.CascadeID,
						Steps: []daemon.Step{
							{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: msg}},
						},
					},
				}
				if err := json.NewEncoder(w).Encode(resp); err != nil {
					t.Errorf("encode response: %v", err)
				}
			default:
				http.NotFound(w, r)
			}
		}))
	}

	t.Run("beforeWriteSidecarHook retargets conversations mid-poll", func(t *testing.T) {
		store := filepath.Join(physicalTempDir(t), "store")
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		now := time.Now()
		seedDB(t, store, "old", firstID, now.Add(-10*time.Minute), time.Time{})
		seedDB(t, store, "old", secondID, now.Add(-20*time.Minute), time.Time{})
		seedDB(t, store, "new", secondID, now.Add(-20*time.Minute), time.Time{})

		srv := fakeDaemon(t, nil)
		defer srv.Close()
		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}

		origHook := beforeWriteSidecarHook
		t.Cleanup(func() { beforeWriteSidecarHook = origHook })
		swapped := false
		beforeWriteSidecarHook = func(sidecarPath string) {
			if strings.HasSuffix(sidecarPath, secondID+".trajectory.json") {
				swapped = true
				repointAlias(t, "new", convLink)
			}
		}

		var logs bytes.Buffer
		w := &Watcher{
			Ctx:       t.Context(),
			Root:      store,
			BaseURL:   srv.URL,
			Client:    daemon.NewClient(srv.URL),
			Logger:    log.New(&logs, "", 0),
			Interval:  time.Second,
			UrlPinned: true,
			polled:    info,
		}
		w.Tick()

		if !swapped {
			t.Fatal("beforeWriteSidecarHook did not fire for second conversation")
		}
		if _, err := os.Stat(filepath.Join(oldDir, secondID+".trajectory.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no second sidecar in old folder, got err=%v\nlogs:\n%s", err, logs.String())
		}
		if _, err := os.Stat(filepath.Join(newDir, secondID+".trajectory.json")); err != nil {
			t.Fatalf("expected second sidecar in new folder: %v\nlogs:\n%s", err, logs.String())
		}
	})

	t.Run("retargeted between syncs with distinct second database", func(t *testing.T) {
		store := filepath.Join(physicalTempDir(t), "store")
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		now := time.Now()
		seedDBWithText(t, oldDir, firstID, "old-1", now.Add(-10*time.Minute))
		seedDBWithText(t, oldDir, secondID, "old-2", now.Add(-20*time.Minute))
		seedDBWithText(t, newDir, secondID, "new-2", now.Add(-20*time.Minute))

		srv := serveReplies(t, map[string]string{
			firstID:  "old-1",
			secondID: "new-2",
		})
		defer srv.Close()
		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}

		origHook := beforeWriteSidecarHook
		t.Cleanup(func() { beforeWriteSidecarHook = origHook })
		wroteSecond := false
		beforeWriteSidecarHook = func(sidecarPath string) {
			if strings.HasSuffix(sidecarPath, secondID+".trajectory.json") {
				wroteSecond = true
			}
		}

		var logs bytes.Buffer
		lw := &syncNotifyWriter{
			buf:    &logs,
			needle: "synced " + firstID,
			onMatch: func() {
				repointAlias(t, "new", convLink)
			},
		}
		w := &Watcher{
			Ctx:       t.Context(),
			Root:      store,
			BaseURL:   srv.URL,
			Client:    daemon.NewClient(srv.URL),
			Logger:    log.New(lw, "", 0),
			Interval:  time.Second,
			UrlPinned: true,
			polled:    info,
		}
		w.Tick()

		if !lw.fired {
			t.Fatalf("did not observe first sync in logs:\n%s", logs.String())
		}
		if !wroteSecond {
			t.Fatalf("beforeWriteSidecarHook did not fire for second conversation:\n%s", logs.String())
		}
		if _, err := os.Stat(filepath.Join(oldDir, secondID+".trajectory.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no second sidecar in old folder, got err=%v\nlogs:\n%s", err, logs.String())
		}
		traj, err := cache.Read(filepath.Join(newDir, secondID+".trajectory.json"))
		if err != nil {
			t.Fatalf("expected second sidecar in new folder: %v\nlogs:\n%s", err, logs.String())
		}
		if len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "new-2" {
			t.Fatalf("unexpected second sidecar payload: %+v", traj.Steps)
		}
	})
}

// agy-reader#yf6x (rv-ryc1.2): when store A's conversations folder is renamed into locked
// store B between two syncs in one poll, openSubdir must drop its cached handle rather than
// continuing to write into B/conversations.
func TestWatchTickRvRyc1RenamedConversationsLeavesOtherStoreUntouched(t *testing.T) {
	const (
		firstID  = "11111111-1111-4111-8111-111111111111"
		secondID = "22222222-2222-4222-8222-222222222222"
	)
	base := physicalTempDir(t)
	storeA := filepath.Join(base, "storeA")
	storeB := filepath.Join(base, "storeB")
	convA := filepath.Join(storeA, "conversations")
	convB := filepath.Join(storeB, "conversations")
	for _, dir := range []string{convA, storeB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	releaseB := ownStore(t, storeB)
	defer releaseB()

	now := time.Now()
	seedPB(t, storeA, "conversations", firstID, now.Add(-10*time.Minute))
	seedPB(t, storeA, "conversations", secondID, now.Add(-20*time.Minute))

	srv := fakeDaemon(t, nil)
	defer srv.Close()
	infoA, err := os.Stat(storeA)
	if err != nil {
		t.Fatal(err)
	}

	origHook := beforeWriteSidecarHook
	t.Cleanup(func() { beforeWriteSidecarHook = origHook })
	renamed := false
	var wantB map[string][]byte
	beforeWriteSidecarHook = func(sidecarPath string) {
		if strings.HasSuffix(sidecarPath, secondID+".trajectory.json") {
			renamed = true
			if err := os.Rename(convA, convB); err != nil {
				t.Fatal(err)
			}
			wantB = snapshotDir(t, convB)
		}
	}

	var logs bytes.Buffer
	w := &Watcher{
		Ctx:       t.Context(),
		Root:      storeA,
		BaseURL:   srv.URL,
		Client:    daemon.NewClient(srv.URL),
		Logger:    log.New(&logs, "", 0),
		Interval:  time.Second,
		UrlPinned: true,
		polled:    infoA,
	}
	w.Tick()

	if !renamed {
		t.Fatal("beforeWriteSidecarHook did not fire for second conversation")
	}
	if !strings.Contains(logs.String(), "write sidecar") {
		t.Fatalf("expected write sidecar failure after renaming conversations away, got logs:\n%s", logs.String())
	}
	assertDirUnchanged(t, convB, wantB)
	if _, err := os.Stat(filepath.Join(convB, secondID+".trajectory.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no second sidecar written into store B, got err=%v", err)
	}
}
