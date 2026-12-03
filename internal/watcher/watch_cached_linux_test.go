package watcher

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/vcache"
	"golang.org/x/sys/unix"
)

func TestCachedTickOpensDatabaseOnlyWhenVerificationExpires(t *testing.T) {
	root, s, _ := completeFixture(t)
	d := newPayloadDaemon(t, completePayload("current"))
	var logs bytes.Buffer
	w := heldWatcher(t, root, d.URL, &logs)
	w.Verification = vcache.Open(root, t.TempDir(), "test-boot")
	w.Tick() // Write the verified sidecar.
	now := time.Now().Add(vcache.SettleWindow + time.Second)
	w.Verification.SetNow(func() time.Time { return now })
	w.Tick() // Remember the completed verification.

	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err := unix.InotifyAddWatch(fd, s.PBPath, unix.IN_OPEN); err != nil {
		t.Fatal(err)
	}
	w.Tick()
	if reused, checked := w.Verification.Stats(); reused != 1 || checked != 0 {
		t.Fatalf("unchanged tick: %d reused, %d checked\n%s", reused, checked, logs.String())
	}
	var event [unix.SizeofInotifyEvent]byte
	if _, err := unix.Read(fd, event[:]); err == nil {
		t.Fatal("cached tick opened the database")
	} else if !errors.Is(err, unix.EAGAIN) {
		t.Fatal(err)
	}
	now = now.Add(vcache.MaxLifetime)
	w.Tick()
	if reused, checked := w.Verification.Stats(); reused != 0 || checked != 1 {
		t.Fatalf("expired tick: %d reused, %d checked", reused, checked)
	}
	if _, err := unix.Read(fd, event[:]); err != nil {
		t.Fatalf("expected a database open when verification expired: %v", err)
	}
}
