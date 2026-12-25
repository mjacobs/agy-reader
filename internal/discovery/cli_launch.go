//go:build linux || darwin

package discovery

import "strings"

// Only accept the first argument: without agy's complete flag schema, a
// later --csrf_token-looking argument could be a prompt or another flag's
// value. Reject repeated token flags rather than guessing which one agy used.
// A separate value that starts with "-" may be the next flag, but an inline
// value (--csrf_token=-abc) is agy's token whatever its first character;
// agy-pair's URL-safe tokens start with "-" about one time in 64.
func cliLaunchToken(cmdline []byte) string {
	args := strings.Split(string(cmdline), "\x00")
	if len(args) < 2 {
		return ""
	}
	name, token, inline := strings.Cut(args[1], "=")
	if name != "--csrf_token" && name != "-csrf_token" {
		return ""
	}
	next := 2
	if !inline {
		if len(args) < 3 {
			return ""
		}
		token = args[2]
		next = 3
	}
	if token == "" || (!inline && strings.HasPrefix(token, "-")) {
		return ""
	}
	for _, arg := range args[next:] {
		name, _, _ := strings.Cut(arg, "=")
		if name == "--csrf_token" || name == "-csrf_token" {
			return ""
		}
	}
	return token
}
