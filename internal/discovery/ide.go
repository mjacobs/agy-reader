package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	if fileExists(filepath.Join(root, "cli.log")) || hasSharedServerFiles(root) {
		return SurfaceCLI
	}
	if fileExists(filepath.Join(root, ideStateFile)) {
		return SurfaceIDE
	}
	if home, err := os.UserHomeDir(); err == nil && isDefaultIDELocation(root, filepath.Join(home, DefaultIDERootSubpath)) {
		return SurfaceIDE
	}
	return SurfaceCLI
}

// isDefaultIDELocation reports whether root names the default IDE location
// directly or reaches it through symlinks. A root whose real directory sits at
// the default IDE location is the IDE's store. If the IDE location is itself a
// symlink, the root's chain of links must pass through that link: comparing
// resolved directories alone would make a default IDE path that links to
// another store (such as the CLI store) claim that store for the IDE.
func isDefaultIDELocation(root, ideRoot string) bool {
	if filepath.Clean(root) == ideRoot {
		return true
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(ideRoot))
	if err != nil {
		return false
	}
	ideLocation := filepath.Join(parent, filepath.Base(ideRoot))
	if resolved == ideLocation {
		return true
	}

	seen := make(map[string]bool)
	for {
		// A link target may end in a separator or a "." element
		// ("antigravity/", "antigravity/."); drop them so the last element
		// names the link itself rather than the directory it resolves to.
		for {
			trimmed := strings.TrimRight(abs, string(filepath.Separator))
			if trimmed == "" {
				trimmed = string(filepath.Separator)
			}
			// Remove a trailing "." as text: filepath.Dir would also clean
			// any ".." lexically, which the walk leaves to EvalSymlinks.
			if strings.HasSuffix(trimmed, string(filepath.Separator)+".") {
				trimmed = trimmed[:len(trimmed)-1]
			}
			if trimmed == abs {
				break
			}
			abs = trimmed
		}
		dir, name := filepath.Split(abs)
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return false
		}
		path := filepath.Join(dir, name)
		if path == ideLocation {
			return true
		}
		if seen[path] {
			return false
		}
		seen[path] = true
		target, err := os.Readlink(path)
		if err != nil {
			return false
		}
		abs = target
		if !filepath.IsAbs(target) {
			// Leave any ".." in the target for EvalSymlinks to interpret.
			abs = filepath.Dir(path) + string(filepath.Separator) + target
		}
	}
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
	return filepath.Join(cfg, "Antigravity", "logs"), nil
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
