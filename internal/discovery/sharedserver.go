package discovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

// agy 1.5.25 added an experimental shared CLI server (`agy server start`,
// enabled with AGY_ENABLE_SHARED_SERVER=1). One background language server
// owns the conversations of every interactive agy session that attaches to
// it. It logs to <root>/daemon/cli-server.log rather than cli.log, takes no
// --csrf_token argument, and instead publishes its address and token in
// <root>/daemon/cli-server.json, an owner-only file in an owner-only
// directory. agy removes the file when the server stops.
const (
	sharedServerDir      = "daemon"
	sharedServerInfoName = "cli-server.json"
	sharedServerLogName  = "cli-server.log"
)

// sharedServerAttachMarker is the line an attached agy session writes to its
// own cli log. Such a session still starts a local language server and logs
// its HTTP port, but its conversations run on the shared server, and that
// local server rejects the shared server's token.
const sharedServerAttachMarker = "Attaching CLI conversation backend to shared server at "

// sharedServerInfo is the part of cli-server.json the reader relies on.
// Version 1 of the file (agy 1.5.25) also records startedAt, binaryId and
// exePath, which the reader does not need.
type sharedServerInfo struct {
	SchemaVersion   int    `json:"schemaVersion"`
	ProtocolVersion int    `json:"protocolVersion"`
	PID             int    `json:"pid"`
	Port            int    `json:"port"`
	CSRFToken       string `json:"csrfToken"`
	Version         string `json:"version"`
	LogFile         string `json:"logFile"`
	Mode            string `json:"mode"`
}

// errNoSharedServer means root has no cli-server.json: no shared server is
// running for it, which is the usual case.
var errNoSharedServer = errors.New("no shared CLI server")

// SharedServerConnection returns the shared CLI server serving root, with its
// published token. ok is false when no server is published, or when the
// published one cannot be confirmed as a live agy process that owns this
// root's server log and listens on the published port; err then says why,
// except when no server is published at all.
func SharedServerConnection(root string) (conn Connection, ok bool, err error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Connection{}, false, nil
	}
	if resolved, err = storepath.Abs(resolved); err != nil {
		return Connection{}, false, nil
	}
	data, err := readSharedServerInfo(filepath.Join(resolved, sharedServerDir, sharedServerInfoName))
	if errors.Is(err, errNoSharedServer) {
		return Connection{}, false, nil
	}
	if err != nil {
		return Connection{}, false, err
	}
	info, err := parseSharedServerInfo(data, resolved)
	if err != nil {
		return Connection{}, false, err
	}
	address, err := verifySharedServer(resolved, info)
	if err != nil {
		return Connection{}, false, err
	}
	return Connection{BaseURL: "http://" + address, Token: info.CSRFToken, Shared: true, Process: true}, true, nil
}

// SameNumericEndpoint reports whether pinned names the same loopback address
// and port as base, an http://<address> URL from discovery. pinned must spell
// its host as an IP address: a name such as localhost may resolve to another
// listener. Any spelling of the IP and port is accepted (::1 and
// 0:0:0:0:0:0:0:1, 46391 and 046391).
func SameNumericEndpoint(pinned, base string) bool {
	a, okA := numericEndpoint(pinned)
	b, okB := numericEndpoint(base)
	return okA && okB && a == b
}

func numericEndpoint(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", false
	}
	ip := net.ParseIP(host)
	n, err := strconv.ParseUint(port, 10, 16)
	if ip == nil || !ip.IsLoopback() || err != nil || n == 0 {
		return "", false
	}
	return net.JoinHostPort(ip.String(), strconv.FormatUint(n, 10)), true
}

// parseSharedServerInfo accepts only the version of the file this reader was
// qualified against, and only a log path inside root's daemon directory, so a
// file copied from another store cannot point the reader at that store's
// server. root must already be resolved.
func parseSharedServerInfo(data []byte, root string) (sharedServerInfo, error) {
	var info sharedServerInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return info, fmt.Errorf("shared CLI server file is not valid JSON: %w", err)
	}
	if info.SchemaVersion != 1 || info.ProtocolVersion != 1 {
		return info, fmt.Errorf("shared CLI server file has schema %d, protocol %d; this reader knows only 1 and 1", info.SchemaVersion, info.ProtocolVersion)
	}
	if info.PID <= 0 || info.Port <= 0 || info.Port > 65535 {
		return info, fmt.Errorf("shared CLI server file names pid %d and port %d", info.PID, info.Port)
	}
	if strings.TrimSpace(info.CSRFToken) == "" {
		return info, errors.New("shared CLI server file has no token")
	}
	want := filepath.Join(root, sharedServerDir, sharedServerLogName)
	logFile := info.LogFile
	if resolved, err := filepath.EvalSymlinks(logFile); err == nil {
		logFile = resolved
	}
	if logFile != want {
		return info, fmt.Errorf("shared CLI server logs to %s, not this store's %s", info.LogFile, want)
	}
	return info, nil
}

// attachedToSharedServer reports whether an agy cli log records that the
// session handed its conversations to the shared server.
func attachedToSharedServer(log string) bool {
	return strings.Contains(log, sharedServerAttachMarker)
}

// hasSharedServerFiles reports whether root holds the files only the CLI's
// shared server writes. The server also writes antigravity_state.pbtxt, the
// marker otherwise used to recognize an IDE store.
func hasSharedServerFiles(root string) bool {
	dir := filepath.Join(root, sharedServerDir)
	return fileExists(filepath.Join(dir, sharedServerInfoName)) || fileExists(filepath.Join(dir, sharedServerLogName))
}

// sharedServerListener finds the published port among a process's loopback
// listeners and returns that listener's address.
func sharedServerListener(addresses []string, port int) (string, bool) {
	want := fmt.Sprint(port)
	for _, address := range addresses {
		key := localAddressKey(address)
		if key != "" && key[strings.LastIndexByte(key, ':')+1:] == want {
			return key, true
		}
	}
	return "", false
}

// sharedServerLogNamesPort reports whether the server's own log declares the
// published port as its HTTP listener, ruling out its gRPC port.
func sharedServerLogNamesPort(logFile string, port int) bool {
	data, err := os.ReadFile(logFile)
	if err != nil {
		return false
	}
	got, ok := parseDaemonPort(string(data))
	return ok && got == fmt.Sprint(port)
}
