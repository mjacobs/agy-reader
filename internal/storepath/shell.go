package storepath

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"
)

// ShellWord keeps a path or session ID one literal argument on one line.
func ShellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._/") == "" {
		return s
	}
	if runtime.GOOS == "windows" {
		return powerShellWord(s)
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

// PowerShell 7 recognizes smart quotes as string delimiters too. Use its
// Unicode escape for those and nonprinting characters, including newlines.
func powerShellWord(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '`' || r == '$' || r == '"':
			b.WriteByte('`')
			b.WriteRune(r)
		case !unicode.IsPrint(r) || (r >= '\u2018' && r <= '\u201f'):
			fmt.Fprintf(&b, "`u{%x}", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
