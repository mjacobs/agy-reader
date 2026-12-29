package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/doctor"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"github.com/mjacobs/agy-reader/internal/watcher"
	"google.golang.org/protobuf/encoding/protowire"
)

func init() {
	// No test may depend on how busy the machine is.
	session.ExecutorBudget, completeness.ExecutorReadLimit = time.Hour, time.Hour
}

// largeStore is a store with one conversation whose executor metadata is too large
// to save, and the agy that serves it.
type largeStore struct {
	root, path, url string
	d               *testfixture.LargeDaemon
}

func newLargeStore(t *testing.T) *largeStore {
	t.Helper()
	if testfixture.RaceDetector {
		t.Skip("takes minutes with the race detector")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-secret")
	l := &largeStore{root: filepath.Join(t.TempDir(), "Jo's store"), d: testfixture.Large.Daemon(30)}
	l.path = filepath.Join(l.root, "conversations", testfixture.LargeID+".db")
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		t.Fatal(err)
	}
	testfixture.Large.Write(t, l.path)
	return l
}

func (l *largeStore) serve(t *testing.T) {
	t.Helper()
	l.url = l.d.Serve(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", l.url)
}

// command is the printed command that checks id in this store.
func (l *largeStore) command(id string) string {
	return "agy-reader --root " + shellWord(l.root) + " --sync " + id
}

func (l *largeStore) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	db := testfixture.OpenSource(t, l.path)
	testfixture.Exec(t, db, q, args...)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func (l *largeStore) watch(t *testing.T) {
	t.Helper()
	var logs bytes.Buffer
	failures := 0
	if synced, _, _, _, _ := watcher.WatchTickPolicy(t.Context(), daemon.NewClient(l.url), l.root, log.New(&logs, "", 0), &failures, true, nil); synced != 1 {
		t.Fatalf("not synced:\n%s", logs.String())
	}
}

func (l *largeStore) sync(t *testing.T) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := Run([]string{"--root", l.root, "--sync", testfixture.LargeID}, &stdout, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	return stderr.String()
}

func (l *largeStore) doctor(t *testing.T) (string, doctor.Report) {
	t.Helper()
	report := doctor.Report{Root: l.root, DaemonURL: l.url, AgyVer: "1.0.13", RecordedVer: "1.0.13", WatchKnown: true, WatchRunning: true}
	doctor.PopulateSidecarCoverage(&report, l.root)
	var out bytes.Buffer
	if code := doctor.WriteReport(&out, report); code != 0 || report.Fresh != 1 {
		t.Fatalf("doctor: code %d, %+v", code, report)
	}
	return out.String(), report
}

// qualify runs audit-qualify on the saved copy, or on a sweep's manifest.
func (l *largeStore) qualify(manifest string) (string, error) {
	args := []string{"--root", l.root}
	if manifest != "" {
		args = append(args, "--manifest", manifest)
	}
	var out bytes.Buffer
	err := RunAuditQualifyTo(append(args, testfixture.LargeID), &out)
	return out.String(), err
}

func (l *largeStore) sweep(t *testing.T, args ...string) (out, manifest string, m SweepManifest, err error) {
	t.Helper()
	var b bytes.Buffer
	dest := filepath.Join(t.TempDir(), "sweep")
	err = RunAuditSweepTo(t.Context(), append([]string{"--root", l.root, "--out", dest, "--timeout", "10m"}, args...), &b)
	return b.String(), filepath.Join(dest, "manifest.json"), readSweepManifest(t, dest), err
}

// Watch saves the transcript alone, and every output that says so names the command
// that checks the rest. After it the conversation is fully checked, until one of
// its records changes.
func TestSyncChecksWhatWatchLeavesOut(t *testing.T) {
	l := newLargeStore(t)
	l.serve(t)
	unchecked := func(why, failed string) {
		t.Helper()
		out, _ := l.doctor(t)
		assertOutputStrings(t, out, []string{
			" 1 verified transcripts,",
			"1 saved, but with executor metadata not checked -> to check it, run: " + l.command("ID") + "\n                 " + testfixture.LargeID + failed + "\n",
		}, []string{"checked but not saved"})
		if out, err := l.qualify(""); err == nil || !strings.Contains(out, "transcript-only: "+completeness.TranscriptReason+failed+"; to check it: "+l.command(testfixture.LargeID)+"\n") {
			t.Fatalf("%s: %v\n%s", why, err, out)
		}
	}
	l.watch(t)
	unchecked("saved by watch", "")

	assertOutputStrings(t, l.sync(t), []string{
		"transcript saved; checking 34 executor metadata records with agy\n",
		".trajectory.json; verified transcript, 34 executor metadata records checked but not saved\n",
	}, nil)
	out, _ := l.doctor(t)
	assertOutputStrings(t, out, []string{"SQLite 0 verified, 1 verified with executor metadata checked but not saved, 0 incomplete, 0 unknown"}, []string{"verified transcripts", "--sync"})
	out, err := l.qualify("")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertOutputStrings(t, out, []string{testfixture.LargeID + " VERIFIED WITH EXECUTOR METADATA NOT SAVED (live sidecar attestation): " + completeness.ExecutorsReason + "\n"}, nil)

	l.exec(t, "UPDATE executor_metadata SET data=(SELECT data FROM executor_metadata WHERE idx=1) WHERE idx=2")
	unchecked("a record changed", "")
	assertOutputStrings(t, l.sync(t), []string{"34 executor metadata records omitted (not checked: executor record 2: " + completeness.PersistedRPCMismatch + ")\n"}, nil)
	unchecked("the check failed", " (last check failed: executor record 2: "+completeness.PersistedRPCMismatch+")")

	l.exec(t, "UPDATE executor_metadata SET data=zeroblob(4194305) WHERE idx=7")
	assertOutputStrings(t, l.sync(t), []string{"omitted (too large to check)\n"}, []string{"checking"})
	out, _ = l.doctor(t)
	assertOutputStrings(t, out, []string{" 1 verified transcripts,"}, []string{"--sync"})
	if out, err = l.qualify(""); err == nil || !strings.Contains(out, completeness.TranscriptTooLargeReason+"\n") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A sweep asks the running agy for every record, whatever the saved copy says, and
// a conversation that it checked so qualifies a record.
func TestSweepChecksLargeConversation(t *testing.T) {
	l := newLargeStore(t)
	l.serve(t)
	l.sync(t)
	l.d.Asked()
	// Only --timeout bounds a sweep: this limit is for a check that has none.
	defer func(budget time.Duration) { session.ExecutorBudget = budget }(session.ExecutorBudget)
	session.ExecutorBudget = time.Nanosecond
	out, manifest, m, err := l.sweep(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if m.ReaderSync.Verified != 1 || m.ReaderSync.ExecutorDigests != 1 || m.ReaderSync.NotVerified != 0 || m.Sessions[0].Profile != completeness.ExecutorsProfile {
		t.Fatalf("manifest: %+v", m)
	}
	assertOutputStrings(t, out, []string{"reader sync verified=1/1 SQLite executor-metadata-checked-not-saved=1 not-verified=0"}, []string{"NOT VERIFIED"})
	// Once for the response to save, which is too large, and once to compare.
	if pages := fmt.Sprint(l.d.Asked()); pages != "[0 30 0 30]" {
		t.Fatalf("pages asked for: %s", pages)
	}
	if out, err = l.qualify(manifest); err != nil || !strings.Contains(out, " VERIFIED WITH EXECUTOR METADATA NOT SAVED (audit-sweep manifest): "+completeness.ExecutorsReason+"\n") {
		t.Fatalf("%v\n%s", err, out)
	}
	// A full copy of such a conversation is still refused.
	if _, _, m, err = l.sweep(t, "--save-full"); err == nil || !strings.Contains(err.Error(), "--save-full cannot save a full response") || m.Complete {
		t.Fatalf("--save-full: %v", err)
	}
	l.exec(t, "UPDATE executor_metadata SET data=(SELECT data FROM executor_metadata WHERE idx=1) WHERE idx=2")
	if out, err = l.qualify(manifest); err == nil || !strings.Contains(out, "source changed since the sweep") {
		t.Fatalf("qualified after a record changed: %v\n%s", err, out)
	}
}

// When the comparison runs out of time, the sweep keeps the transcript, goes on and
// says so.
func TestSweepComparisonOutOfTime(t *testing.T) {
	l := newLargeStore(t)
	pages := 0
	l.d.OnPage = func(int) {
		pages++
		l.d.Stall = pages > 2 // the first two are for the response to save
	}
	l.serve(t)
	out, _, m, err := l.sweep(t, "--timeout", "8s")
	if err != nil || !m.Complete || len(m.Sessions) != 1 || m.Sessions[0].ReaderSync != "transcript-only" {
		t.Fatalf("%v, manifest %+v\n%s", err, m, out)
	}
	assertOutputStrings(t, out, []string{completeness.TranscriptReason + " (not checked: the comparison ran out of time)\n"}, nil)
}

type sweepRoundTrip func(*http.Request) (*http.Response, error)

func (f sweepRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSweepSavesTranscriptAfterPageDeadline(t *testing.T) {
	l := newLargeStore(t)
	l.d.Stall = true
	handler := l.d.Handler(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://daemon.invalid")
	t.Setenv("PATH", t.TempDir())

	var pageErrors []error
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = sweepRoundTrip(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		err := r.Context().Err()
		if filepath.Base(r.URL.Path) == "GetCascadeTrajectoryExecutorMetadatas" {
			pageErrors = append(pageErrors, err)
		}
		if err != nil {
			return nil, err
		}
		return w.Result(), nil
	})

	out, manifest, m, err := l.sweep(t, "--timeout", "1s")
	if len(pageErrors) == 0 || !errors.Is(pageErrors[0], context.DeadlineExceeded) {
		t.Fatalf("executor page errors = %v, want first page to reach its deadline", pageErrors)
	}
	if err != nil || !m.Complete || len(m.Sessions) != 1 || m.Sessions[0].ReaderSync != "transcript-only" {
		t.Fatalf("%v, manifest %+v\n%s", err, m, out)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(manifest), "corpus", testfixture.LargeID+".trajectory.json"))
	if err != nil || !strings.Contains(string(data), "echo fixture") {
		t.Fatalf("saved transcript missing fixture command: %v", err)
	}
}

// A large conversation whose source also carries a field that agy does not send
// counts as verified with source-only fields, like a smaller one, and the reason
// names both exceptions.
func TestExecutorDigestsBesideSourceOnlyField(t *testing.T) {
	l := newLargeStore(t)
	record := testfixture.Message(t, "exa.cortex_pb.CortexStepGeneratorMetadata", []byte(sourceOnlyGeneratorRecord)).ProtoReflect()
	planner := record.Mutable(record.Descriptor().Fields().ByName("planner_config")).Message()
	planner.SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 50, protowire.BytesType), nil))
	l.exec(t, "INSERT INTO gen_metadata VALUES(0,?1,length(?1))", testfixture.Binary(t, record))
	l.d.Generators = []string{sourceOnlyGeneratorRecord}
	l.serve(t)
	l.sync(t)
	if _, report := l.doctor(t); report.VerifiedSourceOnly != 1 || report.VerifiedExecutorDigests != 0 {
		t.Fatalf("doctor: %+v", report)
	}
	out, manifest, m, err := l.sweep(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := m.ReaderSync; r.Verified != 0 || r.VerifiedSourceOnly != 1 || r.ExecutorDigests != 1 || r.NotVerified != 0 {
		t.Fatalf("sweep counts: %+v", r)
	}
	const both = "verified except declared source-only fields absent from RPC; executor metadata checked but not saved"
	for source, manifest := range map[string]string{"audit-sweep manifest": manifest, "live sidecar attestation": ""} {
		out, err := l.qualify(manifest)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		assertOutputStrings(t, out, []string{"VERIFIED WITH SOURCE-ONLY FIELDS (" + source + "): " + both + "\n"}, []string{"NOT VERIFIED"})
	}
}

// A sweep does not count a conversation as verified when its transcript changed
// while the records were compared.
func TestSweepTranscriptChangedDuringComparison(t *testing.T) {
	l := newLargeStore(t)
	pages := 0
	l.d.OnPage = func(int) {
		if pages++; pages == 3 { // the first two are for the response to save
			testfixture.Large.SetCommand(t, l.path, "echo newer")
		}
	}
	l.serve(t)
	out, _, m, err := l.sweep(t)
	if err != nil || m.ReaderSync.Verified != 0 || m.Sessions[0].ReaderSync != "transcript-only" {
		t.Fatalf("%v, manifest %+v\n%s", err, m, out)
	}
	assertOutputStrings(t, out, []string{completeness.TranscriptReason + " (not checked: the conversation changed during the comparison)\n"}, nil)
}

// --sync says in plain words that the conversation changed.
func TestSyncTranscriptChangedDuringComparison(t *testing.T) {
	l := newLargeStore(t)
	l.d.OnPage = func(at int) {
		if at == 0 {
			testfixture.Large.SetCommand(t, l.path, "echo newer")
		}
	}
	l.serve(t)
	assertOutputStrings(t, l.sync(t), []string{"34 executor metadata records omitted (not checked: the conversation changed during the comparison)\n"}, nil)
}

// So it does when a new record arrives, as with every new turn.
func TestSyncRecordAddedDuringComparison(t *testing.T) {
	l := newLargeStore(t)
	l.d.OnPage = func(at int) {
		if at == 0 {
			db := testfixture.OpenSource(t, l.path)
			defer db.Close()
			testfixture.Exec(t, db, "INSERT INTO executor_metadata SELECT 34,data FROM executor_metadata WHERE idx=33")
		}
	}
	l.serve(t)
	assertOutputStrings(t, l.sync(t), []string{"34 executor metadata records omitted (not checked: the conversation changed during the comparison)\n"}, []string{"not saved"})
}

// Slow storage does not make a checked conversation look changed, and no output
// sends the user to a check that would not help.
func TestSlowRereadIsNotAChange(t *testing.T) {
	l := newLargeStore(t)
	l.serve(t)
	l.sync(t)
	_, manifest, _, err := l.sweep(t)
	if err != nil {
		t.Fatal(err)
	}
	defer func(limit time.Duration) { completeness.ExecutorReadLimit = limit }(completeness.ExecutorReadLimit)
	completeness.ExecutorReadLimit = time.Nanosecond
	wrong := []string{"--sync", "changed", "unreadable", "rerun audit-sweep"}
	out, _ := l.doctor(t)
	assertOutputStrings(t, out, []string{"1 saved, but executor metadata could not be checked in time -> run doctor again\n                 " + testfixture.LargeID + "\n"}, wrong)
	for _, manifest := range []string{"", manifest} {
		out, err := l.qualify(manifest)
		if err == nil {
			t.Fatalf("qualified without a check:\n%s", out)
		}
		assertOutputStrings(t, out, []string{"could not be checked in time", "; run audit-qualify again\n"}, wrong)
	}
}
