package completeness

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// LegacyProfile separates authenticated monolithic trajectories from SQLite
// snapshots while sharing their strict schema and presentation policy.
const LegacyProfile = "legacy-aes256gcm-v1-agy-1.4.4-337dcde66844/" + Profile

// legacyKey is the fixed format key distributed in agy, not a user credential.
// Provenance and the independently captured fixture are documented in
// docs/completeness.md. Unknown keys/layouts fail authentication, never fall back.
//
//go:embed legacy_key.bin
var legacyKey []byte

func ProfileForPath(path string) string {
	if filepath.Ext(path) == ".pb" {
		return LegacyProfile
	}
	return Profile
}

func checkLegacyNotSuperseded(pbPath string) error {
	return checkLegacyNotSupersededWith(pbPath, os.Stat)
}

func checkLegacyNotSupersededWith(pbPath string, stat func(string) (os.FileInfo, error)) error {
	// A migration can create SQLite after discovery selected this legacy file.
	// Refuse the obsolete source rather than overwrite the newer format's sidecar,
	// while ignoring directories that happen to end in .db (matching discovery).
	dbPath := strings.TrimSuffix(pbPath, filepath.Ext(pbPath)) + ".db"
	if info, err := stat(dbPath); err == nil {
		if !info.IsDir() {
			return errors.New("legacy source superseded by SQLite")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func readLegacySnapshot(ctx context.Context, path string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkLegacyNotSuperseded(path); err != nil {
		return nil, err
	}
	return readLegacyFile(ctx, path, false)
}

// ReadLegacySnapshotIn reads a legacy .pb snapshot inside dir without traversing
// external symlinks or exceeding path-length limits on dir's ancestors.
func ReadLegacySnapshotIn(ctx context.Context, dir *os.Root, name string) (*Snapshot, error) {
	if dir == nil {
		return nil, errors.New("nil root directory")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkLegacyNotSupersededWith(name, dir.Stat); err != nil {
		return nil, err
	}
	return readLegacyFileWith(ctx, name, false, dir.Stat, dir.Open)
}

func readLegacyMessage(ctx context.Context, path string, implicit bool) (proto.Message, []byte, json.RawMessage, error) {
	return readLegacyMessageWith(ctx, path, implicit, os.Stat, os.Open)
}

func readLegacyMessageWith(ctx context.Context, path string, implicit bool, stat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) (proto.Message, []byte, json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	// Reject special files before opening (a FIFO could otherwise block forever).
	info, err := stat(path)
	if err != nil {
		return nil, nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, nil, refusal("legacy source is not a regular file")
	}
	f, err := open(path)
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, nil, refusal("legacy source is not a regular file")
	}
	const overhead = 12 + 16
	if info.Size() > maxBytes+overhead {
		return nil, nil, nil, refusal("legacy source size limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+overhead+1))
	if err != nil {
		return nil, nil, nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	if len(data) > maxBytes+overhead {
		return nil, nil, nil, refusal("legacy source size limit")
	}
	block, err := aes.NewCipher(legacyKey)
	if err != nil {
		return nil, nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(data) < aead.NonceSize()+aead.Overhead() {
		return nil, nil, nil, refusal("truncated legacy ciphertext")
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], nil)
	if err != nil {
		return nil, nil, nil, refusal("legacy source authentication failed")
	}
	var scope json.RawMessage
	if implicit {
		plain, scope, err = implicitTrajectory(plain)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	m, err := newMessage("gemini_coder.Trajectory")
	if err != nil {
		return nil, nil, nil, refuse(err)
	}
	if err := unmarshalRecord(plain, m); err != nil {
		return nil, nil, nil, refusal("invalid persisted protobuf")
	}
	return m, data, scope, nil
}

// ReadLegacyCascadeID reads the persisted cascade_id from an encrypted legacy
// .pb trajectory file (including implicit/ envelopes).
func ReadLegacyCascadeID(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	abs, err := storepath.Abs(path)
	if err != nil {
		return "", err
	}
	implicit := filepath.Base(filepath.Dir(abs)) == "implicit"
	if !implicit {
		if err := checkLegacyNotSuperseded(abs); err != nil {
			return "", err
		}
	}
	m, _, _, err := readLegacyMessage(ctx, abs, implicit)
	if err != nil {
		return "", err
	}
	msg := m.ProtoReflect()
	return msg.Get(msg.Descriptor().Fields().ByName("cascade_id")).String(), nil
}

func readLegacyFile(ctx context.Context, path string, implicit bool) (*Snapshot, error) {
	return readLegacyFileWith(ctx, path, implicit, os.Stat, os.Open)
}

func readLegacyFileWith(ctx context.Context, path string, implicit bool, stat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) (*Snapshot, error) {
	m, data, scope, err := readLegacyMessageWith(ctx, path, implicit, stat, open)
	if err != nil {
		return nil, err
	}
	profile := LegacyProfile
	if implicit {
		profile = ImplicitProfile
	}
	s, err := finishSnapshotProfile(m, profile)
	if err != nil {
		msg := m.ProtoReflect()
		id := msg.Get(msg.Descriptor().Fields().ByName("cascade_id")).String()
		if id != "" && isShapeError(err) {
			return nil, &UnknownShape{refuse(err), id, msg.Get(msg.Descriptor().Fields().ByName("steps")).List().Len()}
		}
		return nil, refuse(err)
	}
	// Bind evidence to the exact authenticated file, including its nonce and tag.
	s.implicitScope = scope
	sum := sha256.Sum256(append([]byte(profile+"\x00"), data...))
	s.Digest = hex.EncodeToString(sum[:])
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}
