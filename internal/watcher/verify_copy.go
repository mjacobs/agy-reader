package watcher

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	origHdrLen  int
	origWAL     *os.File
	walInfo     os.FileInfo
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
	n, hdrErr := origFile.ReadAt(p.origHdr[:], 0)
	if hdrErr != nil && !errors.Is(hdrErr, io.EOF) {
		p.close()
		return nil, hdrErr
	}
	p.origHdrLen = n
	if origWAL, walErr := os.Open(source.PBPath + "-wal"); walErr == nil {
		if walInfo, statErr := origWAL.Stat(); statErr == nil {
			p.origWAL = origWAL
			p.walInfo = walInfo
		} else {
			_ = origWAL.Close()
		}
	}

	dir, err := os.MkdirTemp(config.Directory, "agy-reader-verify-")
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
	if err := backupConversation(ctx, source.PBPath, copySession.PBPath); err != nil {
		p.close()
		return nil, fmt.Errorf("back up conversation: %w", err)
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
	return trajectory, nil
}

func (p *preparedCopy) snapshotForArchivedSource(ctx context.Context) (*completeness.Snapshot, error) {
	if p == nil || p.dir == "" {
		return nil, errors.New("isolated snapshot no longer open")
	}
	if p.origFile == nil {
		return completeness.ReadSyncSnapshot(ctx, p.copySession.PBPath)
	}
	walPath := p.source.PBPath + "-wal"
	walInfo, walErr := os.Lstat(walPath)
	if walErr == nil {
		if p.origWAL == nil || walInfo.Size() != p.walInfo.Size() || !walInfo.ModTime().Equal(p.walInfo.ModTime()) {
			return nil, errors.New("persisted source WAL changed before archive")
		}
	} else if !errors.Is(walErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat source WAL: %w", walErr)
	}
	if p.origWAL != nil {
		curWAL, walStatErr := p.origWAL.Stat()
		if walStatErr != nil || curWAL.Size() != p.walInfo.Size() || !curWAL.ModTime().Equal(p.walInfo.ModTime()) {
			return nil, errors.New("persisted source WAL changed before archive")
		}
	} else if p.origHdrLen >= 20 && p.origHdr[18] == 2 && p.origHdr[19] == 2 {
		return nil, errors.New("persisted WAL source archived without captured WAL")
	}
	curInfo, err := p.origFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat open source: %w", err)
	}
	var curHdr [100]byte
	n, hdrErr := p.origFile.ReadAt(curHdr[:], 0)
	if hdrErr != nil && !errors.Is(hdrErr, io.EOF) {
		return nil, fmt.Errorf("read open source header: %w", hdrErr)
	}
	unchanged := curInfo.Size() == p.origInfo.Size() &&
		curInfo.ModTime().Equal(p.origInfo.ModTime()) &&
		n == p.origHdrLen && curHdr == p.origHdr
	if unchanged {
		return completeness.ReadSyncSnapshot(ctx, p.copySession.PBPath)
	}
	if n >= 20 && curHdr[18] == 2 && curHdr[19] == 2 {
		return nil, errors.New("persisted WAL source changed before archive")
	}
	// The source inode changed before/during archive (for example, a new turn
	// written and closed). Re-read the open inode so stale backups fail
	// attestation rather than exporting an incomplete archived transcript.
	recheckPath, err := copyOpenFile(p.origFile, curInfo, p.dir)
	if err != nil {
		return nil, fmt.Errorf("copy modified source inode: %w", err)
	}
	return completeness.ReadSyncSnapshot(ctx, recheckPath)
}

func copyOpenFile(src *os.File, info os.FileInfo, dir string) (string, error) {
	f, err := os.CreateTemp(dir, "recheck-*.db")
	if err != nil {
		return "", err
	}
	path := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(path)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if _, err := io.Copy(f, io.NewSectionReader(src, 0, info.Size())); err != nil {
		cleanup()
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	after, err := src.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		_ = os.Remove(path)
		return "", errors.New("source changed while copying")
	}
	return path, nil
}

func backupConversation(ctx context.Context, source, destination string) error {
	absolute, err := storepath.Abs(source)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro&_pragma=busy_timeout%28250%29"}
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
