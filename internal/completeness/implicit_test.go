package completeness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/testfixture"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestOfflineImplicitEnvelope(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "implicit")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "activity.pb")
	raw, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(legacyFixture)))
	if err != nil {
		t.Fatal(err)
	}
	scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "topic")
	envelope := protowire.AppendBytes(protowire.AppendTag(nil, 5, protowire.BytesType), scope)
	envelope = protowire.AppendBytes(protowire.AppendTag(envelope, 1, protowire.BytesType), raw)
	testfixture.LegacyBytes(t, path, envelope)
	t.Chdir(dir)
	snapshot, err := ReadOfflineSnapshot(t.Context(), filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	data, err := snapshot.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Steps     []json.RawMessage
		AgyReader struct {
			Offline struct {
				Profile       string
				ImplicitScope struct{ BranchName string }
			}
		}
	}
	if err = json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.AgyReader.Offline.Profile != ImplicitProfile || got.AgyReader.Offline.ImplicitScope.BranchName != "topic" {
		t.Fatal("implicit steps or provenance lost")
	}
	for _, bad := range [][]byte{nil, envelope[:len(envelope)-1], append(append([]byte{}, envelope...), envelope...), protowire.AppendTag(envelope, 7, protowire.VarintType)} {
		if _, _, err := implicitTrajectory(bad); err == nil {
			t.Fatal("accepted unsupported implicit envelope")
		}
	}
}

// A relative path is read from the physical working directory, also when the
// shell entered it through a link (agy-reader#7pjq).
func TestReadOfflineSnapshotFromLinkedWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the spelling of a path")
	}
	base := t.TempDir()
	for _, dir := range []string{"store/conversations", "store/work", "launch"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(legacyFixture)))
	if err != nil {
		t.Fatal(err)
	}
	testfixture.LegacyBytes(t, filepath.Join(base, "store", "conversations", "chat.pb"), raw)
	if err := os.Symlink(filepath.Join(base, "store", "work"), filepath.Join(base, "launch", "work")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(filepath.Join(base, "launch", "work"))
	if _, err := ReadOfflineSnapshot(t.Context(), "../conversations/chat.pb"); err != nil {
		t.Fatal(err)
	}
}

// TestReadOfflineSnapshotFromVeryDeepWorkingDirectory is agy-reader#fxkz: no
// absolute path opens the working directory, but "../" from it leads back to a
// short path that opens the session.
func TestReadOfflineSnapshotFromVeryDeepWorkingDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the 4,096-byte working directory limit is Linux's")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(legacyFixture)))
	if err != nil {
		t.Fatal(err)
	}
	testfixture.LegacyBytes(t, filepath.Join(base, "chat.pb"), raw)
	const depth = 21
	name := strings.Repeat("d", 200)
	t.Chdir(base) // and back, afterwards
	for range depth {
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := syscall.Getwd(); err == nil {
		t.Skip("this host returns a working directory of 4,200 bytes")
	}
	half := strings.Repeat(name+"/", 10)
	for link, target := range map[string]string{"half": half, "work": "half/" + half + name} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	path := strings.Repeat("../", depth) + "chat.pb"
	for _, pwd := range []string{"", base + strings.Repeat("/"+name, depth), filepath.Join(base, "work")} {
		t.Setenv("PWD", pwd)
		if pwd == "" {
			os.Unsetenv("PWD")
		}
		if _, err := ReadOfflineSnapshot(t.Context(), path); err != nil {
			t.Errorf("$PWD of %d bytes: %v", len(pwd), err)
		}
	}
}

// TestReadOfflineSnapshotWhenTheSessionsOwnPathIsTooLong is agy-reader#k0nt: the
// session is reached by "../chat.pb", but its own absolute spelling is over 4,096
// bytes, so no absolute path opens it. It is opened relative to the working directory.
func TestReadOfflineSnapshotWhenTheSessionsOwnPathIsTooLong(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the 4,096-byte path limit is Linux's")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(testfixture.Message(t, "gemini_coder.Trajectory", []byte(legacyFixture)))
	if err != nil {
		t.Fatal(err)
	}
	const depth = 22
	name := strings.Repeat("d", 200)
	t.Chdir(base) // and back, afterwards
	for i := range depth {
		if i == depth-1 {
			// The session sits one level above the working directory.
			testfixture.LegacyBytes(t, "chat.pb", raw)
		}
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := syscall.Getwd(); err == nil {
		t.Skip("this host returns a working directory of 4,200 bytes")
	}
	t.Setenv("PWD", "")
	os.Unsetenv("PWD")
	if _, err := ReadOfflineSnapshot(t.Context(), "../chat.pb"); err != nil {
		t.Errorf("ReadOfflineSnapshot: %v", err)
	}
	// export-offline resolves the name first, then reads it.
	if _, err := ReadSelectedOfflineSnapshot(t.Context(), storepath.Resolve("../chat.pb")); err != nil {
		t.Errorf("ReadSelectedOfflineSnapshot: %v", err)
	}
}
