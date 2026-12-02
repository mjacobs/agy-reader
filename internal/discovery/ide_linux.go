package discovery

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const ideServerCSRFEnv = "ANTIGRAVITY_SERVER_CSRF_TOKEN"

func ideProcessCSRFToken(root, base string, pid int) string {
	return ideCSRFTokenFromProc("/proc", root, base, pid)
}

// The desktop daemon inherits its credential through its process environment.
// Look up only the PID from the IDE startup log and require it to own the
// logged HTTP listener before reading that credential.
func ideCSRFTokenFromProc(proc, root, base string, pid int) string {
	home, err := os.UserHomeDir()
	// The daemon opens the default path even when it is a symlink to a
	// moved store. Use the same spelling and alias checks as DetectSurface.
	if err != nil || !isDefaultIDELocation(root, filepath.Join(home, DefaultIDERootSubpath)) {
		return ""
	}
	if pid <= 0 {
		return ""
	}
	dir := filepath.Join(proc, strconv.Itoa(pid))
	if !sameNetworkNamespace(proc, dir) {
		return ""
	}
	exe, err := os.Readlink(filepath.Join(dir, "exe"))
	if err != nil || filepath.Base(exe) != "language_server" {
		return ""
	}
	cmdline, err := readProcFile(filepath.Join(dir, "cmdline"))
	if err != nil || !isLocalDesktopServer(cmdline) {
		return ""
	}
	fds, err := os.ReadDir(filepath.Join(dir, "fd"))
	if err != nil {
		return ""
	}
	sockets := map[string]bool{}
	for _, fd := range fds {
		target, _ := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
		if inode, ok := strings.CutPrefix(target, "socket:["); ok {
			sockets[strings.TrimSuffix(inode, "]")] = true
		}
	}
	for _, listener := range listeningEndpoints(dir, sockets) {
		if sameLocalEndpoint(base, "http://"+listener.address) {
			env, err := readProcFile(filepath.Join(dir, "environ"))
			if err != nil {
				return ""
			}
			return singleProcEnvValue(env, ideServerCSRFEnv)
		}
	}
	return ""
}

func isLocalDesktopServer(cmdline []byte) bool {
	args := strings.Split(string(cmdline), "\x00")
	dirs := 0
	standalone := false
	for i, arg := range args[1:] {
		name, value, inline := strings.Cut(arg, "=")
		switch name {
		case "--standalone":
			standalone = !inline || value == "true"
		case "--gemini_dir", "--gemini-dir":
			return false
		case "--app_data_dir":
			if !inline && i+2 < len(args) {
				value = args[i+2]
			}
			if value != filepath.Base(DefaultIDERootSubpath) {
				return false
			}
			dirs++
		}
	}
	return standalone && dirs == 1
}
