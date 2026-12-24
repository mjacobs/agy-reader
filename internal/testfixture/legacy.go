package testfixture

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"google.golang.org/protobuf/proto"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// LegacySource builds an encrypted fixture with the distributed agy format key.
func LegacySource(t testing.TB, path string, raw []byte) {
	t.Helper()
	m := Message(t, "gemini_coder.Trajectory", raw)
	plain, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	LegacyBytes(t, path, plain)
}

// LegacyBytesDeterministic builds an encrypted fixture using caller-supplied
// plaintext and a fixed 12-byte GCM nonce for reproducible tests.
func LegacyBytesDeterministic(t testing.TB, path string, plain []byte, nonce [12]byte) {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	key, err := os.ReadFile(filepath.Join(filepath.Dir(file), "../completeness/legacy_key.bin"))
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	data := aead.Seal(append([]byte(nil), nonce[:]...), nonce[:], plain, nil)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// LegacySourceDeterministic builds a deterministic encrypted legacy .pb file
// from synthetic protobuf JSON and a fixed 12-byte GCM nonce.
func LegacySourceDeterministic(t testing.TB, path string, raw []byte, nonce [12]byte) {
	t.Helper()
	m := Message(t, "gemini_coder.Trajectory", raw)
	plain, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	LegacyBytesDeterministic(t, path, plain, nonce)
}

// ImplicitSourceDeterministic wraps a trajectory and optional encoded
// exa.cortex_pb.TrajectoryScope bytes into an encrypted implicit/*.pb envelope
// (field 1 = trajectory, field 5 = scope) with a fixed 12-byte GCM nonce.
func ImplicitSourceDeterministic(t testing.TB, path string, raw []byte, scopeProto []byte, nonce [12]byte) {
	t.Helper()
	m := Message(t, "gemini_coder.Trajectory", raw)
	plain, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var env []byte
	env = appendProtoBytesField(env, 1, plain)
	if len(scopeProto) > 0 {
		env = appendProtoBytesField(env, 5, scopeProto)
	}
	LegacyBytesDeterministic(t, path, env, nonce)
}

func appendProtoBytesField(dst []byte, fieldNum uint64, val []byte) []byte {
	dst = appendVarint(dst, (fieldNum<<3)|2)
	dst = appendVarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func LegacyBytes(t testing.TB, path string, plain []byte) {
	t.Helper()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	LegacyBytesDeterministic(t, path, plain, nonce)
}
