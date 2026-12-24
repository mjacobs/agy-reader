package validation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/cli"
	"github.com/mjacobs/agy-reader/internal/contract"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/shapefp"
	"github.com/mjacobs/agy-reader/internal/testfixture"
)

// minCorpusShapePaths guards against accidental loss of canonical trajectory
// shape-path coverage across the committed testdata/validation corpus.
const minCorpusShapePaths = 1732

func TestVerifyContractSchemaMatchesPublished(t *testing.T) {
	publishedPath := filepath.Join("..", "..", "schema", "trajectory-sidecar.schema.json")
	published, err := os.ReadFile(publishedPath)
	if err != nil {
		t.Fatalf("read published schema %s: %v", publishedPath, err)
	}
	var got bytes.Buffer
	if err := cli.Run([]string{"verify-contract", "--schema"}, &got, io.Discard); err != nil {
		t.Fatalf("verify-contract --schema: %v", err)
	}
	if !bytes.Equal(got.Bytes(), published) {
		t.Fatalf("verify-contract --schema output differs from %s", publishedPath)
	}
}

func writeVerifiedSidecarViaCache(t *testing.T, mc testfixture.MaterializedCase) []byte {
	t.Helper()
	replay := testfixture.NewReplayDaemon(t, testfixture.ReplayEntry{
		CascadeID:   mc.Case.ID,
		FullJSON:    mc.FullJSON,
		DefaultJSON: mc.DefaultJSON,
	})
	client := session.NewDaemonClient(filepath.Dir(filepath.Dir(mc.SourcePath)), discovery.Connection{BaseURL: replay.BaseURL})
	sess := discovery.Session{
		CascadeID:   mc.Case.ID,
		PBPath:      mc.SourcePath,
		SidecarPath: mc.SidecarPath,
	}
	traj, err := session.Fetch(context.Background(), client, sess)
	if err != nil {
		t.Fatalf("case %s: session.Fetch: %v", mc.Case.Slug, err)
	}
	if err := cache.Write(mc.SidecarPath, traj); err != nil {
		t.Fatalf("case %s: cache.Write: %v", mc.Case.Slug, err)
	}
	data, err := os.ReadFile(mc.SidecarPath)
	if err != nil {
		t.Fatalf("case %s: read sidecar %s: %v", mc.Case.Slug, mc.SidecarPath, err)
	}
	return data
}

func TestContractValidationCorpusAndSidecars(t *testing.T) {
	corpus := testfixture.LoadCorpus(t, validationCorpusDir)

	var defaultCount, offlineCount, sidecarCount atomic.Int64
	t.Run("corpus", func(t *testing.T) {
		for _, c := range corpus.Cases {
			if c.ExpectedVerdict != "verified" && c.ExpectedVerdict != "verified-source-only" {
				continue
			}
			c := c
			t.Run(c.Slug, func(t *testing.T) {
				t.Parallel()
				mc := testfixture.MaterializeCase(t, validationCorpusDir, t.TempDir(), c)
				if len(mc.DefaultJSON) == 0 {
					t.Fatalf("case %s: missing default JSON", c.Slug)
				}
				if err := contract.ValidateBytes(mc.DefaultJSON); err != nil {
					t.Fatalf("case %s: default JSON failed contract validation: %v", c.Slug, err)
				}
				defaultCount.Add(1)

				var offline bytes.Buffer
				if err := cli.Run([]string{"export-offline", "--format=json", mc.SourcePath}, &offline, io.Discard); err != nil {
					t.Fatalf("case %s: export-offline --format=json: %v", c.Slug, err)
				}
				if err := contract.ValidateBytes(offline.Bytes()); err != nil {
					t.Fatalf("case %s: offline JSON failed contract validation: %v", c.Slug, err)
				}
				offlineCount.Add(1)

				if mc.SidecarPath != "" {
					sidecar := writeVerifiedSidecarViaCache(t, mc)
					if err := contract.ValidateBytes(sidecar); err != nil {
						t.Fatalf("case %s: cache.Write sidecar failed contract validation: %v", c.Slug, err)
					}
					sidecarCount.Add(1)
				}
			})
		}
	})

	t.Run("smoke/verified-sidecar", func(t *testing.T) {
		const id = "30000000-0000-4000-8000-000000000001"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Verified sidecar smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-verified", "sqlite", payload)
		if err := contract.ValidateBytes(mc.DefaultJSON); err != nil {
			t.Fatalf("smoke verified default JSON: %v", err)
		}
		var offline bytes.Buffer
		if err := cli.Run([]string{"export-offline", "--format=json", mc.SourcePath}, &offline, io.Discard); err != nil {
			t.Fatalf("smoke verified export-offline: %v", err)
		}
		if err := contract.ValidateBytes(offline.Bytes()); err != nil {
			t.Fatalf("smoke verified offline JSON: %v", err)
		}
		sidecar := writeVerifiedSidecarViaCache(t, mc)
		if err := contract.ValidateBytes(sidecar); err != nil {
			t.Fatalf("smoke verified sidecar: %v", err)
		}
		var meta struct {
			AgyReader struct {
				Completeness struct {
					State        string `json:"state"`
					SourceDigest string `json:"sourceDigest"`
				} `json:"completeness"`
			} `json:"agyReader"`
		}
		if err := json.Unmarshal(sidecar, &meta); err != nil {
			t.Fatal(err)
		}
		if meta.AgyReader.Completeness.State != "" || meta.AgyReader.Completeness.SourceDigest == "" {
			t.Fatalf("unexpected verified attestation: %+v", meta.AgyReader.Completeness)
		}
	})

	t.Run("smoke/source-only-sidecar", func(t *testing.T) {
		const id = "30000000-0000-4000-8000-000000000002"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"generatorMetadata":[{"plannerConfig":{"maxOutputTokens":64}}],"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Source-only sidecar smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-source-only", "sqlite-planner50", payload)
		var offline bytes.Buffer
		if err := cli.Run([]string{"export-offline", "--format=json", mc.SourcePath}, &offline, io.Discard); err != nil {
			t.Fatalf("smoke source-only export-offline: %v", err)
		}
		if err := contract.ValidateBytes(offline.Bytes()); err != nil {
			t.Fatalf("smoke source-only offline JSON: %v", err)
		}
		sidecar := writeVerifiedSidecarViaCache(t, mc)
		if err := contract.ValidateBytes(sidecar); err != nil {
			t.Fatalf("smoke source-only sidecar: %v", err)
		}
		var meta struct {
			AgyReader struct {
				Completeness struct {
					State      string            `json:"state"`
					Reason     string            `json:"reason"`
					SourceOnly []json.RawMessage `json:"sourceOnly"`
				} `json:"completeness"`
			} `json:"agyReader"`
		}
		if err := json.Unmarshal(sidecar, &meta); err != nil {
			t.Fatal(err)
		}
		if meta.AgyReader.Completeness.State != "" || len(meta.AgyReader.Completeness.SourceOnly) == 0 || meta.AgyReader.Completeness.Reason == "" {
			t.Fatalf("unexpected source-only attestation: %+v", meta.AgyReader.Completeness)
		}
	})

	t.Run("smoke/unverified-provisional-capture", func(t *testing.T) {
		const id = "30000000-0000-4000-8000-000000000003"
		payload := []byte(`{"cascadeId":"` + id + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"Provisional unverified smoke"}}]}`)
		mc := materializeInlineCase(t, t.TempDir(), id, "smoke-unverified", "sqlite", payload)
		traj := &daemon.Trajectory{
			CascadeID:  id,
			RawJSON:    payload,
			SourcePath: mc.SourcePath,
		}
		ok, err := cache.Capture(mc.SidecarPath, traj, id, "provisional validation capture", time.Unix(1700000000, 0))
		if err != nil || !ok {
			t.Fatalf("cache.Capture() = (%t, %v), want (true, nil)", ok, err)
		}
		sidecar, err := os.ReadFile(mc.SidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := contract.ValidateBytes(sidecar); err != nil {
			t.Fatalf("provisional unverified sidecar failed contract validation: %v", err)
		}
		var meta struct {
			AgyReader struct {
				Completeness struct {
					State  string `json:"state"`
					Reason string `json:"reason"`
				} `json:"completeness"`
			} `json:"agyReader"`
		}
		if err := json.Unmarshal(sidecar, &meta); err != nil {
			t.Fatal(err)
		}
		if meta.AgyReader.Completeness.State != "unverified" || meta.AgyReader.Completeness.Reason == "" {
			t.Fatalf("expected unverified provisional completeness block, got %+v", meta.AgyReader.Completeness)
		}
	})

	t.Logf("contract validation summary: corpus defaults=%d offline=%d sidecars=%d (plus inline verified/source-only/unverified)", defaultCount.Load(), offlineCount.Load(), sidecarCount.Load())
}

func injectAgyReaderMetadata(t *testing.T, doc []byte, parentID string, completeness any) []byte {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(doc, &top); err != nil {
		t.Fatalf("unmarshal doc for agyReader injection: %v", err)
	}
	reader, err := json.Marshal(map[string]any{
		"parentCascadeId": parentID,
		"completeness":    completeness,
	})
	if err != nil {
		t.Fatal(err)
	}
	top["agyReader"] = reader
	out, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestShapeFingerprintCorpusAndInvariants(t *testing.T) {
	corpus := testfixture.LoadCorpus(t, validationCorpusDir)

	var docs [][]byte
	source := "corpus"
	for _, c := range corpus.Cases {
		if c.DefaultFile == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(validationCorpusDir, c.DefaultFile))
		if err != nil {
			t.Fatalf("case %s: read defaultFile %s: %v", c.Slug, c.DefaultFile, err)
		}
		docs = append(docs, b)
	}
	if len(docs) == 0 {
		source = "inline-fallback"
		docs = [][]byte{
			[]byte(`{"cascadeId":"40000000-0000-4000-8000-000000000001","metadata":{"createdAt":"2026-01-01T00:00:00Z","workspaceUrisToRelativePaths":{"file:///workspace/fixture":"."}},"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:00Z","source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"shape check"}}],"agyReader":{"parentCascadeId":"40000000-0000-4000-8000-000000000099"}}`),
			[]byte(`{"cascadeId":"40000000-0000-4000-8000-000000000002","metadata":{"createdAt":"2026-01-01T00:00:01Z"},"steps":[{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":"2026-01-01T00:00:01Z","source":"CORTEX_STEP_SOURCE_MODEL"},"plannerResponse":{"response":"ok","toolCalls":[{"name":"run_command","argumentsJson":"{}"}]}}]}`),
			[]byte(`{"cascadeId":"40000000-0000-4000-8000-000000000003","metadata":{},"steps":[]}`),
		}
	}

	fp, lines, err := shapefp.FingerprintDocs(docs)
	if err != nil {
		t.Fatalf("shapefp.FingerprintDocs: %v", err)
	}
	if !strings.HasPrefix(fp, "sha256:") {
		t.Fatalf("unexpected fingerprint format: %q", fp)
	}
	if len(lines) < minCorpusShapePaths {
		t.Fatalf("shape path count %d < minCorpusShapePaths %d", len(lines), minCorpusShapePaths)
	}

	// Adding or modifying agyReader (parentCascadeId and completeness) must not alter the fingerprint or paths.
	mutated := make([][]byte, len(docs))
	for i, doc := range docs {
		var comp any
		if i%2 == 0 {
			comp = map[string]any{
				"profile":        "sqlite-trajectory-v1",
				"sourceDigest":   strings.Repeat("a", 64),
				"payloadDigest":  strings.Repeat("b", 64),
				"representation": "supported-daemon-projection",
			}
		} else {
			comp = map[string]any{
				"state":  "unverified",
				"reason": "provisional validation test",
			}
		}
		mutated[i] = injectAgyReaderMetadata(t, doc, "40000000-0000-4000-8000-0000000000aa", comp)
	}
	fpMut, linesMut, err := shapefp.FingerprintDocs(mutated)
	if err != nil {
		t.Fatalf("shapefp.FingerprintDocs(mutated): %v", err)
	}
	if fpMut != fp || !slices.Equal(linesMut, lines) {
		t.Fatalf("agyReader mutation changed shape fingerprint: got %s (%d paths), want %s (%d paths)", fpMut, len(linesMut), fp, len(lines))
	}

	// Order independence: reversing document order must yield the exact same digest and canonical path list.
	reversed := slices.Clone(docs)
	slices.Reverse(reversed)
	fpRev, linesRev, err := shapefp.FingerprintDocs(reversed)
	if err != nil {
		t.Fatalf("shapefp.FingerprintDocs(reversed): %v", err)
	}
	if fpRev != fp || !slices.Equal(linesRev, lines) {
		t.Fatalf("reversing document order changed shape fingerprint: got %s (%d paths), want %s (%d paths)", fpRev, len(linesRev), fp, len(lines))
	}

	t.Logf("shapefp summary: source=%s docs=%d paths=%d fingerprint=%s", source, len(docs), len(lines), fp)
}
