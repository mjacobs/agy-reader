//go:build !linux

package discovery

func ideProcessCSRFToken(root, base string, pid int) string { return "" }
