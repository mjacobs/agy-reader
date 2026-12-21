package cache

import (
	"bytes"
	"context"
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
