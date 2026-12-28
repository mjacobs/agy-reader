package watcher

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

const verifierEnv = "AGY_READER_PAIR_VERIFIER"

// agy-pair supplies a helper command and its validated private run directory.
func pairedVerifierConfig() verifierConfig {
	var config verifierConfig
	if json.Unmarshal([]byte(os.Getenv(verifierEnv)), &config) != nil ||
		len(config.Command) == 0 || !filepath.IsAbs(config.Command[0]) || !filepath.IsAbs(config.Directory) {
		return verifierConfig{}
	}
	return config
}

type verifierConfig struct {
	Command   []string
	Directory string
}

type copyVerifier struct {
	config      verifierConfig
	lastAttempt map[string]time.Time
	// confirms lets a slow-current conversation's confirmation fetch use the
	// verifier. Tick sets it when an idle timeout is enabled, the only case
	// in which a confirmation can change whether watch exits.
	confirms bool
}

func (v *copyVerifier) order(sessions []discovery.Session) {
	if len(v.lastAttempt) == 0 {
		return
	}
	present := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		present[s.PBPath] = true
	}
	for path := range v.lastAttempt {
		if !present[path] {
			delete(v.lastAttempt, path)
		}
	}
	// Spend the next launch on an untried source or the one that has waited
	// longest. Keep discovery order for sources with equal priority.
	slices.SortStableFunc(sessions, func(a, b discovery.Session) int {
		return v.lastAttempt[a.PBPath].Compare(v.lastAttempt[b.PBPath])
	})
}

func canVerifyCopy(s discovery.Session, err error) bool {
	if filepath.Ext(s.PBPath) != ".db" {
		return false
	}
	if errors.Is(err, daemon.ErrTranscriptTotalsMismatch) {
		return true
	}
	var mismatch *session.CompletenessError
	return errors.As(err, &mismatch) && !mismatch.BeforeRPC && mismatch.CaptureID == "" &&
		mismatch.Result.State == completeness.Incomplete &&
		(mismatch.Result.Reason == completeness.PersistedRPCMismatch || mismatch.Result.Reason == completeness.StaleDaemonCopy)
}

type preparedCopy struct {
	dir         string
	source      discovery.Session
	copySession discovery.Session
	origFile    *os.File
	origInfo    os.FileInfo
	origHdr     [100]byte
	origWAL     *os.File
	// evidence is nil when the backup cannot be tied to exact file contents.
	evidence *backupEvidence
	// noEvidence says why evidence is nil.
	noEvidence error
	// checked is the archive as it was when its content was last accepted. Its
	// files stay open so that no new file can take their identity.
	checked *archivedState
}

func (p *preparedCopy) close() {
	if p == nil {
		return
	}
	if p.origFile != nil {
		_ = p.origFile.Close()
		p.origFile = nil
	}
	if p.origWAL != nil {
		_ = p.origWAL.Close()
		p.origWAL = nil
	}
	if p.checked != nil {
		p.checked.close()
		p.checked = nil
	}
	if p.dir != "" {
		_ = os.RemoveAll(p.dir)
		p.dir = ""
	}
}

func prepareCopy(ctx context.Context, config verifierConfig, source discovery.Session) (*preparedCopy, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	origFile, err := os.Open(source.PBPath)
	if err != nil {
		return nil, err
	}
	p := &preparedCopy{source: source, origFile: origFile}
	origInfo, err := origFile.Stat()
	if err != nil {
		p.close()
		return nil, err
	}
	p.origInfo = origInfo
	if _, hdrErr := origFile.ReadAt(p.origHdr[:], 0); hdrErr != nil && !errors.Is(hdrErr, io.EOF) {
		p.close()
		return nil, hdrErr
	}
	if origWAL, walErr := os.Open(source.PBPath + "-wal"); walErr == nil {
		p.origWAL = origWAL
	}

	dir, err := privatefs.MkdirTemp(config.Directory, "agy-reader-verify-")
	if err != nil {
		p.close()
		return nil, err
	}
	p.dir = dir
	root := filepath.Join(dir, ".gemini", "antigravity-cli")
	conversations := filepath.Join(root, "conversations")
	if err := os.MkdirAll(conversations, 0700); err != nil {
		p.close()
		return nil, err
	}
	copySession := source
	copySession.PBPath = filepath.Join(conversations, filepath.Base(source.PBPath))
	p.copySession = copySession
	evidence, evidenceErr := p.recordSource(ctx)
	if err := backupConversation(ctx, source.PBPath, copySession.PBPath); err != nil {
		p.close()
		return nil, fmt.Errorf("back up conversation: %w", err)
	}
	// SQLite opened the source by its path; the record is of the open files.
	backedUp, err := os.Stat(source.PBPath)
	switch {
	case evidenceErr != nil:
		p.noEvidence = evidenceErr
	case err != nil:
		p.noEvidence = err
	case !os.SameFile(backedUp, origInfo):
		p.noEvidence = errors.New("another file took the original path during the backup")
	default:
		// A backup that cannot be read is refused when it is verified.
		if evidence.snapshot, p.noEvidence = completeness.ReadSyncSnapshot(ctx, copySession.PBPath); p.noEvidence == nil {
			p.evidence = evidence
		}
	}
	return p, nil
}

func (p *preparedCopy) verify(ctx context.Context, config verifierConfig) (*daemon.Trajectory, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := config.Command
	cmd := exec.CommandContext(ctx, command[0], append(command[1:len(command):len(command)], p.dir)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	cmd.Cancel = stdin.Close
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start verifier: %w", err)
	}
	defer func() {
		// EOF asks the helper to stop and reap its child. Cancel also arms
		// WaitDelay in case the helper does not respond.
		cancel()
		_ = cmd.Wait()
	}()

	scanner := bufio.NewScanner(stdout)
	var ready struct {
		Port  int
		Token string
	}
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &ready) != nil ||
		ready.Port < 1 || ready.Port > 65535 || ready.Token == "" {
		return nil, errors.New("isolated daemon did not become ready")
	}
	client := daemon.NewClient("http://127.0.0.1:" + strconv.Itoa(ready.Port))
	client.CSRFToken = ready.Token
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client.HTTP.Transport = transport
	client.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	trajectory, err := session.Fetch(ctx, client, p.copySession)
	if err != nil {
		return nil, err
	}
	// WriteVerified checks this attestation against the live SQLite source
	// immediately before replacing the sidecar, or against SnapshotPath when a
	// deferred verification's source was archived mid-poll. The copy is never a
	// write target.
	trajectory.SourcePath = p.source.PBPath
	trajectory.SnapshotPath = p.copySession.PBPath
	trajectory.SnapshotFallback = p.snapshotForArchivedSource
	trajectory.SnapshotRecheck = p.recheckArchivedSource
	return trajectory, nil
}

func (p *preparedCopy) snapshotForArchivedSource(ctx context.Context) (*completeness.Snapshot, error) {
	if p == nil || p.dir == "" {
		return nil, errors.New("isolated snapshot no longer open")
	}
	if p.origFile == nil {
		return completeness.ReadSyncSnapshot(ctx, p.copySession.PBPath)
	}
	state, err := p.archivedState()
	if err != nil {
		return nil, err
	}
	defer state.close()
	snapshot, err := p.readArchivedSource(ctx, state)
	if err != nil {
		return nil, err
	}
	if archivedReadHook != nil {
		archivedReadHook()
	}
	after, err := p.archivedState()
	if err != nil {
		return nil, err
	}
	if err := p.sameSinceRead(ctx, state, after, snapshot); err != nil {
		after.close()
		return nil, err
	}
	if p.checked != nil {
		p.checked.close()
	}
	p.checked = after
	return snapshot, nil
}

// sameSinceRead fails unless after shows what was read as snapshot from before.
// The one move it allows is that of the log, from the original path to a place
// beside the archived database where no log was. A moved log keeps its file,
// size and time, and is read again so that its contents are compared too.
func (p *preparedCopy) sameSinceRead(ctx context.Context, before, after *archivedState, snapshot *completeness.Snapshot) error {
	changed := errors.New("persisted source changed while its archive was read")
	if after.unchangedSince(before) {
		return nil
	}
	if before.moved != nil || !after.logFollowedSince(before) {
		return changed
	}
	again, err := p.readArchivedSource(ctx, after)
	if err != nil {
		return err
	}
	if again.Profile != snapshot.Profile || again.Digest != snapshot.Digest {
		return changed
	}
	return nil
}

// recheckArchivedSource looks at the archive again just before the transcript
// is published. It looks twice because one look takes the logs before the
// database: a reply that reaches a new log after that log was looked for leaves
// the database as it was, and only another look for the log finds it.
//
// SQLite writers are not locked out, so a reply committed after the last look
// for a log, and before the sidecar is linked into place, is still missed. That
// leaves a few system calls, not the time to check, encode and sync.
//
// Another filesystem may keep times too coarsely to show a write that came right
// after the copy. Without a write-ahead log, the database header shows it. With
// one it need not: a reply can be moved from a new log to the database, and the
// log deleted, between the two looks. So the bytes of a copy are compared between
// them. Such a reply is missed only if all of that happens once its page has been
// compared, before the second look, and within one step of the file time.
func (p *preparedCopy) recheckArchivedSource() error {
	if p == nil || p.checked == nil {
		return errors.New("archived source was not checked")
	}
	for look := range 2 {
		if look == 1 && p.checked.copied != nil {
			if err := p.matchArchivedCopy(context.Background(), p.checked); err != nil {
				return err
			}
		}
		now, err := p.archivedState()
		if err != nil {
			return err
		}
		same := now.unchangedSince(p.checked) || now.logFollowedSince(p.checked)
		now.close()
		if !same {
			return errors.New("persisted source changed after its archive was read")
		}
	}
	return nil
}

// matchArchivedCopy fails, and says which proof is missing, unless the other
// file in archive/ is an exact copy of what was backed up.
func (p *preparedCopy) matchArchivedCopy(ctx context.Context, state *archivedState) error {
	var err error
	if p.evidence == nil {
		err = fmt.Errorf("no record of the backed-up bytes: %w", p.noEvidence)
	} else {
		err = p.evidence.matchesCopy(ctx, state)
	}
	if err != nil {
		return fmt.Errorf("archive holds a different file, not proven to be a copy of the one backed up: %w", err)
	}
	return nil
}

func (p *preparedCopy) readArchivedSource(ctx context.Context, state *archivedState) (*completeness.Snapshot, error) {
	usesWAL := isWALHeader(p.origHdr) || isWALHeader(state.header) || state.left != nil || state.moved != nil || state.captured != nil
	if usesWAL && !state.located {
		return nil, errors.New("persisted WAL source is not in archive")
	}
	if state.copied != nil {
		if err := p.matchArchivedCopy(ctx, state); err != nil {
			return nil, err
		}
		return p.evidence.snapshot, nil
	}
	if same, err := p.evidence.matches(ctx, state); err != nil {
		return nil, fmt.Errorf("compare archived source with its backup: %w", err)
	} else if same {
		return p.evidence.snapshot, nil
	}
	if usesWAL {
		return p.readArchivedWAL(ctx, state)
	}
	// The source inode changed before/during archive (for example, a new turn
	// written and closed). Re-read the open inode so stale backups fail
	// attestation rather than exporting an incomplete archived transcript.
	snapshot, err := p.readPrivately(ctx, &state.main, nil)
	if err != nil {
		return nil, fmt.Errorf("read modified source inode: %w", err)
	}
	return snapshot, nil
}

func backupConversation(ctx context.Context, source, destination string) error {
	absolute, err := storepath.Abs(source)
	if err != nil {
		return err
	}
	uri := completeness.SQLiteSourceURI(absolute)
	uri.RawQuery = "mode=ro&_pragma=busy_timeout%28250%29"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	// VACUUM INTO takes a consistent snapshot including committed WAL pages,
	// without copying the writer's locks, journal or shared memory.
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", destination)
	return err
}
