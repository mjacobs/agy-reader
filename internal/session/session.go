package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

type CompletenessError struct {
	Result       completeness.Result
	BeforeRPC    bool
	CaptureID    string
	CaptureSteps int
	Presentation *daemon.Trajectory
	// SourceDigest is the digest of the source snapshot, set only when that
	// snapshot and the profile alone prove the refusal: an empty persisted
	// identity or a projection the profile does not support. Retrying the same
	// source would be refused whatever the daemon answered. A refusal that
	// comes from the daemon's responses leaves it empty, so watch retries it.
	SourceDigest string
	// Copies holds a digest of the steps each daemon served, by its URL, when
	// Result names an earlier daemon copy (completeness.StaleDaemonCopy). With
	// FetchCandidatesContext it also covers the other daemons that served one. An
	// empty digest stands for a refusal that can pass without the source or the
	// daemon's steps changing, such as an ordinary response still catching up.
	Copies map[string]string
	// SourceDir and SourceFile record the source directory and file identity
	// observed when the snapshot was read, so unverified capture can detect a
	// directory or symlink swap even for BeforeRPC refusals without a digest.
	SourceDir  os.FileInfo
	SourceFile os.FileInfo
}

func (e *CompletenessError) Error() string {
	return fmt.Sprintf("completeness %s: %s", e.Result.State, e.Result.Reason)
}

// StaleTranscriptError labels a transcript fetch whose totals differed from
// the source because the daemon serves an earlier copy of the conversation
// (completeness.StaleDaemonCopy). It only names the refusal: it wraps the
// fetch's own error, so callers handle it as that error (a recovery failure)
// in every other respect.
type StaleTranscriptError struct {
	Err error
}

func (e *StaleTranscriptError) Error() string {
	return fmt.Sprintf("%v (%s)", e.Err, completeness.StaleDaemonCopy)
}

func (e *StaleTranscriptError) Unwrap() error { return e.Err }

func Unverified(state completeness.State, reason string) error {
	return &CompletenessError{Result: completeness.Result{State: state, Reason: reason}}
}

// NewDaemonClient builds a client for a discovered daemon connection. The
// token found alongside the endpoint is used as-is; only a connection that
// carries none (a pinned URL, or a rediscovery that found no credential)
// falls back to a fresh token scan.
//
// A client whose daemon can be identified, by its process or as T3 Code, does that
// again on every new connection that gets a token (daemon.Client.GuardToken), unless
// the user chose the address. That leaves the IDE, and a CLI known only from cli.log.
func NewDaemonClient(root string, conn discovery.Connection) *daemon.Client {
	c := daemon.NewClient(conn.BaseURL)
	c.CSRFToken = conn.Token
	c.Shared = conn.Shared
	if c.CSRFToken == "" {
		token, shared := discovery.DiscoverCredentialForURL(root, conn.BaseURL)
		c.CSRFToken, c.Shared = token, c.Shared || shared
	}
	if conn.BaseURL != "" && strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")) == "" && discovery.DetectSurface(root) != discovery.SurfaceIDE {
		owned := func() bool { return discovery.OwnsEndpoint(root, conn.BaseURL) }
		if conn.Process || discovery.UsesACPLog(root) || owned() {
			c.GuardToken(owned)
		}
	}
	return c
}

// Fetch uses one authenticated endpoint and persisted identity for both
// representations. A second source snapshot rejects same-step writes in flight.
// An error after any reply carried the conversation is marked
// daemon.ErrCredentialAccepted (see daemon.ReplyEvidence).
func Fetch(ctx context.Context, client *daemon.Client, s discovery.Session) (*daemon.Trajectory, error) {
	ctx, evidence := daemon.WithReplyEvidence(ctx)
	traj, err := fetchOnce(ctx, client, s)
	return traj, evidence.Mark(err)
}

func statSource(pbPath string) (dirInfo, fileInfo os.FileInfo) {
	if pbPath == "" {
		return nil, nil
	}
	dirInfo, _ = os.Stat(filepath.Dir(pbPath))
	fileInfo, _ = os.Stat(pbPath)
	return dirInfo, fileInfo
}

func sameSource(dirA, fileA, dirB, fileB os.FileInfo) bool {
	if dirA == nil || dirB == nil || fileA == nil || fileB == nil {
		return true
	}
	return os.SameFile(dirA, dirB) && os.SameFile(fileA, fileB)
}

func fetchOnce(ctx context.Context, client *daemon.Client, s discovery.Session) (*daemon.Trajectory, error) {
	beforeDir, beforeFile := statSource(s.PBPath)
	before, err := completeness.ReadSyncSnapshot(ctx, s.PBPath)
	if err != nil {
		afterDir, afterFile := statSource(s.PBPath)
		if !sameSource(beforeDir, beforeFile, afterDir, afterFile) {
			return nil, Unverified(completeness.Incomplete, "persisted source changed during fetch")
		}
		refusal := &CompletenessError{
			Result:     completeness.Result{State: completeness.Unknown, Reason: err.Error()},
			BeforeRPC:  true,
			SourceDir:  afterDir,
			SourceFile: afterFile,
		}
		var shape *completeness.UnknownShape
		if errors.As(err, &shape) {
			refusal.CaptureID = shape.CascadeID
			refusal.CaptureSteps = shape.StepCount
		}
		return nil, refusal
	}
	if err = client.LoadTrajectory(ctx, s.CascadeID); err != nil {
		return nil, err
	}
	id := before.CascadeID()
	if id == "" {
		return nil, &CompletenessError{Result: completeness.Result{State: completeness.Unknown, Reason: "persisted cascade identity is empty"}, SourceDigest: before.Digest}
	}
	fetch := func(raw bool) (*daemon.Trajectory, error) {
		if before.OmittedExecutors > 0 {
			t, err := client.GetTranscript(ctx, id, raw, before.StepCount, before.GeneratorCount(), before.OmittedExecutors)
			if err != nil {
				err = fmt.Errorf("%w: %w", daemon.ErrRecovery, err)
				if earlierTranscript(ctx, client, id, before, err) {
					err = &StaleTranscriptError{Err: err}
				} else if ctx.Value(skipEarlyCopyCheckKey{}) != nil {
					var totals *daemon.TranscriptTotalsError
					if errors.As(err, &totals) && totals.Steps <= before.StepCount {
						err = &SkippedEarlyCopyError{CascadeID: id, Totals: *totals, Err: err}
					}
				}
				return nil, err
			}
			return t, nil
		}
		if raw {
			return client.GetFullRawTrajectory(ctx, id)
		}
		return client.GetCascadeTrajectory(ctx, id)
	}
	presentation, err := fetch(false)
	if err != nil {
		return nil, err
	}
	raw, err := fetch(true)
	if err != nil {
		return nil, err
	}
	if presentation.AgyReader != nil || presentation.CompactionInfo != nil || raw.AgyReader != nil || raw.CompactionInfo != nil {
		return nil, Unverified(completeness.Unknown, "daemon response carried reader-only trajectory metadata")
	}
	attestation, result, sourceProven := before.Verify(raw.RawJSON, presentation.RawJSON)
	if result.State != completeness.Verified {
		if result.Reason == completeness.PresentationDiffers && (presentation.CascadeID != id || len(presentation.Steps) != before.StepCount) {
			result.Reason = completeness.PresentationStepsDiffer
		}
		refusal := &CompletenessError{Result: result}
		if result.Reason == completeness.StaleDaemonCopy {
			refusal.Copies = map[string]string{client.BaseURL: stepsDigest(raw)}
		}
		if sourceProven {
			afterDir, afterFile := statSource(s.PBPath)
			if !sameSource(beforeDir, beforeFile, afterDir, afterFile) {
				return nil, Unverified(completeness.Incomplete, "persisted source changed during fetch")
			}
			refusal.SourceDigest = before.Digest
			refusal.SourceDir = afterDir
			refusal.SourceFile = afterFile
			if presentation.CascadeID == id && len(presentation.Steps) == before.StepCount {
				refusal.CaptureID = id
				refusal.Presentation = presentation
			} else {
				return nil, Unverified(completeness.Incomplete, completeness.PresentationStepsDiffer)
			}
		}
		return nil, refusal
	}
	after, err := completeness.ReadSyncSnapshot(ctx, s.PBPath)
	if err != nil {
		return nil, Unverified(completeness.Unknown, err.Error())
	}
	if after.Digest != before.Digest || after.OmittedExecutors != before.OmittedExecutors {
		return nil, Unverified(completeness.Incomplete, "persisted source changed during fetch")
	}
	presentation.Verification = attestation
	presentation.SourcePath = s.PBPath
	if before.OmittedExecutors > 0 && !before.ExecutorsTooLarge {
		served := *client // the caller may point its client at another daemon
		if served.HTTP != nil {
			// A page is 60 MB or more: only the comparison's own deadline bounds it.
			unhurried := *served.HTTP
			unhurried.Timeout = 0
			served.HTTP = &unhurried
		}
		presentation.CheckExecutors = func(ctx context.Context) {
			presentation.Verification, presentation.SnapshotRecheck = checkExecutors(ctx, &served, s, id, attestation)
		}
	}
	return presentation, nil
}

// ExecutorBudget bounds the comparison of one conversation's executor records when
// the caller sets no deadline. It is a variable for tests, which may run on a busy machine.
var ExecutorBudget = 5 * time.Minute

// checkExecutors compares the executor records of s with agy, one at a time, and
// returns a, the attestation of its transcript, with the outcome. Records that the
// saved copy says were compared before, and that are unchanged, are not asked for.
// unchanged fails once the source is no longer what a claim was made for.
func checkExecutors(ctx context.Context, client *daemon.Client, s discovery.Session, id string, a *completeness.Attestation) (_ *completeness.Attestation, unchanged func() error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ExecutorBudget)
		defer cancel()
	}
	set, err := completeness.ReadExecutorSet(ctx, s.PBPath)
	if err == nil && len(set.Records) != a.OmittedExecutors {
		err = completeness.ErrExecutorsChanged
	}
	if err == nil {
		err = compareExecutors(ctx, client, s, id, set)
	}
	if err == nil {
		unchanged = sourceUnchanged(s.PBPath)
		if err = sameContent(ctx, s.PBPath, a, set); err == nil {
			err = unchanged()
		}
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return a.WithExecutors(set, executorFailure(err)), unchanged
}

// sameContent reads the source again and fails unless it still holds the
// transcript of a and the records in set.
func sameContent(ctx context.Context, path string, a *completeness.Attestation, set *completeness.ExecutorSet) error {
	transcript, err := completeness.ReadSyncSnapshot(ctx, path)
	if err != nil {
		return err
	}
	records, err := completeness.ReadExecutorSet(ctx, path)
	if err == nil && (transcript.Digest != a.SourceDigest || !set.Equal(records)) {
		err = completeness.ErrExecutorsChanged
	}
	return err
}

// sourceUnchanged returns a check that fails once the database at path has been
// written to. It compares size and time only: it runs under the lock that watch
// needs to save, where reading the records again would take too long.
func sourceUnchanged(path string) func() error {
	look := func() (seen string) {
		// SQLite writes the WAL beside the target of a database link.
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		for _, name := range []string{target, target + "-wal"} {
			// Opening a database can create an empty log.
			info, err := os.Stat(name)
			if name != target && os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return ""
			}
			if info.Size() > 0 {
				seen += fmt.Sprintln(name, info.Size(), info.ModTime().UnixNano())
			}
		}
		return seen
	}
	before := look()
	return func() error {
		if before == "" || look() != before {
			return completeness.ErrExecutorsChanged
		}
		return nil
	}
}

func compareExecutors(ctx context.Context, client *daemon.Client, s discovery.Session, id string, set *completeness.ExecutorSet) error {
	proven := set.ProvenBy(savedAttestation(s))
	if proven == len(set.Records) {
		return nil
	}
	source, err := set.Open(ctx, s.PBPath)
	if err != nil {
		return err
	}
	defer source.Close()
	return client.StreamExecutors(ctx, id, proven, len(set.Records), func(i int, raw json.RawMessage) error {
		err := source.Compare(ctx, i, raw)
		if len(raw) > 1<<20 {
			// Collect before the next record, or the heap grows to several of them.
			runtime.GC()
		}
		return err
	})
}

// executorFailure words an error that is not about the records' content. The
// sidecar keeps the text, so it must not quote an address or a reply.
func executorFailure(err error) error {
	var fault completeness.ExecutorFault
	var status *daemon.StatusError
	switch {
	case err == nil || errors.As(err, &fault):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the comparison ran out of time")
	case errors.Is(err, context.Canceled):
		return errors.New("the comparison was interrupted")
	case errors.As(err, &status):
		return fmt.Errorf("agy answered with HTTP status %d", status.StatusCode)
	}
	return errors.New("reading from agy or from the conversation database failed")
}

func savedAttestation(s discovery.Session) *completeness.Attestation {
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		return nil
	}
	return completeness.ReadAttestation(raw)
}

// stepsDigest identifies the steps of a full response, so that a later response
// shows whether the daemon's copy moved on. The order of JSON fields does not
// matter.
func stepsDigest(t *daemon.Trajectory) string {
	var fields struct {
		Steps any `json:"steps"`
	}
	if json.Unmarshal(t.RawJSON, &fields) != nil {
		return ""
	}
	sorted, err := json.Marshal(fields.Steps)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(sorted))
}

type skipEarlyCopyCheckKey struct{}

// SkipEarlyCopyCheck returns ctx telling Fetch not to fetch a daemon's
// transcript to label a totals refusal as an early copy. Watch passes it once
// it has reported the early copy, so later retries cost no extra fetch; it
// then treats the unlabelled refusal as the same copy.
func SkipEarlyCopyCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipEarlyCopyCheckKey{}, true)
}

// earlyCopyCheckTimeout bounds the extra fetch that labels an early transcript
// copy. It runs only for a caller that supplies an EarlyCopyBudget. Watch
// fetches conversations one at a time, so a slow daemon must not hold up the
// rest of the poll for a log label; past this budget the refusal is reported
// unlabelled, as before.
var earlyCopyCheckTimeout = 5 * time.Second

// EarlyCopyBudget is the time a caller allows for early-copy checks across
// several fetches, such as one watch poll. Each check takes at most what is
// left, up to earlyCopyCheckTimeout, and returns what it did not use.
type EarlyCopyBudget struct {
	mu   sync.Mutex
	left time.Duration
}

func NewEarlyCopyBudget(total time.Duration) *EarlyCopyBudget {
	return &EarlyCopyBudget{left: total}
}

func (b *EarlyCopyBudget) take(most time.Duration) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := min(most, b.left)
	b.left -= d
	return d
}

func (b *EarlyCopyBudget) refund(d time.Duration) {
	if d <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.left += d
}

type earlyCopyBudgetKey struct{}

// WithEarlyCopyBudget returns ctx whose early-copy checks share b.
func WithEarlyCopyBudget(ctx context.Context, b *EarlyCopyBudget) context.Context {
	return context.WithValue(ctx, earlyCopyBudgetKey{}, b)
}

// earlierTranscript reports whether a transcript fetch refused for its totals
// met a daemon serving an earlier copy of the source. It fetches the daemon's
// full transcript at the daemon's own totals and compares it with the source,
// so the label rests on the same evidence as a full-response comparison. Like
// that comparison it does not count generator records.
func earlierTranscript(ctx context.Context, client *daemon.Client, id string, before *completeness.Snapshot, err error) bool {
	var totals *daemon.TranscriptTotalsError
	if !errors.As(err, &totals) || totals.Steps > before.StepCount || ctx.Value(skipEarlyCopyCheckKey{}) != nil {
		return false
	}
	// Only a caller that supplied a budget wants the label: watch, for its
	// log. A one-shot read keeps its whole deadline for the fetch it asked for
	// and its cached fallback.
	b, ok := ctx.Value(earlyCopyBudgetKey{}).(*EarlyCopyBudget)
	if !ok || b == nil {
		return false
	}
	limit := b.take(earlyCopyCheckTimeout)
	start := time.Now()
	defer func(granted time.Duration) { b.refund(granted - time.Since(start)) }(limit)
	if limit <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	t, err := client.GetTranscript(ctx, id, true, totals.Steps, totals.Generators, totals.Executors)
	return err == nil && before.EarlierCopy(t.RawJSON)
}

// SkippedEarlyCopyError wraps a transcript totals refusal whose early-copy
// check was skipped via SkipEarlyCopyCheck. It carries the persisted cascade ID
// read from that fetch's snapshot so a later ProbeEarlierTranscript uses the
// same ID even if the source is moved or archived before probing.
type SkippedEarlyCopyError struct {
	CascadeID string
	Totals    daemon.TranscriptTotalsError
	Err       error
}

func (e *SkippedEarlyCopyError) Error() string { return e.Err.Error() }
func (e *SkippedEarlyCopyError) Unwrap() error { return e.Err }

// ProbeEarlierTranscript runs the raw transcript fetch that SkipEarlyCopyCheck
// skipped and reports whether any reply carried conversation data for client's
// endpoint and credential, along with the fetch error (agy-reader#73m4). It
// bounds each probe by earlyCopyCheckTimeout and, when ctx carries an
// EarlyCopyBudget, shares that budget across probes so stalled checks cannot
// accumulate past it (agy-reader#w0c5).
func ProbeEarlierTranscript(ctx context.Context, client *daemon.Client, id string, totals daemon.TranscriptTotalsError) (carried bool, err error) {
	if id == "" {
		return false, &CompletenessError{
			Result:    completeness.Result{State: completeness.Incomplete, Reason: "persisted cascade identity is empty"},
			BeforeRPC: true,
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	limit := earlyCopyCheckTimeout
	if b, ok := ctx.Value(earlyCopyBudgetKey{}).(*EarlyCopyBudget); ok && b != nil {
		limit = b.take(earlyCopyCheckTimeout)
		start := time.Now()
		defer func(granted time.Duration) { b.refund(granted - time.Since(start)) }(limit)
		if limit <= 0 {
			return false, &CompletenessError{
				Result:    completeness.Result{State: completeness.Incomplete, Reason: "early-copy probe budget exhausted"},
				BeforeRPC: true,
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ctx, ev := daemon.WithReplyEvidence(ctx)
	_, err = client.GetTranscript(ctx, id, true, totals.Steps, totals.Generators, totals.Executors)
	return ev.Carried(), err
}

// FetchRecover tries a finite scan of existing root-owned candidates
// after a content mismatch. It never falls back from an explicitly pinned URL.
func FetchRecover(ctx context.Context, client *daemon.Client, root string, s discovery.Session, pinned bool) (*daemon.Trajectory, error) {
	traj, _, _, err := FetchCandidatesContext(ctx, client, root, s, pinned, discovery.ConnectionsContext)
	return traj, err
}

func FetchCandidates(ctx context.Context, client *daemon.Client, root string, s discovery.Session, pinned bool, candidates func(string) []discovery.Connection) (*daemon.Trajectory, error) {
	traj, _, _, err := FetchCandidatesContext(ctx, client, root, s, pinned, func(_ context.Context, r string) []discovery.Connection {
		return candidates(r)
	})
	return traj, err
}

// FetchCandidatesContext fetches s through client and, after a content
// mismatch or a failed shared CLI server, through other candidate daemons.
//
// err is the outcome of the returned trajectory, and from is the client that
// answered it. own is the outcome of the first fetch, through the endpoint and
// credential client held when called, with its reply evidence (daemon.Served).
// It differs from err only when another daemon served the conversation: a
// standalone session after the shared CLI server failed it, or after the first
// daemon returned a copy that did not match the source (a content mismatch).
// own then keeps the first daemon's own error, which says whether it served
// the conversation with its credential (agy-reader#8d4y, agy-reader#2wzn,
// agy-reader#zqm3). After a shared-server failure from is that session and
// client is unchanged. After a content mismatch, client itself moves to the
// daemon that served (*client is overwritten), so from is client, which no
// longer holds the endpoint and credential own belongs to: a caller that needs
// that identity takes it before the call.
func FetchCandidatesContext(ctx context.Context, client *daemon.Client, root string, s discovery.Session, pinned bool, candidates func(context.Context, string) []discovery.Connection) (traj *daemon.Trajectory, from *daemon.Client, own, err error) {
	traj, err = Fetch(ctx, client, s)
	var contentErr *CompletenessError
	incomplete := errors.As(err, &contentErr) && contentErr.Result.State == completeness.Incomplete
	// A request the shared CLI server failed (not a refusal of the source,
	// which every server would repeat, and not its credential) may succeed
	// in a standalone agy session that holds the conversation.
	sharedFailed := err != nil && client.Shared && contentErr == nil && !errors.Is(err, daemon.ErrAuthentication) &&
		(ctx == nil || ctx.Err() == nil)
	if err == nil || pinned || (!incomplete && !sharedFailed) {
		return traj, client, err, err
	}
	seen := map[string]bool{client.BaseURL: true}
	attempts := 0
	for _, conn := range candidates(ctx, root) {
		if seen[conn.BaseURL] {
			continue
		}
		seen[conn.BaseURL] = true
		if attempts >= 8 || ctx.Err() != nil {
			break
		}
		attempts++
		next := NewDaemonClient(root, conn)
		attemptCtx, cancel := context.WithTimeout(ctx, next.HTTP.Timeout)
		recovered, nextErr := Fetch(attemptCtx, next, s)
		cancel()
		if nextErr == nil {
			if incomplete {
				*client = *next
				return recovered, client, err, nil
			}
			return recovered, next, err, nil
		}
		if incomplete && contentErr.Copies != nil {
			var nextContent *CompletenessError
			var invalid *daemon.InvalidResponseError
			switch {
			case errors.As(nextErr, &nextContent) && nextContent.Copies != nil:
				maps.Copy(contentErr.Copies, nextContent.Copies)
			case nextContent != nil && nextContent.Result.Reason != completeness.PresentationDiffers, errors.As(nextErr, &invalid):
				contentErr.Copies[next.BaseURL] = ""
			}
		}
		// Keep the reachable-but-incomplete diagnosis: an alternative endpoint's
		// failure must not turn a content problem into an idle/unreachable state.
	}
	return nil, client, err, err
}

// SourceOnlyVerified reports a verified result that relies on declared
// source-only content the RPC never carries. Each output that reports a
// verification result labels or counts it apart from plain verified. It is
// otherwise a verified result: fresh, not stale, and qualifying wherever plain
// verified does.
func SourceOnlyVerified(state, reason string) bool {
	return state == string(completeness.Verified) && (reason == completeness.SourceOnlyReason || reason == completeness.ExecutorsSourceOnlyReason)
}

// TranscriptOnly reports a verified result whose executor records were left out
// and are not known to be checked.
func TranscriptOnly(r completeness.Result) bool {
	return r.State == completeness.Verified && (r.Reason == completeness.TranscriptReason || r.Reason == completeness.TranscriptTooLargeReason || r.Reason == completeness.TranscriptLateReason)
}

// CheckCommand is the command that compares the executor records of a verified
// transcript in the store at root with agy.
func CheckCommand(root, id string) string {
	return "agy-reader --root " + storepath.ShellWord(root) + " --sync " + storepath.ShellWord(id)
}

// CheckFailure says why the last comparison of s failed, if its saved copy does.
func CheckFailure(s discovery.Session) string {
	if a := savedAttestation(s); a != nil && a.ExecutorCheck != nil {
		return " (last check failed: " + a.ExecutorCheck.Reason + ")"
	}
	return ""
}

// VerifiedNote is the suffix a sync message adds for a source-only or transcript
// verification, so that message never reads as a plain verified write.
func VerifiedNote(t *daemon.Trajectory) string {
	if t != nil && t.Verification != nil && t.Verification.OmittedExecutors > 0 {
		a := t.Verification
		note := fmt.Sprintf("; verified transcript, %d executor metadata records ", a.OmittedExecutors)
		switch {
		case a.Executors != nil:
			return note + "checked but not saved"
		case a.ExecutorCheck != nil:
			return note + "omitted (not checked: " + a.ExecutorCheck.Reason + ")"
		case t.CheckExecutors == nil:
			return note + "omitted (too large to check)"
		}
		fileID := strings.TrimSuffix(filepath.Base(t.SourcePath), filepath.Ext(t.SourcePath))
		return note + "omitted (not checked; to check them: " + CheckCommand(filepath.Dir(filepath.Dir(t.SourcePath)), fileID) + ")"
	}
	if t == nil || t.Verification == nil || t.Verification.Reason != completeness.SourceOnlyReason {
		return ""
	}
	return "; " + t.Verification.Reason
}

func Completeness(s discovery.Session) completeness.Result {
	res, _ := CompletenessClassified(s)
	return res
}

// SourceClass says what a result that is not verified asks of the user.
type SourceClass int

const (
	// SourceRepairable: verified, or a watch run can verify the source and
	// rewrite its sidecar. A missing sidecar, one without completeness
	// metadata, one minted under an older profile, a malformed one, and
	// changed content all belong here.
	SourceRepairable SourceClass = iota
	// SourceUnsupported: the profile refuses the source or its projection.
	// Watch reads the same source and refuses it again, so only an
	// agy-reader compatibility update can verify it.
	SourceUnsupported
	// SourceUnreadable: the source could not be read now, for example
	// while agy holds an exclusive SQLite lock past the busy timeout, or
	// for lack of permission. That says nothing about support; retry once
	// the lock clears or access is fixed.
	SourceUnreadable
)

// CheckTimeout is the deadline one source check gets, from the start of its
// read. A private read may finish after it and still decode under a fresh
// deadline of the same length (agy-reader#3xjr); the reader then reports that
// the check was slow.
const CheckTimeout = 5 * time.Second

// checkContext starts a source check's deadline. Tests replace it through
// SetCheckContext to expire the deadline at a chosen point without waiting.
var checkContext = func() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), CheckTimeout)
}

// CheckContext starts the deadline of one source read: a check, or a held
// refusal's digest read, which main bounds the same way.
func CheckContext() (context.Context, context.CancelFunc) {
	return checkContext()
}

// SetCheckContext replaces how a source check's deadline starts and returns a
// function that restores the previous one. It is a test seam: production code
// never calls it.
func SetCheckContext(f func() (context.Context, context.CancelFunc)) (restore func()) {
	prev := checkContext
	checkContext = f
	return func() { checkContext = prev }
}

// ErrDeferred reports that reading the source snapshot was deferred because
// the source changed recently or a writer raced the snapshot copy.
var ErrDeferred = errors.New("source check deferred")

// CompletenessClassified also reports which class a result falls in.
// A result is unsupported only on the profile's own refusal
// (completeness.IsUnsupported); an Unknown result alone is not enough.
func CompletenessClassified(s discovery.Session) (res completeness.Result, class SourceClass) {
	return CompletenessClassifiedWith(s, func(ctx context.Context, path string) (*completeness.Snapshot, error) {
		snapshot, err := completeness.ReadSyncSnapshot(ctx, path)
		if err == nil {
			snapshot.ReadExecutors(path, savedAttestation(s))
		}
		return snapshot, err
	})
}

// CompletenessClassifiedWith classifies s using read to obtain the snapshot.
func CompletenessClassifiedWith(s discovery.Session, read func(context.Context, string) (*completeness.Snapshot, error)) (res completeness.Result, class SourceClass) {
	res, class, _ = completenessClassifiedWith(s, read)
	return res, class
}

func completenessClassifiedWith(s discovery.Session, read func(context.Context, string) (*completeness.Snapshot, error)) (res completeness.Result, class SourceClass, deferred bool) {
	if read == nil {
		read = completeness.ReadSyncSnapshot
	}
	ctx, cancel := checkContext()
	defer cancel()
	snapshot, err := read(ctx, s.PBPath)
	if err != nil {
		res = completeness.Result{State: completeness.Unknown, Reason: err.Error()}
		if errors.Is(err, ErrDeferred) {
			return res, SourceUnreadable, true
		}
		if completeness.IsUnsupported(err) {
			return res, SourceUnsupported, false
		}
		return res, SourceUnreadable, false
	}
	// Checked before the sidecar: watch never writes a sidecar for a source
	// with no persisted identity or a projection the profile refuses
	// (Fetch), so neither a missing nor an old one is watch work.
	if err = snapshot.Refusal(); err != nil {
		return completeness.Result{State: completeness.Unknown, Reason: err.Error()}, SourceUnsupported, false
	}
	raw, err := os.ReadFile(s.SidecarPath)
	if err != nil {
		return completeness.Result{State: completeness.Unknown, Reason: "sidecar unavailable"}, SourceRepairable, false
	}
	// With a supported projection, an Unknown here is missing, obsolete or
	// malformed evidence, which the next verified fetch replaces.
	return snapshot.CheckAttestation(raw, completeness.ReadAttestation(raw)), SourceRepairable, false
}

// ExpectedCascadeID returns the session's authoritative cascade ID on disk:
// the persisted identity read from a .db or .pb source file (failing closed as
// "" if that source cannot be read or decoded), or InternalCascadeID / CascadeID
// when PBPath is unset (synthetic test sessions).
func ExpectedCascadeID(s discovery.Session) string {
	return ExpectedCascadeIDContext(context.Background(), s)
}

// ExpectedCascadeIDContext is ExpectedCascadeID bound to ctx.
func ExpectedCascadeIDContext(ctx context.Context, s discovery.Session) string {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ""
	}
	if s.PBPath != "" {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		switch {
		case strings.EqualFold(filepath.Ext(s.PBPath), ".db"):
			id, err := completeness.ReadCascadeID(ctx, s.PBPath)
			if err != nil {
				return ""
			}
			return id
		case strings.EqualFold(filepath.Ext(s.PBPath), ".pb"):
			id, err := completeness.ReadLegacyCascadeID(ctx, s.PBPath)
			if err != nil {
				return ""
			}
			return id
		default:
			return ""
		}
	}
	if s.InternalCascadeID != "" {
		return s.InternalCascadeID
	}
	return s.CascadeID
}

// CheckSidecarSession checks whether cached matches s, returning the
// authoritative expected cascade ID (when determined) and whether it matched.
func CheckSidecarSession(cached *daemon.Trajectory, s discovery.Session) (expectedID string, ok bool) {
	return CheckSidecarSessionContext(context.Background(), cached, s)
}

// CheckSidecarSessionContext is CheckSidecarSession bound to ctx.
func CheckSidecarSessionContext(ctx context.Context, cached *daemon.Trajectory, s discovery.Session) (expectedID string, ok bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", false
	}
	if cached == nil || cached.CascadeID == "" {
		return "", false
	}
	if len(cached.RawJSON) > 0 {
		trimmed := bytes.TrimSpace(cached.RawJSON)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return "", false
		}
	}
	expectedID = ExpectedCascadeIDContext(ctx, s)
	if ctx.Err() != nil {
		return "", false
	}
	return expectedID, expectedID != "" && strings.EqualFold(cached.CascadeID, expectedID)
}

// SidecarMatchesSession reports whether a cached sidecar trajectory's cascade
// identity matches the session's authoritative cascade ID on disk. A sidecar
// with no cascadeId, such as a damaged "{}", or a session whose authoritative
// cascade ID cannot be determined, identifies no match.
func SidecarMatchesSession(cached *daemon.Trajectory, s discovery.Session) bool {
	_, ok := CheckSidecarSession(cached, s)
	return ok
}

// SidecarFallback says which sidecars may stand in for a fetch by id when no
// daemon can verify the session FindByID chose (Primary).
type SidecarFallback struct {
	// Primary is the session FindByID chose; its own sidecar is always a
	// candidate.
	Primary discovery.Session
	// PrimaryID is Primary's persisted cascade id, read before the daemon was
	// asked. Another copy is admitted only when its source stores this id, so
	// copies restored under a new filename still match each other while a
	// different conversation under the same filename, or one restored over
	// Primary during the request, does not. Empty admits no other copy.
	PrimaryID string
	// Copies lists every exact filename match, newest first. It is called only
	// when the fallback is needed, so the order reflects the store then.
	Copies func() []discovery.Session
}

// Candidates returns the sessions whose sidecars to try, in order.
func (f SidecarFallback) Candidates() []discovery.Session {
	if f.Copies != nil {
		if c := f.Copies(); len(c) > 0 {
			return c
		}
	}
	return []discovery.Session{f.Primary}
}

// Admits reports whether cand, whose source stores candID, may stand in for
// Primary.
func (f SidecarFallback) Admits(cand discovery.Session, candID string) bool {
	if cand.PBPath == f.Primary.PBPath {
		return true
	}
	return f.PrimaryID != "" && strings.EqualFold(f.PrimaryID, candID)
}

func FetchDisk(ctx context.Context, conn discovery.Connection, root string, s discovery.Session) (*daemon.Trajectory, error) {
	return fetchDiskWithClient(ctx, NewDaemonClient(root, conn), root, s)
}

// FetchDiskWithFallback is FetchDisk with the sidecars fb admits standing in
// when the daemon cannot verify fb.Primary. It returns the session whose
// sidecar served, or fb.Primary when the daemon answered.
func FetchDiskWithFallback(ctx context.Context, conn discovery.Connection, root string, fb SidecarFallback) (*daemon.Trajectory, discovery.Session, error) {
	return fetchDiskWithFallback(ctx, NewDaemonClient(root, conn), root, fb)
}

func fetchDiskWithClient(ctx context.Context, client *daemon.Client, root string, s discovery.Session) (*daemon.Trajectory, error) {
	traj, _, err := fetchDiskWithFallback(ctx, client, root, SidecarFallback{Primary: s})
	return traj, err
}

func fetchDiskWithFallback(ctx context.Context, client *daemon.Client, root string, fbs SidecarFallback) (*daemon.Trajectory, discovery.Session, error) {
	s := fbs.Primary
	traj, err := FetchRecover(ctx, client, root, s, strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")) != "")
	if err == nil {
		return traj, s, nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, s, ctxErr
		}
	}
	for _, fb := range fbs.Candidates() {
		cached, cacheErr := cache.Read(fb.SidecarPath)
		if cacheErr != nil {
			continue
		}
		expectedID, ok := CheckSidecarSessionContext(ctx, cached, fb)
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, s, ctxErr
			}
		}
		if ok && !fbs.Admits(fb, expectedID) {
			fmt.Fprintf(os.Stderr, "warning: ignoring cached sidecar %s: %s holds a different conversation than %s\n", fb.SidecarPath, fb.PBPath, s.PBPath)
			continue
		}
		if ok {
			if ctx != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, s, ctxErr
				}
			}
			// A cached fallback remains useful for reading, but never grants write
			// authority or claims the current source is complete.
			fmt.Fprintf(os.Stderr, "warning: daemon fetch not verified (%v); using cached sidecar without refreshing it\n", err)
			return cached, fb, nil
		}
		fmt.Fprintf(os.Stderr, "warning: ignoring cached sidecar %s: cascadeId %q does not match session %q\n", fb.SidecarPath, cached.CascadeID, expectedID)
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, s, ctxErr
		}
	}
	return nil, s, err
}

// IsStale rechecks native content and its attestation for both source formats.
func IsStale(s discovery.Session) (bool, string) {
	stale, _, reason := IsStaleWith(s, completeness.ReadSyncSnapshot)
	return stale, reason
}

// IsStaleWith rechecks native content using read to obtain the snapshot.
// When read returns ErrDeferred, deferred is true and stale is false.
func IsStaleWith(s discovery.Session, read func(context.Context, string) (*completeness.Snapshot, error)) (stale bool, deferred bool, reason string) {
	result, _, deferred := completenessClassifiedWith(s, read)
	if deferred {
		return false, true, result.Reason
	}
	reason = result.Reason
	if reason == "" {
		reason = string(result.State)
	}
	return result.State != completeness.Verified, false, reason
}
