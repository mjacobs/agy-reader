package cli

import (
	"fmt"
	"strings"
	"unicode"
)

// showStep is the command that opens one step of a saved conversation. The
// root is already a shell word, since a masked store needs a variable instead.
// The -- keeps an id such as latest from being read as a shortcut.
func showStep(step int, root, id string) string {
	return fmt.Sprintf("agy-reader show --around %d --root %s -- %s", step, root, shellWord(id))
}

// shellWord quotes file names and store paths for any POSIX shell, including a
// masked id whose square brackets would otherwise be a glob.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._/") == "" {
		return s
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return quote(s)
	}
	// Keep the command on one line even for names containing terminal
	// controls. Not every shell reads $'...', but printf %b is standard.
	// $(...) drops line breaks at the end, so those few are quoted as they are.
	body := strings.TrimRight(s, "\n")
	end := s[len(body):]
	if end != "" {
		end = quote(end)
	}
	if body == "" {
		return end
	}
	var b strings.Builder
	for _, r := range body {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		default:
			for _, c := range []byte(string(r)) {
				fmt.Fprintf(&b, `\0%03o`, c)
			}
		}
	}
	return `"$(printf %b ` + quote(b.String()) + `)"` + end
}
