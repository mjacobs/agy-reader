package doctor

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/discovery"
)

func healthyReport(root string, surface discovery.Surface) Report {
	return Report{
		Surface:      surface,
		Root:         root,
		DaemonURL:    "http://127.0.0.1:51847",
		CSRFFound:    surface == discovery.SurfaceIDE,
		AgyVer:       "1.0.16",
		RecordedVer:  "1.0.16",
		Total:        3,
		Fresh:        3,
		WatchKnown:   true,
		WatchRunning: true,
	}
}

func staleReport(root string, surface discovery.Surface) Report {
	r := healthyReport(root, surface)
	r.Fresh = 1
	r.Stale = 2
	return r
}

// A multi-root doctor run renders one block per root, each naming its root
// and surface, with a single trailing exit line.
func TestWriteMultiDoctorReportRendersPerRootBlocks(t *testing.T) {
	var buf bytes.Buffer
	code := WriteMultiReport(&buf, []Report{
		healthyReport("/home/x/.gemini/antigravity-cli", discovery.SurfaceCLI),
		healthyReport("/home/x/.gemini/antigravity", discovery.SurfaceIDE),
	}, false)
	if code != 0 {
		t.Fatalf("two healthy roots should exit 0, got %d:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{
		"/home/x/.gemini/antigravity-cli:",
		"/home/x/.gemini/antigravity:",
		"surface:     cli",
		"surface:     ide",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in multi-root report:\n%s", want, out)
		}
	}
	if got := strings.Count(out, "exit 0"); got != 1 {
		t.Errorf("want exactly one exit line, got %d:\n%s", got, out)
	}
}

// Single-root doctor output is a live contract: no root header line appears,
// matching the pre-multi-root report shape.
func TestWriteMultiDoctorReportSingleRootHasNoHeader(t *testing.T) {
	var buf bytes.Buffer
	WriteMultiReport(&buf, []Report{
		healthyReport("/home/x/.gemini/antigravity-cli", discovery.SurfaceCLI),
	}, true)
	if strings.Contains(buf.String(), "antigravity-cli:") {
		t.Fatalf("single-root report must not grow a root header:\n%s", buf.String())
	}
}

// Explicitly requested roots are hard requirements: any unhealthy one fails
// the run, even when another root is fine.
func TestWriteMultiDoctorReportExplicitUnhealthyFails(t *testing.T) {
	var buf bytes.Buffer
	code := WriteMultiReport(&buf, []Report{
		healthyReport("/a", discovery.SurfaceCLI),
		staleReport("/b", discovery.SurfaceIDE),
	}, true)
	if code == 0 {
		t.Fatalf("an unhealthy explicitly requested root must fail doctor:\n%s", buf.String())
	}
}

// The phase-2 crux: with discovered (non-explicit) roots, one unhealthy root
// is WAITING, not failing — doctor reports it per-surface but exits 0 while
// any root is healthy. Only all-roots-unhealthy fails.
func TestWriteMultiDoctorReportDiscoveredSoftFails(t *testing.T) {
	var buf bytes.Buffer
	code := WriteMultiReport(&buf, []Report{
		healthyReport("/a", discovery.SurfaceCLI),
		staleReport("/b", discovery.SurfaceIDE),
	}, false)
	if code != 0 {
		t.Fatalf("a discovered unhealthy root must not fail doctor while another is healthy:\n%s", buf.String())
	}

	buf.Reset()
	code = WriteMultiReport(&buf, []Report{
		staleReport("/a", discovery.SurfaceCLI),
		staleReport("/b", discovery.SurfaceIDE),
	}, false)
	if code == 0 {
		t.Fatalf("all discovered roots unhealthy must fail doctor:\n%s", buf.String())
	}
}

// A published shared server the reader would not use is named with its
// reason, so "not running" does not stand alone while agy runs.
func TestDoctorReportsUnusedSharedServer(t *testing.T) {
	r := healthyReport("/home/x/.gemini/antigravity-cli", discovery.SurfaceCLI)
	r.DaemonURL = ""
	r.SharedServerErr = errors.New("shared CLI server file has schema 2, protocol 1; this reader knows only 1 and 1")
	var buf bytes.Buffer
	WriteReport(&buf, r)
	if !strings.Contains(buf.String(), "shared:      published shared CLI server not used: shared CLI server file has schema 2") {
		t.Fatalf("doctor did not explain the unused server:\n%s", buf.String())
	}
	r.SharedServerErr = nil
	r.SharedServerURL = "http://127.0.0.1:46391"
	buf.Reset()
	WriteReport(&buf, r)
	if !strings.Contains(buf.String(), "shared:      shared CLI server at http://127.0.0.1:46391 not used: ANTIGRAVITY_DAEMON_URL is pinned") {
		t.Fatalf("doctor did not say a pin bypasses the shared server:\n%s", buf.String())
	}
	r.SharedServerURL = ""
	r.SharedServerErr = errors.New("shared CLI server file has schema 2, protocol 1; this reader knows only 1 and 1")
	// Also when a standalone session answered instead.
	r.DaemonURL = "http://127.0.0.1:45993"
	buf.Reset()
	WriteReport(&buf, r)
	if !strings.Contains(buf.String(), "shared:      published shared CLI server not used") {
		t.Fatalf("a reachable standalone server hid the unused shared server:\n%s", buf.String())
	}
}
