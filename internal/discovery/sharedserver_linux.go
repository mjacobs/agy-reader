package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// sharedServerProc is the process table the shared server is checked in;
// tests point it at a fake one.
var sharedServerProc = "/proc"

func verifySharedServer(root string, info sharedServerInfo) (string, error) {
	return verifySharedServerProc(sharedServerProc, root, info)
}

// verifySharedServerProc confirms that the published pid is a live agy in this
// network namespace that has this root's server log open and listens on the
// published port, and that the log names that port as HTTP. A stale file
// after a crash, or a recycled pid, fails one of these checks.
func verifySharedServerProc(proc, root string, info sharedServerInfo) (string, error) {
	dir := filepath.Join(proc, strconv.Itoa(info.PID))
	cmdline, err := readProcFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return "", fmt.Errorf("shared CLI server pid %d is not running", info.PID)
	}
	if filepath.Base(strings.SplitN(string(cmdline), "\x00", 2)[0]) != "agy" || !sameNetworkNamespace(proc, dir) {
		return "", fmt.Errorf("shared CLI server pid %d is not an agy process here", info.PID)
	}
	logFile := filepath.Join(root, sharedServerDir, sharedServerLogName)
	fds, err := os.ReadDir(filepath.Join(dir, "fd"))
	if err != nil {
		return "", fmt.Errorf("shared CLI server pid %d: %w", info.PID, err)
	}
	sockets := map[string]bool{}
	hasLog := false
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
		if err != nil {
			continue
		}
		if strings.HasPrefix(target, "socket:[") {
			sockets[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] = true
		}
		hasLog = hasLog || target == logFile
	}
	if !hasLog {
		return "", fmt.Errorf("shared CLI server pid %d does not hold %s open", info.PID, logFile)
	}
	var addresses []string
	for _, l := range listeningEndpoints(dir, sockets) {
		addresses = append(addresses, l.address)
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
