package cache

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// agy-reader#2ys6 (rv-ypde.3). A concurrent manual cache.Write must not be
// clobbered by watch's archive snapshot replacement of an unverified capture.
func TestReplaceVerifiedSnapshotDoesNotClobberConcurrentManualWrite(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	convDir := filepath.Join(base, "conversations")
	snapDir := filepath.Join(base, "snapshot")
	otherDir := filepath.Join(base, "other")
	for _, dir := range []string{convDir, snapDir, otherDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const id = "11111111-1111-4111-8111-111111111111"
	const (
		common  = `"status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"run_command"},"completedAt":"2026-01-01T00:00:02Z"}`
		payload = `"@type":"type.googleapis.com/exa.cortex.core.tools.RunCommand","commandLine":"echo fixture","cwd":"/fixture","shellName":"bash","sandboxDetails":{"ranInSandbox":true,"sandboxErrors":"fixture denial"}`
		args    = `"CommandLine":"echo fixture","WaitMsBeforeAsync":"5000","toolSummary":"Fixture"`
		result  = `"result":"fixture result","fullOutputUri":"file:///fixture/output.txt","stepRenderInfo":{"title":"fixture title"},"payload":{` + payload + `}`
		generic = `"generic":{"args":{` + args + `},"result":{` + result + `}}`
		pres    = `"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture","proposedCommandLine":"echo fixture","cwd":"/fixture","shellName":"bash","exitCode":0,"blocking":true,"ranInSandbox":true,"sandboxErrors":"fixture denial","combinedOutput":{"full":"fixture result"}}`
	)
	raw := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC",%s,%s}]}`, id, common, generic))
	oldPres := []byte(fmt.Sprintf(`{"cascadeId":%q,"metadata":{},"steps":[{%s,%s}]}`, id, pres, common))
	curPres := bytes.Replace(oldPres, []byte(`"runCommand":{`), []byte(`"runCommand":{"waitMsBeforeAsync":"5000",`), 1)

	liveDB := filepath.Join(convDir, id+".db")
	db := testfixture.Source(t, liveDB, raw)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapDB := filepath.Join(snapDir, id+".db")
	snapDBConn := testfixture.Source(t, snapDB, raw)
	if err := snapDBConn.Close(); err != nil {
		t.Fatal(err)
	}

	snap, err := completeness.ReadSyncSnapshot(context.Background(), liveDB)
	if err != nil {
		t.Fatal(err)
	}
	attOld, resOld, _ := snap.Verify(raw, oldPres)
	if resOld.State != completeness.Verified {
		t.Fatalf("Verify oldPres = %+v", resOld)
	}
	attCur, resCur, _ := snap.Verify(raw, curPres)
	if resCur.State != completeness.Verified {
		t.Fatalf("Verify curPres = %+v", resCur)
	}

	sub, err := os.OpenRoot(convDir)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	watchStamp := time.Now().Add(-time.Hour).Truncate(time.Second)
	manualStamp := time.Now().Truncate(time.Second)
	if created, err := CaptureIn(sub, id+".trajectory.json", &daemon.Trajectory{
		CascadeID: id,
		RawJSON:   oldPres,
	}, id, "unsupported projection", watchStamp); err != nil || !created {
		t.Fatalf("CaptureIn = (%v, %v), want (true, nil)", created, err)
	}

	manualPaused := make(chan struct{})
	releaseManual := make(chan struct{})
	var hookCalls atomic.Int64
	origHook := beforePublishHook
	t.Cleanup(func() { beforePublishHook = origHook })
	beforePublishHook = func(string) {
		if hookCalls.Add(1) == 1 {
			close(manualPaused)
			<-releaseManual
		}
	}

	manualErrCh := make(chan error, 1)
	go func() {
		manualErrCh <- WriteVerified(filepath.Join(convDir, id+".trajectory.json"), &daemon.Trajectory{
			RawJSON:      curPres,
			Verification: attCur,
			SourcePath:   liveDB,
		}, manualStamp)
	}()

	<-manualPaused

	// Archive the database unchanged while manual is paused just before publish.
	if err := os.Rename(liveDB, filepath.Join(otherDir, id+".db")); err != nil {
		t.Fatal(err)
	}

	watchDone := make(chan error, 1)
	go func() {
		_, err := ReplaceVerifiedIn(sub, id+".trajectory.json", &daemon.Trajectory{
			RawJSON:      oldPres,
			Verification: attOld,
			SourcePath:   liveDB,
			SnapshotPath: snapDB,
		}, watchStamp)
		watchDone <- err
	}()

	// Let watch either block on the directory flock (fixed) or reach and
	// pause/proceed past os.SameFile before manual finishes (buggy).
	select {
	case err := <-watchDone:
		close(releaseManual)
		t.Fatalf("watch completed before manual released publish lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseManual)
	if err := <-manualErrCh; err != nil {
		t.Fatalf("manual WriteVerified failed: %v", err)
	}
	watchErr := <-watchDone
	if !errors.Is(watchErr, errRefuseSnapshotOverwrite) {
		t.Fatalf("expected watch to refuse overwriting concurrent manual export, got err=%v", watchErr)
	}

	sidecarPath := filepath.Join(convDir, id+".trajectory.json")
	got, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"waitMsBeforeAsync"`)) {
		t.Fatalf("watch clobbered manual export (missing waitMsBeforeAsync):\n%s", got)
	}
	info, err := os.Stat(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(manualStamp) {
		t.Fatalf("sidecar mtime = %v, want manual stamp %v", info.ModTime(), manualStamp)
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != id+".trajectory.json" {
		t.Fatalf("unexpected files left in %s: %v", convDir, entries)
	}
}

// agy-reader#m17q. The source is still live for the attestation check.
// Archive it and commit a reply in a new WAL while the sidecar is staged.
func TestReplaceVerifiedArchiveAfterLiveCheck(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		pinned, isolated, unchanged, reusePath   bool
		linked, previous, concurrent, checkpoint bool
		openLog, leaveLog                        bool
	}{
		{name: "live"},
		{name: "isolated", isolated: true},
		{name: "pinned live", pinned: true},
		{name: "pinned isolated", pinned: true, isolated: true},
		{name: "unchanged archive", isolated: true, unchanged: true},
		{name: "unchanged direct", unchanged: true},
		{name: "unchanged pinned", pinned: true, unchanged: true},
		{name: "clean checkpoint", checkpoint: true, unchanged: true},
		{name: "checkpoint with reply", pinned: true, checkpoint: true},
		{name: "unchanged open WAL", openLog: true, unchanged: true},
		{name: "open WAL with reply", openLog: true, pinned: true},
		{name: "unchanged WAL left behind", openLog: true, leaveLog: true, unchanged: true},
		{name: "reply in WAL left behind", openLog: true, leaveLog: true},
		{name: "update previous export", pinned: true, isolated: true, previous: true, unchanged: true},
		{name: "concurrent export", pinned: true, isolated: true, concurrent: true, unchanged: true},
		{name: "linked source", pinned: true, linked: true},
		{name: "different database at live path", pinned: true, isolated: true, reusePath: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "11111111-1111-4111-8111-111111111111"
			raw := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"first"}}]}`)
			base := t.TempDir()
			dir := filepath.Join(base, "conversations")
			live := filepath.Join(dir, id+".db")
			archived := filepath.Join(base, "archive", id+".db")
			if err := os.Mkdir(filepath.Dir(archived), 0o700); err != nil {
				t.Fatal(err)
			}
			db := testfixture.Source(t, live, raw)
			testfixture.Exec(t, db, "PRAGMA journal_mode=WAL")
			backup := filepath.Join(base, "backup.db")
			testfixture.Exec(t, db, "VACUUM INTO ?", backup)
			if tc.checkpoint || tc.openLog {
				// Closing the last writer will change the database file even
				// when the transcript itself is unchanged.
				testfixture.Exec(t, db, "PRAGMA wal_autocheckpoint=0")
				testfixture.Exec(t, db, "PRAGMA application_id=1")
				if wal, err := os.Stat(live + "-wal"); err != nil || wal.Size() == 0 {
					t.Fatal("expected pending WAL pages before close")
				}
			} else if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			snapshot, err := completeness.ReadSyncSnapshot(t.Context(), backup)
			if err != nil {
				t.Fatal(err)
			}
			att, result, _ := snapshot.Verify(raw, raw)
			if result.State != completeness.Verified {
				t.Fatalf("verify backup: %+v", result)
			}
			traj := &daemon.Trajectory{RawJSON: raw, SourcePath: live, Verification: att}
			var readArchive, rechecked bool
			if tc.isolated {
				traj.SnapshotPath = backup
				traj.SnapshotFallback = func(ctx context.Context) (*completeness.Snapshot, error) {
					readArchive = true
					return completeness.ReadSyncSnapshot(ctx, archived)
				}
				traj.SnapshotRecheck = func() error {
					rechecked = true
					return nil
				}
			}

			name := id + ".trajectory.json"
			path := filepath.Join(dir, name)
			prior := []byte(`{"cascadeId":"` + id + `","steps":[]}`)
			if tc.previous {
				if err := os.WriteFile(path, prior, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.linked {
				target := filepath.Join(base, "other.db")
				if err := os.Rename(live, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, live); err != nil {
					t.Fatal(err)
				}
			}
			addReply := func(writer *sql.DB) {
				reply := bytes.Replace(raw, []byte("first"), []byte("second"), 1)
				m := testfixture.Message(t, "gemini_coder.Trajectory", reply).ProtoReflect()
				testfixture.InsertStep(t, writer, 1, m.Get(m.Descriptor().Fields().ByName("steps")).List().Get(0).Message())
			}
			original := beforePublishHook
			t.Cleanup(func() { beforePublishHook = original })
			beforePublishHook = func(string) {
				beforePublishHook = nil
				if tc.linked {
					return
				}
				if tc.concurrent {
					if err := os.WriteFile(path, prior, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if tc.checkpoint || tc.openLog {
					if !tc.unchanged {
						addReply(db)
					}
					if tc.checkpoint {
						if err := db.Close(); err != nil {
							t.Fatal(err)
						}
					}
				}
				if tc.openLog {
					testfixture.FreezeForMove(t, db, live)
				}
				for _, suffix := range []string{"", "-wal", "-shm"} {
					if tc.leaveLog && suffix != "" {
						continue
					}
					if err := os.Rename(live+suffix, archived+suffix); err != nil && (suffix == "" || !os.IsNotExist(err)) {
						t.Fatal(err)
					}
				}
				if tc.unchanged || tc.checkpoint || tc.openLog {
					return
				}
				if tc.reusePath {
					// A file in the same place does not make the original live again.
					testfixture.Source(t, live, raw)
				}
				writer, err := sql.Open("sqlite", archived)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { writer.Close() })
				writer.SetMaxOpenConns(1)
				testfixture.Exec(t, writer, "PRAGMA wal_autocheckpoint=0")
				addReply(writer)
			}

			var replaced bool
			if tc.pinned {
				root, openErr := os.OpenRoot(dir)
				if openErr != nil {
					t.Fatal(openErr)
				}
				defer root.Close()
				replaced, err = ReplaceVerifiedIn(root, name, traj, time.Now())
			} else {
				replaced, err = ReplaceVerified(filepath.Join(dir, name), traj, time.Now())
			}
			if tc.concurrent {
				data, readErr := os.ReadFile(path)
				if err == nil || replaced || readErr != nil || !bytes.Equal(prior, data) {
					t.Fatalf("clobbered concurrent export: replaced=%v err=%v read=%v", replaced, err, readErr)
				}
				return
			}
			if tc.unchanged || tc.linked {
				if err != nil || !replaced || (tc.isolated && (!readArchive || !rechecked)) {
					t.Fatalf("valid export: replaced=%v read=%v rechecked=%v err=%v", replaced, readArchive, rechecked, err)
				}
				got, readErr := Read(path)
				if readErr != nil || len(got.Steps) != 1 {
					t.Fatalf("missing complete transcript: %v", readErr)
				}
				return
			}
			if tc.leaveLog {
				// Reunite the fixture only after Watch has made its decision.
				for _, suffix := range []string{"-wal", "-shm"} {
					if err := os.Rename(live+suffix, archived+suffix); err != nil {
						t.Fatal(err)
					}
				}
			}
			current, readErr := completeness.ReadSyncSnapshot(t.Context(), archived)
			if readErr != nil || current.StepCount != 2 {
				t.Fatalf("expected two committed steps in archive, got %+v, %v", current, readErr)
			}
			if replaced || err == nil {
				got, readErr := Read(filepath.Join(dir, name))
				if readErr != nil {
					t.Fatal(readErr)
				}
				t.Fatalf("published %d-step transcript after archive reached %d steps", len(got.Steps), current.StepCount)
			}
			if tc.isolated && !tc.reusePath && !readArchive {
				t.Fatal("late archive was not checked")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if !tc.reusePath || entry.Name() != filepath.Base(live) {
					t.Fatalf("unexpected file after refusal: %s", entry.Name())
				}
			}
		})
	}
}

func TestWatchKeepsExecutorCheckPublishedDuringStaging(t *testing.T) {
	for _, previous := range []bool{false, true} {
		t.Run(fmt.Sprintf("previous=%v", previous), func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "sample.db")
			if err := os.WriteFile(source, nil, 0600); err != nil {
				t.Fatal(err)
			}
			dst := sidecarTarget{path: filepath.Join(dir, "sample.trajectory.json")}
			transcript := []byte(`{"agyReader":{"completeness":{"omittedExecutors":2}}}`)
			if previous {
				if err := os.WriteFile(dst.path, transcript, 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := dst.liveSourceCheck(source, &daemon.Trajectory{Verification: &completeness.Attestation{OmittedExecutors: 2}})
			checked := []byte(`{"agyReader":{"completeness":{"representation":"verified-transcript-executors-v1"}}}`)
			if _, _, err := dst.writeAtomicWithStamp(checked, time.Now(), dst.chtimes); err != nil {
				t.Fatal(err)
			}
			if _, _, err := dst.writeAtomicChecked(transcript, time.Now(), dst.chtimes, check); err == nil {
				t.Fatal("watch published over the completed executor check")
			}
			if got, err := dst.readFile(); err != nil || !bytes.Equal(got, checked) {
				t.Fatalf("manual check after watch: %s, %v", got, err)
			}
		})
	}
}
