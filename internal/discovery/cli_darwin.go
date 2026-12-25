package discovery

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mjacobs/agy-reader/internal/storepath"
)

func discoverCLIEndpoint(root, wantedURL string) (string, string) {
	if found := darwinCLIConnections(root, wantedURL); len(found) != 0 {
		return found[0].BaseURL, found[0].Token
	}
	return "", ""
}

func discoverCLIConnections(root string) []Connection { return darwinCLIConnections(root, "") }

func darwinCLIConnections(root, wantedURL string) []Connection {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	root, err = storepath.Abs(root)
	if err != nil {
		return nil
	}
	uid := os.Getuid()
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.uid", uid)
	if err != nil {
		return nil
	}
	children := make(map[int32][]unix.KinfoProc)
	var cli []unix.KinfoProc
	for _, p := range processes {
		if p.Eproc.Pcred.P_ruid != uint32(uid) || p.Proc.P_pid <= 0 {
			continue
		}
		children[p.Eproc.Ppid] = append(children[p.Eproc.Ppid], p)
		if darwinCLIName(unix.ByteSliceToString(p.Proc.P_comm[:])) {
			cli = append(cli, p)
		}
	}
	slices.SortFunc(cli, func(a, b unix.KinfoProc) int {
		return cmp.Compare(b.Proc.P_starttime.Nano(), a.Proc.P_starttime.Nano())
	})

	var authenticated, pending []Connection
	for _, p := range cli {
		listeners := darwinCLIListeners(root, p.Proc.P_pid)
		launchToken := ""
		if len(listeners) != 0 {
			launchToken = darwinCLILaunchToken(p.Proc.P_pid)
		}
		for _, address := range listeners {
			base := "http://" + address
			if wantedURL != "" && !sameLocalEndpoint(wantedURL, base) {
				continue
			}
			// darwinCLIListeners returns only the HTTP port from agy's own open
			// log, so a launch token is never paired with its gRPC listener.
			token := launchToken
			if token == "" {
				token = darwinCLIToolToken(p.Proc.P_pid, children, address)
			}
			if !sameDarwinProcess(p) {
				break
			}
			conn := Connection{BaseURL: base, Token: token}
			if token != "" {
				authenticated = append(authenticated, conn)
			} else {
				pending = append(pending, conn)
			}
		}
	}
	return append(authenticated, pending...)
}

// The kernel names a process after the file it runs, not the symlink used to
// start it. Some installers keep the binary as antigravity and link agy to it.
// The name only selects candidates: darwinCLIListeners still requires an open
// CLI log in the requested store.
func darwinCLIName(comm string) bool { return comm == "agy" || comm == "antigravity" }

// An explicit --csrf_token stays readable while agy is idle, unlike the token
// agy generates, which only its tool processes carry.
func darwinCLILaunchToken(pid int32) string {
	data, err := unix.SysctlRaw("kern.procargs2", int(pid))
	if err != nil {
		return ""
	}
	args, _, ok := splitDarwinProcArgs(data)
	if !ok {
		return ""
	}
	return cliLaunchToken(args)
}

// Use PID selection because lsof may truncate the executable's name. Accept
// only a loopback TCP listener whose port is declared HTTP in a CLI log
// this process has open inside the requested store.
func darwinCLIListeners(root string, pid int32) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nPa", "-p", strconv.Itoa(int(pid)), "-FfntT0").Output()
	if err != nil {
		return nil
	}
	return darwinCLIHTTPListeners(root, data)
}

func darwinCLIHTTPListeners(root string, data []byte) []string {
	var name, fileType string
	var descriptor, listening bool
	var listeners []string
	ports := make(map[string]bool)
	logs := make(map[string]bool)
	finishFile := func() {
		if !descriptor {
			return
		}
		if listening && (fileType == "IPv4" || fileType == "IPv6") {
			if address := localAddressKey(name); address != "" {
				listeners = append(listeners, address)
			}
		}
		if fileType == "REG" && !logs[name] && (name == filepath.Join(root, "cli.log") ||
			(filepath.Dir(name) == filepath.Join(root, "log") && strings.HasPrefix(filepath.Base(name), "cli-") && strings.HasSuffix(name, ".log"))) {
			logs[name] = true
			if log, err := os.ReadFile(name); err == nil && !attachedToSharedServer(string(log)) {
				if port, ok := parseDaemonPort(string(log)); ok {
					ports[port] = true
				}
			}
		}
	}
	for _, field := range strings.Split(string(data), "\x00") {
		field = strings.TrimPrefix(field, "\n")
		if field == "" {
			continue
		}
		switch field[0] {
		case 'f':
			finishFile()
			_, err := strconv.Atoi(field[1:])
			descriptor = err == nil
			name, fileType, listening = "", "", false
		case 't':
			fileType = field[1:]
		case 'n':
			name = field[1:]
		case 'T':
			listening = listening || field == "TST=LISTEN"
		}
	}
	finishFile()
	return slices.DeleteFunc(listeners, func(address string) bool {
		return !ports[address[strings.LastIndexByte(address, ':')+1:]]
	})
}

// Same-user descendants can carry the credentials agy delegates to tools.
// The watcher never probes unrelated environments or crosses daemon endpoints.
func darwinCLIToolToken(pid int32, children map[int32][]unix.KinfoProc, address string) string {
	queue := append([]unix.KinfoProc(nil), children[pid]...)
	token := ""
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if p.Proc.P_pid == pid || !sameDarwinProcess(p) {
			continue
		}
		queue = append(queue, children[p.Proc.P_pid]...)
		data, err := unix.SysctlRaw("kern.procargs2", int(p.Proc.P_pid))
		if err != nil || !sameDarwinProcess(p) {
			continue
		}
		candidate := darwinCLIEnvironmentToken(data, address)
		if candidate == "" {
			continue
		}
		if token != "" && token != candidate {
			return ""
		}
		token = candidate
	}
	return token
}

func sameDarwinProcess(p unix.KinfoProc) bool {
	current, err := unix.SysctlKinfoProc("kern.proc.pid", int(p.Proc.P_pid))
	return err == nil && current.Proc.P_starttime == p.Proc.P_starttime &&
		current.Eproc.Ppid == p.Eproc.Ppid && current.Eproc.Pcred.P_ruid == p.Eproc.Pcred.P_ruid &&
		current.Eproc.Ucred.Uid == p.Eproc.Ucred.Uid
}

// KERN_PROCARGS2 starts with argc, the executable path and alignment padding,
// then argc NUL-terminated arguments followed by the initial environment. The
// returned args keep their NUL separators but not the final terminator.
func splitDarwinProcArgs(data []byte) (args, env []byte, ok bool) {
	if len(data) < 4 {
		return nil, nil, false
	}
	argc := int(int32(binary.NativeEndian.Uint32(data[:4])))
	_, rest, ok := bytes.Cut(data[4:], []byte{0})
	if !ok || argc <= 0 {
		return nil, nil, false
	}
	rest = bytes.TrimLeft(rest, "\x00")
	env = rest
	for range argc {
		_, env, ok = bytes.Cut(env, []byte{0})
		if !ok {
			return nil, nil, false
		}
	}
	return rest[:len(rest)-len(env)-1], env, true
}

func darwinCLIEnvironmentToken(data []byte, address string) string {
	_, env, ok := splitDarwinProcArgs(data)
	if !ok {
		return ""
	}
	var endpoint, token, version string
	for len(env) > 0 && env[0] != 0 {
		var entry []byte
		entry, env, ok = bytes.Cut(env, []byte{0})
		if !ok {
			return ""
		}
		key, value, hasValue := bytes.Cut(entry, []byte{'='})
		if !hasValue {
			continue
		}
		var field *string
		switch string(key) {
		case "ANTIGRAVITY_LS_ADDRESS":
			field = &endpoint
		case "ANTIGRAVITY_CSRF_TOKEN":
			field = &token
		case "ANTIGRAVITY_LS_VERSION":
			field = &version
		default:
			continue
		}
		if *field != "" || len(value) == 0 {
			return ""
		}
		*field = string(value)
	}
	if !strings.HasPrefix(version, "cli-") || localAddressKey(endpoint) != address {
		return ""
	}
	return token
}
