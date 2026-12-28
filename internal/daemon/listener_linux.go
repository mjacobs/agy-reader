package daemon

import (
	"net"
	"os"
	"strconv"
	"strings"
)

// listenerID names the listening socket at address, or is "" if the port has none or
// more than one. The name stays the same for as long as that socket is open, and
// another program that takes the port has another socket.
func listenerID(address string) string {
	_, portText, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return ""
	}
	id := ""
	for _, name := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile("/proc/self/net/" + name)
		if err != nil && !os.IsNotExist(err) {
			return ""
		}
		for line := range strings.Lines(string(data)) {
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "0A" {
				continue
			}
			_, hex, _ := strings.Cut(f[1], ":")
			if n, err := strconv.ParseUint(hex, 16, 16); err != nil || n != port {
				continue
			}
			if id != "" || f[9] == "0" {
				return ""
			}
			id = f[9]
		}
	}
	return id
}
