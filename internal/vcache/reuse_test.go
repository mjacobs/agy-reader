//go:build linux

package vcache

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

// lookupAt runs one cache lookup with the clock at now and reports whether the
// remembered result was reused instead of checked in full.
func lookupAt(t *testing.T, c *Cache, s discovery.Session, now time.Time) bool {
	t.Helper()
	c.SetNow(func() time.Time { return now })
	stale, reason := c.IsStale(s, alwaysFresh)
	if stale {
		t.Fatalf("stale at %v: %s", now, reason)
	}
	return reason == "verified-cached"
}

// changedAtOf is when the fixture's files last changed, as the cache sees it.
func changedAtOf(t *testing.T, s discovery.Session) time.Time {
	t.Helper()
	files, ok := Fingerprint(s)
	if !ok {
		t.Fatal("no fingerprint")
	}
	changed, ok := files.changedAt()
	if !ok {
		t.Fatalf("no change time: %+v", files)
	}
	return changed
}

// awaitTimestampTick waits until the file clock has moved past every timestamp
// in the fixture's fingerprint, so a change made next gets a later ctime than
// the one the cache remembered. Without multigrain timestamps the kernel
// stamps files from a coarse clock that ticks every few milliseconds, so a
// change in the same tick as the fixture's own writes can leave size, mtime
// and ctime as they were, and the test would fail for a reason unrelated to
// the cache.
func awaitTimestampTick(t *testing.T, s discovery.Session) {
	t.Helper()
	latest := changedAtOf(t, s)
	probe := filepath.Join(filepath.Dir(s.PBPath), ".tick-probe")
	defer os.Remove(probe)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if err := os.WriteFile(probe, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		state, ok := statFile(probe, true)
		if !ok {
			t.Fatal("cannot stat timestamp probe")
		}
		if time.Unix(0, max(state.Mtime, state.Ctime)).After(latest) {
			return
		}
	}
	t.Fatalf("file clock did not move past %v within 5s", latest)
}

// How long a checked result is reused depends on how long the session had
// been quiet when it was checked (agy-reader#5kdz). A session that changed
// recently keeps the four-to-five-minute limit. One quiet for an hour is
// reused for a quarter of that, 15 minutes. One quiet for a day or a month
// reaches the cap, which stays below six hours.
func TestReuseGrowsWithQuietTime(t *testing.T) {
	for _, tc := range []struct {
		name  string
		quiet time.Duration
		want  func(path string) time.Duration
	}{
		{"changed-recently", SettleWindow + time.Second, Lifetime},
		{"changed-ten-minutes-ago", 10 * time.Minute, Lifetime},
		{"quiet-for-an-hour", time.Hour, func(string) time.Duration { return 15 * time.Minute }},
		{"quiet-for-a-day", 24 * time.Hour, QuietLifetime},
		{"quiet-for-a-month", 30 * 24 * time.Hour, QuietLifetime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, c := dummyFixture(t)
			checkedAt := changedAtOf(t, s).Add(tc.quiet)
			if lookupAt(t, c, s, checkedAt) {
				t.Fatal("first lookup reused")
			}
			limit := tc.want(s.PBPath)
			if limit > MaxLifetime {
				t.Fatalf("expected limit %v exceeds %v", limit, MaxLifetime)
			}
			if got := ReuseLimit(s.PBPath, c.entries[s.PBPath].Files, checkedAt); got != limit {
				t.Fatalf("ReuseLimit = %v, want %v", got, limit)
			}
			if !lookupAt(t, c, s, checkedAt.Add(limit-time.Second)) {
				t.Fatalf("not reused %v after the check, within the %v limit", limit-time.Second, limit)
			}
			if lookupAt(t, c, s, checkedAt.Add(limit)) {
				t.Fatalf("still reused %v after the check, at the limit", limit)
			}
		})
	}
}

// The short limit is spread over minute four to five and the cap over hour
// five to six, per source, and no limit reaches six hours however long the
// session has been quiet.
func TestReuseLimitBounds(t *testing.T) {
	changed := time.Unix(1_700_000_000, 0)
	files := Files{Source: File{Exists: true, Size: 1, Mtime: changed.UnixNano(), Ctime: changed.UnixNano()}}
	for i := range 2000 {
		path := fmt.Sprintf("/store/conversations/%04d.db", i)
		if l := Lifetime(path); l < 4*time.Minute || l >= 5*time.Minute {
			t.Fatalf("Lifetime(%s) = %v", path, l)
		}
		if q := QuietLifetime(path); q < 5*time.Hour || q >= MaxLifetime {
			t.Fatalf("QuietLifetime(%s) = %v", path, q)
		}
		for _, quiet := range []time.Duration{-time.Hour, 0, time.Minute, time.Hour, 20 * time.Hour, 100 * 365 * 24 * time.Hour} {
			l := ReuseLimit(path, files, changed.Add(quiet))
			if l < Lifetime(path) || l >= MaxLifetime {
				t.Fatalf("ReuseLimit(%s, quiet %v) = %v", path, quiet, l)
			}
		}
	}
}

// Quiet time counts from the later of each file's mtime and ctime. Setting
// the mtimes back two days, which anyone can do, leaves the ctime at the
// moment of the change, so the session still counts as just changed.
func TestReuseIgnoresMtimeSetBack(t *testing.T) {
	_, s, c := dummyFixture(t)
	old := time.Now().Add(-48 * time.Hour)
	for _, path := range []string{s.PBPath, s.SidecarPath} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	files, ok := Fingerprint(s)
	if !ok {
		t.Fatal("no fingerprint after backdating the files")
	}
	checkedAt := time.Unix(0, max(files.Source.Ctime, files.Sidecar.Ctime)).Add(SettleWindow + time.Nanosecond)
	if lookupAt(t, c, s, checkedAt) {
		t.Fatal("first lookup reused")
	}
	limit := Lifetime(s.PBPath)
	if !lookupAt(t, c, s, checkedAt.Add(limit-time.Second)) {
		t.Fatal("settled files were not reused within the short limit")
	}
	if lookupAt(t, c, s, checkedAt.Add(limit)) {
		t.Fatal("mtimes set back lengthened reuse past the short limit")
	}
}

// A WAL with content counts towards quiet time: the session changed when its
// last frame was written, whatever the database file's own times say.
func TestReuseCountsWALWithContent(t *testing.T) {
	_, s, _ := dummyFixture(t)
	files, ok := Fingerprint(s)
	if !ok {
		t.Fatal("no fingerprint")
	}
	walChanged := time.Unix(0, files.Source.Ctime).Add(30 * time.Hour)
	checkedAt := walChanged.Add(time.Minute)
	files.WAL = File{Exists: true, Size: 8272, Mtime: walChanged.UnixNano(), Ctime: walChanged.UnixNano()}
	if got := ReuseLimit(s.PBPath, files, checkedAt); got != Lifetime(s.PBPath) {
		t.Fatalf("WAL written a minute before the check: limit %v, want %v", got, Lifetime(s.PBPath))
	}
	files.WAL.Size = 0
	if got, want := ReuseLimit(s.PBPath, files, checkedAt), QuietLifetime(s.PBPath); got != want {
		t.Fatalf("empty WAL counted: limit %v, want %v", got, want)
	}
}

// A long-quiet session that is reused for hours is still checked in full at
// once when anything the fingerprint sees changes (agy-reader#8k4s): a
// metadata-only change to the source or the sidecar, or a new WAL-index header.
func TestQuietSessionRechecksVisibleChangeAtOnce(t *testing.T) {
	for _, change := range []string{"none", "source-chmod", "sidecar-rewrite", "wal-index-header"} {
		t.Run(change, func(t *testing.T) {
			_, s, c := dummyFixture(t)
			if err := os.WriteFile(s.PBPath+"-wal", testWAL("cursalts", nil), 0600); err != nil {
				t.Fatal(err)
			}
			writeShmHeader(t, s, testWALIndex(1))
			checkedAt := changedAtOf(t, s).Add(24 * time.Hour)
			lookupAt(t, c, s, checkedAt)
			if !lookupAt(t, c, s, checkedAt.Add(time.Hour)) {
				t.Fatal("quiet session not reused an hour after its check")
			}
			awaitTimestampTick(t, s)
			switch change {
			case "source-chmod":
				if err := os.Chmod(s.PBPath, 0o640); err != nil {
					t.Fatal(err)
				}
			case "sidecar-rewrite":
				info, err := os.Stat(s.SidecarPath)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(s.SidecarPath)
				if err != nil {
					t.Fatal(err)
				}
				copy(raw[len(raw)-5:], "54321")
				if err := os.WriteFile(s.SidecarPath, raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(s.SidecarPath, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "wal-index-header":
				writeShmHeader(t, s, testWALIndex(2))
			}
			reused := lookupAt(t, c, s, checkedAt.Add(time.Hour+time.Minute))
			if want := change == "none"; reused != want {
				t.Fatalf("reused after %s = %v, want %v", change, reused, want)
			}
		})
	}
}

// A check of files changed within SettleWindow of its start is not remembered:
// a same-size write after the check read the content, in the clock tick of the
// change before it, would leave every timestamp in the fingerprint as it was.
// Once the files have settled, the same check is remembered.
func TestCacheDoesNotRememberUnsettledCheck(t *testing.T) {
	_, s, c := dummyFixture(t)
	changed := time.Unix(0, func() int64 {
		files, ok := Fingerprint(s)
		if !ok {
			t.Fatal("no fingerprint")
		}
		return max(files.Source.Ctime, files.Sidecar.Ctime)
	}())
	for _, tc := range []struct {
		name     string
		at       time.Time
		remember bool
	}{
		{"same-tick", changed, false},
		{"ctime-in-future", changed.Add(-time.Hour), false},
		{"at-window", changed.Add(SettleWindow), false},
		{"settled", changed.Add(SettleWindow + time.Nanosecond), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delete(c.entries, s.PBPath)
			lookupAt(t, c, s, tc.at)
			if _, remembered := c.entries[s.PBPath]; remembered != tc.remember {
				t.Fatalf("check at %v remembered = %v, want %v", tc.at.Sub(changed), remembered, tc.remember)
			}
			if got := lookupAt(t, c, s, tc.at.Add(time.Second)); got != tc.remember {
				t.Fatalf("next lookup reused = %v, want %v", got, tc.remember)
			}
		})
	}
}

// Settled counts the ctime of every file in the fingerprint, and only ctime:
// an mtime anyone set into the future does not keep a session from being
// remembered, and one set back does not make a fresh change settled.
func TestSettledCountsEveryFilesCtime(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	old := at.Add(-time.Hour).UnixNano()
	fresh := at.Add(-SettleWindow).UnixNano()
	settled := File{Exists: true, Size: 1, Mtime: old, Ctime: old}
	base := Files{Source: settled, Sidecar: settled}
	if !Settled(base, at) {
		t.Fatal("files changed an hour ago not settled")
	}
	future := base
	future.Source.Mtime = at.Add(time.Hour).UnixNano()
	if !Settled(future, at) {
		t.Fatal("an mtime in the future kept settled files from being remembered")
	}
	for _, name := range []string{"source", "wal", "journal", "sidecar"} {
		files := base
		changed := File{Exists: true, Mtime: old, Ctime: fresh}
		switch name {
		case "source":
			files.Source = changed
		case "wal":
			files.WAL = changed
		case "journal":
			files.Journal = changed
		case "sidecar":
			files.Sidecar = changed
		}
		if Settled(files, at) {
			t.Fatalf("%s changed SettleWindow before the check counted as settled", name)
		}
	}
	missing := base
	missing.WAL = File{}
	if !Settled(missing, at) {
		t.Fatal("a missing WAL kept settled files from being remembered")
	}
}

// A sidecar the watcher has just written does not make a long-quiet session
// look recently changed (agy-reader#mfkv): after an upgrade rewrites every
// sidecar, each check is still reused for hours. A sidecar that anything else
// changed, or a source that changed, keeps the short limit. A mtime in the
// future stands in for the later change, since nothing can set ctime back.
func TestReuseAfterOwnSidecarWrite(t *testing.T) {
	const quiet = 30 * time.Hour
	for _, tc := range []struct {
		name            string
		record, restart bool
		recheckRestart  bool                             // restart again between the two checks
		touch           func(s discovery.Session) string // changed after the write
		long            bool
	}{
		{name: "own write", record: true, long: true},
		{name: "own write, after a restart", record: true, restart: true, long: true},
		{name: "own write, restart after its check", record: true, recheckRestart: true, long: true},
		{name: "write by something else"},
		{name: "own write, then changed by something else", record: true, touch: func(s discovery.Session) string { return s.SidecarPath }},
		{name: "own write, source changed", record: true, touch: func(s discovery.Session) string { return s.PBPath }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, s, c := dummyFixture(t)
			written := time.Now().Add(quiet)
			if err := os.Chtimes(s.SidecarPath, written, written); err != nil {
				t.Fatal(err)
			}
			if tc.record {
				c.RecordWrite(s)
			}
			changed := written
			if tc.touch != nil {
				changed = written.Add(time.Second)
				if err := os.Chtimes(tc.touch(s), changed, changed); err != nil {
					t.Fatal(err)
				}
			}
			if tc.restart {
				if err := c.Save(); err != nil {
					t.Fatal(err)
				}
				c = openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
			}
			checkedAt := changed.Add(time.Minute)
			if lookupAt(t, c, s, checkedAt) {
				t.Fatal("first lookup reused")
			}
			if tc.recheckRestart {
				if err := c.Save(); err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(c.path)
				if err != nil {
					t.Fatal(err)
				}
				// A path repeated for its write could push a large store's
				// file past the size Open reads (agy-reader#fvw7).
				if n := strings.Count(string(raw), s.PBPath); n != 1 {
					t.Fatalf("saved cache names the source %d times, want 1: %s", n, raw)
				}
				c = openSettled(dir, filepath.Dir(filepath.Dir(c.path)))
			}
			if !lookupAt(t, c, s, checkedAt.Add(Lifetime(s.PBPath)-time.Second)) {
				t.Fatal("not reused within the short limit")
			}
			if got := lookupAt(t, c, s, checkedAt.Add(time.Hour)); got != tc.long {
				t.Fatalf("reused an hour after the check = %v, want %v", got, tc.long)
			}
			// The long limit still ends, and the next check gets it again: the
			// write is remembered past the result it was recorded for.
			if tc.long {
				next := checkedAt.Add(MaxLifetime)
				if lookupAt(t, c, s, next) {
					t.Fatal("reused past the longest limit")
				}
				if !lookupAt(t, c, s, next.Add(time.Hour)) {
					t.Fatal("second check not reused an hour later")
				}
			}
		})
	}
}

// A second own write after the check, as when a parent link is added later, is
// remembered across a restart too (agy-reader#kc2t).
func TestOwnWriteAfterCheckSurvivesRestart(t *testing.T) {
	dir, s, c := dummyFixture(t)
	c.RecordWrite(s)
	lookupAt(t, c, s, settledNow())
	if !c.entries[s.PBPath].OwnWrite {
		t.Fatal("check not stored as covering an own write")
	}
	later := time.Now().Add(30 * time.Hour)
	if err := os.Chtimes(s.SidecarPath, later, later); err != nil {
		t.Fatal(err)
	}
	c.RecordWrite(s)
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if c = openSettled(dir, filepath.Dir(filepath.Dir(c.path))); !c.OwnsSidecar(s) {
		t.Fatal("restart forgot the later own write")
	}
}

// A remembered write goes when its session does.
func TestPruneForgetsOwnWrites(t *testing.T) {
	_, s, c := dummyFixture(t)
	c.RecordWrite(s)
	c.Prune([]discovery.Session{s})
	if len(c.written) != 1 {
		t.Fatalf("pruned the write of a present session: %v", c.written)
	}
	c.Prune(nil)
	if len(c.written) != 0 {
		t.Fatalf("kept the write of a missing session: %v", c.written)
	}
}
