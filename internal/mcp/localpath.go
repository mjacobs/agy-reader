package mcp

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const localPath = "[local path]"

const (
	// slash is one or more separators, also escaped as in JSON, sed or a link.
	slash = `(?:\\*/|\\+(?:u002|x2)[Ff]|\\+|%(?:25)*(?:2[Ff]|5[Cc]))+`
	home  = `(?:` + slash + `(?:home|Users)` + slash + `|\\+users\\+)`
	// code is an escaped line break or tab, or a colour code without its ESC.
	code      = `\\[nrt]|\[[0-9;]*m`
	pathStart = `(?:[A-Za-z]:\\*[\\/]|\\\\[\w.$?\-]+\\|~[\w.\-]*/|~[a-z][\w.\-]*|(?:\$\{?HOME\}?|\$\{?(?i:env:USERPROFILE)\}?|%(?i:USERPROFILE|(?:LOCAL)?APPDATA|(?:HOMEDRIVE%%)?HOMEPATH)%)["']?[\\/]["']?|\\*/|(?i:file(?::|%3A)(?:[\\/]|%2F|%5C)))`
	// In quotes, a path that uses .. to leave a workspace can hold spaces too.
	quotedStart = `(?:` + pathStart + `|\x00[^\x00]*\x00/(?:[^\s"'\x00]*/)?\.\./)`
	pathBody    = `(?:\\ |/"[^"\s]+"|/'[^'\s]+'|/\{[^}\s]*,[^}\s]*\}|\[REDACTED[^\]\n]*\]|[^\s"'` + "`" + `<>|;,()\[\]{}“”«»\x00])*`
)

var (
	// A quoted path can hold spaces. A quote that shortening cut off is open.
	quotedPathRe = regexp.MustCompile(`(?:^|[\s=(:,\[{>@]|` + code + `)(?:"` + quotedStart + `[^"\n]*|'` + quotedStart + `[^'\n]*|` + "`" + quotedStart + "[^`\n]*|“" + quotedStart + `[^”\n]*)|<` + quotedStart + `[^<>\n]*>`)
	// Group 1 is a whole URL. Group 2 is an absolute path: a slash inside a
	// relative path starts none. Group 3 is a home folder after a mark that a
	// relative path can also follow, or one that a diff puts after a/ or b/.
	barePathRe = regexp.MustCompile(`([A-Za-z][\w+.\-]*://[^\s"'` + "`" + `<>)\]]*)` +
		`|(?:^|[^\w.\-\])}%~/\\$\x00]|` + code + `|(?:^|\s)-[A-Za-z])(` + pathStart + pathBody + `)` +
		`|(?:^|[^A-Za-z0-9.\x00]|` + code + `|(?:^|\s)[ab]|(?:\.\./)+\.\.)(` + home + pathBody + `)`)
	// A local path inside another URL, as in an editor link or a query value.
	urlPathRe = regexp.MustCompile(`(?i:=|%3D)(?:(?i:file:)|~|[A-Za-z](?::|%3[Aa])` + slash + `|(?:/|%2[Ff])[^&]*(?:/|%2[Ff])).*|` + home + `.*`)
	// A path from a workspace, which stands between two zero bytes.
	insideRe = regexp.MustCompile(`\x00[^\x00]*\x00(/` + pathBody + `)`)
	homeRe   = regexp.MustCompile(home)
	routeRe  = regexp.MustCompile(`^(?:api|v[0-9]+)$`)
	localRe  = regexp.MustCompile(`^` + pathStart)
)

// hidePaths replaces absolute local paths and file links, and counts them. A
// workspace folder becomes [workspace], which keeps a path that stays inside it.
// Give a folder inside another one first. Like redactText it goes by shape, so
// the end of an unquoted path with spaces stays.
func hidePaths(text string, workspaces []string) (string, int) {
	text = strings.ReplaceAll(text, "\x00", "")
	for i, root := range workspaces {
		name := "[workspace]"
		if i > 0 {
			name = fmt.Sprintf("[workspace %d]", i+1)
		}
		if root = strings.TrimRight(root, "/"); root != "" {
			whole := regexp.MustCompile(`(^|[^\w.\-/\\]|` + code + `)(?:file://)?` + regexp.QuoteMeta(root) + `([^\w\-]|$)`)
			text = whole.ReplaceAllString(text, "${1}\x00"+name+"\x00${2}")
		}
	}
	hidden := 0
	text = quotedPathRe.ReplaceAllStringFunc(text, func(match string) string {
		at := strings.IndexAny(match, "\"'`“<")
		_, n := utf8.DecodeRuneInString(match[at:])
		inside, closed := strings.CutSuffix(match[at+n:], ">")
		if publicPath(inside) {
			return match
		}
		hidden++
		if match = match[:at+n] + localPath; closed {
			match += ">"
		}
		return match
	})
	text = insideRe.ReplaceAllStringFunc(text, func(match string) string {
		inside := match[strings.LastIndexByte(match, 0)+1:]
		if !strings.HasPrefix(path.Clean("."+inside), "..") {
			return match
		}
		hidden++
		return localPath
	})
	var b strings.Builder
	last := 0
	for _, m := range barePathRe.FindAllStringSubmatchIndex(text, -1) {
		from, to := max(m[4], m[6]), max(m[5], m[7])
		if m[2] >= 0 {
			url := text[m[2]:m[3]]
			from, to = m[2], m[3]
			if len(url) < 5 || !strings.EqualFold(url[:5], "file:") {
				at := urlPathRe.FindStringIndex(url)
				if at == nil {
					continue
				}
				from += at[0]
			}
		} else if m[4] >= 0 && publicPath(text[from:to]) {
			continue
		}
		hidden++
		to = from + len(strings.TrimRight(text[from:to], ".:!?*_"))
		b.WriteString(text[last:from] + localPath)
		last = to
	}
	return strings.ReplaceAll(b.String()+text[last:], "\x00", ""), hidden
}

// publicPath keeps what reads as a web route, such as /health or /api/users.
// Any longer path may be a private one.
func publicPath(path string) bool {
	path = strings.TrimRight(strings.ReplaceAll(path, `\/`, "/"), ".:!?*_")
	first, rest, _ := strings.Cut(strings.TrimLeft(path, "/"), "/")
	return strings.HasPrefix(path, "/") && (path == "/dev/null" || rest == "" || routeRe.MatchString(first) && !homeRe.MatchString(path))
}
