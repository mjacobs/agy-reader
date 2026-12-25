package discovery

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// verifySharedServer confirms that the published pid is this user's agy, that
// it has this root's server log open and listens on the published port, and
// that the log names that port as HTTP.
func verifySharedServer(root string, info sharedServerInfo) (string, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", info.PID)
	if err != nil || p.Proc.P_pid != int32(info.PID) {
		return "", fmt.Errorf("shared CLI server pid %d is not running", info.PID)
	}
	if uid := uint32(os.Getuid()); p.Eproc.Pcred.P_ruid != uid || !darwinCLIName(unix.ByteSliceToString(p.Proc.P_comm[:])) {
		return "", fmt.Errorf("shared CLI server pid %d is not this user's agy", info.PID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nPa", "-p", strconv.Itoa(info.PID), "-FfntT0").Output()
	if err != nil || !sameDarwinProcess(*p) {
		return "", fmt.Errorf("shared CLI server pid %d: cannot list its open files", info.PID)
	}
	logFile := filepath.Join(root, sharedServerDir, sharedServerLogName)
	addresses, hasLog := darwinSharedServerFiles(data, logFile)
	if !hasLog {
		return "", fmt.Errorf("shared CLI server pid %d does not hold %s open", info.PID, logFile)
	}
	address, ok := sharedServerListener(addresses, info.Port)
	if !ok {
		return "", fmt.Errorf("shared CLI server pid %d is not listening on port %d", info.PID, info.Port)
	}
	if !sharedServerLogNamesPort(logFile, info.Port) {
		return "", fmt.Errorf("shared CLI server log does not name port %d as its HTTP listener", info.Port)
	}
	return address, nil
}

// darwinSharedServerFiles reads lsof -F output for the process's loopback TCP
// listeners and whether logFile is among its open regular files.
func darwinSharedServerFiles(data []byte, logFile string) (listeners []string, hasLog bool) {
	var name, fileType string
	var descriptor, listening bool
	finishFile := func() {
		if !descriptor {
			return
		}
		if listening && (fileType == "IPv4" || fileType == "IPv6") {
			if address := localAddressKey(name); address != "" {
				listeners = append(listeners, address)
			}
		}
		if fileType == "REG" {
			if resolved, err := filepath.EvalSymlinks(name); err == nil {
				name = resolved
			}
			hasLog = hasLog || name == logFile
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
	return listeners, hasLog
}
