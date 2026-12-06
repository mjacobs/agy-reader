package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// seedRestoredCopies writes conversations/<id>.pb and a newer implicit/<id>.pb
// whose transcripts differ, as after restoring sessions into one store.
func seedRestoredCopies(t *testing.T, root, id string) (convPB, impPB string) {
	t.Helper()
	return seedRestoredCopiesAs(t, root, id, id)
}

// seedRestoredCopiesAs is seedRestoredCopies with the implicit/ source
// persisting implicitID, as when another conversation is restored under id.
func seedRestoredCopiesAs(t *testing.T, root, id, implicitID string) (convPB, impPB string) {
	t.Helper()
	older := time.Unix(1700000000, 0)
	convPB = seedPB(t, root, "conversations", id, older)
	impPB = filepath.Join(root, "implicit", id+".pb")
	raw, err := json.Marshal(daemon.Trajectory{CascadeID: implicitID, Steps: []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "restored implicit copy"}}}})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", raw))
	if err != nil {
		t.Fatal(err)
	}
	// implicit/ sources wrap the trajectory (field 1) and its scope (field 5).
	envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), plain)
	scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "restored")
	envelope = protowire.AppendBytes(protowire.AppendTag(envelope, 5, protowire.BytesType), scope)
	testfixture.LegacyBytes(t, impPB, envelope)
	newer := older.Add(time.Hour)
	if err := os.Chtimes(impPB, newer, newer); err != nil {
		t.Fatal(err)
	}
	return convPB, impPB
}

func sidecarJSON(id, text string) []byte {
	return []byte(`{"cascadeId":"` + id + `","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"` + text + `"}}]}`)
}

// With no daemon, the newer implicit/ copy's sidecar is exported.
func TestRunFetchByIDOfflineExportsNewerImplicitSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "pn83-offline-newer"
	seedRestoredCopies(t, root, id)
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), sidecarJSON(id, "older conversations transcript"))
	writeFileT(t, filepath.Join(root, "implicit", id+".trajectory.json"), sidecarJSON(id, "newer implicit transcript"))

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); err != nil {
		t.Fatalf("Run: %v\nstderr:\n%s", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "newer implicit transcript") || strings.Contains(out.String(), "older conversations transcript") {
		t.Fatalf("expected the newer implicit transcript, got:\n%s", out.String())
	}
}

// With no daemon and no sidecar beside the newer copy, the older copy's
// sidecar still serves.
func TestFetchByIDOfflineFallsBackToConversationsSidecar(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "pn83-offline-no-implicit-sidecar"
	seedRestoredCopies(t, root, id)
	convSidecar := filepath.Join(root, "conversations", id+".trajectory.json")
	writeFileT(t, convSidecar, sidecarJSON(id, "conversations transcript"))

	traj, sidecarPath, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	if sidecarPath != convSidecar || traj == nil || !traj.FromCache {
		t.Fatalf("got sidecar %q traj %+v, want cached %q", sidecarPath, traj, convSidecar)
	}
}

// With a daemon, the conversations/ copy it loads is the one fetched and
// compared, so a newer, unsyncable implicit/ copy does not break the fetch.
func TestFetchByIDWithDaemonUsesConversationsCopy(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "pn83-daemon"
	seedRestoredCopies(t, root, id)
	srv := fakeDaemon(t, nil)
	defer srv.Close()
	advertiseCLIDaemon(t, root, srv.URL)

	traj, sidecarPath, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	want := filepath.Join(root, "conversations", id+".trajectory.json")
	if sidecarPath != want || traj == nil || traj.FromCache {
		t.Fatalf("got sidecar %q traj %+v, want a fresh fetch for %q", sidecarPath, traj, want)
	}
}

// A newer implicit/ copy that persists another conversation's id must not
// answer for id, even when its own sidecar matches its source.
func TestRunFetchByIDOfflineIgnoresNewerCopyOfAnotherConversation(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "pn83-offline-shared-name"
	const other = "pn83-other-conversation"
	seedRestoredCopiesAs(t, root, id, other)
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), sidecarJSON(id, "requested conversation"))
	writeFileT(t, filepath.Join(root, "implicit", id+".trajectory.json"), sidecarJSON(other, "other conversation"))

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "json", id}, &out, &errBuf); err != nil {
		t.Fatalf("Run: %v\nstderr:\n%s", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "requested conversation") || strings.Contains(out.String(), "other conversation") {
		t.Fatalf("expected the requested conversation, got:\n%s", out.String())
	}
}

// writeLegacySource writes an encrypted legacy source at path persisting
// persistedID, wrapped in an implicit/ envelope when implicit is true.
func writeLegacySource(t *testing.T, path, persistedID string, implicit bool, mtime time.Time) {
	t.Helper()
	raw, err := json.Marshal(daemon.Trajectory{CascadeID: persistedID, Steps: []daemon.Step{{Type: "CORTEX_STEP_TYPE_USER_INPUT", UserInput: &daemon.UserInput{UserResponse: "source"}}}})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", raw))
	if err != nil {
		t.Fatal(err)
	}
	if implicit {
		envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), plain)
		scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "restored")
		plain = protowire.AppendBytes(protowire.AppendTag(envelope, 5, protowire.BytesType), scope)
	}
	testfixture.LegacyBytes(t, path, plain)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// Two copies of one conversation restored under a new filename persist the
// original id, not the filename; they are still the same conversation, so the
// newer copy's sidecar serves, and serves alone when the older has none.
func TestRunFetchByIDOfflineRenamedCopiesUseNewer(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	const name, original = "backup-name", "original-id"
	for _, olderSidecar := range []bool{true, false} {
		root := t.TempDir()
		older := time.Unix(1700000000, 0)
		writeLegacySource(t, filepath.Join(root, "conversations", name+".pb"), original, false, older)
		writeLegacySource(t, filepath.Join(root, "implicit", name+".pb"), original, true, older.Add(time.Hour))
		if olderSidecar {
			writeFileT(t, filepath.Join(root, "conversations", name+".trajectory.json"), sidecarJSON(original, "older renamed transcript"))
		}
		writeFileT(t, filepath.Join(root, "implicit", name+".trajectory.json"), sidecarJSON(original, "newer renamed transcript"))

		var out, errBuf bytes.Buffer
		if err := Run([]string{"--root", root, "--format", "json", name}, &out, &errBuf); err != nil {
			t.Fatalf("olderSidecar=%v: Run: %v\nstderr:\n%s", olderSidecar, err, errBuf.String())
		}
		if !strings.Contains(out.String(), "newer renamed transcript") {
			t.Fatalf("olderSidecar=%v: expected the newer renamed transcript, got:\n%s", olderSidecar, out.String())
		}
	}
}

// daemonThatFailsAfter serves a daemon whose LoadTrajectory runs during, then
// fails with HTTP 503, so the fetch falls back to sidecars afterwards.
func daemonThatFailsAfter(t *testing.T, during func()) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/LoadTrajectory") && during != nil {
			during()
			during = nil
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A restore that replaces the newer copy with another conversation while the
// daemon is asked must not make that conversation answer for id.
func TestFetchByIDCopyReplacedDuringDaemonRequestIsNotUsed(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id, other = "pn83-race", "pn83-race-other"
	seedRestoredCopies(t, root, id)
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), sidecarJSON(id, "requested conversation"))
	impPB := filepath.Join(root, "implicit", id+".pb")
	impSidecar := filepath.Join(root, "implicit", id+".trajectory.json")
	writeFileT(t, impSidecar, sidecarJSON(id, "newer copy before restore"))
	t.Setenv("ANTIGRAVITY_DAEMON_URL", daemonThatFailsAfter(t, func() {
		writeLegacySource(t, impPB, other, true, time.Unix(1700007200, 0))
		writeFileT(t, impSidecar, sidecarJSON(other, "other conversation"))
	}))

	traj, _, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	if traj == nil || traj.CascadeID != id {
		t.Fatalf("got %+v, want the requested conversation %q", traj, id)
	}
}

// A newer copy that cannot be read until the daemon request fails is checked
// then, so its sidecar still serves when it is the only one.
func TestFetchByIDCopyReadableAfterDaemonRequestServes(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "pn83-unlock"
	seedRestoredCopies(t, root, id)
	impPB := filepath.Join(root, "implicit", id+".pb")
	writeFileT(t, filepath.Join(root, "implicit", id+".trajectory.json"), sidecarJSON(id, "only saved transcript"))
	if err := os.Chmod(impPB, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(impPB, 0o600) })
	if f, err := os.Open(impPB); err == nil {
		f.Close()
		t.Skip("the current account can read a mode-000 file")
	}
	t.Setenv("ANTIGRAVITY_DAEMON_URL", daemonThatFailsAfter(t, func() {
		if err := os.Chmod(impPB, 0o600); err != nil {
			t.Error(err)
		}
	}))

	traj, sidecarPath, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	if want := filepath.Join(root, "implicit", id+".trajectory.json"); sidecarPath != want || traj == nil || !traj.FromCache {
		t.Fatalf("got sidecar %q traj %+v, want cached %q", sidecarPath, traj, want)
	}
}

// A restore over the chosen copy during the daemon request must not let a
// different conversation under the same filename answer for id.
func TestFetchByIDChosenCopyReplacedDuringDaemonRequest(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id, other = "thread-a", "thread-b"
	base := time.Unix(1700000000, 0)
	convPB := filepath.Join(root, "conversations", id+".pb")
	writeLegacySource(t, convPB, id, false, base)
	writeLegacySource(t, filepath.Join(root, "implicit", id+".pb"), other, true, base.Add(time.Hour))
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), sidecarJSON(id, "thread a"))
	writeFileT(t, filepath.Join(root, "implicit", id+".trajectory.json"), sidecarJSON(other, "thread b"))
	t.Setenv("ANTIGRAVITY_DAEMON_URL", daemonThatFailsAfter(t, func() {
		writeLegacySource(t, convPB, other, false, base)
	}))

	traj, _, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err == nil {
		t.Fatalf("FetchByIDPolicy returned %+v, want an error rather than another conversation", traj)
	}
}

// Copies are ordered when the fallback is needed: a copy restored during the
// daemon request with an older timestamp does not jump ahead of a newer one.
func TestFetchByIDOrdersCopiesAtFallbackTime(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id, other = "thread-a", "thread-b"
	jan1, jan2, jan3 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	writeLegacySource(t, filepath.Join(root, "conversations", id+".pb"), id, false, jan2)
	writeFileT(t, filepath.Join(root, "conversations", id+".trajectory.json"), sidecarJSON(id, "january 2 copy"))
	impPB := filepath.Join(root, "implicit", id+".pb")
	writeLegacySource(t, impPB, other, true, jan3)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", daemonThatFailsAfter(t, func() {
		writeLegacySource(t, impPB, id, true, jan1)
		writeFileT(t, filepath.Join(root, "implicit", id+".trajectory.json"), sidecarJSON(id, "january 1 copy"))
	}))

	traj, _, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	if traj == nil || len(traj.Steps) != 1 || traj.Steps[0].UserInput == nil || traj.Steps[0].UserInput.UserResponse != "january 2 copy" {
		t.Fatalf("got %+v, want the january 2 copy", traj)
	}
}

// A .db written beside the chosen legacy copy during the daemon request does
// not stop another copy of the same conversation from serving.
func TestFetchByIDChosenCopyUpgradedDuringDaemonRequest(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const id = "thread-a"
	base := time.Unix(1700000000, 0)
	writeLegacySource(t, filepath.Join(root, "conversations", id+".pb"), id, false, base)
	writeLegacySource(t, filepath.Join(root, "implicit", id+".pb"), id, true, base.Add(time.Hour))
	impSidecar := filepath.Join(root, "implicit", id+".trajectory.json")
	writeFileT(t, impSidecar, sidecarJSON(id, "restored copy"))
	t.Setenv("ANTIGRAVITY_DAEMON_URL", daemonThatFailsAfter(t, func() {
		seedSQLite(t, root, id, "upgraded")
	}))

	traj, sidecarPath, err := FetchByIDPolicy(t.Context(), []string{root}, id, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("FetchByIDPolicy: %v", err)
	}
	if sidecarPath != impSidecar || traj == nil || !traj.FromCache {
		t.Fatalf("got sidecar %q traj %+v, want cached %q", sidecarPath, traj, impSidecar)
	}
}

// When a restored implicit/ copy of a parent serves, its subagent transcripts
// saved under conversations/ are still rendered.
func TestRunFetchByIDRestoredParentKeepsConversationsChildren(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const parent = "11111111-1111-4111-8111-111111111111"
	const child = "22222222-2222-4222-8222-222222222222"
	base := time.Unix(1700000000, 0)
	writeLegacySource(t, filepath.Join(root, "conversations", parent+".pb"), parent, false, base)
	writeLegacySource(t, filepath.Join(root, "implicit", parent+".pb"), parent, true, base.Add(time.Hour))
	writeFileT(t, filepath.Join(root, "conversations", parent+".trajectory.json"), sidecarJSON(parent, "older parent"))
	writeFileT(t, filepath.Join(root, "implicit", parent+".trajectory.json"), sidecarJSON(parent, "newer parent"))
	writeFileT(t, filepath.Join(root, "conversations", child+".trajectory.json"),
		[]byte(`{"cascadeId":"`+child+`","agyReader":{"parentCascadeId":"`+parent+`"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"distinctive child text"}}]}`))

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "md", parent}, &out, &errBuf); err != nil {
		t.Fatalf("Run: %v\nstderr:\n%s", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "newer parent") || !strings.Contains(out.String(), "distinctive child text") {
		t.Fatalf("expected the newer parent with its child, got:\n%s\nstderr:\n%s", out.String(), errBuf.String())
	}
}

// A child saved in both implicit/ and conversations/ keeps its implicit/ copy
// and that copy's parent link; a stale conversations/ link does not move it.
func TestRunFetchByIDRestoredChildKeepsImplicitParentLink(t *testing.T) {
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	root := t.TempDir()
	const p = "33333333-3333-4333-8333-333333333333"
	const b = "55555555-5555-4555-8555-555555555555"
	const c = "44444444-4444-4444-8444-444444444444"
	writeLegacySource(t, filepath.Join(root, "implicit", p+".pb"), p, true, time.Unix(1700000000, 0))
	writeFileT(t, filepath.Join(root, "implicit", p+".trajectory.json"), sidecarJSON(p, "parent P"))
	child := func(id, parent, text string) []byte {
		return []byte(`{"cascadeId":"` + id + `","agyReader":{"parentCascadeId":"` + parent + `"},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"userResponse":"` + text + `"}}]}`)
	}
	writeFileT(t, filepath.Join(root, "implicit", b+".trajectory.json"), child(b, p, "child B"))
	writeFileT(t, filepath.Join(root, "implicit", c+".trajectory.json"), child(c, b, "restored C"))
	writeFileT(t, filepath.Join(root, "conversations", c+".trajectory.json"), child(c, p, "old C"))

	var out, errBuf bytes.Buffer
	if err := Run([]string{"--root", root, "--format", "md", p}, &out, &errBuf); err != nil {
		t.Fatalf("Run: %v\nstderr:\n%s", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "restored C") || strings.Contains(out.String(), "old C") {
		t.Fatalf("expected restored C under B and no old C, got:\n%s", out.String())
	}
	res := BuildSubagentResolver(filepath.Join(root, "implicit", p+".trajectory.json"), io.Discard)
	ids := func(parent string) []string {
		var out []string
		for _, c := range res.Children(parent) {
			out = append(out, c.CascadeID)
		}
		return out
	}
	if got := ids(p); len(got) != 1 || got[0] != b {
		t.Errorf("children of P = %v, want [B]", got)
	}
	if got := ids(b); len(got) != 1 || got[0] != c {
		t.Errorf("children of B = %v, want [C]", got)
	}
}
