package completeness

import (
	"net/url"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// Interpret saved drive paths the same way on every host. Never resolve them
// against a local filesystem or clean away a traversal or empty component.
func drivePath(raw string) (string, bool) {
	if len(raw) < 4 || !('a' <= raw[0] && raw[0] <= 'z' || 'A' <= raw[0] && raw[0] <= 'Z') || raw[1] != ':' {
		return "", false
	}
	path := strings.ReplaceAll(raw, `\`, "/")
	if path[2] != '/' || !verbatimURIPath(path[2:]) || strings.ContainsAny(path[3:], `:<>"|?*`) {
		return "", false
	}
	for _, part := range strings.Split(path[3:], "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", false
		}
	}
	return path, true
}

// Return the part appended to file:// by failed file projections.
func failedURIPath(generic protoreflect.Message, offline bool) (string, bool) {
	raw, ok := genericArg(generic, "Path")
	if offline {
		if path, valid := drivePath(raw); valid {
			return (&url.URL{Path: "/" + path}).EscapedPath(), true
		}
	}
	return raw, ok && verbatimURIPath(raw)
}

// Match only separator spelling, not case or filesystem aliases. Keep the
// original argument for edit validation and escape only the presentation URI.
func offlineDriveFile(step, generic protoreflect.Message, payloadPath string) (arg, uri string, ok bool) {
	path, ok := drivePath(payloadPath)
	if !ok {
		return "", "", false
	}
	arg, _ = genericArg(generic, "Path")
	if strings.ReplaceAll(arg, `\`, "/") != path || !argumentsPresented(generic, step) {
		return "", "", false
	}
	return arg, (&url.URL{Scheme: "file", Path: "/" + path}).String(), true
}
