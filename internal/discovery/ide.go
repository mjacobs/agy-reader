package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// DefaultIDERootSubpath is the user-relative location of the Antigravity IDE
// session tree. The IDE stores conversations in the same shape as the CLI
// (conversations/<uuid>.db, identical SQLite schema) but is served by its own
// language-server daemon, which logs under IDELogsDir rather than writing a
// cli.log inside the root.
const DefaultIDERootSubpath = ".gemini/antigravity"

// ideStateFile is an IDE-only marker file inside the session root. The CLI
// root writes jetski_state.pbtxt instead, so this file identifies an IDE
// tree even under a nonstandard path.
const ideStateFile = "antigravity_state.pbtxt"

// ideServerLogName is the IDE language server's glog file (port lines) and
// ideMainLogName is the IDE process log that records the exact command the
// language server was spawned with (including --csrf_token). Both live in
// IDELogsDir.
const (
	ideServerLogName = "language_server.log"
	ideMainLogName   = "main.log"
)

// Surface identifies which Antigravity product owns a session root: the CLI
// (`agy`) or the IDE. Both run the same Exafunction language-server daemon
// with the same RPCs, but they publish connection details differently.
type Surface string

const (
	SurfaceCLI Surface = "cli"
	SurfaceIDE Surface = "ide"
)

// DetectSurface reports whether root belongs to the Antigravity CLI or the
// IDE. A cli.log inside the root is authoritative for the CLI — agy writes
// it on every run and the IDE never does — and so are the shared CLI server's
// daemon/cli-server.json and daemon/cli-server.log, which a store used only
// through that server has instead. Otherwise the root is the IDE's
// when it carries the IDE-only antigravity_state.pbtxt marker or is the
// default IDE location. Everything else defaults to the CLI surface,
// preserving the original behavior for custom CLI roots.
func DetectSurface(root string) Surface {
	root = storepath.Resolve(root)
	if fileExists(filepath.Join(root, "cli.log")) || hasSharedServerFiles(root) {
		return SurfaceCLI
	}
	if fileExists(filepath.Join(root, ideStateFile)) {
		return SurfaceIDE
	}
	if ideRoot, err := defaultIDERoot(); err == nil && isDefaultIDELocation(root, ideRoot) {
		return SurfaceIDE
	}
	return SurfaceCLI
}

func defaultIDERoot() (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, DefaultIDERootSubpath), nil
}

// isDefaultIDELocation reports whether root is the default IDE store. Its
// literal spelling is enough. Otherwise root is walked one path element at a
// time, from its absolute spelling, the way the operating system resolves a
// path: each symbolic link is followed where it is met, and a ".." in a link
// target leaves the directory the walk has physically reached, not the one its
// spelling names. storepath.Abs gives both root and the default path their
// absolute spellings: a relative --root and a relative HOME start at the
// physical working directory, whatever $PWD calls it, so the two sides agree
// (agy-reader#8623, option 2).
//
// The walk tracks whether it is inside the store by way of the default IDE
// entry (the "antigravity" entry of ~/.gemini):
//
//   - naming that entry in its directory enters the store, after following
//     the entry's own links;
//   - naming any other entry of that directory leaves it;
//   - a symbolic link is followed as if its target were written in its place:
//     a relative target continues from the directory the link is in, in the
//     state the walk had, so a link inside the store to another folder of the
//     store, then "..", returns to the store as the real folder would; an
//     absolute target restarts at the root of the filesystem, outside the
//     store, unless that target enters it again;
//   - real subdirectories, "." and ".." keep the walk where it was.
//
// Root is the IDE store when the walk ends, inside, at the directory the entry
// opens. When the entry is itself a real directory, ending there is enough,
// since nothing else names it. The rules let a link reach a relocated store
// through the default entry (antigravity, antigravity/., or
// antigravity/conversations/..), and keep a default IDE entry that links to
// another store, such as the CLI store, from claiming that store when it is
// reached by its own name. Names match case-insensitively only when they open
// the same file, so a case-insensitive volume resolves the entry the way the
// operating system does. Anything the walk cannot examine (a missing or
// unreadable element, a file where a directory belongs, too many links)
// refuses.
//
// The default path (the directory that holds the entry, then the entry) is one
// lookup for the operating system, and root is another, each with its own
// budget of links (ideWalk.lookup); the entry's links count with those of the
// directory that holds it.
//
// A store is classified by the directory its path opens, not by the program
// that wrote it. A T3 Code store that has moved to the default IDE directory
// with a link left at its old path is therefore the IDE store: the old path
// reads the IDE daemon's log, not log/acp-server-*.log. That keeps a custom
// --root that links to the real IDE store an IDE store, which is the same
// layout (agy-reader#95cz, option 1; docs/surfaces.md).
func isDefaultIDELocation(root, ideRoot string) bool {
	abs, err := storepath.Abs(root)
	if err != nil {
		return false
	}
	if ideRoot, err = storepath.Abs(ideRoot); err != nil {
		return false
	}
	if abs == ideRoot {
		return true
	}
	w := &ideWalk{name: filepath.Base(ideRoot)}
	parent, _, ok := w.lookup("", filepath.Dir(ideRoot))
	if !ok {
		return false
	}
	if w.parentInfo, err = ideStat(parent); err != nil {
		return false
	}
	if w.entryInfo, err = ideLstat(filepath.Join(parent, w.name)); err != nil {
		return false
	}
	w.parent = parent
	// Not lookup: the links the parent took stay counted for the entry.
	store, _, ok := w.walk(parent, w.name, stateOut)
	if !ok {
		return false
	}
	if w.storeInfo, err = ideStat(store); err != nil {
		return false
	}
	end, inside, ok := w.lookup("", abs)
	if !ok || !w.sameDir(end, store) {
		return false
	}
	return inside || w.entryInfo.IsDir()
}

// maxIDEWalkLinks bounds the links one lookup follows, which also ends a cycle
// of links. Linux allows 40 in one path lookup.
const maxIDEWalkLinks = 40

// The walk reads the filesystem through these, so a test can present a
// case-insensitive view of a directory tree on a case-sensitive volume.
var (
	ideLstat    = os.Lstat
	ideStat     = os.Stat
	ideReadlink = os.Readlink
)

// ideWalk resolves the paths of one isDefaultIDELocation call. parent is the
// physical directory that holds the default IDE entry, and name is the entry's
// name; parent is empty while the walk resolves that directory itself. links
// counts the links of the lookup in progress.
type ideWalk struct {
	parent     string
	parentInfo os.FileInfo
	name       string
	entryInfo  os.FileInfo
	// storeInfo is the directory the entry opens, once it is known.
	storeInfo os.FileInfo
	links     int
}

// ideState is where a walk stands in relation to the IDE store.
type ideState int

const (
	// outside the store, or inside it but not by way of the default entry.
	stateOut ideState = iota
	// back is the walk that came by way of the entry, left the store with "..",
	// and named the folder the entry opens by another name (a link written
	// "../moved/live" when the entry links to "moved"). It is inside again only
	// when a later ".." returns to that folder; ending at the name itself is
	// the store reached by its own name. Only a walk that began inside the
	// store, the target of a link that sits in it, can be back: a walk that
	// names the entry itself and then names the folder it opens has reached
	// that folder by its own name, and stays out of the store whatever it
	// visits there.
	stateBack
	// inside the store by way of the default entry.
	stateIn
)

// lookup resolves path from the physical directory dir (an absolute path
// restarts at its root) as one path lookup, the way the operating system
// opens a path: with its own budget of maxIDEWalkLinks links, outside the
// store. It returns the physical directory it reaches and whether the walk
// ended inside the IDE store by way of the default entry. ok is false when any
// element cannot be examined.
func (w *ideWalk) lookup(dir, path string) (end string, inside bool, ok bool) {
	w.links = 0
	end, state, ok := w.walk(dir, path, stateOut)
	return end, state == stateIn, ok
}

// walk resolves path from the physical directory dir, given whether the walk
// is inside the store when it starts: a link target is walked in the state of
// the link, unless it is absolute.
func (w *ideWalk) walk(dir, path string, inside ideState) (end string, in ideState, ok bool) {
	sep := string(filepath.Separator)
	if filepath.IsAbs(path) {
		vol := filepath.VolumeName(path)
		dir, path, inside = vol+sep, path[len(vol):], stateOut
	}
	isSep := func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) }
	// startedInside is true when the walk began in the store, as the target of
	// a link that sits there; an absolute path begins outside it.
	startedInside := inside != stateOut
	// up is true right after a ".." that took the walk, inside the store, to the
	// directory that holds the entry.
	up := false
	for _, name := range strings.FieldsFunc(path, isSep) {
		wasUp := up
		up = false
		switch name {
		case ".":
			up = wasUp
			continue
		case "..":
			dir = filepath.Dir(dir)
			up = inside == stateIn && w.atParent(dir)
			if inside == stateBack && w.storeInfo != nil {
				if info, err := ideStat(dir); err == nil && os.SameFile(info, w.storeInfo) {
					inside = stateIn
				}
			}
			continue
		}
		next := filepath.Join(dir, name)
		info, err := ideLstat(next)
		if err != nil {
			return "", stateOut, false
		}
		entering := false
		if w.atParent(dir) {
			entering = strings.EqualFold(name, w.name) && os.SameFile(info, w.entryInfo)
			inside = stateOut
			switch {
			case entering:
				inside = stateIn
			case wasUp && startedInside && w.storeInfo != nil && os.SameFile(info, w.storeInfo):
				inside = stateBack
			}
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if w.links++; w.links > maxIDEWalkLinks {
				return "", stateOut, false
			}
			target, err := ideReadlink(next)
			if err != nil {
				return "", stateOut, false
			}
			var targetState ideState
			if dir, targetState, ok = w.walk(dir, target, inside); !ok {
				return "", stateOut, false
			}
			inside = targetState
			if entering {
				inside = stateIn
			}
			continue
		}
		if !info.IsDir() {
			return "", stateOut, false
		}
		dir = next
	}
	return dir, inside, true
}

// atParent reports whether the physical directory dir holds the default IDE
// entry.
func (w *ideWalk) atParent(dir string) bool {
	if w.parent == "" || !strings.EqualFold(dir, w.parent) {
		return false
	}
	info, err := ideStat(dir)
	return err == nil && os.SameFile(info, w.parentInfo)
}

// sameDir reports whether physical directories a and b are one directory.
func (w *ideWalk) sameDir(a, b string) bool {
	if !strings.EqualFold(a, b) {
		return false
	}
	ai, err := ideStat(a)
	if err != nil {
		return false
	}
	bi, err := ideStat(b)
	return err == nil && os.SameFile(ai, bi)
}

// IDELogsDir returns the Antigravity IDE's log directory for this OS,
// resolved via os.UserConfigDir: ~/.config/Antigravity/logs on Linux,
// ~/Library/Application Support/Antigravity/logs on macOS, and
// %AppData%\Antigravity\logs on Windows. Verified on Linux; the other
// locations follow the IDE's Electron user-data convention.
func IDELogsDir() (string, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(storepath.Resolve(cfg), "Antigravity", "logs"), nil
}

func discoverIDEConnection(root, logsDir string) (Connection, error) {
	port, pid, err := readIDEEndpoint(logsDir)
	if err != nil {
		return Connection{}, err
	}
	base, err := reachableDaemonURL(port)
	if err != nil {
		return Connection{}, err
	}
	return Connection{BaseURL: base, Token: ideCSRFToken(root, logsDir, base, pid)}, nil
}

func readIDEEndpoint(logsDir string) (port string, pid int, err error) {
	data, err := os.ReadFile(filepath.Join(logsDir, ideServerLogName))
	if err != nil {
		return "", 0, fmt.Errorf("read %s: %w", ideServerLogName, err)
	}
	port, pid = parseIDEEndpoint(string(data))
	if port == "" {
		return "", 0, fmt.Errorf("no active HTTP daemon port found in %s", ideServerLogName)
	}
	return port, pid, nil
}

func parseIDEEndpoint(data string) (string, int) {
	const start = "] Starting language server process with pid "
	lines := strings.Split(data, "\n")
	port, listeningLine := parseDaemonPortLine(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		_, value, ok := strings.Cut(lines[i], start)
		if !ok {
			continue
		}
		if i > listeningLine {
			// A newer daemon has not announced its HTTP listener yet.
			return "", 0
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(value))
		return port, pid
	}
	return port, 0
}

// DiscoverCSRFToken returns credentials for the root's discovered daemon.
// The explicit override wins; older CLI daemons may need no token.
func DiscoverCSRFToken(root string) string {
	base, _ := DiscoverDaemonURL(root)
	return DiscoverCSRFTokenForURL(root, base)
}

// DiscoverCSRFTokenForURL binds discovered credentials to the selected endpoint,
// including when the URL was pinned explicitly. Tokens are never logged.
func DiscoverCSRFTokenForURL(root, baseURL string) string {
	token, _ := DiscoverCredentialForURL(root, baseURL)
	return token
}

// DiscoverCredentialForURL also reports when the credential came from a
// verified shared CLI server, so long-lived clients can invalidate it.
func DiscoverCredentialForURL(root, baseURL string) (token string, shared bool) {
	if v := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN")); v != "" {
		return v, false
	}
	if DetectSurface(root) != SurfaceIDE {
		if baseURL == "" {
			return "", false
		}
		// The shared server's token goes only to the exact address it was
		// verified on: "localhost" may reach another service over IPv6.
		if shared, ok, _ := SharedServerConnection(root); ok && SameNumericEndpoint(baseURL, shared.BaseURL) {
			return shared.Token, true
		}
		_, token := discoverCLIEndpoint(root, baseURL)
		return token, false
	}
	logsDir, err := IDELogsDir()
	if err != nil {
		return "", false
	}
	port, pid, err := readIDEEndpoint(logsDir)
	base := "http://127.0.0.1:" + port
	if baseURL != "" && (err != nil || !sameLocalEndpoint(baseURL, base)) {
		return "", false
	}
	return ideCSRFToken(root, logsDir, base, pid), false
}

func ideCSRFToken(root, logsDir, base string, pid int) string {
	if token := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN")); token != "" {
		return token
	}
	if token := ideProcessCSRFToken(root, base, pid); token != "" {
		return token
	}
	token, _ := CSRFTokenFromLog(filepath.Join(logsDir, ideMainLogName))
	return token
}

// CSRFTokenFromLog extracts the token from the latest IDE spawn. Recent
// releases omit the token from the log, so older spawns cannot supply it.
func CSRFTokenFromLog(logPath string) (string, error) {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", filepath.Base(logPath), err)
	}
	return parseCSRFToken(string(data)), nil
}

func parseCSRFToken(data string) string {
	lines := strings.Split(data, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if _, command, ok := strings.Cut(lines[i], "Spawning: "); ok {
			return csrfTokenInLine(command)
		}
	}
	return ""
}

// csrfTokenInLine finds the first --csrf_token value in one log line.
func csrfTokenInLine(line string) string {
	const flagMarker = "--csrf_token"
	for {
		idx := strings.Index(line, flagMarker)
		if idx == -1 {
			return ""
		}
		rest := line[idx+len(flagMarker):]
		line = rest // continue after this occurrence if it doesn't parse
		switch {
		case strings.HasPrefix(rest, "="):
			rest = rest[1:]
		case strings.HasPrefix(rest, " "):
			rest = strings.TrimLeft(rest, " ")
		default:
			continue // different flag sharing the prefix, or value missing
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "-") {
			continue // "--csrf_token --next_flag": no value was passed
		}
		return fields[0]
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
