// Package discovery enumerates Antigravity session files on disk and locates
// the language-server daemon serving them. It covers the surfaces that share
// one on-disk format: the Antigravity CLI (`agy`, ~/.gemini/antigravity-cli),
// the Antigravity IDE (~/.gemini/antigravity), and T3 Code's Antigravity ACP
// provider (~/.t3/userdata/providers/antigravity/<hash>/antigravity-acp),
// which runs the CLI's language server as `antigravity acp`.
//
// A root is classified by the directory its path opens (DetectSurface), so a
// T3 Code store moved into the IDE directory, with a link left at its old
// path, is treated as the IDE store (agy-reader#95cz).
package discovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

// DefaultRootSubpath is the user-relative location of the CLI session tree.
const DefaultRootSubpath = ".gemini/antigravity-cli"

// acpProvidersSubpath is the user-relative directory where T3 Code's
// Antigravity ACP provider creates per-instance subdirectories, each holding
// the app data directory T3 Code passes as --app-data-dir.
var acpProvidersSubpath = filepath.Join(".t3", "userdata", "providers", "antigravity")

// Subdirs that hold session files inside the root.
var subdirs = []string{"conversations", "implicit"}

// Session describes one discovered .pb or .db session file.
type Session struct {
	// CascadeID is the bare UUID (filename minus suffix).
	CascadeID string
	// InternalCascadeID is the cascade_id recorded inside the session file,
	// when known and distinct from CascadeID.
	InternalCascadeID string
	// PBPath is the absolute path to the session file (.db or legacy .pb).
	PBPath string
	// SidecarPath is where the trajectory sidecar lives (or would live)
	// — same dir, suffix replaced with .trajectory.json.
	SidecarPath string
	// Bucket is "conversations" or "implicit".
	Bucket string
	// ModTime is the .pb or .db file's last-modified time.
	ModTime time.Time
}

// homeDir returns the user's home directory, spelled so that a store path can be
// joined to it: HOME may be relative or hold a ".." after a link.
func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return storepath.Resolve(home), nil
}

// Root returns the configured root directory for CLI sessions. Honors
// ANTIGRAVITY_CLI_ROOT if set, otherwise ~/.gemini/antigravity-cli.
func Root() (string, error) {
	if v := os.Getenv("ANTIGRAVITY_CLI_ROOT"); v != "" {
		return storepath.Resolve(v), nil
	}
	home, err := homeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home: %w", err)
	}
	return filepath.Join(home, DefaultRootSubpath), nil
}

// DefaultRoots returns the session roots a bare invocation (no --root)
// operates on. ANTIGRAVITY_CLI_ROOT, when set, wins as the single root —
// explicit configuration never grows extra stores, so existing scripts keep
// their exact behavior. Otherwise each of the known store locations that
// exists on disk is included, CLI first: ~/.gemini/antigravity-cli (the agy
// CLI), ~/.gemini/antigravity (Antigravity 2.0), then each T3 Code ACP root
// under ~/.t3/userdata/providers/antigravity in path order. Nothing else under
// ~/.gemini is ever scanned — that directory is Gemini CLI's config home,
// and the empty antigravity-ide/ dir some installs leave there is a known
// red herring. With neither store on disk the CLI default is returned alone.
func DefaultRoots() ([]string, error) {
	if v := os.Getenv("ANTIGRAVITY_CLI_ROOT"); v != "" {
		return []string{storepath.Resolve(v)}, nil
	}
	return DefaultStoreRoots()
}

// DefaultStoreRoots is DefaultRoots without the ANTIGRAVITY_CLI_ROOT
// override: the roots a bare invocation with no env pin would operate on.
// Use it to reason about some OTHER process's bare invocation (e.g. doctor
// attributing a running `--watch`), where honoring this process's env pin
// would give the wrong answer.
func DefaultStoreRoots() ([]string, error) {
	home, err := homeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home: %w", err)
	}
	return DefaultStoreRootsUnder(home), nil
}

// readProvidersDir lists the ACP providers directory. A variable so tests can
// inject a read that fails partway through.
var readProvidersDir = os.ReadDir

// acpStoreRootsUnder lists the T3 Code store candidates under home. problem is
// "dir: error" when the providers directory exists but could not be listed in
// full, so the stores in it may be missing from roots; it is empty otherwise.
func acpStoreRootsUnder(home string) (roots []string, problem string) {
	dir := filepath.Join(home, acpProvidersSubpath)
	// os.ReadDir returns the entries it read before an error along with the
	// error. A read that fails partway still names instances that exist, and
	// DefaultStoreRootsUnder stats each candidate, so keep what was listed. A
	// read that fails at once lists nothing.
	entries, err := readProvidersDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		problem = fmt.Sprintf("%s: %v", dir, err)
	}
	roots = make([]string, 0, len(entries))
	for _, entry := range entries {
		// os.ReadDir returns entries sorted by name and leaves directory/symlink
		// checks to os.Stat in DefaultStoreRootsUnder.
		roots = append(roots, filepath.Join(dir, entry.Name(), "antigravity-acp"))
	}
	return roots, problem
}

// DefaultStoreRootsUnder computes the default store roots under an explicit
// home directory — for reasoning about a process whose home is not this
// process's (e.g. doctor attributing another user context's watcher).
func DefaultStoreRootsUnder(home string) []string {
	roots, _ := DefaultStoreRootsAndProblemsUnder(home)
	return roots
}

// DefaultStoreRootsAndProblems is DefaultStoreRoots plus the default store
// locations that exist but could not be searched for stores, each as
// "path: error". Today that is T3 Code's providers directory: when it cannot
// be listed, the stores inside it are missing from roots, and a caller should
// say so. Both come from one read of each location, so they always agree.
func DefaultStoreRootsAndProblems() (roots, problems []string, err error) {
	home, err := homeDir()
	if err != nil {
		return nil, nil, fmt.Errorf("resolve home: %w", err)
	}
	roots, problems = DefaultStoreRootsAndProblemsUnder(home)
	return roots, problems, nil
}

// DefaultStoreRootsAndProblemsUnder is DefaultStoreRootsAndProblems for an
// explicit home.
func DefaultStoreRootsAndProblemsUnder(home string) (roots, problems []string) {
	// A relative home may be another process's, which starts it in a directory of
	// its own. homeDir has already resolved this process's.
	given := home
	if filepath.IsAbs(home) {
		home = storepath.Resolve(home)
	}
	acpRoots, problem := acpStoreRootsUnder(home)
	if problem != "" {
		problems = []string{problem}
	}
	// A home that Linux refuses for its links or its length resolves to a path
	// that only looks missing, so no store would be found and none reported. Say
	// why, so a caller does not read the empty result as a store with no activity.
	if limit := storepath.LimitError(home); limit != nil {
		var pe *os.PathError
		if errors.As(limit, &pe) {
			problems = append(problems, fmt.Sprintf("%s: %v", given, pe.Err))
		}
	}
	cli := filepath.Join(home, DefaultRootSubpath)
	roots = []string{}
	foundExisting := false
	candidates := []string{cli, filepath.Join(home, DefaultIDERootSubpath)}
	candidates = append(candidates, acpRoots...)
	for _, root := range candidates {
		info, err := os.Stat(root)
		if err == nil {
			if info.IsDir() {
				roots = append(roots, root)
				if storeReadable(root) {
					foundExisting = true
				}
			}
			continue
		}
		// Keep candidates that failed for reasons other than absence or a
		// non-directory path component (such as EACCES on a mode-000 ACP
		// instance directory) so default-root callers can warn and skip
		// instead of silently omitting the store.
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			roots = append(roots, root)
		}
	}
	if !foundExisting && !slices.Contains(roots, cli) {
		roots = append([]string{cli}, roots...)
	}
	return roots, problems
}

// storeReadable reports whether root and its conversations/ directory, when
// present, can be listed and searched. A store whose top level opens but whose
// conversations/ cannot be listed (no permission, or a file in its place)
// cannot stand in for the default CLI root.
func storeReadable(root string) bool {
	for _, dir := range []string{root, filepath.Join(root, "conversations")} {
		f, err := os.Open(dir)
		if err != nil {
			if dir != root && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false
		}
		_, err = f.Readdirnames(1)
		_ = f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return false
		}
		// Listing needs read permission; reaching entries needs search
		// permission, which resolving "dir/." checks even when dir is empty.
		// (filepath.Join would clean the "." away.)
		if _, err := os.Lstat(dir + string(filepath.Separator) + "."); err != nil {
			return false
		}
	}
	return true
}

// ListSessions walks the conversations/ and implicit/ subdirs under root
// and returns one Session per conversation, sorted by ModTime descending.
//
// A conversation is normally one .pb or one .db file. agy 1.2.17 leaves both
// for a forked conversation: <id>.pb written when the fork is created and
// <id>.db once the fork continues. Such an id is listed once, with the .db as
// its source, because the .db holds the later, complete history (see
// agy-reader#3g5w). The .pb is not read.
//
// Missing subdirs are silently skipped; a missing root returns an empty list
// without error. An entry that exists but cannot be read (a symlink loop, or a
// link into a folder that cannot be searched) is left out of the list and
// returned in a PartialListError beside the sessions that could be read. A
// folder that cannot be listed is reported alongside the other folder's sessions.
func ListSessions(root string) ([]Session, error) {
	return listSessions(root, subdirs, true, "")
}

// ListConversationSessions returns sessions the daemon can currently load via
// LoadTrajectory. The RPC accepts only a cascade ID and resolves it under
// conversations/, so implicit/ entries are visible to ListSessions but not
// syncable here.
func ListConversationSessions(root string) ([]Session, error) {
	return listSessions(root, []string{"conversations"}, true, "")
}

// ListConversationFiles lists the same conversations without opening databases
// to fill InternalCascadeID. Watch mode gets the persisted ID from the source
// snapshot when it verifies and fetches a conversation.
func ListConversationFiles(root string) ([]Session, error) {
	return listSessions(root, []string{"conversations"}, false, "")
}

// UnreadableEntry names a conversation entry that could not be read or a
// session folder that could not be listed in a multi-folder listing.
type UnreadableEntry struct {
	// ID is the entry's filename minus its .pb or .db suffix: the conversation
	// the entry may be a source of. A folder has no ID.
	ID string
	// Path is the entry's path under the store.
	Path string
	// Err is why the entry could not be read.
	Err error
	// IsShadowed marks an unreadable .pb whose conversation has a readable .db
	// in the same folder. The .db wins (see ListSessions), so the .pb is never
	// read and cannot be the source of anything.
	IsShadowed bool
	// DatabaseOpenFailed means the entry was statted as a file, but opening
	// the .db to read its stored ID failed. Its source type is known.
	DatabaseOpenFailed bool
}

func (u UnreadableEntry) Error() string { return fmt.Sprintf("read %s: %v", u.Path, u.Err) }

func (u UnreadableEntry) Unwrap() error { return u.Err }

// PartialListError reports entries or folders that could not be read. Callers
// use the readable sessions returned beside it and report this error. See
// Shadowed, MayBeSourceOf and ListProblem for the paths that affect each caller.
type PartialListError struct {
	Entries  []UnreadableEntry
	readable []Session
}

func (e *PartialListError) Error() string {
	const shown = 3
	var parts []string
	for i, entry := range e.Entries {
		if i == shown {
			parts = append(parts, fmt.Sprintf("and %d more unreadable entries", len(e.Entries)-shown))
			break
		}
		parts = append(parts, entry.Error())
	}
	return strings.Join(parts, "; ")
}

func (e *PartialListError) Unwrap() []error {
	errs := make([]error, len(e.Entries))
	for i, entry := range e.Entries {
		errs[i] = entry
	}
	return errs
}

// Shadowed returns the entries a readable .db makes harmless, which are
// reported by name but change no result.
func (e *PartialListError) Shadowed() []UnreadableEntry {
	var out []UnreadableEntry
	for _, entry := range e.Entries {
		if entry.IsShadowed {
			out = append(out, entry)
		}
	}
	return out
}

// Blocking returns the paths that can affect a listing: unreadable folders
// and conversation entries that a readable database does not shadow.
func (e *PartialListError) Blocking() []UnreadableEntry {
	var out []UnreadableEntry
	for _, entry := range e.Entries {
		if !entry.IsShadowed {
			out = append(out, entry)
		}
	}
	return out
}

// MayBeSourceOf returns unreadable entries that could supply id. Without a
// readable exact filename, keep the case-insensitive guard before daemon lookup.
// A readable exact filename takes precedence over differently spelled entries.
func (e *PartialListError) MayBeSourceOf(id string) []UnreadableEntry {
	var out []UnreadableEntry
	for _, entry := range e.Blocking() {
		if entry.ID == "" || !strings.EqualFold(entry.ID, id) {
			continue
		}
		if entry.ID != id && hasDistinctSource(id, e.readable, entry) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func hasDistinctSource(id string, sessions []Session, entry UnreadableEntry) bool {
	for _, s := range sessions {
		if s.CascadeID != id || filepath.Dir(s.PBPath) != filepath.Dir(entry.Path) {
			continue
		}
		// A readable .db wins over a .pb. Two listed entries with the same
		// extension and different spellings are distinct directory entries.
		if strings.HasSuffix(s.PBPath, ".db") || strings.HasSuffix(entry.Path, ".pb") {
			return true
		}
		// Could the differently spelled database still win over this .pb?
		// Lstat checks the directory entry even when its link target is broken.
		_, err := os.Lstat(strings.TrimSuffix(s.PBPath, ".pb") + ".db")
		return errors.Is(err, fs.ErrNotExist)
	}
	return false
}

// IsPartialList reports whether err is only a PartialListError, that is,
// whether the sessions returned with it are a usable listing.
func IsPartialList(err error) bool {
	return AsPartialList(err) != nil
}

// AsPartialList returns the PartialListError in err, or nil if there is none.
func AsPartialList(err error) *PartialListError {
	var p *PartialListError
	if errors.As(err, &p) {
		return p
	}
	return nil
}

// ListProblem is err without what a listing can ignore. An unreadable entry
// that a readable .db shadows changes no listed conversation, so a listing
// whose only problem is such entries returns nil. A listing that failed for
// any other reason, or has an entry that may be the source of a conversation,
// returns that failure, naming only the entries that matter.
func ListProblem(err error) error {
	if err == nil {
		return nil
	}
	p := AsPartialList(err)
	if p == nil {
		return err
	}
	blocking := p.Blocking()
	if len(blocking) == 0 {
		return nil
	}
	if len(blocking) == len(p.Entries) {
		return err
	}
	return &PartialListError{Entries: blocking, readable: p.readable}
}

func listSessions(root string, buckets []string, readInternalID bool, matchID string) ([]Session, error) {
	if _, err := os.Stat(root); err != nil {
		if limit := storepath.LimitError(root); limit != nil {
			err = limit
		}
		if errors.Is(err, fs.ErrNotExist) {
			return []Session{}, nil
		}
		return nil, fmt.Errorf("stat root: %w", err)
	}

	out := []Session{}
	var unreadable []UnreadableEntry
	for _, sub := range buckets {
		dir := filepath.Join(root, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if len(buckets) == 1 {
				return nil, fmt.Errorf("read %s: %w", dir, err)
			}
			unreadable = append(unreadable, UnreadableEntry{Path: dir, Err: err})
		}
		// One source per id within a bucket: a .db shadows a .pb of the same
		// id whatever order the directory lists them in.
		byID := map[string]int{}
		firstBad := len(unreadable)
		for _, e := range entries {
			name := e.Name()
			var suffix string
			if strings.HasSuffix(name, ".pb") {
				suffix = ".pb"
			} else if strings.HasSuffix(name, ".db") {
				suffix = ".db"
			}
			if e.IsDir() || suffix == "" {
				continue
			}
			id := strings.TrimSuffix(name, suffix)
			if matchID != "" && !strings.EqualFold(id, matchID) {
				continue
			}
			// An entry that vanished since the listing (or a dangling symlink) is
			// skipped. Any other failure, such as a folder that lists names but
			// cannot be searched, means the store cannot be read: fail the root
			// rather than report it empty.
			info, err := e.Info()
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				unreadable = append(unreadable, UnreadableEntry{ID: id, Path: filepath.Join(dir, name), Err: err})
				continue
			}
			fullPath := filepath.Join(dir, name)
			targetInfo, statErr := os.Stat(fullPath)
			if statErr != nil {
				if errors.Is(statErr, fs.ErrNotExist) {
					continue
				}
				unreadable = append(unreadable, UnreadableEntry{ID: id, Path: fullPath, Err: statErr})
				continue
			}
			if targetInfo.IsDir() {
				continue
			}
			mtime := info.ModTime()
			var internalID string
			if suffix == ".db" {
				// SQLite in WAL mode writes updates to the -wal sidecar file first,
				// which may have a newer modification time than the main .db file
				// before checkpointing. An empty WAL means everything has been
				// checkpointed — its mtime then only reflects the daemon opening
				// the file, so only honor it when it has content.
				if walInfo, err := os.Stat(fullPath + "-wal"); err == nil {
					if walInfo.Size() > 0 && walInfo.ModTime().After(mtime) {
						mtime = walInfo.ModTime()
					}
				}
				// Also check rollback journal just in case
				if journalInfo, err := os.Stat(fullPath + "-journal"); err == nil {
					if journalInfo.Size() > 0 && journalInfo.ModTime().After(mtime) {
						mtime = journalInfo.ModTime()
					}
				}
				if readInternalID {
					idFromDB, err := ReadSQLiteCascadeID(fullPath)
					if err != nil {
						if !errors.Is(err, fs.ErrNotExist) {
							unreadable = append(unreadable, UnreadableEntry{ID: id, Path: fullPath, Err: err, DatabaseOpenFailed: true})
						}
						continue
					}
					if idFromDB != id {
						internalID = idFromDB
					}
				}
			}
			session := Session{
				CascadeID:         id,
				InternalCascadeID: internalID,
				PBPath:            fullPath,
				SidecarPath:       filepath.Join(dir, id+".trajectory.json"),
				Bucket:            sub,
				ModTime:           mtime,
			}
			if i, ok := byID[id]; ok {
				if suffix == ".db" {
					out[i] = session
				}
				continue
			}
			byID[id] = len(out)
			out = append(out, session)
		}
		// An unreadable .pb beside a readable .db of the same id is never read:
		// the .db wins. An unreadable .db beside a readable .pb is not harmless,
		// since the .pb would have been the source only if the .db were absent.
		for i := firstBad; i < len(unreadable); i++ {
			if !strings.HasSuffix(unreadable[i].Path, ".pb") {
				continue
			}
			if j, ok := byID[unreadable[i].ID]; ok && strings.HasSuffix(out[j].PBPath, ".db") {
				unreadable[i].IsShadowed = true
			}
		}
	}
	slices.SortFunc(out, func(a, b Session) int {
		return b.ModTime.Compare(a.ModTime)
	})
	if len(unreadable) > 0 {
		return out, &PartialListError{Entries: unreadable, readable: out}
	}
	return out, nil
}

// FindByID returns the Session whose CascadeID matches id, searching both
// subdirs under root. Returns ok=false if no such session exists.
//
// A filename id is authoritative, so every session is checked for an exact
// CascadeID match before any internal id is considered. Checking both in one
// newest-first pass let an imported database that happens to carry another
// session's internal cascade_id answer for a filename id that names a
// different transcript.
//
// An entry that could not be read is no obstacle to finding any other
// conversation. When one may be the source of id (it has id's filename stem and
// no readable .db shadows it), the lookup fails and names it instead of
// returning an older copy or reporting id absent.
func FindByID(root, id string) (Session, bool, error) {
	id = strings.TrimSuffix(id, ".pb")
	id = strings.TrimSuffix(id, ".db")
	// Most lookups name a file in conversations/, so look for that name before
	// opening any other database. Anything else, errors included, takes the full
	// lookup below.
	if id != "" {
		if matches, err := listSessions(root, []string{"conversations"}, true, id); err == nil {
			for _, s := range matches {
				if s.CascadeID == id {
					return s, true, nil
				}
			}
		}
	}
	// Check conversations/ before implicit/ so a readable conversations/<id>
	// match succeeds even if implicit/ is unreadable.
	convSessions, err := listSessions(root, []string{"conversations"}, true, "")
	if err != nil && !IsPartialList(err) {
		return Session{}, false, err
	}
	// An entry that cannot be read does not matter to the other conversations,
	// but it may be the source of this one, even beside a readable copy: an
	// unreadable .db would have won over a readable .pb of the same id. Say so
	// rather than report the conversation absent or answer from the older copy.
	if sourceErr := unreadableSourceError(id, err); sourceErr != nil {
		return Session{}, false, sourceErr
	}
	for _, s := range convSessions {
		if s.CascadeID == id {
			return s, true, nil
		}
	}
	impSessions, impErr := listSessions(root, []string{"implicit"}, true, "")
	if impErr != nil && !IsPartialList(impErr) {
		for _, s := range convSessions {
			if s.InternalCascadeID != "" && s.InternalCascadeID == id {
				return s, true, nil
			}
		}
		return Session{}, false, impErr
	}
	if sourceErr := unreadableSourceError(id, impErr); sourceErr != nil {
		return Session{}, false, sourceErr
	}
	for _, s := range impSessions {
		if s.CascadeID == id {
			return s, true, nil
		}
	}
	combined := make([]Session, 0, len(convSessions)+len(impSessions))
	combined = append(combined, convSessions...)
	combined = append(combined, impSessions...)
	slices.SortFunc(combined, func(a, b Session) int {
		return b.ModTime.Compare(a.ModTime)
	})
	for _, s := range combined {
		if s.InternalCascadeID != "" && s.InternalCascadeID == id {
			return s, true, nil
		}
	}
	return Session{}, false, nil
}

// UnreadableSourceError is the error of a lookup of ID that found no readable
// source while entries that may be one could not be read: each such entry has
// ID's filename stem and no readable .db shadows it. The caller cannot check
// any copy of the conversation against its source, so it must not answer from
// a daemon either; stores that cannot be listed at all are not this error.
type UnreadableSourceError struct {
	ID      string
	Entries []UnreadableEntry
}

func (e *UnreadableSourceError) Error() string {
	return fmt.Sprintf("conversation %s: its source could not be read: %s", e.ID, (&PartialListError{Entries: e.Entries}).Error())
}

func (e *UnreadableSourceError) Unwrap() []error {
	return (&PartialListError{Entries: e.Entries}).Unwrap()
}

// unreadableSourceError is the error for a lookup of id, when a listing error
// shows an entry that may be its source: it names each such entry. It is nil
// when err shows none.
func unreadableSourceError(id string, err error) error {
	p := AsPartialList(err)
	if p == nil {
		return nil
	}
	entries := p.MayBeSourceOf(id)
	if len(entries) == 0 {
		return nil
	}
	return &UnreadableSourceError{ID: id, Entries: entries}
}

// ExactMatchesByID returns every session under root whose filename id is
// exactly id, newest first. A tie keeps conversations/ ahead of implicit/.
//
// FindByID prefers conversations/ because a daemon resolves an id there, so a
// daemon can verify only that copy. When no daemon can verify any copy, the
// offline sidecar fallback uses this list instead, so a newer implicit/ copy
// restored into the same store is not hidden by an older conversations/ one.
// A conversations/ match is still returned when implicit/ cannot be listed.
// Only filenames are compared, so no source is opened; callers read a copy's
// stored id when they need it.
func ExactMatchesByID(root, id string) ([]Session, error) {
	id = strings.TrimSuffix(id, ".pb")
	id = strings.TrimSuffix(id, ".db")
	var out []Session
	for _, bucket := range []string{"conversations", "implicit"} {
		sessions, err := listSessions(root, []string{bucket}, false, id)
		if err != nil && !IsPartialList(err) {
			if len(out) > 0 {
				break
			}
			return nil, err
		}
		for _, s := range sessions {
			if s.CascadeID == id {
				out = append(out, s)
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Session) int {
		return b.ModTime.Compare(a.ModTime)
	})
	return out, nil
}

// Connection is a daemon endpoint together with the credential found for it.
// Token is empty when the daemon needs none or none could be discovered.
type Connection struct {
	BaseURL string
	Token   string
	// Shared marks the store's confirmed shared CLI server, as found when
	// the connection was discovered.
	Shared bool
	// Process is set when a running process named the address, so that it can be
	// identified again even if that process has ended since (agy-reader#dvxm).
	Process bool
}

// DiscoverConnection finds the daemon serving root and the token that
// authenticates it in a single scan. CLI credentials live in short-lived tool
// processes, so a second scan can miss a process that has just exited: that
// would keep the endpoint and silently lose its valid token, leaving one-shot
// commands unauthenticated and watchers blocked until another tool appears.
// Callers that already hold an endpoint use DiscoverCSRFTokenForURL instead.
func DiscoverConnection(root string) (Connection, error) {
	return DiscoverConnectionContext(context.Background(), root)
}

// DiscoverConnectionContext is DiscoverConnection bound to ctx for daemon
// identification probes.
func DiscoverConnectionContext(ctx context.Context, root string) (Connection, error) {
	return discoverConnection(ctx, root, func(ctx context.Context, _, base string) error {
		return daemon.IdentifyDaemon(ctx, base)
	})
}

// identifyACP asks the service at base, the address in a T3 Code server log,
// whether it is the daemon.
type identifyACP func(ctx context.Context, log, base string) error

func discoverConnection(ctx context.Context, root string, identify identifyACP) (Connection, error) {
	if DetectSurface(root) == SurfaceIDE {
		logsDir, err := IDELogsDir()
		if err != nil {
			return Connection{}, err
		}
		return discoverIDEConnection(root, logsDir)
	}
	// A running shared CLI server owns the conversations of every session
	// attached to it and can load any other conversation in the store, so
	// it comes first. Sessions started apart from it remain recovery
	// candidates (ConnectionsContext).
	shared, ok, sharedErr := SharedServerConnection(root)
	if ok {
		if v := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN")); v != "" {
			shared.Token = v
		}
		return shared, nil
	}
	conn, err := discoverCLIConnection(ctx, root, identify)
	if err != nil && sharedErr != nil {
		return Connection{}, fmt.Errorf("%w (published shared CLI server not used: %v)", err, sharedErr)
	}
	return conn, err
}

func discoverCLIConnection(ctx context.Context, root string, identify identifyACP) (Connection, error) {
	if base, token := discoverCLIEndpoint(root, ""); base != "" {
		if v := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN")); v != "" {
			token = v
		}
		return Connection{BaseURL: base, Token: token, Process: true}, nil
	}
	base, err := daemonURLFromLog(filepath.Join(root, "cli.log"))
	if err != nil {
		if !fileExists(filepath.Join(root, "cli.log")) {
			log, logErr := newestACPServerLog(root)
			if logErr != nil {
				return Connection{}, logErr
			}
			if log != "" {
				base, err = daemonURLFromACPLog(ctx, log, identify)
			}
		}
		if err != nil {
			return Connection{}, err
		}
	}
	token, shared := DiscoverCredentialForURL(root, base)
	return Connection{BaseURL: base, Token: token, Shared: shared}, nil
}

// newestACPServerLog selects the latest server start by log modification
// time, using the later name to break ties.
func newestACPServerLog(root string) (string, error) {
	dir := filepath.Join(root, "log")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%w: list %s: %v", ErrUnverifiedACPDaemon, dir, err)
	}
	var newest string
	var mod time.Time
	for _, e := range entries {
		path := filepath.Join(root, "log", e.Name())
		if e.IsDir() || !isACPServerLog(root, path) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			// Its timestamp is unknown, so selecting another log could
			// authorize an older port.
			return "", fmt.Errorf("%w: stat %s: %v", ErrUnverifiedACPDaemon, path, err)
		}
		// ReadDir orders entries by name, so an equal timestamp wins.
		if newest == "" || !info.ModTime().Before(mod) {
			newest, mod = path, info.ModTime()
		}
	}
	return newest, nil
}

// UsesACPLog reports whether the daemon of root is looked up in T3 Code's
// log/acp-server-*.log files, whose port another program can take over once the
// server has ended.
func UsesACPLog(root string) bool {
	if DetectSurface(root) == SurfaceIDE || fileExists(filepath.Join(root, "cli.log")) {
		return false
	}
	log, err := newestACPServerLog(root)
	return err != nil || log != ""
}

// OwnsEndpoint reports whether a process that discovery accepts as a daemon of
// root listens at baseURL now. Where processes cannot be inspected it is false.
func OwnsEndpoint(root, baseURL string) bool {
	if base, _ := discoverCLIEndpoint(root, baseURL); base != "" {
		return true
	}
	shared, ok, _ := SharedServerConnection(root)
	return ok && SameNumericEndpoint(baseURL, shared.BaseURL)
}

// isACPServerLog reports whether path is an ACP server log directly in
// root/log.
func isACPServerLog(root, path string) bool {
	name := filepath.Base(path)
	return filepath.Dir(path) == filepath.Join(root, "log") && strings.HasPrefix(name, "acp-server-") && strings.HasSuffix(name, ".log")
}

// ErrUnverifiedACPDaemon means the newest T3 log could not establish the
// identity of the server. Callers must discard any previous log address.
var ErrUnverifiedACPDaemon = errors.New("cannot verify T3 Code daemon")

// DaemonNotRunningError means a log has no HTTP port or its port cannot be reached.
type DaemonNotRunningError struct {
	cause error
}

func (e *DaemonNotRunningError) Error() string { return e.cause.Error() }
func (e *DaemonNotRunningError) Unwrap() error { return e.cause }

func daemonURLFromACPLog(ctx context.Context, log string, identify identifyACP) (string, error) {
	base, err := daemonURLFromLog(log)
	if err != nil {
		return "", fmt.Errorf("%w from %s: %w", ErrUnverifiedACPDaemon, log, err)
	}
	if err := identify(ctx, log, base); errors.Is(err, ErrACPUndecided) {
		return "", fmt.Errorf("%w at %s from %s", ErrACPUndecided, base, log)
	} else if err != nil {
		// An unidentified HTTP service controls its response body. Include
		// the address and source log in the diagnostic, not that body.
		return "", fmt.Errorf("%w at %s from %s: expected a tokenless trajectory listing", ErrUnverifiedACPDaemon, base, log)
	}
	return base, nil
}

// DiscoverDaemonURL attempts to find the HTTP URL of the language server
// serving root. For a CLI root it prefers the live Linux process and falls
// back to cli.log, or, for a T3 Code ACP root without one, to its
// newest log/acp-server-*.log file. For an IDE root it parses the
// IDE's language_server.log under IDELogsDir — the IDE never writes a
// cli.log. Returns the URL (e.g. "http://127.0.0.1:36871") or an error if not
// found or unreachable.
func DiscoverDaemonURL(root string) (string, error) {
	conn, err := DiscoverConnection(root)
	return conn.BaseURL, err
}

// daemonURLFromLog parses a language-server glog file for the most recent
// HTTP port line and dial-verifies that the port is still listening.
func daemonURLFromLog(logPath string) (string, error) {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", filepath.Base(logPath), err)
	}

	if attachedToSharedServer(string(data)) {
		return "", &DaemonNotRunningError{cause: fmt.Errorf("%s belongs to a session attached to the shared CLI server, which could not be found", filepath.Base(logPath))}
	}
	port, ok := parseDaemonPort(string(data))
	if !ok {
		return "", &DaemonNotRunningError{cause: fmt.Errorf("no active HTTP daemon port found in %s", filepath.Base(logPath))}
	}
	return reachableDaemonURL(port)
}

func reachableDaemonURL(port string) (string, error) {
	url := "http://127.0.0.1:" + port
	// Verification check: verify the port is active and responding
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 150*time.Millisecond)
	if err != nil {
		return "", &DaemonNotRunningError{cause: fmt.Errorf("discovered daemon port %s is unreachable: %w", port, err)}
	}
	conn.Close()

	return url, nil
}

// parseDaemonPort scans language-server log output for the newest
// "listening on random port at <port> for HTTP" line and returns that port.
// The server logs a companion "listening on random port at <port> for HTTPS
// (gRPC)" line alongside it; that line also contains " for HTTP" as a
// substring, so the match explicitly rejects the HTTPS variant — the gRPC
// port does not speak the JSON dialect this tool uses.
func parseDaemonPort(data string) (string, bool) {
	port, _ := parseDaemonPortLine(strings.Split(data, "\n"))
	return port, port != ""
}

func parseDaemonPortLine(lines []string) (string, int) {
	const marker = "listening on random port at "
	const suffix = " for HTTP"
	for i := len(lines) - 1; i >= 0; i-- {
		idx := strings.Index(lines[i], marker)
		if idx == -1 {
			continue
		}
		rest := lines[i][idx+len(marker):]
		endIdx := strings.Index(rest, suffix)
		if endIdx == -1 {
			continue
		}
		// " for HTTPS (gRPC)" also matches the suffix; skip it.
		if after := rest[endIdx+len(suffix):]; strings.HasPrefix(after, "S") {
			continue
		}
		if port := strings.TrimSpace(rest[:endIdx]); port != "" {
			return port, i
		}
	}
	return "", -1
}
