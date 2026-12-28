package watcher

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/vcache"
)

// An unchanged source whose projection the profile does not support is fetched
// once, then held without daemon calls; a content change and an endpoint
// change each earn exactly one retry and one log line.
func TestWatchHoldsUnchangedUnknownSourceWithoutDaemonCalls(t *testing.T) {
	root, s, db := unsupportedProjectionFixture(t)
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)

	w.Tick()
	first := d.calls.Load()
	if first == 0 {
		t.Fatal("first tick did not fetch the unsupported source")
	}
	if got := refusalLines(&logs); got != 1 || !strings.Contains(logs.String(), "(completeness unknown: unsupported generic arguments); not retrying") {
		t.Fatalf("first refusal not held and logged once (%d):\n%s", got, logs.String())
	}
	for range 3 {
		w.Tick()
	}
	if got := d.calls.Load(); got != first {
		t.Fatalf("unchanged unsupported source fetched again: %d daemon calls after first tick's %d", got, first)
	}
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("refusal logged on every tick (%d lines):\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 1 failed") ||
		!strings.Contains(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 0 failed") {
		t.Fatalf("held source not reported as skipped:\n%s", logs.String())
	}
	if w.ConsecutiveFailures != 0 {
		t.Fatalf("reachable daemon counted as failing: %d", w.ConsecutiveFailures)
	}
	raw, err := os.ReadFile(s.SidecarPath)
	a := completeness.ReadAttestation(raw)
	if err != nil || a == nil || a.State != "unverified" || a.Reason != "unsupported generic arguments" || a.Representation != "" {
		t.Fatalf("missing provisional capture: %v %v", a, err)
	}

	// Content change, which the daemon also serves: retried on the very next
	// tick, refused for the same reason, then held again.
	moved := unsupportedProjectionPayload("the source moved on")
	replaceStep(t, db, moved)
	d.serve(moved, moved)
	w.Tick()
	afterChange := d.calls.Load()
	if afterChange == first {
		t.Fatal("changed source was not retried on the next tick")
	}
	w.Tick()
	if d.calls.Load() != afterChange {
		t.Fatal("changed-then-refused source not held again")
	}
	if got := refusalLines(&logs); got != 2 {
		t.Fatalf("want one refusal line per change, got %d:\n%s", got, logs.String())
	}

	// Endpoint change: the new daemon gets one try.
	next := newPayloadDaemon(t, moved)
	w.BaseURL = next.URL
	w.Client = daemon.NewClient(next.URL)
	w.Tick()
	tried := next.calls.Load()
	if tried == 0 {
		t.Fatal("source not retried after the daemon endpoint changed")
	}
	w.Tick()
	if next.calls.Load() != tried || d.calls.Load() != afterChange {
		t.Fatal("source not held at the new endpoint")
	}
	if got := refusalLines(&logs); got != 3 {
		t.Fatalf("want one refusal line per change, got %d:\n%s", got, logs.String())
	}
}

// A refusal that comes from validating the daemon's response is never held. At
// the same endpoint, with the source unchanged, the watcher fetches it again
// on every tick and syncs as soon as the daemon's answer becomes valid
// (roborev 18304).
func TestWatchRetriesRefusedDaemonResponseAtSameEndpoint(t *testing.T) {
	valid := completePayload("current")
	// The typed daemon view accepts this string; the protobuf JSON parser does
	// not accept it as a Timestamp.
	malformed := bytes.Replace(valid, []byte(`"metadata":{}`), []byte(`"metadata":{"createdAt":"not a timestamp"}`), 1)
	for _, tc := range []struct {
		name, reason       string
		full, presentation []byte
	}{
		{"RPC enum outside the profile", "unsupported RPC enum name", unsupportedPayload(), unsupportedPayload()},
		{"malformed protobuf JSON", "unsupported RPC protobuf JSON", malformed, malformed},
		{"invalid presentation after full match", "unsupported RPC enum name", valid, unsupportedPayload()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, s, _ := completeFixture(t)
			d := newPayloadDaemon(t, tc.full)
			d.serve(tc.full, tc.presentation)
			var logs bytes.Buffer
			w := heldWatcher(t, root, d.URL, &logs)

			w.Tick()
			first := d.calls.Load()
			if first == 0 || !strings.Contains(logs.String(), "completeness unknown: "+tc.reason) {
				t.Fatalf("first tick did not refuse the response as %q (%d calls):\n%s", tc.reason, first, logs.String())
			}
			w.Tick()
			if second := d.calls.Load(); second <= first {
				t.Fatalf("refused response not fetched again at the same endpoint: %d then %d calls\n%s", first, second, logs.String())
			}
			if strings.Contains(logs.String(), "not retrying") {
				t.Fatalf("response refusal held:\n%s", logs.String())
			}

			d.serve(valid, valid)
			w.Tick()
			if result := session.Completeness(s); result.State != "verified" {
				t.Fatalf("valid response at the same endpoint not synced: %+v\n%s", result, logs.String())
			}
			if !strings.Contains(logs.String(), "tick: 1 synced, 0 skipped, 0 up-to-date, 0 failed") {
				t.Fatalf("sync not reported on the tick after the response became valid:\n%s", logs.String())
			}
		})
	}
}

// An mtime advance alone releases a hold, even when the content digest is the
// same.
func TestWatchRetriesHeldSourceWhenOnlyMtimeAdvances(t *testing.T) {
	root, s, _ := unsupportedProjectionFixture(t)
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	first := d.calls.Load()
	w.Tick()
	if d.calls.Load() != first {
		t.Fatal("unchanged source fetched again")
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(s.PBPath, later, later); err != nil {
		t.Fatal(err)
	}
	w.Tick()
	if d.calls.Load() == first {
		t.Fatal("source with an advanced mtime was not retried")
	}
}

// A held source's digest is read once to confirm the hold, then trusted while
// the source's files are unchanged, so an idle watch does not decode every held
// source on every tick. A metadata change that leaves the mtime alone, or a
// match older than the verification lifetime, reads the digest again.
func TestWatchRereadsHeldDigestOnlyAfterSourceFilesChangeOrMatchExpires(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("source file metadata is only compared on Linux")
	}
	for _, change := range []string{"none", "chmod", "expiry"} {
		t.Run(change, func(t *testing.T) {
			// SettleWindow ahead, so the source just written counts as settled.
			refusalNow = func() time.Time { return time.Now().Add(vcache.SettleWindow) }
			t.Cleanup(func() { refusalNow = time.Now })
			root, s, _ := unsupportedProjectionFixture(t)
			d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
			w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
			w.Tick() // fetched, refused and held
			w.Tick() // digest read and matched
			held := w.Held[s.PBPath]
			if held.DigestMatchedAt.IsZero() {
				t.Fatalf("matched digest not remembered: %+v", held)
			}
			// Reading the digest now would release the hold, which refetches.
			held.SourceDigest = "not the source's digest"
			switch change {
			case "chmod":
				info, err := os.Stat(s.PBPath)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(s.PBPath, info.Mode().Perm()^0o040); err != nil {
					t.Fatal(err)
				}
			case "expiry":
				held.DigestMatchedAt = held.DigestMatchedAt.Add(-vcache.Lifetime(s.PBPath))
			}
			w.Held[s.PBPath] = held
			fetched := d.calls.Load()
			for range 3 {
				w.Tick()
			}
			if reread, want := d.calls.Load() != fetched, change != "none"; reread != want {
				t.Fatalf("digest read again = %v, want %v", reread, want)
			}
		})
	}
}

// A held source whose WAL has frames is read on every tick, never trusted by
// its metadata: a commit writes its WAL frames before readers can see them, so
// a read in that gap sees the previous content under the new metadata
// (agy-reader#q0mh).
func TestWatchRereadsHeldDigestWhileWALHasFrames(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("source file metadata is only compared on Linux")
	}
	root, s, db := unsupportedProjectionFixture(t)
	testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
	// Rewriting step 0 with the payload it already holds writes no WAL frame
	// when the bytes match, so the fixture adds and removes a row: the inserted
	// row's page is always new content, and the net content is unchanged.
	testfixture.Exec(t, db, "INSERT INTO battle_mode_infos(idx,data) VALUES(0,zeroblob(16))")
	testfixture.Exec(t, db, "DELETE FROM battle_mode_infos WHERE idx=0")
	if info, err := os.Stat(s.PBPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture WAL has no frames: %v", err)
	}
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
	w.Tick()
	first := d.calls.Load()
	for range 3 {
		w.Tick()
	}
	held, ok := w.Held[s.PBPath]
	if !ok || d.calls.Load() != first {
		t.Fatalf("unchanged source with WAL frames not held: held=%v, %d daemon calls after the first tick's %d", ok, d.calls.Load(), first)
	}
	if !held.DigestMatchedAt.IsZero() {
		t.Fatalf("match remembered while the WAL has frames: %+v", held)
	}
}

// A source refused before any RPC is held too, logged once, and released as
// soon as it becomes readable, which then syncs it.
func TestWatchReleasesUnreadableSourceOnceReadable(t *testing.T) {
	root, s, db := completeFixture(t)
	testfixture.Exec(t, db, "PRAGMA user_version=2")
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	for range 3 {
		w.Tick()
	}
	if d.calls.Load() != 0 {
		t.Fatalf("unreadable source reached the daemon: %d calls", d.calls.Load())
	}
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("unreadable source refusal logged %d times:\n%s", got, logs.String())
	}
	if held := w.Held[s.PBPath]; !held.DigestMatchedAt.IsZero() {
		t.Fatalf("hold on an unreadable source trusts its file metadata: %+v", held)
	}
	testfixture.Exec(t, db, "PRAGMA user_version=1")
	w.Tick()
	if d.calls.Load() == 0 {
		t.Fatal("readable source not retried")
	}
	if result := session.Completeness(s); result.State != "verified" {
		t.Fatalf("readable source not synced: %+v\n%s", result, logs.String())
	}
}

// Incomplete results use a short backoff. A new daemon endpoint releases it
// immediately, so a current daemon can sync on the next tick.
func TestWatchBackoffDoesNotBlockCurrentDaemon(t *testing.T) {
	root, s, _ := completeFixture(t)
	stale := newPayloadDaemon(t, completePayload("stale"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, stale.URL, &logs)
	w.Tick()
	first := stale.calls.Load()
	w.Tick()
	second := stale.calls.Load()
	if first == 0 || second != first {
		t.Fatalf("incomplete result not backed off: %d then %d calls", first, second)
	}
	if strings.Contains(logs.String(), "not retrying") {
		t.Fatalf("incomplete result held:\n%s", logs.String())
	}
	current := newPayloadDaemon(t, completePayload("current"))
	w.BaseURL = current.URL
	w.Client = daemon.NewClient(current.URL)
	w.Tick()
	if result := session.Completeness(s); result.State != "verified" {
		t.Fatalf("current daemon did not sync: %+v", result)
	}
}

// Sources that disappear from the root are forgotten.
func TestRefusalMemoPrunesMissingSources(t *testing.T) {
	root, s, db := unsupportedProjectionFixture(t)
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	w := heldWatcher(t, root, d.URL, new(bytes.Buffer))
	w.Tick()
	if _, ok := w.Held[s.PBPath]; !ok {
		t.Fatal("refusal not held")
	}
	if runtime.GOOS == "windows" {
		// SQLite's open handle prevents deletion on Windows.
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{s.PBPath, s.PBPath + "-wal", s.PBPath + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	w.Tick()
	if len(w.Held) != 0 {
		t.Fatalf("missing source still held: %v", w.Held)
	}
}

// A forked conversation leaves <id>.pb from the fork beside the <id>.db that
// holds its history. The watcher must treat the id as one source, the .db:
// once its refusal is held, later ticks make no daemon calls and log no
// failed sidecar write for the .pb (agy-reader#3g5w). Before the fix the .pb
// was listed as a second, legacy source that was fetched on every tick and
// whose sidecar write was then refused against the .db.
func TestWatchTreatsForkedConversationAsOneDBSource(t *testing.T) {
	root, s, _ := unsupportedProjectionFixture(t)
	seedPB(t, root, "conversations", completeID, time.Now().Add(-time.Hour))
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)

	w.Tick()
	first := d.calls.Load()
	if first == 0 {
		t.Fatal("first tick did not fetch the fork's .db")
	}
	for range 3 {
		w.Tick()
	}
	if got := d.calls.Load(); got != first {
		t.Fatalf("fork fetched again after its refusal was held: %d daemon calls after the first tick's %d\n%s", got, first, logs.String())
	}
	if strings.Contains(logs.String(), "write sidecar") {
		t.Fatalf("watcher tried to write a sidecar for the fork's .pb:\n%s", logs.String())
	}
	if got := refusalLines(&logs); got != 1 {
		t.Fatalf("want one held refusal for the fork, got %d:\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 1 failed") ||
		strings.Count(logs.String(), "tick: 0 synced, 1 skipped, 0 up-to-date, 0 failed") != 3 {
		t.Fatalf("fork not counted as one held source per tick:\n%s", logs.String())
	}
	if len(w.Held) != 1 {
		t.Fatalf("want the .db alone held, got %v", w.Held)
	}
	if _, ok := w.Held[s.PBPath]; !ok {
		t.Fatalf("held source is not the .db %s: %v", s.PBPath, w.Held)
	}
}

// Exercise the refusal before the first RPC, then restart with a source whose
// fields the profile recognizes. Both ticks use the normal watcher entry point.
func TestUnknownPersistedFieldCaptureAndPromotion(t *testing.T) {
	root, s, db := completeFixture(t)
	var original []byte
	if err := db.QueryRow("SELECT step_payload FROM steps WHERE idx=0").Scan(&original); err != nil {
		t.Fatal(err)
	}
	testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", append(bytes.Clone(original), 0xf8, 0x7f, 0x01))
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	heldWatcher(t, root, d.URL, &logs).Tick()
	data, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatalf("%v %s", err, &logs)
	}
	a := completeness.ReadAttestation(data)
	if a == nil || a.State != "unverified" || a.Reason != "unknown persisted protobuf fields" {
		t.Fatal(a)
	}
	testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", original)
	heldWatcher(t, root, d.URL, &logs).Tick()
	if got := session.Completeness(s); got.State != completeness.Verified {
		t.Fatal(got, logs.String())
	}
}

func TestRestartPromotesFirstCaptureWithUnchangedSource(t *testing.T) {
	root, s, _ := completeFixture(t)
	raw := completePayload("current")
	_, err := cache.Capture(s.SidecarPath, &daemon.Trajectory{CascadeID: completeID, RawJSON: raw}, completeID, "previous profile refused this shape", s.ModTime)
	if err != nil {
		t.Fatal(err)
	}
	d := newPayloadDaemon(t, raw)
	heldWatcher(t, root, d.URL, new(bytes.Buffer)).Tick()
	if got := session.Completeness(s); got.State != completeness.Verified {
		t.Fatal(got)
	}
}

// A conversation the reader stops recognizing keeps its verified transcript, and
// its later steps are saved beside it until a verified one can hold them.
func TestRefusedUpdateIsSavedBesideVerifiedTranscriptUntilVerified(t *testing.T) {
	root, s, db := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	heldWatcher(t, root, d.URL, &logs).Tick()
	verified, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err, logs.String())
	}
	var original []byte
	if err := db.QueryRow("SELECT step_payload FROM steps WHERE idx=0").Scan(&original); err != nil {
		t.Fatal(err)
	}
	newer := cache.NewerPath(s.SidecarPath)
	saved := func() string {
		data, err := os.ReadFile(newer)
		if err != nil {
			t.Fatal(err, logs.String())
		}
		if a := completeness.ReadAttestation(data); a == nil || a.State != "unverified" {
			t.Fatal(a)
		}
		if now, err := os.ReadFile(s.SidecarPath); err != nil || !bytes.Equal(now, verified) {
			t.Fatal("the verified transcript changed", err)
		}
		return string(data)
	}
	w := heldWatcher(t, root, d.URL, &logs)
	for i, text := range []string{"current, later", "current, much later"} {
		testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", append(bytes.Clone(original), 0xf8, 0x7f, byte(i+1)))
		payload := completePayload(text)
		d.full.Store(&payload)
		d.presentation.Store(&payload)
		w.Tick()
		if got := saved(); !strings.Contains(got, `"`+text+`"`) {
			t.Fatalf("newer transcript lacks %q: %s\n%s", text, got, logs.String())
		}
		calls := d.calls.Load()
		w.Tick()
		if d.calls.Load() != calls {
			t.Fatalf("unchanged refused conversation was fetched again:\n%s", logs.String())
		}
	}

	// The conversation can be verified again, first unchanged from the verified
	// transcript and then with new content.
	testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", original)
	payload := completePayload("current")
	d.full.Store(&payload)
	d.presentation.Store(&payload)
	w.Tick()
	if _, err := os.Stat(newer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("superseded transcript remains: %v\n%s", err, logs.String())
	}
	if got := session.Completeness(s); got.State != completeness.Verified {
		t.Fatal(got, logs.String())
	}
}

// Without the database, a fork's sidecar verifies against the .pb from before
// the fork. That must not delete the saved copy of the later history.
func TestForkWithoutDatabaseKeepsNewerTranscript(t *testing.T) {
	root := t.TempDir()
	pb := seedPB(t, root, "conversations", completeID, time.Now().Add(-time.Hour))
	attestLegacyFixture(t, pb)
	base := strings.TrimSuffix(pb, ".pb")
	db := testfixture.Source(t, base+".db", unsupportedProjectionPayload("first"))
	s := mkSession(completeID, base+".db", base+".trajectory.json", time.Now())
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	newer := cache.NewerPath(s.SidecarPath)
	if _, err := os.Stat(newer); err != nil {
		t.Fatal(err, logs.String())
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(s.PBPath + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	w.Tick()
	attestLegacyFixture(t, pb) // what a one-shot sync writes
	if !strings.Contains(logs.String(), "1 up-to-date") {
		t.Fatalf("the original file was not checked:\n%s", logs.String())
	}
	if _, err := os.Stat(newer); err != nil {
		t.Fatalf("later history deleted: %v\n%s", err, logs.String())
	}
}

func TestFailedFirstCaptureBacksOffAndRecovers(t *testing.T) {
	root, s, _ := unsupportedProjectionFixture(t)
	dir := filepath.Dir(s.SidecarPath)
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if probe, err := os.CreateTemp(dir, "probe"); err == nil {
		probe.Close()
		t.Skip("process can write read-only directory")
	}
	d := newPayloadDaemon(t, unsupportedProjectionPayload("first"))
	var logs bytes.Buffer
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	w := heldWatcher(t, root, d.URL, &logs)
	w.Tick()
	calls := d.calls.Load()
	now = now.Add(time.Minute)
	w.Tick()
	if d.calls.Load() != calls || !strings.Contains(logs.String(), "retrying capture") {
		t.Fatal(logs.String())
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	now = now.Add(captureRetryDelay)
	w.Tick()
	if _, err := os.Stat(s.SidecarPath); err != nil {
		t.Fatal(err, logs.String())
	}
}

// agy-reader#zf7k: the daemon serves the newest conversation, but its
// unverified transcript cannot be saved (conversations/ is read-only), and it
// refuses an older conversation with HTTP 403. The daemon still served a
// trajectory with this endpoint and token, so the refusal is forbidden-only:
// it does not count toward the idle timeout, also once the failed capture is
// held and later polls fetch only the refused conversation.
func TestFailedCaptureOfServedConversationKeepsRefusalForbiddenOnly(t *testing.T) {
	isolateTestHome(t)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "valid")
	root, s, _ := unsupportedProjectionFixture(t)
	seedPB(t, root, "conversations", "denied", time.Now().Add(-time.Hour))
	dir := filepath.Dir(s.SidecarPath)
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if probe, err := os.CreateTemp(dir, "probe"); err == nil {
		probe.Close()
		t.Skip("process can write read-only directory")
	}
	d := &authDaemon{rejectStatus: http.StatusUnauthorized}
	valid := "valid"
	d.token.Store(&valid)
	d.forbid("denied")
	payload := unsupportedProjectionPayload("first")
	var served atomic.Int32
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetCascadeTrajectory") && r.Header.Get(daemon.CSRFHeader) == "valid" {
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte(completeID)) {
				served.Add(1)
				fmt.Fprintf(w, `{"trajectory":%s}`, payload)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		d.serve(w, r)
	}))
	t.Cleanup(d.Close)
	var logs bytes.Buffer
	w := authWatcher(t, root, authClient(t, d, false), &logs)

	for poll := 1; poll <= 4; poll++ {
		assertTick(t, w, &logs, "poll with the served capture unsaved and the other conversation refused", false, 0)
		if w.AuthBlocked {
			t.Fatalf("poll %d: the refusal blocked a credential the daemon served a trajectory with\n%s", poll, logs.String())
		}
	}
	if served.Load() == 0 || !strings.Contains(logs.String(), "retrying capture") {
		t.Fatalf("fixture did not serve the conversation and hold the failed capture\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "refused for this conversation only") {
		t.Fatalf("later polls did not treat the refusal as forbidden-only\n%s", logs.String())
	}
}

func TestOversizedTranscriptRecoveryBacksOff(t *testing.T) {
	root, _, db := unsupportedProjectionFixture(t)
	testfixture.Exec(t, db, "INSERT INTO executor_metadata VALUES(0,zeroblob(67108865))")
	var calls atomic.Int64
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") == "application/proto" {
			calls.Add(1)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer d.Close()
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	now := time.Now()
	old := refusalNow
	refusalNow = func() time.Time { return now }
	t.Cleanup(func() { refusalNow = old })
	w.Tick()
	first := calls.Load()
	if first == 0 {
		t.Fatal("first recovery did not contact daemon")
	}
	now = now.Add(time.Minute)
	w.Tick()
	if calls.Load() != first {
		t.Fatal("retried recovery after one minute", logs.String())
	}
	now = now.Add(captureRetryDelay)
	w.Tick()
	if calls.Load() == first {
		t.Fatal("recovery never retried", logs.String())
	}
}

// agy-reader#8f0d: when a store's conversations link is switched from old to new
// after captureRefusalAt validates old's database and before lockedFolder.capture
// opens the destination, watch must not save old's unverified transcript beside
// new's different copy. With a stable link, the unverified transcript is saved.
func TestWatchCaptureRefusalRefusesSwappedConversationsLink(t *testing.T) {
	repoint := func(t *testing.T, target, link string) {
		t.Helper()
		tmp := link + ".next"
		_ = os.Remove(tmp)
		if err := os.Symlink(target, tmp); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			// Windows cannot replace directory symlinks atomically.
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Rename(tmp, link); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("swapped conversations link at entry to lockedFolder.capture", func(t *testing.T) {
		store := t.TempDir()
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		testfixture.Source(t, filepath.Join(oldDir, completeID+".db"), unsupportedProjectionPayload("old-copy"))
		testfixture.Source(t, filepath.Join(newDir, completeID+".db"), unsupportedProjectionPayload("new-copy"))
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}
		d := newPayloadDaemon(t, unsupportedProjectionPayload("old-copy"))

		origHook := beforeCaptureSidecarHook
		t.Cleanup(func() { beforeCaptureSidecarHook = origHook })
		swapped := false
		beforeCaptureSidecarHook = func(sidecarPath string) {
			if strings.HasSuffix(sidecarPath, completeID+".trajectory.json") {
				swapped = true
				repoint(t, "new", convLink)
			}
		}

		var logs bytes.Buffer
		w := heldWatcher(t, store, d.URL, &logs)
		w.polled = info
		w.Tick()

		if !swapped {
			t.Fatalf("beforeCaptureSidecarHook did not fire:\n%s", logs.String())
		}
		newSidecar := filepath.Join(newDir, completeID+".trajectory.json")
		if _, err := os.Stat(newSidecar); !errors.Is(err, fs.ErrNotExist) {
			raw, _ := os.ReadFile(newSidecar)
			t.Fatalf("old unverified transcript saved beside new's database (err=%v):\n%s", err, raw)
		}
		oldSidecar := filepath.Join(oldDir, completeID+".trajectory.json")
		if _, err := os.Stat(oldSidecar); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected no transcript in old after link switched to new, got err=%v", err)
		}
	})

	t.Run("swapped conversations link for BeforeRPC refusal", func(t *testing.T) {
		store := t.TempDir()
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			dir  string
			text string
		}{
			{oldDir, "old-copy"},
			{newDir, "new-copy"},
		} {
			db := testfixture.Source(t, filepath.Join(tc.dir, completeID+".db"), completePayload(tc.text))
			var original []byte
			if err := db.QueryRow("SELECT step_payload FROM steps WHERE idx=0").Scan(&original); err != nil {
				t.Fatal(err)
			}
			testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", append(bytes.Clone(original), 0xf8, 0x7f, 0x01))
		}
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}
		d := newPayloadDaemon(t, completePayload("old-copy"))

		origHook := beforeCaptureSidecarHook
		t.Cleanup(func() { beforeCaptureSidecarHook = origHook })
		swapped := false
		beforeCaptureSidecarHook = func(sidecarPath string) {
			if strings.HasSuffix(sidecarPath, completeID+".trajectory.json") {
				swapped = true
				repoint(t, "new", convLink)
			}
		}

		var logs bytes.Buffer
		w := heldWatcher(t, store, d.URL, &logs)
		w.polled = info
		w.Tick()

		if !swapped {
			t.Fatalf("beforeCaptureSidecarHook did not fire:\n%s", logs.String())
		}
		newSidecar := filepath.Join(newDir, completeID+".trajectory.json")
		if _, err := os.Stat(newSidecar); !errors.Is(err, fs.ErrNotExist) {
			raw, _ := os.ReadFile(newSidecar)
			t.Fatalf("old BeforeRPC transcript saved beside new's database (err=%v):\n%s", err, raw)
		}
	})

	t.Run("stable conversations link still captures unverified transcript", func(t *testing.T) {
		store := t.TempDir()
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		testfixture.Source(t, filepath.Join(oldDir, completeID+".db"), unsupportedProjectionPayload("old-copy"))
		testfixture.Source(t, filepath.Join(newDir, completeID+".db"), unsupportedProjectionPayload("new-copy"))
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}
		d := newPayloadDaemon(t, unsupportedProjectionPayload("old-copy"))

		var logs bytes.Buffer
		w := heldWatcher(t, store, d.URL, &logs)
		w.polled = info
		w.Tick()

		oldSidecar := filepath.Join(oldDir, completeID+".trajectory.json")
		raw, err := os.ReadFile(oldSidecar)
		a := completeness.ReadAttestation(raw)
		if err != nil || a == nil || a.State != "unverified" || a.Reason != "unsupported generic arguments" || !strings.Contains(string(raw), "old-copy") {
			t.Fatalf("missing valid unverified capture in old: err=%v att=%+v raw=%s\nlogs:\n%s", err, a, raw, logs.String())
		}
		if _, err := os.Stat(filepath.Join(newDir, completeID+".trajectory.json")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected sidecar in new: err=%v", err)
		}
	})

	t.Run("swapped conversations link between Fetch and captureRefusalAt for BeforeRPC refusal", func(t *testing.T) {
		store := t.TempDir()
		oldDir := filepath.Join(store, "old")
		newDir := filepath.Join(store, "new")
		for _, dir := range []string{oldDir, newDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			dir  string
			text string
		}{
			{oldDir, "old-copy"},
			{newDir, "new-copy"},
		} {
			db := testfixture.Source(t, filepath.Join(tc.dir, completeID+".db"), completePayload(tc.text))
			var original []byte
			if err := db.QueryRow("SELECT step_payload FROM steps WHERE idx=0").Scan(&original); err != nil {
				t.Fatal(err)
			}
			testfixture.Exec(t, db, "UPDATE steps SET step_payload=? WHERE idx=0", append(bytes.Clone(original), 0xf8, 0x7f, 0x01))
		}
		convLink := filepath.Join(store, "conversations")
		symlinkT(t, "old", convLink)

		info, err := os.Stat(store)
		if err != nil {
			t.Fatal(err)
		}
		payload := completePayload("old-copy")
		var swapped atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") {
				_, _ = io.WriteString(rw, `{}`)
				return
			}
			if swapped.CompareAndSwap(false, true) {
				repoint(t, "new", convLink)
			}
			fmt.Fprintf(rw, `{"trajectory":%s}`, payload)
		}))
		t.Cleanup(srv.Close)

		var logs bytes.Buffer
		w := heldWatcher(t, store, srv.URL, &logs)
		w.polled = info
		w.Tick()

		if !swapped.Load() {
			t.Fatalf("daemon capture RPC did not run:\n%s", logs.String())
		}
		newSidecar := filepath.Join(newDir, completeID+".trajectory.json")
		if _, err := os.Stat(newSidecar); !errors.Is(err, fs.ErrNotExist) {
			raw, _ := os.ReadFile(newSidecar)
			t.Fatalf("old BeforeRPC transcript saved beside new's database (err=%v):\n%s", err, raw)
		}
	})

	t.Run("swapped root alias keeps valid capture in locked store", func(t *testing.T) {
		base := t.TempDir()
		storeA := filepath.Join(base, "storeA")
		storeB := filepath.Join(base, "storeB")
		convA := filepath.Join(storeA, "conversations")
		convB := filepath.Join(storeB, "conversations")
		for _, dir := range []string{convA, convB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		testfixture.Source(t, filepath.Join(convA, completeID+".db"), unsupportedProjectionPayload("store-a"))
		testfixture.Source(t, filepath.Join(convB, completeID+".db"), unsupportedProjectionPayload("store-b"))
		alias := filepath.Join(base, "alias")
		symlinkT(t, storeA, alias)

		infoA, err := os.Stat(alias)
		if err != nil {
			t.Fatal(err)
		}
		d := newPayloadDaemon(t, unsupportedProjectionPayload("store-a"))

		origHook := beforeCaptureSidecarHook
		t.Cleanup(func() { beforeCaptureSidecarHook = origHook })
		swapped := false
		beforeCaptureSidecarHook = func(sidecarPath string) {
			if strings.HasSuffix(sidecarPath, completeID+".trajectory.json") {
				swapped = true
				repoint(t, storeB, alias)
			}
		}

		var logs bytes.Buffer
		w := heldWatcher(t, alias, d.URL, &logs)
		w.polled = infoA
		w.Tick()

		if !swapped {
			t.Fatalf("beforeCaptureSidecarHook did not fire:\n%s", logs.String())
		}
		if _, err := os.Stat(filepath.Join(convB, completeID+".trajectory.json")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected sidecar in storeB: err=%v", err)
		}
		raw, err := os.ReadFile(filepath.Join(convA, completeID+".trajectory.json"))
		a := completeness.ReadAttestation(raw)
		if err != nil || a == nil || a.State != "unverified" || !strings.Contains(string(raw), "store-a") {
			t.Fatalf("expected unverified capture in storeA: err=%v att=%+v raw=%s\nlogs:\n%s", err, a, raw, logs.String())
		}
	})
}
