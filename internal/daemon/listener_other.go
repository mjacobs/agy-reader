//go:build !linux

package daemon

// listenerID is not known here, so every connection is identified by itself.
func listenerID(string) string { return "" }
