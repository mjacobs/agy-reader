//go:build !linux && !darwin

package discovery

import "errors"

// Other platforms keep log discovery and the explicit overrides: the reader
// cannot check who owns the file or which process listens on its port.
func readSharedServerInfo(string) ([]byte, error) { return nil, errNoSharedServer }

func verifySharedServer(string, sharedServerInfo) (string, error) {
	return "", errors.New("shared CLI server discovery is not supported on this platform")
}
