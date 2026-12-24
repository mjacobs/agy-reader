package testfixture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// CorpusManifest describes the committed public validation corpus under
// testdata/validation/manifest.json.
type CorpusManifest struct {
	Version    int          `json:"version"`
	AgyVersion string       `json:"agyVersion"`
	Cases      []CorpusCase `json:"cases"`
}

// CorpusCase describes a single public validation conversation or refusal fixture.
type CorpusCase struct {
	ID                 string   `json:"id"`
	Slug               string   `json:"slug"`
	Surface            string   `json:"surface"` // cli | ide | acp
	Storage            string   `json:"storage"` // sqlite | sqlite-wal | sqlite-null158 | sqlite-planner50 | sqlite-unknown | sqlite-shadowed-pb | legacy-pb | implicit-pb | binary
	Origin             string   `json:"origin"`  // clean-room | promoted | synthetic
	ExpectedVerdict    string   `json:"expectedVerdict"`
	ExpectedReason     string   `json:"expectedReason,omitempty"`
	ExpectedSourceOnly []string `json:"expectedSourceOnly,omitempty"`
	ParentSlug         string   `json:"parentSlug,omitempty"`
	FullFile           string   `json:"fullFile,omitempty"`
	DefaultFile        string   `json:"defaultFile,omitempty"`
	BinaryFile         string   `json:"binaryFile,omitempty"`
	Features           []string `json:"features,omitempty"`
	SyntheticSecrets   bool     `json:"syntheticSecrets,omitempty"`
	Notes              string   `json:"notes,omitempty"`
}

// MaterializedCase holds the paths and JSON payloads written for one CorpusCase.
type MaterializedCase struct {
	Case        CorpusCase
	SourcePath  string
	ShadowPath  string
	SidecarPath string
	FullJSON    []byte
	DefaultJSON []byte
}

// FixedTestNonce is a deterministic 12-byte AES-GCM nonce for legacy .pb fixtures.
var FixedTestNonce = [12]byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c}

// LoadCorpus reads and parses manifest.json from corpusDir.
func LoadCorpus(t testing.TB, corpusDir string) CorpusManifest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read corpus manifest: %v", err)
	}
	var m CorpusManifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("parse corpus manifest: %v", err)
	}
	if m.Version < 1 {
		t.Fatalf("unsupported corpus manifest version %d", m.Version)
	}
	return m
}

// MaterializeCase writes c's native source file(s) into storeRoot and returns
// its paths alongside the loaded full/default JSON payloads.
func MaterializeCase(t testing.TB, corpusDir, storeRoot string, c CorpusCase) MaterializedCase {
	t.Helper()
	mc := MaterializedCase{Case: c}
	if c.FullFile != "" {
		b, err := os.ReadFile(filepath.Join(corpusDir, c.FullFile))
		if err != nil {
			t.Fatalf("case %s: read fullFile %s: %v", c.Slug, c.FullFile, err)
		}
		mc.FullJSON = b
	}
	if c.DefaultFile != "" {
		b, err := os.ReadFile(filepath.Join(corpusDir, c.DefaultFile))
		if err != nil {
			t.Fatalf("case %s: read defaultFile %s: %v", c.Slug, c.DefaultFile, err)
		}
		mc.DefaultJSON = b
	}

	convDir := filepath.Join(storeRoot, "conversations")
	switch c.Storage {
	case "sqlite":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := Source(t, mc.SourcePath, mc.FullJSON)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	case "sqlite-wal":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := SourceWAL(t, mc.SourcePath, mc.FullJSON)
		t.Cleanup(func() { _ = db.Close() })
	case "sqlite-null158":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := SourceNullRedundant158(t, mc.SourcePath, mc.FullJSON)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	case "sqlite-planner50":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := SourceWithPlanner50(t, mc.SourcePath, mc.FullJSON)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	case "sqlite-unknown":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := SourceWithUnknownField(t, mc.SourcePath, mc.FullJSON)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	case "sqlite-shadowed-pb":
		mc.SourcePath = filepath.Join(convDir, c.ID+".db")
		db := Source(t, mc.SourcePath, mc.FullJSON)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		mc.ShadowPath = filepath.Join(convDir, c.ID+".pb")
		LegacySourceDeterministic(t, mc.ShadowPath, mc.FullJSON, FixedTestNonce)
	case "legacy-pb":
		mc.SourcePath = filepath.Join(convDir, c.ID+".pb")
		LegacySourceDeterministic(t, mc.SourcePath, mc.FullJSON, FixedTestNonce)
	case "implicit-pb":
		mc.SourcePath = filepath.Join(storeRoot, "implicit", c.ID+".pb")
		scope := protowire.AppendString(protowire.AppendTag(nil, 3, protowire.BytesType), "public-validation")
		ImplicitSourceDeterministic(t, mc.SourcePath, mc.FullJSON, scope, FixedTestNonce)
	case "binary":
		if c.BinaryFile == "" {
			t.Fatalf("case %s: storage=binary requires binaryFile", c.Slug)
		}
		raw, err := os.ReadFile(filepath.Join(corpusDir, c.BinaryFile))
		if err != nil {
			t.Fatalf("case %s: read binaryFile %s: %v", c.Slug, c.BinaryFile, err)
		}
		ext := filepath.Ext(c.BinaryFile)
		if ext == "" {
			ext = ".db"
		}
		mc.SourcePath = filepath.Join(convDir, c.ID+ext)
		if err := os.MkdirAll(convDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mc.SourcePath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("case %s: unsupported storage mode %q", c.Slug, c.Storage)
	}

	if strings.HasSuffix(mc.SourcePath, ".db") {
		mc.SidecarPath = strings.TrimSuffix(mc.SourcePath, ".db") + ".trajectory.json"
	} else if strings.HasSuffix(mc.SourcePath, ".pb") && c.Storage != "implicit-pb" {
		mc.SidecarPath = strings.TrimSuffix(mc.SourcePath, ".pb") + ".trajectory.json"
	}
	return mc
}
