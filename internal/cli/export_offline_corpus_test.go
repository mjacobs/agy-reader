package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

var generatedOnLine = regexp.MustCompile(`(?m)^- \*\*Generated on:\*\* .*\n`)

// withoutGeneratedOn removes the "Generated on" line of a Markdown export, which
// carries the time in whole seconds and so differs between two exports made a
// second apart (agy-reader#8hjy). The line must be there exactly once, so that
// the pattern cannot silently match nothing, or more than the header.
func withoutGeneratedOn(t *testing.T, markdown []byte) []byte {
	t.Helper()
	if n := len(generatedOnLine.FindAll(markdown, -1)); n != 1 {
		t.Fatalf("the export has %d \"Generated on\" lines, want exactly 1:\n%s", n, markdown)
	}
	return generatedOnLine.ReplaceAll(markdown, nil)
}

type offlineCorpusManifest struct {
	Version             int    `json:"manifestVersion"`
	Complete            bool   `json:"complete"`
	InstalledAgyVersion string `json:"installedAgyVersion"`
	Sessions            []struct {
		FileID       string `json:"fileId"`
		Source       string `json:"source"`
		SourceDigest string `json:"sourceDigest"`
		Profile      string `json:"profile"`
		Steps        int    `json:"steps"`
	} `json:"sessions"`
}

func validateOfflineCorpusManifest(manifest offlineCorpusManifest) error {
	if !manifest.Complete || manifest.Version < 4 || strings.TrimSpace(manifest.InstalledAgyVersion) == "" {
		return fmt.Errorf("expected complete manifest with manifestVersion >= 4 and non-empty installedAgyVersion (got complete=%t version=%d installedAgyVersion=%q)", manifest.Complete, manifest.Version, manifest.InstalledAgyVersion)
	}
	return nil
}

// Opt-in comparison against independently captured daemon exports. No discovery
// or RPC is performed. The supplied manifest binds each response to its source.
func TestExportOfflineCorpus(t *testing.T) {
	manifestPath, root := os.Getenv("AGY_READER_OFFLINE_MANIFEST"), os.Getenv("AGY_READER_OFFLINE_SOURCES")
	if manifestPath == "" || root == "" {
		t.Skip("explicit offline corpus not supplied")
	}
	verifyExportOfflineCorpus(t, manifestPath, root)
}

func verifyExportOfflineCorpus(t *testing.T, manifestPath, root string) {
	t.Helper()
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest offlineCorpusManifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if err = validateOfflineCorpusManifest(manifest); err != nil {
		t.Fatal(err)
	}
	checked, steps, emptyArrays := 0, 0, 0
	for i, s := range manifest.Sessions {
		if s.Source != "sqlite" {
			continue
		}
		if filepath.Base(s.FileID) != s.FileID || s.FileID == "." || s.FileID == "" {
			t.Fatal("invalid manifest file ID")
		}
		t.Run(fmt.Sprintf("session-%03d", i), func(t *testing.T) {
			path := filepath.Join(root, s.FileID+".db")
			var out bytes.Buffer
			if err := Run([]string{"export-offline", "--format=json", path}, &out, io.Discard); err != nil {
				t.Fatal(err)
			}
			var offline struct {
				AgyReader struct {
					Offline struct {
						SourceDigest string
						Profile      string
					}
				}
				Steps []json.RawMessage
			}
			if err := json.Unmarshal(out.Bytes(), &offline); err != nil {
				t.Fatal(err)
			}
			if offline.AgyReader.Offline.SourceDigest != s.SourceDigest || offline.AgyReader.Offline.Profile != s.Profile {
				t.Fatal("source differs from independently captured response")
			}
			if len(offline.Steps) != s.Steps {
				t.Fatal("step count differs")
			}
			expected, err := os.ReadFile(filepath.Join(filepath.Dir(manifestPath), "corpus", s.FileID+".trajectory.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got, want map[string]any
			gotDecoder := json.NewDecoder(bytes.NewReader(out.Bytes()))
			gotDecoder.UseNumber()
			if err := gotDecoder.Decode(&got); err != nil {
				t.Fatal(err)
			}
			wantDecoder := json.NewDecoder(bytes.NewReader(expected))
			wantDecoder.UseNumber()
			if err := wantDecoder.Decode(&want); err != nil {
				t.Fatal(err)
			}
			delete(got, "agyReader")
			delete(want, "agyReader")
			// agy omits steps for empty sessions; offline exports make it explicit.
			if _, exists := want["steps"]; !exists && s.Steps == 0 {
				want["steps"] = []any{}
				emptyArrays++
			}
			if !reflect.DeepEqual(got, want) {
				t.Error("JSON representation differs from daemon export")
			}
			var trajectory daemon.Trajectory
			if err = json.Unmarshal(expected, &trajectory); err != nil {
				t.Fatal(err)
			}
			var md bytes.Buffer
			if _, err = render.Markdown(&md, &trajectory, time.Unix(0, 0)); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			if err = Run([]string{"export-offline", path}, &out, io.Discard); err != nil {
				t.Fatal(err)
			}
			actual := bytes.TrimPrefix(out.Bytes(), []byte(offlineMarkdownNotice))
			if !bytes.Equal(withoutGeneratedOn(t, actual), withoutGeneratedOn(t, md.Bytes())) {
				t.Error("Markdown differs from daemon export")
			}
			checked++
			steps += s.Steps
		})
	}
	if checked == 0 {
		t.Fatal("no SQLite sessions checked")
	}
	t.Logf("compared %d SQLite sessions (manifest v%d, agy %s), %d steps; %d empty step arrays normalized", checked, manifest.Version, manifest.InstalledAgyVersion, steps, emptyArrays)
}

func TestExportOfflineCorpusGeneralizedManifest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		agyVer  string
		wantErr bool
		done    bool
	}{
		{name: "v4 1.4.4", version: 4, agyVer: "1.4.4", done: true},
		{name: "v5 1.6.4", version: 5, agyVer: "1.6.4", done: true},
		{name: "incomplete", version: 5, agyVer: "1.6.4", done: false, wantErr: true},
		{name: "v3 rejected", version: 3, agyVer: "1.4.4", done: true, wantErr: true},
		{name: "empty version rejected", version: 5, agyVer: "  ", done: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOfflineCorpusManifest(offlineCorpusManifest{
				Version:             tc.version,
				Complete:            tc.done,
				InstalledAgyVersion: tc.agyVer,
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateOfflineCorpusManifest() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}

	// Run verifyExportOfflineCorpus end-to-end against a synthetic v5/1.6.4 manifest.
	dir := t.TempDir()
	srcRoot := filepath.Join(dir, "sources")
	corpusDir := filepath.Join(dir, "sweep", "corpus")
	if err := os.MkdirAll(corpusDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const (
		nonEmptyID = "10000000-0000-4000-8000-000000000101"
		emptyID    = "10000000-0000-4000-8000-000000000102"
	)
	sessions := []struct {
		id      string
		payload string
		steps   int
	}{
		{
			id:      nonEmptyID,
			payload: `{"cascadeId":"` + nonEmptyID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"fixture parity"}}]}`,
			steps:   1,
		},
		{
			id:      emptyID,
			payload: `{"cascadeId":"` + emptyID + `","metadata":{}}`,
			steps:   0,
		},
	}
	manifest := offlineCorpusManifest{
		Version:             5,
		Complete:            true,
		InstalledAgyVersion: "1.6.4",
	}
	for _, s := range sessions {
		dbPath := filepath.Join(srcRoot, s.id+".db")
		db := testfixture.Source(t, dbPath, []byte(s.payload))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		snap, err := completeness.ReadOfflineSnapshot(context.Background(), dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corpusDir, s.id+".trajectory.json"), []byte(s.payload), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest.Sessions = append(manifest.Sessions, struct {
			FileID       string `json:"fileId"`
			Source       string `json:"source"`
			SourceDigest string `json:"sourceDigest"`
			Profile      string `json:"profile"`
			Steps        int    `json:"steps"`
		}{
			FileID:       s.id,
			Source:       "sqlite",
			SourceDigest: snap.Digest,
			Profile:      snap.Profile,
			Steps:        s.steps,
		})
	}
	manifestPath := filepath.Join(dir, "sweep", "manifest.json")
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	verifyExportOfflineCorpus(t, manifestPath, srcRoot)
}
