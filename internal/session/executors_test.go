package session_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/watcher"
	"google.golang.org/protobuf/encoding/protowire"
)

func init() {
	// No test may depend on how busy the machine is.
	session.ExecutorBudget, completeness.ExecutorReadLimit = time.Hour, time.Hour
}

var large = testfixture.Large

const (
	changeOneRecord = "UPDATE executor_metadata SET data=(SELECT data FROM executor_metadata WHERE idx=1) WHERE idx=2"
	addOneRecord    = "INSERT INTO executor_metadata SELECT 34,data FROM executor_metadata WHERE idx=33"
)

func largeSession(path string) discovery.Session {
	return discovery.Session{CascadeID: testfixture.LargeID, PBPath: path, SidecarPath: strings.TrimSuffix(path, ".db") + ".trajectory.json"}
}

// slowUnderRace leaves TestExecutorConnectionFailure, which takes the whole path
// twice, to the race detector: the others repeat it on 64 MiB each.
func slowUnderRace(t *testing.T) {
	t.Helper()
	if testfixture.RaceDetector {
		t.Skip("takes minutes with the race detector")
	}
}

// largeTemplate writes the conversation once; copyLarge gives a test its own.
func largeTemplate(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "template.db")
	large.Write(t, path)
	return path
}

func copyLarge(t *testing.T, template string) discovery.Session {
	t.Helper()
	path := filepath.Join(t.TempDir(), testfixture.LargeID+".db")
	in, err := os.Open(template)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	return largeSession(path)
}

func fetchLarge(t *testing.T, url string, s discovery.Session) *daemon.Trajectory {
	t.Helper()
	tr, err := session.Fetch(t.Context(), daemon.NewClient(url), s)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	writeLarge(t, s, tr)
	return tr
}

func writeLarge(t *testing.T, s discovery.Session, tr *daemon.Trajectory) {
	t.Helper()
	if err := cache.WriteVerified(s.SidecarPath, tr, time.Now()); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// syncLarge does what --sync does: it saves the transcript, compares the executor
// records and saves the outcome.
func syncLarge(t *testing.T, url string, s discovery.Session) *completeness.Attestation {
	t.Helper()
	tr := fetchLarge(t, url, s)
	if tr.CheckExecutors != nil {
		tr.CheckExecutors(t.Context())
		writeLarge(t, s, tr)
	}
	return savedLarge(t, s)
}

func savedLarge(t *testing.T, s discovery.Session) *completeness.Attestation {
	t.Helper()
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	return completeness.ReadAttestation(raw)
}

// editSaved changes the saved copy's completeness block.
func editSaved(t *testing.T, s discovery.Session, edit func(*completeness.Attestation)) {
	t.Helper()
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	a := completeness.ReadAttestation(raw)
	edit(a)
	if top["agyReader"], err = json.Marshal(map[string]any{"completeness": a}); err != nil {
		t.Fatal(err)
	}
	if raw, err = json.Marshal(top); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(s.SidecarPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// wantReason wants the copy current for its transcript, as doctor sees it, with
// this reason.
func wantReason(t *testing.T, s discovery.Session, reason, why string) {
	t.Helper()
	if r := session.Completeness(s); r != (completeness.Result{State: completeness.Verified, Reason: reason}) {
		t.Fatalf("%s: %+v, want %q", why, r, reason)
	}
}

func wantTranscriptOnly(t *testing.T, a *completeness.Attestation, reason string) {
	t.Helper()
	if a.Representation != completeness.TranscriptRepresentation || a.OmittedExecutors != large.N || a.Executors != nil ||
		a.ExecutorCheck == nil || !strings.HasPrefix(a.ExecutorCheck.Reason, reason) {
		t.Fatalf("attestation = %+v, check %+v, want reason %q", a, a.ExecutorCheck, reason)
	}
}

func wantCompared(t *testing.T, a *completeness.Attestation, n int) {
	t.Helper()
	if a.Representation != completeness.ExecutorsRepresentation || a.OmittedExecutors != n || a.Executors == nil || len(a.Executors.Records) != n || a.ExecutorCheck != nil {
		t.Fatalf("attestation = %+v, check %+v", a, a.ExecutorCheck)
	}
}

func execSource(t *testing.T, path, q string, args ...any) {
	t.Helper()
	db := testfixture.OpenSource(t, path)
	testfixture.Exec(t, db, q, args...)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// Every fault in what agy serves ends in the transcript, the omission count and
// no claim about the executor records.
func TestExecutorFaultsKeepTranscript(t *testing.T) {
	slowUnderRace(t)
	template := largeTemplate(t)
	good := large.Daemon(30).Record
	record := func(f func(i int) string) func(*testfixture.LargeDaemon) {
		return func(d *testfixture.LargeDaemon) { d.Record = f }
	}
	for name, tc := range map[string]struct {
		fault  func(d *testfixture.LargeDaemon)
		reason string
	}{
		"missing": {record(func(i int) string {
			if i >= 12 {
				i++
			}
			return good(i)
		}), "executor record 12: " + completeness.PersistedRPCMismatch},
		"repeated": {record(func(i int) string {
			if i >= 12 && i < large.N {
				i--
			}
			return good(i)
		}), "executor record 12: " + completeness.PersistedRPCMismatch},
		"reordered": {record(func(i int) string {
			if i == 20 || i == 21 {
				i = 41 - i
			}
			return good(i)
		}), "executor record 20: " + completeness.PersistedRPCMismatch},
		"changed": {record(func(i int) string {
			return strings.Replace(good(i), `"lastStepIdx":33`, `"lastStepIdx":34`, 1)
		}), "executor record 33: " + completeness.PersistedRPCMismatch},
		"unknown enum": {record(func(i int) string {
			return strings.Replace(good(i), "REASON_NO_TOOL_CALL", "REASON_FUTURE", 1)
		}), "executor record 0: "},
		"extra": {record(func(i int) string {
			if i == large.N {
				i--
			}
			return good(i)
		}), "agy has more executor records than the source"},
		"empty page": {record(func(i int) string {
			if i >= 30 {
				return ""
			}
			return good(i)
		}), "agy returned an empty page before the last executor record"},
		"oversized record": {record(func(i int) string {
			if i == 3 {
				return large.Oversized(i)
			}
			return good(i)
		}), "unusable page of executor records: executor record exceeds size limit"},
		"repeated key": {record(func(i int) string {
			return strings.Replace(good(i), `{"term`, `{"lastStepIdx":1,"term`, 1)
		}), "executor record 0: "},
		"page cut short": {func(d *testfixture.LargeDaemon) { d.CutPage = 2 }, "unusable page of executor records: unexpected EOF"},
		// All records arrived and matched, but the answer did not end.
		"page cut after its last record":  {func(d *testfixture.LargeDaemon) { d.Tail = " " }, "unusable page of executor records: "},
		"repeated key beside the records": {func(d *testfixture.LargeDaemon) { d.Head = `"extra":{"x":1,"x":2},` }, "unusable page of executor records: duplicate fields"},
		"repeated page key":               {func(d *testfixture.LargeDaemon) { d.Tail = `,"executorMetadata":[]}` }, "unusable page of executor records: duplicate or excess fields"},
		"data after the page":             {func(d *testfixture.LargeDaemon) { d.Tail = `} {}` }, "unusable page of executor records: data after the response"},
	} {
		t.Run(name, func(t *testing.T) {
			s := copyLarge(t, template)
			d := large.Daemon(30)
			tc.fault(d)
			wantTranscriptOnly(t, syncLarge(t, d.Serve(t), s), tc.reason)
			wantReason(t, s, completeness.TranscriptReason, "after the failure")
			if stale, reason := session.IsStale(s); stale {
				t.Fatalf("watch would fetch the transcript again: %s", reason)
			}
		})
	}
}

// A lost connection costs the comparison, not the transcript, and the next sync
// makes it.
func TestExecutorConnectionFailure(t *testing.T) {
	s := copyLarge(t, largeTemplate(t))
	d := large.Daemon(30)
	d.CutPage, d.Drop = 2, true
	url := d.Serve(t)
	wantTranscriptOnly(t, syncLarge(t, url, s), "reading from agy or from the conversation database failed")
	d.Set(func() { d.CutPage = 0 })
	wantCompared(t, syncLarge(t, url, s), large.N)
	wantReason(t, s, completeness.ExecutorsReason, "after the next sync")
}

// A comparison that is stopped says why.
func TestExecutorComparisonStopped(t *testing.T) {
	slowUnderRace(t)
	s := copyLarge(t, largeTemplate(t))
	d := large.Daemon(30)
	d.Stall = true
	asked := make(chan struct{}, 1)
	d.OnPage = func(int) { asked <- struct{}{} }
	tr := fetchLarge(t, d.Serve(t), s)
	for reason, stop := range map[error]string{
		context.Canceled:         "the comparison was interrupted",
		context.DeadlineExceeded: "the comparison ran out of time",
	} {
		ctx := &stoppable{t.Context(), make(chan struct{}), reason}
		go func() { <-asked; close(ctx.done) }()
		tr.CheckExecutors(ctx)
		wantTranscriptOnly(t, tr.Verification, stop)
	}
}

// stoppable is a context that ends with err when done is closed, so that no test
// has to guess how long a step takes.
type stoppable struct {
	context.Context
	done chan struct{}
	err  error
}

func (c *stoppable) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *stoppable) Done() <-chan struct{}       { return c.done }
func (c *stoppable) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func TestExecutorsComparedAndRechecked(t *testing.T) {
	slowUnderRace(t)
	template := largeTemplate(t)
	var saved []byte
	for _, page := range []int{1, 7, 30, 100} {
		s := copyLarge(t, template)
		wantCompared(t, syncLarge(t, large.Daemon(page).Serve(t), s), large.N)
		wantReason(t, s, completeness.ExecutorsReason, fmt.Sprintf("pages of %d", page))
		saved, _ = os.ReadFile(s.SidecarPath)
	}
	for name, change := range map[string]string{
		"changed":   changeOneRecord,
		"reordered": "UPDATE executor_metadata SET idx=CASE idx WHEN 5 THEN 6 ELSE 5 END WHERE idx IN (5,6)",
		"cut short": "UPDATE executor_metadata SET data=substr(data,1,length(data)-1) WHERE idx=9",
	} {
		s := copyLarge(t, template)
		if err := os.WriteFile(s.SidecarPath, saved, 0600); err != nil {
			t.Fatal(err)
		}
		wantReason(t, s, completeness.ExecutorsReason, "before the change")
		execSource(t, s.PBPath, change)
		wantReason(t, s, completeness.TranscriptReason, name+" record")
	}
	for name, change := range map[string]string{"removed": "DELETE FROM executor_metadata WHERE idx=33", "added": addOneRecord} {
		s := copyLarge(t, template)
		if err := os.WriteFile(s.SidecarPath, saved, 0600); err != nil {
			t.Fatal(err)
		}
		execSource(t, s.PBPath, change)
		if r := session.Completeness(s); r.State == completeness.Verified {
			t.Fatalf("%s record: %+v", name, r)
		}
	}
}

// A sync asks only for what the last comparison did not cover. A comparison under
// older rules, or another profile, covers nothing.
func TestExecutorsReuseProvenRecords(t *testing.T) {
	slowUnderRace(t)
	s := copyLarge(t, largeTemplate(t))
	d := large.Daemon(30)
	url := d.Serve(t)
	sync := func(why string, records int, pages ...int) {
		t.Helper()
		d.Asked()
		wantCompared(t, syncLarge(t, url, s), records)
		if asked := d.Asked(); !slices.Equal(asked, pages) {
			t.Fatalf("%s: pages asked for %v, want %v", why, asked, pages)
		}
	}
	sync("first", large.N, 0, 30)
	sync("unchanged", large.N)

	execSource(t, s.PBPath, addOneRecord)
	served := d.Record
	d.Set(func() {
		d.Total = large.N + 1
		d.Record = func(i int) string {
			if i == large.N {
				i--
			}
			return served(i)
		}
	})
	sync("grown", large.N+1, large.N)

	editSaved(t, s, func(a *completeness.Attestation) { a.Executors.Rules = "older rules" })
	wantReason(t, s, completeness.TranscriptReason, "older rules")
	sync("older rules", large.N+1, 0, 30)
	editSaved(t, s, func(a *completeness.Attestation) { a.Profile += "-older" })
	sync("older profile", large.N+1, 0, 30)

	// A record is reused for its content, not its number.
	execSource(t, s.PBPath, changeOneRecord)
	d.Asked()
	a := syncLarge(t, url, s)
	if asked := d.Asked(); a.ExecutorCheck == nil || a.ExecutorCheck.Reason != "executor record 2: "+completeness.PersistedRPCMismatch || !slices.Equal(asked, []int{2}) {
		t.Fatalf("changed inside: %+v, pages %v", a.ExecutorCheck, asked)
	}
}

// Whatever changes while the records are compared, there is no claim about
// records that were not, and the transcript stays as it was saved.
func TestExecutorChangeDuringComparison(t *testing.T) {
	slowUnderRace(t)
	template := largeTemplate(t)
	const changed = "the conversation changed during the comparison"
	for name, tc := range map[string]struct {
		offset int
		change string
	}{
		"record not compared yet":  {0, changeOneRecord},
		"record compared before":   {30, changeOneRecord},
		"record added":             {30, addOneRecord},
		"rows moved, as by VACUUM": {0, "UPDATE executor_metadata SET rowid=rowid+100"},
	} {
		t.Run(name, func(t *testing.T) {
			s := copyLarge(t, template)
			d := large.Daemon(30)
			d.OnPage = func(at int) {
				if at == tc.offset {
					execSource(t, s.PBPath, tc.change)
				}
			}
			tr := fetchLarge(t, d.Serve(t), s)
			tr.CheckExecutors(t.Context())
			wantTranscriptOnly(t, tr.Verification, changed)
		})
	}
	s := copyLarge(t, template)
	tr := fetchLarge(t, large.Daemon(30).Serve(t), s)
	tr.CheckExecutors(t.Context())
	wantCompared(t, tr.Verification, large.N)
	large.SetCommand(t, s.PBPath, "echo newer")
	if err := cache.WriteVerified(s.SidecarPath, tr, time.Now()); err == nil {
		t.Fatal("saved an outcome over a transcript that changed")
	}
	if a := savedLarge(t, s); a.Representation != completeness.TranscriptRepresentation {
		t.Fatalf("saved %+v", a)
	}
}

// The source is looked at again directly before the claim is written, whatever
// changed: a record, or the transcript.
func TestExecutorChangeBeforeClaimIsWritten(t *testing.T) {
	slowUnderRace(t)
	template := largeTemplate(t)
	for name, change := range map[string]func(path string){
		"record":     func(path string) { execSource(t, path, changeOneRecord) },
		"transcript": func(path string) { large.SetCommand(t, path, "echo newer") },
	} {
		t.Run(name, func(t *testing.T) {
			s := copyLarge(t, template)
			tr := fetchLarge(t, large.Daemon(30).Serve(t), s)
			tr.CheckExecutors(t.Context())
			wantCompared(t, tr.Verification, large.N)
			look := tr.SnapshotRecheck
			tr.SnapshotRecheck = func() error {
				change(s.PBPath)
				if look == nil {
					return nil
				}
				return look()
			}
			if err := cache.WriteVerified(s.SidecarPath, tr, time.Now()); !errors.Is(err, completeness.ErrExecutorsChanged) {
				t.Errorf("write: %v", err)
			}
			if a := savedLarge(t, s); a.Representation != completeness.TranscriptRepresentation {
				t.Fatalf("saved %+v", a)
			}
		})
	}
}

// Records the reader will not compare leave the result as it was, without a
// request to agy.
func TestExecutorRecordOverLimit(t *testing.T) {
	slowUnderRace(t)
	s := copyLarge(t, largeTemplate(t))
	execSource(t, s.PBPath, "UPDATE executor_metadata SET data=zeroblob(4194305) WHERE idx=7")
	d := large.Daemon(30)
	tr := fetchLarge(t, d.Serve(t), s)
	if note := session.VerifiedNote(tr); tr.CheckExecutors != nil || len(d.Asked()) != 0 || note != "; verified transcript, 34 executor metadata records omitted (too large to check)" {
		t.Fatalf("note %q", note)
	}
	wantReason(t, s, completeness.TranscriptTooLargeReason, "over the limit")
}

// agy never sends a retired field, so its record cannot be compared.
func TestExecutorRetiredFieldKeepsTranscript(t *testing.T) {
	slowUnderRace(t)
	s := copyLarge(t, largeTemplate(t))
	field := func(n protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), v)
	}
	m := testfixture.Message(t, "exa.cortex_pb.ExecutorMetadata", []byte(`{}`)).ProtoReflect().Descriptor().Fields()
	cascade := m.ByName("cascade_config")
	planner := cascade.Message().Fields().ByName("planner_config")
	retired := field(cascade.Number(), field(planner.Number(), field(50, nil)))
	execSource(t, s.PBPath, "UPDATE executor_metadata SET data=CAST(data||? AS BLOB) WHERE idx=0", retired)
	wantTranscriptOnly(t, syncLarge(t, large.Daemon(30).Serve(t), s), "executor record 0: has source-only fields")
}

// Watch saves the transcript of a large conversation and never asks for its
// executor records. It leaves a complete copy alone until the transcript changes,
// and then keeps what the next sync can reuse.
func TestWatchNeverComparesExecutors(t *testing.T) {
	slowUnderRace(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")
	root := t.TempDir()
	s := largeSession(filepath.Join(root, "conversations", testfixture.LargeID+".db"))
	large.Write(t, s.PBPath)
	d := large.Daemon(30)
	url := d.Serve(t)
	failures := 0
	poll := func(why string, synced int) {
		t.Helper()
		var logs bytes.Buffer
		got, _, upToDate, _, _ := watcher.WatchTickPolicy(t.Context(), daemon.NewClient(url), root, log.New(&logs, "", 0), &failures, true, nil)
		if asked := d.Asked(); got != synced || upToDate != 1-synced || len(asked) != 0 {
			t.Fatalf("%s: synced %d, up to date %d, pages %v\n%s", why, got, upToDate, asked, logs.String())
		}
		if note := "34 executor metadata records omitted (not checked; to check them: agy-reader --root " + storepath.ShellWord(root) + " --sync " + testfixture.LargeID + ")"; synced == 1 && !strings.Contains(logs.String(), note) {
			t.Fatalf("%s:\n%s", why, logs.String())
		}
	}
	poll("first copy", 1)
	poll("unchanged", 0)
	wantReason(t, s, completeness.TranscriptReason, "saved by watch")

	wantCompared(t, syncLarge(t, url, s), large.N)
	d.Asked()
	complete, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	poll("after a sync", 0)
	execSource(t, s.PBPath, changeOneRecord)
	poll("a record alone changed", 0)
	if now, err := os.ReadFile(s.SidecarPath); err != nil || !bytes.Equal(now, complete) {
		t.Fatalf("watch changed the copy: %v", err)
	}
	wantReason(t, s, completeness.TranscriptReason, "a record alone changed")

	large.SetCommand(t, s.PBPath, "echo second")
	d.Set(func() { d.Command = "echo second" })
	poll("the transcript changed", 1)
	if a := savedLarge(t, s); a.Representation != completeness.TranscriptRepresentation || a.Executors != nil || a.Compared == nil || a.ExecutorCheck != nil {
		t.Fatalf("saved %+v", a)
	}
	wantReason(t, s, completeness.TranscriptReason, "the transcript changed")
	syncLarge(t, url, s)
	if asked := d.Asked(); !slices.Equal(asked, []int{2}) {
		t.Fatalf("pages asked for: %v, want those from the changed record on", asked)
	}
}

// Reading a conversation without --sync saves its transcript again. That does not
// withdraw what a sync found about the same transcript.
func TestCompleteCopySurvivesTranscriptWrite(t *testing.T) {
	slowUnderRace(t)
	s := copyLarge(t, largeTemplate(t))
	url := large.Daemon(30).Serve(t)
	syncLarge(t, url, s)
	fetchLarge(t, url, s)
	wantCompared(t, savedLarge(t, s), large.N)
	wantReason(t, s, completeness.ExecutorsReason, "written again")
}

func TestReadExecutorSetEndsWithContext(t *testing.T) {
	slowUnderRace(t)
	path := largeTemplate(t)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if set, err := completeness.ReadExecutorSet(ctx, path); set != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v, %v", set, err)
	}
}

func TestExecutorMemoryChild(t *testing.T) {
	url := os.Getenv("AGY_READER_TEST_LARGE_URL")
	if url == "" {
		t.Skip("child of TestExecutorComparisonMemory")
	}
	s := largeSession(os.Getenv("AGY_READER_TEST_LARGE_DB"))
	wantCompared(t, syncLarge(t, url, s), 132)
	wantReason(t, s, completeness.ExecutorsReason, "after the comparison")
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(status), "\n") {
		var kb int
		if n, _ := fmt.Sscanf(line, "VmHWM: %d kB", &kb); n == 1 {
			fmt.Printf("LARGE %d\n", kb>>10)
		}
	}
}

// The conversation that needs this comparison holds 132 records of 2.2 MB. One
// record is held at a time, so little memory is enough to check it.
func TestExecutorComparisonMemory(t *testing.T) {
	if runtime.GOOS != "linux" || testfixture.RaceDetector {
		t.Skip("reads the peak from /proc, without the race detector's own memory")
	}
	shape := testfixture.LargeShape{N: 132, Size: 2_200_000, Text: 1024}
	db := filepath.Join(t.TempDir(), testfixture.LargeID+".db")
	shape.Write(t, db)
	url := shape.Daemon(30).Serve(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecutorMemoryChild$")
	cmd.Env = append(os.Environ(), "AGY_READER_TEST_LARGE_URL="+url, "AGY_READER_TEST_LARGE_DB="+db)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var peak int
	for _, line := range strings.Split(string(out), "\n") {
		_, _ = fmt.Sscanf(line, "LARGE %d", &peak)
	}
	t.Logf("peak %d MiB", peak)
	if peak == 0 || peak >= 96 {
		t.Fatalf("peak %d MiB, want under 96\n%s", peak, out)
	}
}
