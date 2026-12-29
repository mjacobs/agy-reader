package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/doctor"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

const SweepManifestVersion = 5

const (
	ReaderSyncManifestVersion = 2
	SourceOnlyManifestVersion = 3
)

const (
	ReaderSyncVerified   = string(completeness.Verified)
	SourceSQLite         = "sqlite"
	SourceLegacyProtobuf = "legacy-protobuf"
)

type SweepSession struct {
	FileID           string `json:"fileId"`
	CascadeID        string `json:"cascadeId"`
	Steps            int    `json:"steps"`
	Source           string `json:"source"`
	ReaderSync       string `json:"readerSync"`
	ReaderSyncReason string `json:"readerSyncReason,omitempty"`
	SourceDigest     string `json:"sourceDigest,omitempty"`
	Profile          string `json:"profile,omitempty"`
}

type SweepReaderSummary struct {
	SQLite   int `json:"sqlite"`
	Protobuf int `json:"protobuf"`
	Verified int `json:"verified"`
	// ExecutorDigests is how many of Verified and VerifiedSourceOnly have
	// executor metadata that was checked but is not in the sidecar.
	ExecutorDigests    int `json:"verifiedExecutorDigests,omitempty"`
	VerifiedSourceOnly int `json:"verifiedSourceOnly"`
	NotVerified        int `json:"notVerified"`
	Legacy             int `json:"legacyUnverifiable"`
}

func (r SweepReaderSummary) Counts() string {
	sourceOnly := ""
	if r.VerifiedSourceOnly > 0 {
		sourceOnly = fmt.Sprintf(" verified-with-source-only-fields=%d", r.VerifiedSourceOnly)
	}
	if r.ExecutorDigests > 0 {
		sourceOnly = fmt.Sprintf(" executor-metadata-checked-not-saved=%d", r.ExecutorDigests) + sourceOnly
	}
	if r.Protobuf == 0 {
		return fmt.Sprintf("verified=%d/%d SQLite%s not-verified=%d legacy-unverifiable=%d", r.Verified, r.SQLite, sourceOnly, r.NotVerified, r.Legacy)
	}
	return fmt.Sprintf("verified=%d/%d sources (%d SQLite, %d protobuf)%s not-verified=%d legacy-unverifiable=%d", r.Verified, r.SQLite+r.Protobuf, r.SQLite, r.Protobuf, sourceOnly, r.NotVerified, r.Legacy)
}

type SweepManifest struct {
	Version    int                `json:"manifestVersion"`
	Complete   bool               `json:"complete"`
	Root       string             `json:"root"`
	Endpoint   string             `json:"endpoint"`
	AgyVersion string             `json:"installedAgyVersion"`
	Started    time.Time          `json:"started"`
	Finished   time.Time          `json:"finished"`
	Selected   int                `json:"selected"`
	FailedID   string             `json:"failedId,omitempty"`
	ReaderSync SweepReaderSummary `json:"readerSync"`
	Sessions   []SweepSession     `json:"sessions"`
}

const maxListedUnverified = 20

func RunAuditSweep(args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return RunAuditSweepTo(ctx, args, os.Stderr)
}

func RunAuditSweepTo(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("audit-sweep", flag.ContinueOnError)
	fs.SetOutput(out)
	root := fs.String("root", "", "one session store (default: ANTIGRAVITY_CLI_ROOT or CLI store)")
	dest := fs.String("out", "", "new private directory for corpus/ and manifest.json; must not exist")
	timeout := fs.Duration("timeout", 30*time.Second, "timeout per conversation fetch")
	saveFull := fs.Bool("save-full", false, "also save full raw daemon responses under full/<id>.full.json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *dest == "" || *timeout <= 0 {
		return fmt.Errorf("usage: agy-reader audit-sweep --out=NEW_DIRECTORY [--root=PATH] [--timeout=30s] [--save-full]")
	}
	if *root == "" {
		var err error
		*root, err = discovery.Root()
		if err != nil {
			return err
		}
	}
	absRoot, err := storepath.Abs(*root)
	if err != nil {
		return err
	}
	// The sweep covers every conversation in the root, so an entry that cannot
	// be read may be one it was asked to cover: it fails the sweep. An old .pb
	// that a readable .db shadows is never read and does not.
	sessions, err := discovery.ListConversationSessions(absRoot)
	if problem := discovery.ListProblem(err); problem != nil {
		return problem
	}
	if len(sessions) == 0 {
		return fmt.Errorf("audit-sweep: no syncable conversations under %s", absRoot)
	}
	seen := map[string]bool{}
	for _, s := range sessions {
		if daemon.CanonicalCascadeID(s.CascadeID) == "" || seen[s.CascadeID] {
			return fmt.Errorf("audit-sweep: invalid or duplicate session ID %q", s.CascadeID)
		}
		seen[s.CascadeID] = true
	}
	conn, err := RequireDaemonConnectionContext(ctx, absRoot)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	if err := privatefs.Mkdir(*dest); err != nil {
		return fmt.Errorf("audit-sweep: create new output directory: %w", err)
	}
	corpus := filepath.Join(*dest, "corpus")
	if err := os.Mkdir(corpus, 0o700); err != nil {
		return err
	}
	var fullDir string
	if *saveFull {
		fullDir = filepath.Join(*dest, "full")
		if err := os.Mkdir(fullDir, 0o700); err != nil {
			return err
		}
	}
	m := SweepManifest{
		Version: SweepManifestVersion, Root: absRoot, Endpoint: conn.BaseURL, AgyVersion: doctor.AgyVersion(),
		Started: time.Now().UTC(), Selected: len(sessions), Sessions: []SweepSession{},
	}
	if err := WriteSweepManifest(*dest, m); err != nil {
		return err
	}
	client := session.NewDaemonClient(absRoot, conn)
	client.HTTP.Timeout = *timeout
	returned := map[string]string{}
	for _, s := range sessions {
		var fullTraj *daemon.Trajectory
		t, fetchErr := fetchSweepPresentation(ctx, client, s, *timeout)
		if fetchErr == nil {
			fetchErr = checkSweepIdentity(ctx, s, t.CascadeID, returned)
		}
		if fetchErr == nil {
			_, fetchErr = render.Markdown(io.Discard, t, time.Now())
		}
		if fetchErr == nil {
			fetchErr = os.WriteFile(filepath.Join(corpus, s.CascadeID+".trajectory.json"), t.RawJSON, 0o600)
		}
		if fetchErr == nil && *saveFull {
			fullCtx, fullCancel := context.WithTimeout(ctx, *timeout)
			var fullErr error
			fullTraj, fullErr = fetchSweepFull(fullCtx, client, s, t.CascadeID)
			fullCancel()
			if fullErr != nil {
				fetchErr = fmt.Errorf("fetch full response: %w", fullErr)
			} else if fullID := daemon.CanonicalCascadeID(fullTraj.CascadeID); fullID == "" || !selectedSweepIdentity(ctx, s, fullID) {
				fetchErr = fmt.Errorf("fetch full response: daemon returned invalid or mismatched trajectory identity %q", fullTraj.CascadeID)
			} else {
				fetchErr = os.WriteFile(filepath.Join(fullDir, s.CascadeID+".full.json"), fullTraj.RawJSON, 0o600)
			}
		}
		if fetchErr != nil {
			m.FailedID = s.CascadeID
			m.Finished = time.Now().UTC()
			if err := WriteSweepManifest(*dest, m); err != nil {
				return fmt.Errorf("audit-sweep: fetch failed (%v); write incomplete manifest: %w", fetchErr, err)
			}
			return fmt.Errorf("audit-sweep: %s: %w; incomplete corpus retained at %s (do not use --corpus-swept)", s.CascadeID, fetchErr, *dest)
		}
		entry := SweepSession{FileID: s.CascadeID, CascadeID: t.CascadeID, Steps: len(t.Steps)}
		qualifyErr := qualifySweepSession(ctx, client, s, *timeout, !*saveFull, &entry)
		// Qualification compares its own fetch with the source, so a verified
		// result says nothing yet about the two responses saved above.
		if qualifyErr == nil && *saveFull && entry.ReaderSync == ReaderSyncVerified {
			qualifyErr = checkSavedPair(ctx, s, *timeout, fullTraj, t, filepath.Join(fullDir, s.CascadeID+".full.json"), &entry)
		}
		if qualifyErr != nil {
			m.FailedID = s.CascadeID
			m.Finished = time.Now().UTC()
			if err := WriteSweepManifest(*dest, m); err != nil {
				return fmt.Errorf("audit-sweep: qualification interrupted (%v); write incomplete manifest: %w", qualifyErr, err)
			}
			return fmt.Errorf("audit-sweep: %s: %w; incomplete corpus retained at %s (do not use --corpus-swept)", s.CascadeID, qualifyErr, *dest)
		}
		m.ReaderSync.Add(entry)
		m.Sessions = append(m.Sessions, entry)
		if len(m.Sessions)%40 == 0 {
			if _, err := fmt.Fprintf(out, "audit-sweep: fetched and rendered %d/%d\n", len(m.Sessions), m.Selected); err != nil {
				return err
			}
		}
	}
	m.Complete = true
	m.Finished = time.Now().UTC()
	if err := WriteSweepManifest(*dest, m); err != nil {
		return err
	}
	if _, err = fmt.Fprintf(out, "audit-sweep: selected=%d fetched=%d rendered=%d failures=0 corpus=%s\n", m.Selected, len(m.Sessions), len(m.Sessions), corpus); err != nil {
		return err
	}
	return printSweepReaderSync(out, m)
}

// Keep corpus rendering independent of qualification. If full JSON or a
// continuation exceeds the budget, use the same bounded transcript as sync
// when SQLite confirms executor records are outside the transcript scope.
func fetchSweepPresentation(ctx context.Context, c *daemon.Client, s discovery.Session, timeout time.Duration) (*daemon.Trajectory, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	t, err := c.FetchTrajectoryWithFallback(fetchCtx, s.CascadeID, s.InternalCascadeID)
	cancel()
	if !errors.Is(err, daemon.ErrRecovery) || errors.Is(err, daemon.ErrAuthentication) {
		return t, err
	}
	// A stalled continuation can use the whole first deadline.
	transcriptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	snap, sourceErr := completeness.ReadSyncSnapshot(transcriptCtx, s.PBPath)
	if sourceErr != nil || snap.OmittedExecutors == 0 {
		return nil, err
	}
	return c.GetTranscript(transcriptCtx, snap.CascadeID(), false, snap.StepCount, snap.GeneratorCount(), snap.OmittedExecutors)
}

func fetchSweepFull(ctx context.Context, c *daemon.Client, s discovery.Session, id string) (*daemon.Trajectory, error) {
	t, err := c.GetFullRawTrajectory(ctx, id)
	if err == nil {
		return t, nil
	}
	if errors.Is(err, daemon.ErrRecovery) && !errors.Is(err, daemon.ErrAuthentication) {
		if snap, sourceErr := completeness.ReadSyncSnapshot(ctx, s.PBPath); sourceErr == nil && snap.OmittedExecutors > 0 {
			return nil, fmt.Errorf("--save-full cannot save a full response for transcript-only session with %d omitted executor record(s): %w", snap.OmittedExecutors, err)
		}
	}
	return nil, err
}

func checkSweepIdentity(ctx context.Context, s discovery.Session, got string, returned map[string]string) error {
	id := daemon.CanonicalCascadeID(got)
	if id == "" {
		return fmt.Errorf("daemon returned no valid trajectory identity")
	}
	if !selectedSweepIdentity(ctx, s, id) {
		return fmt.Errorf("daemon returned trajectory %s, not the selected conversation", id)
	}
	if earlier, ok := returned[id]; ok {
		return fmt.Errorf("daemon returned trajectory %s already fetched for %s", id, earlier)
	}
	returned[id] = s.CascadeID
	return nil
}

func selectedSweepIdentity(ctx context.Context, s discovery.Session, id string) bool {
	if id == daemon.CanonicalCascadeID(s.CascadeID) {
		return true
	}
	if internal := daemon.CanonicalCascadeID(s.InternalCascadeID); internal != "" && id == internal {
		return true
	}
	snapshot, err := completeness.ReadSyncSnapshot(ctx, s.PBPath)
	return err == nil && id == daemon.CanonicalCascadeID(snapshot.CascadeID())
}

// qualifySweepSession verifies s against its source. With executors it also
// compares the executor records of a conversation too large to save with them, in a
// timeout of their own. A copy saved in full by --save-full is not held to those.
func qualifySweepSession(ctx context.Context, client *daemon.Client, s discovery.Session, timeout time.Duration, executors bool, entry *SweepSession) error {
	entry.Source = SourceSQLite
	if strings.HasSuffix(s.PBPath, ".pb") {
		entry.Source = SourceLegacyProtobuf
	}

	// A sweep qualifies the running agy, so no comparison recorded in a live
	// sidecar, which an earlier agy may have answered, may stand in for its own.
	s.SidecarPath = ""
	verifyCtx, cancel := context.WithTimeout(ctx, timeout)
	t, err := session.Fetch(verifyCtx, client, s)
	cancel()
	if err == nil && t.CheckExecutors != nil && executors {
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		t.CheckExecutors(checkCtx)
		cancel()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var contentErr *session.CompletenessError
	switch {
	case err == nil:
		entry.ReaderSync = ReaderSyncVerified
		if t.Verification != nil {
			entry.ReaderSyncReason = t.Verification.Reason
			entry.SourceDigest = t.Verification.SourceDigest
			entry.Profile = t.Verification.Profile
			switch {
			case t.Verification.Executors != nil:
				entry.ReaderSyncReason = t.Verification.ExecutorsVerifiedReason()
			case t.Verification.OmittedExecutors > 0:
				entry.ReaderSync = "transcript-only"
				entry.ReaderSyncReason = completeness.TranscriptReason
				if check := t.Verification.ExecutorCheck; check != nil {
					entry.ReaderSyncReason += " (not checked: " + check.Reason + ")"
				} else if t.CheckExecutors == nil {
					entry.ReaderSyncReason = completeness.TranscriptTooLargeReason
				}
			}
		}
	case errors.As(err, &contentErr):
		entry.ReaderSync = string(contentErr.Result.State)
		entry.ReaderSyncReason = contentErr.Result.Reason
	default:
		entry.ReaderSync = string(completeness.Unknown)
		entry.ReaderSyncReason = "verification fetch failed: " + err.Error()
	}
	return nil
}

// checkSavedPair holds the saved responses of a verified session to the same
// check against the source. If they fail it, the session is recorded as not
// verified and the full response is removed: what is left is no pair, and the
// fixture scrubber refuses the sweep.
func checkSavedPair(ctx context.Context, s discovery.Session, timeout time.Duration, full, presentation *daemon.Trajectory, fullPath string, entry *SweepSession) error {
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	snap, err := completeness.ReadSyncSnapshot(readCtx, s.PBPath)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var result completeness.Result
	switch {
	case err != nil:
		result = completeness.Result{State: completeness.Unknown, Reason: err.Error()}
	case snap.Digest != entry.SourceDigest:
		result = completeness.Result{State: completeness.Incomplete, Reason: "persisted source changed since they were saved"}
	case full.AgyReader != nil || full.CompactionInfo != nil || presentation.AgyReader != nil || presentation.CompactionInfo != nil:
		result = completeness.Result{State: completeness.Unknown, Reason: "daemon response carried reader-only trajectory metadata"}
	default:
		_, result = snap.VerifyResponses(full.RawJSON, presentation.RawJSON)
	}
	if result.State == completeness.Verified {
		return nil
	}
	entry.ReaderSync = string(result.State)
	entry.ReaderSyncReason = "saved responses failed verification, full response not kept: " + result.Reason
	entry.SourceDigest = ""
	entry.Profile = ""
	if err := os.Remove(fullPath); err != nil {
		return fmt.Errorf("remove unverified full response: %w", err)
	}
	return nil
}

func (r *SweepReaderSummary) Add(s SweepSession) {
	if s.Source == SourceLegacyProtobuf {
		r.Protobuf++
	} else {
		r.SQLite++
	}
	if executorDigestsVerified(s.ReaderSync, s.ReaderSyncReason) {
		r.ExecutorDigests++
	}
	switch {
	case session.SourceOnlyVerified(s.ReaderSync, s.ReaderSyncReason):
		r.VerifiedSourceOnly++
	case s.ReaderSync == ReaderSyncVerified:
		r.Verified++
	default:
		r.NotVerified++
		if s.Source == SourceLegacyProtobuf {
			r.Legacy++
		}
	}

}

func printSweepReaderSync(out io.Writer, m SweepManifest) error {
	r := m.ReaderSync
	if _, err := fmt.Fprintf(out, "audit-sweep: reader sync %s (ordinary sync verification; no sidecars written)\n", r.Counts()); err != nil {
		return err
	}
	listed := 0
	for _, s := range m.Sessions {
		if s.ReaderSync == ReaderSyncVerified {
			continue
		}
		if listed == maxListedUnverified {
			if _, err := fmt.Fprintf(out, "audit-sweep: ... %d more not verified; see manifest.json\n", r.NotVerified-listed); err != nil {
				return err
			}
			break
		}
		listed++
		if _, err := fmt.Fprintf(out, "audit-sweep: NOT VERIFIED %s: %s: %s\n", s.FileID, s.ReaderSync, s.ReaderSyncReason); err != nil {
			return err
		}
	}
	if r.NotVerified == 0 {
		return nil
	}
	_, err := fmt.Fprintln(out, "audit-sweep: fetched and rendered is not synced; audit_format.sh refuses a record unless the newest and AGY_QUALIFY_SESSIONS conversations are verified")
	return err
}

func WriteSweepManifest(dest string, m SweepManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dest, "manifest.json.tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dest, "manifest.json"))
}
