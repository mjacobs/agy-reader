package cache_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/testperm"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
)

const newerID = "11111111-2222-4333-8444-555555555555"

func capturedAs(t *testing.T, path, raw string) bool {
	t.Helper()
	saved, err := cache.Capture(path, &daemon.Trajectory{CascadeID: newerID, RawJSON: []byte(raw)}, newerID, "unsupported projection", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCaptureKeepsVerifiedSidecarAndSavesNewerBesideIt(t *testing.T) {
	p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
	verified := `{"cascadeId":"` + newerID + `","steps":[1],"agyReader":{"parentCascadeId":"p","completeness":{"profile":"older"}}}`
	if err := os.WriteFile(p, []byte(verified), 0o600); err != nil {
		t.Fatal(err)
	}
	newer := cache.NewerPath(p)
	if strings.HasSuffix(newer, ".trajectory.json") {
		t.Fatalf("%s would be read as another conversation's sidecar", newer)
	}
	for _, steps := range []string{"[1,2]", "[1,2,3]"} {
		raw := `{"cascadeId":"` + newerID + `","steps":` + steps + `}`
		if !capturedAs(t, p, raw) {
			t.Fatal("newer transcript was not saved")
		}
		if capturedAs(t, p, raw) {
			t.Fatal("unchanged newer transcript was written again")
		}
		if got := readText(t, p); got != verified {
			t.Fatalf("verified sidecar changed: %s", got)
		}
		got := readText(t, newer)
		if a := completeness.ReadAttestation([]byte(got)); a == nil || a.State != "unverified" {
			t.Fatalf("newer transcript is not marked unverified: %s", got)
		}
		if !strings.Contains(got, `"parentCascadeId": "p"`) {
			t.Fatalf("newer transcript lost its parent link: %s", got)
		}
		if last := steps[len(steps)-2 : len(steps)-1]; !strings.Contains(got, "\n    "+last+"\n") {
			t.Fatalf("newer transcript lacks step %s: %s", last, got)
		}
	}
	if info, err := os.Stat(newer); err != nil {
		t.Fatal(err)
	} else {
		testperm.Check(t, newer, info, true)
	}

	// An unverified reply equal to the sidecar can be an older copy, so only a
	// verification removes the newer transcript.
	same := &daemon.Trajectory{CascadeID: newerID, RawJSON: []byte(`{ "cascadeId": "` + newerID + `", "steps": [ 1 ] }`)}
	if saved, err := cache.Capture(p, same, newerID, "unsupported projection", time.Now()); saved || err == nil {
		t.Fatal("a reply equal to the older sidecar was taken as current")
	}
	if _, err := os.Stat(newer); err != nil {
		t.Fatal(err)
	}
	cache.RemoveNewer(p, time.Now().Add(-time.Hour))
	if _, err := os.Stat(newer); err != nil {
		t.Fatalf("removed for an older source: %v", err)
	}
	cache.RemoveNewer(p, time.Now())
	if _, err := os.Stat(newer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("superseded transcript remains: %v", err)
	}
}

func TestCaptureUpdatesEarlierUnverifiedTranscriptInPlace(t *testing.T) {
	p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
	for _, text := range []string{"first", "second"} {
		if !capturedAs(t, p, `{"cascadeId":"`+newerID+`","steps":["`+text+`"]}`) {
			t.Fatalf("%s transcript was not saved", text)
		}
		if got := readText(t, p); !strings.Contains(got, text) {
			t.Fatal(got)
		}
	}
	if _, err := os.Stat(cache.NewerPath(p)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a second file was written: %v", err)
	}
}

func TestCaptureDoesNotReplaceAnotherConversation(t *testing.T) {
	p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
	other := `{"cascadeId":"other","agyReader":{"parentCascadeId":"p","completeness":{"state":"unverified","reason":"x"}}}`
	if err := os.WriteFile(p, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if !capturedAs(t, p, `{"cascadeId":"`+newerID+`","steps":[1]}`) || readText(t, p) != other {
		t.Fatal("another conversation's transcript was replaced")
	}
	if got := readText(t, cache.NewerPath(p)); strings.Contains(got, "parentCascadeId") {
		t.Fatalf("took another conversation's parent: %s", got)
	}
}

// A daemon can hold an older copy with as many steps as the source. While the
// source is unchanged, it must not take a saved reply away.
func TestOlderReplyForUnchangedSourceKeepsSavedTranscript(t *testing.T) {
	stamp := time.Now().Add(-time.Minute)
	reply := func(text string) *daemon.Trajectory {
		return &daemon.Trajectory{CascadeID: newerID, RawJSON: []byte(`{"cascadeId":"` + newerID + `","steps":["` + text + `"]}`)}
	}
	for _, beside := range []bool{false, true} {
		p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
		saved := p
		if beside {
			saved = cache.NewerPath(p)
			if err := os.WriteFile(p, []byte(`{"cascadeId":"`+newerID+`","steps":["run"],"agyReader":{"completeness":{}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			// Even the first newer transcript must not hold less than the sidecar.
			if saved, err := cache.Capture(p, reply("ru"), newerID, "unsupported projection", stamp); saved || err == nil {
				t.Fatal("saved an older reply beside the sidecar")
			}
		}
		capture := func(text string, at time.Time) {
			t.Helper()
			_, err := cache.Capture(p, reply(text), newerID, "unsupported projection", at)
			if older := text == "run" || text == "running"; older != (err != nil) {
				t.Fatalf("beside=%v %q: %v", beside, text, err)
			}
		}
		capture("running and finished", stamp)
		for _, older := range []string{"run", "running", "running and FINISHED"} {
			capture(older, stamp)
			if got := readText(t, saved); !strings.Contains(got, "finished") {
				t.Fatalf("beside=%v: %q replaced the later reply: %s", beside, older, got)
			}
		}
		capture("running", stamp.Add(time.Second))
		if got := readText(t, saved); !strings.Contains(got, "finished") {
			t.Fatalf("beside=%v: an unfinished step replaced the finished one: %s", beside, got)
		}
		capture(`x","y`, stamp.Add(2*time.Second))
		if got := readText(t, saved); strings.Contains(got, "finished") {
			t.Fatalf("beside=%v: a changed conversation was not saved: %s", beside, got)
		}
	}
}

func TestReplyFromOlderSourceKeepsSavedTranscript(t *testing.T) {
	p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
	now := time.Now()
	for _, c := range []struct {
		steps string
		at    time.Time
	}{{`["before","after the fork"]`, now}, {`["before"]`, now.Add(-time.Hour)}} {
		raw := `{"cascadeId":"` + newerID + `","steps":` + c.steps + `}`
		if _, err := cache.Capture(p, &daemon.Trajectory{CascadeID: newerID, RawJSON: []byte(raw)}, newerID, "unsupported projection", c.at); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, p); !strings.Contains(got, "after the fork") {
			t.Fatalf("the file from before the fork replaced the later history: %s", got)
		}
	}
}

// Neither the reason nor the way a file escapes "<" is conversation content.
func TestCaptureComparesOnlyConversationContent(t *testing.T) {
	p := filepath.Join(t.TempDir(), newerID+".trajectory.json")
	save := func(text, reason string, at time.Time) {
		t.Helper()
		raw := `{"cascadeId":"` + newerID + `","steps":["` + text + `"]}`
		if _, err := cache.Capture(p, &daemon.Trajectory{CascadeID: newerID, RawJSON: []byte(raw)}, newerID, reason, at); (err != nil) != (text == "finished") {
			t.Fatal(text, err)
		}
	}
	now := time.Now()
	save("finished!", "short", now)
	save("finished", "a much longer reason", now.Add(time.Second))
	if got := readText(t, p); !strings.Contains(got, "finished!") {
		t.Fatalf("a longer reason hid a shorter reply: %s", got)
	}

	verified := `{"cascadeId":"` + newerID + `","steps":["a \u003c b"],"agyReader":{"completeness":{"profile":"x"}}}`
	if err := os.WriteFile(p, []byte(verified), 0o600); err != nil {
		t.Fatal(err)
	}
	save("a < b", "short", now.Add(2*time.Second))
	if _, err := os.Stat(cache.NewerPath(p)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("saved a second copy of the same conversation: %v", err)
	}
}
