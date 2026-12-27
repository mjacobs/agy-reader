package cli

import (
	"bytes"
	"log"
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
	l := &largeStore{root: t.TempDir(), d: testfixture.Large.Daemon(30)}
	l.path = filepath.Join(l.root, "conversations", testfixture.LargeID+".db")
	testfixture.Large.Write(t, l.path)
	return l
}

func (l *largeStore) serve(t *testing.T) {
	t.Helper()
	l.url = l.d.Serve(t)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", l.url)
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
	report := doctor.Report{DaemonURL: l.url, AgyVer: "1.0.13", RecordedVer: "1.0.13", WatchKnown: true, WatchRunning: true}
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

// Watch saves the transcript alone, and every output that says so names the command
// that checks the rest. After it the conversation is fully checked, until one of
// its records changes.
func TestSyncChecksWhatWatchLeavesOut(t *testing.T) {
	l := newLargeStore(t)
	l.serve(t)
	const command = "agy-reader --sync " + testfixture.LargeID
	unchecked := func(why string) {
		t.Helper()
		out, _ := l.doctor(t)
		assertOutputStrings(t, out, []string{
			" 1 verified transcripts,",
			"1 saved, but with executor metadata not checked -> to check it, run: agy-reader --sync ID\n                 " + testfixture.LargeID + "\n",
		}, []string{"checked but not saved"})
		if out, err := l.qualify(""); err == nil || !strings.Contains(out, "transcript-only: "+completeness.TranscriptReason+"; to check it: "+command+"\n") {
			t.Fatalf("%s: %v\n%s", why, err, out)
		}
	}
	l.watch(t)
	unchecked("saved by watch")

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
	unchecked("a record changed")
	assertOutputStrings(t, l.sync(t), []string{"34 executor metadata records omitted (not checked: executor record 2: " + completeness.PersistedRPCMismatch + ")\n"}, nil)
	unchecked("the check failed")

	l.exec(t, "UPDATE executor_metadata SET data=zeroblob(4194305) WHERE idx=7")
	assertOutputStrings(t, l.sync(t), []string{"omitted (too large to check)\n"}, []string{"checking"})
	out, _ = l.doctor(t)
	assertOutputStrings(t, out, []string{" 1 verified transcripts,"}, []string{"--sync"})
	if out, err = l.qualify(""); err == nil || !strings.Contains(out, completeness.TranscriptTooLargeReason+"\n") {
		t.Fatalf("%v\n%s", err, out)
	}
}
