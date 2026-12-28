//go:build linux

package vcache

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// setSavedProfile gives the cache file c last saved another verification
// profile, as if a build with other rules had written it.
func setSavedProfile(t *testing.T, c *Cache, profile string) {
	t.Helper()
	raw, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	var disk DiskCache
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	disk.Profile = profile
	if raw, err = json.Marshal(disk); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An install that changes the verification rules forgets every result, but not
// which sidecars the watcher wrote. Rules that refuse more need not rewrite a
// sidecar (completeness.VerifierRevision), so a second install soon after one
// that rewrote them all would otherwise bring back the short limit for every
// quiet session (agy-reader#mfkv).
func TestOwnWriteSurvivesRuleChange(t *testing.T) {
	for _, tc := range []struct {
		name            string
		checked         bool // checked, so stored with its entry, before the install
		record, touched bool
		long            bool
	}{
		{name: "own write", record: true, long: true},
		{name: "own write, checked before", record: true, checked: true, long: true},
		{name: "own write, then changed by something else", record: true, checked: true, touched: true},
		{name: "write by something else", checked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, s, c := dummyFixture(t)
			written := time.Now().Add(30 * time.Hour)
			if err := os.Chtimes(s.SidecarPath, written, written); err != nil {
				t.Fatal(err)
			}
			if tc.record {
				c.RecordWrite(s)
			}
			at := written.Add(time.Minute)
			if tc.checked {
				lookupAt(t, c, s, at)
			}
			if err := c.Save(); err != nil {
				t.Fatal(err)
			}
			setSavedProfile(t, c, "older rules")
			if tc.touched {
				// In the same second as the watcher's own write.
				other := written.Add(time.Millisecond)
				if err := os.Chtimes(s.SidecarPath, other, other); err != nil {
					t.Fatal(err)
				}
			}
			c = openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
			at = at.Add(time.Second)
			if lookupAt(t, c, s, at) {
				t.Fatal("a result checked under older rules was reused")
			}
			if !lookupAt(t, c, s, at.Add(Lifetime(s.PBPath)-time.Second)) {
				t.Fatal("not reused within the short limit")
			}
			if got := lookupAt(t, c, s, at.Add(time.Hour)); got != tc.long {
				t.Fatalf("reused an hour after the check = %v, want %v", got, tc.long)
			}
		})
	}
}

// Over random days of writes, restarts, installs and clock steps, no change
// goes unnoticed for longer than docs/watch-mode.md promises. A change file
// metadata shows is noticed by the next poll. One it does not show is noticed
// within a limit worked out here from the test's own record of what changed,
// not from the cache's: five minutes, or a quarter of the time the session had
// been quiet when checked, and never six hours. The watcher's own writes do
// not count as changes; the same write by anything else does.
//
// Changes are dated with mtime, since only the kernel sets ctime.
func TestRandomDayNoticesEveryChangeInTime(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { randomDay(t, rand.New(rand.NewPCG(seed, 55))) })
	}
}

func randomDay(t *testing.T, r *rand.Rand) {
	const poll = time.Minute
	type conversation struct {
		s discovery.Session
		// content counts every change; checked is what the last full check saw.
		content, checked int
		hiddenSince      time.Duration // first change since that check, in real time
		visible          bool          // a change since that check shows in metadata
		// Wall-clock time of the source's last change, and of the present
		// sidecar if anything but the watcher wrote it.
		source, sidecar time.Time
		checkedAt       time.Duration
		promised        time.Duration
	}
	dir, cacheDir := t.TempDir(), t.TempDir()
	// The files' real ctime is now; the simulated day starts well after it.
	elapsed := time.Duration(0)
	wall := time.Now().Add(48 * time.Hour)
	stepped := map[int]time.Duration{} // clock steps back since each check
	all := make([]*conversation, 30)
	byPath := map[string]*conversation{}
	var sessions []discovery.Session
	put := func(path string, at time.Time) {
		t.Helper()
		// Replace the file, as the sidecar writer does.
		if err := os.WriteFile(path+".tmp", fmt.Appendf(nil, "%d", r.IntN(1000)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path+".tmp", at, at); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	for i := range all {
		base := filepath.Join(dir, fmt.Sprintf("made-up-%02d", i))
		c := &conversation{s: discovery.Session{PBPath: base + ".db", SidecarPath: base + ".trajectory.json"}, checked: -1}
		c.source = wall.Add(-time.Duration(r.Int64N(int64(47 * time.Hour))))
		c.sidecar = c.source
		put(c.s.PBPath, c.source)
		put(c.s.SidecarPath, c.sidecar)
		all[i], byPath[c.s.PBPath] = c, c
		sessions = append(sessions, c.s)
	}
	open := func() *Cache {
		c := Open(dir, cacheDir, "test-boot")
		c.SetNow(func() time.Time { return wall })
		return c
	}
	cache := open()
	var hidden, seen, longReuse, ownWrites int
	for ; elapsed < 24*time.Hour; elapsed, wall = elapsed+poll, wall.Add(poll) {
		if r.IntN(240) == 0 { // restart, at times into other rules
			if err := cache.Save(); err != nil {
				t.Fatal(err)
			}
			if r.IntN(2) == 0 {
				if _, err := os.Stat(cache.path); err == nil {
					setSavedProfile(t, cache, "older rules")
				}
			}
			cache = open()
		}
		if r.IntN(480) == 0 { // the clock goes back
			back := time.Duration(r.Int64N(int64(2 * time.Hour)))
			wall = wall.Add(-back)
			for i := range all {
				stepped[i] += back
			}
		}
		for _, c := range all {
			if r.IntN(200) != 0 {
				continue
			}
			if c.content == c.checked {
				c.hiddenSince, c.visible = elapsed, false
			}
			c.content++
			switch r.IntN(4) {
			case 0: // nothing in the metadata shows it
				hidden++
				continue
			case 1:
				put(c.s.PBPath, wall)
				c.source = wall
			case 2: // something else replaces the sidecar
				put(c.s.SidecarPath, wall)
				c.sidecar = wall
			case 3: // the watcher writes it, and at times something else does in the same second
				put(c.s.SidecarPath, wall)
				cache.RecordWrite(c.s)
				c.sidecar = time.Time{}
				ownWrites++
				if r.IntN(2) == 0 {
					c.sidecar = wall.Add(time.Millisecond)
					put(c.s.SidecarPath, c.sidecar)
				}
			}
			c.visible = true
			seen++
		}
		cache.Prune(sessions)
		for i, c := range all {
			before := c.checked
			cache.IsStale(c.s, func(s discovery.Session) (bool, string) {
				c := byPath[s.PBPath]
				c.checked, c.checkedAt = c.content, elapsed
				changed := c.source
				if c.sidecar.After(changed) {
					changed = c.sidecar
				}
				c.promised = min(max(5*time.Minute, wall.Sub(changed)/4), 6*time.Hour)
				stepped[i] = 0
				return false, "verified"
			})
			if c.checkedAt != elapsed && elapsed-c.checkedAt > 5*time.Minute {
				longReuse++
			}
			if c.content == c.checked {
				continue
			}
			if c.visible {
				t.Fatalf("%v: a visible change to conversation %d was not noticed at once (content %d, checked %d)", elapsed, i, c.content, before)
			}
			// The test's clock is a wall clock alone, so a step back hides as
			// much of a result's age. A running watcher reads Go's monotonic
			// clock; only a restart can lose the step.
			if late := elapsed - c.hiddenSince; late >= c.promised+stepped[i] {
				t.Fatalf("%v: conversation %d has a change unnoticed for %v, promised %v", elapsed, i, late, c.promised)
			}
			if age := elapsed - c.checkedAt; age >= c.promised+stepped[i] {
				t.Fatalf("%v: conversation %d reused for %v, promised %v", elapsed, i, age, c.promised)
			}
		}
	}
	if hidden == 0 || seen == 0 || ownWrites == 0 || longReuse == 0 {
		t.Fatalf("day too quiet to test anything: %d hidden, %d visible, %d own writes, %d long reuses", hidden, seen, ownWrites, longReuse)
	}
}
