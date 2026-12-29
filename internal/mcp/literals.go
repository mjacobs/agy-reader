package mcp

import (
	"regexp"
	"strings"
)

// Code and Markdown put more between a name and its secret than a settings file
// does: a type, a call, an operator, emphasis or the border of a table. The pattern
// for assignments takes the first word after the sign, so there it would hide the
// type and show the secret. The functions here look for a literal instead.

var (
	// The end of a name. Shorter words count only before a literal.
	secretEndRe = longest(`(?i)(?:` + sensitiveWord + `|pass|pwd)`)

	// Between a name and its literal: a type in front of "=", also without a colon as
	// in Go, or a call that only wraps the text. These start after the name.
	typedRe     = regexp.MustCompile("^[?!]?\\s*:(?:[^=\n\"`;,(){}]{1,80}[ \\t]=\\s*|[^=\\s\"`;,(){}]{1,60}=[ \\t]*)$")
	typedGoRe   = regexp.MustCompile(`^(?:[ \t]+[A-Za-z*\[\].]{2,40}[ \t]+|[ \t]*\[\d*\]\s*|[ \t]*\{[a-z; ]{3,40}\}\s*)=\s*$`)
	assignRe2   = regexp.MustCompile(`^[?!]?\s*(?::=|=>|\|\|=|\?\?=|=|:)\s*$`)
	comparedRe  = regexp.MustCompile(`^(?:\s*[!=]==?\s*|\.(?:equals|eq|equalsIgnoreCase)\(\s*)$`)
	wrappedRe   = regexp.MustCompile(`(?i)^[?!]?\s*(?::[^=\n"` + "`" + `;,(){}]{1,80})?(?::=|=>|=|:)\s*(?:(?:new|await|return)\s+)?&?(?:[a-z_][a-z0-9_]*(?:\.|::))*(?:(?:|new|secret_?str|secret(?:_?string|_?key_?spec|_?value)?|secure_?string|string|str|bytes|bytearray|field|some|ok|from|text|b64decode|atob|default|\[\]byte|\[\]rune|\w*(?:hash|crypt|encode)\w*)\(\s*)+(?:default\s*=\s*)?$`)
	fallbackRe  = regexp.MustCompile("^(?:(?:[^=:\\n`;{}|]{0,40}:)?\\s*:?=[^\\n`;{}]{0,100}?|\\s*(?::\\s[^\\n`;{}]{0,100}?)?)(?:\\|\\||\\?\\?|\\?:|\\bor\\b|\\belse\\b|\\.unwrap_or\\(|\\.unwrap_or_else\\(\\|[^|]*\\||\\.or_?[eE]lse\\(|\\)\\s*\\{)\\s*$")
	saidRe      = regexp.MustCompile(`(?i)^(?:\s+(?:is|was|is now|(?:is )?set to|to|[–—→-])\s*:?|\s*\([^()\n]{1,40}\)\s*:)\s*$`)
	callRe      = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)[!?]?\(\s*$`)
	settingFnRe = regexp.MustCompile(`(?i)env|header|define|^(?:set|put|get|fetch|default|getordefault|setdefault|setproperty|getproperty|option|with|secret|append|field|config|var)`)

	// Values that say something about a secret instead of being one.
	plainValueRe = regexp.MustCompile(`(?i)^(?:none|null|nil|undefined|unknown|unset|missing|empty|default|n/?a|yes|no|on|off|true|false|required|optional|string|text|(?:var)?char|uuid|bytea|blob|jsonb?|bytes?|str|bool(?:ean)?|int(?:eger)?|number|object|any|hidden|masked|redacted|changed|invalid|valid|anonymous|list|dict|map|set|tuple|float|double|ok|error|failed|passed|md5|sha-?\d+|utf-?8|hex|base64|bcrypt|argon2(?:id?)?|scrypt|bearer|basic|[-–—.…*•xX]+|\d+(?:[.,:]\d+)*\s*(?:%|[kmg]b?|ms|s|min|h|d|days?)?)$`)
	schemeRe     = regexp.MustCompile(`(?i)^(?:bearer|basic|token|digest)?[\s:/|.,\-_]*$`)
	fieldRe      = regexp.MustCompile(`\$?\{[^{}]*\}|%[sdvqw]|\$[A-Za-z_][A-Za-z0-9_]*`)
	codeWordRe   = regexp.MustCompile(`^(?:--?[A-Za-z][A-Za-z0-9\-]*(?:[= ]\S*)?|[A-Za-z_$][A-Za-z0-9_.:$]*\(.*\)|[A-Za-z_][A-Za-z0-9_]*(?:(?:\.|::)[A-Za-z_][A-Za-z0-9_]*)+|[~.]{0,2}/?(?:[A-Za-z_.*\-]+/)+[A-Za-z_.*\-]*|[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)$`)
)

// longest is the pattern that prefers secret_key to secret.
func longest(pattern string) *regexp.Regexp {
	re := regexp.MustCompile(pattern)
	re.Longest()
	return re
}

// literal is a quoted text in code. from and to are its ends with the quotes and any
// letter in front of them, as in b"x", and inside is what they hold.
type literal struct {
	from, to int
	quote    byte
	inside   string
}

// prefixRe is what can stand directly in front of a quote.
var prefixRe = regexp.MustCompile(`^(?:&?(?:[brufBRUF]{1,2}|[LNE]|u8)#*|&|[@$]{1,2})`)

// literalAt reads the literal at i. Quotes in text that is itself in a string have
// backslashes. A quote that its line does not close is no literal, unless three open
// it: then it goes on to the next three.
func literalAt(text string, i int) (literal, bool) {
	l := literal{from: i}
	i += len(prefixRe.FindString(text[i:min(len(text), i+8)]))
	if i > l.from && text[i-1] == '#' {
		// r#"x"# in Rust
		mark := `"` + strings.TrimLeft(text[l.from:i], "brBR")
		if !strings.HasPrefix(text[i:], `"`) {
			return l, false
		}
		end := strings.Index(text[i+1:min(len(text), i+1+maxLiteral)], mark)
		if end < 0 {
			return l, false
		}
		l.quote, l.inside, l.to = '"', text[i+1:i+1+end], i+1+end+len(mark)
		return l, true
	}
	open := i
	for i < len(text) && text[i] == '\\' {
		i++
	}
	if i == len(text) || strings.IndexByte("\"'`", text[i]) < 0 {
		return l, false
	}
	l.quote = text[i]
	mark := text[open : i+1]
	if three := strings.Repeat(mark, 3); strings.HasPrefix(text[open:], three) {
		if l.quote == '`' {
			return l, false // a fence
		}
		from := open + len(three)
		end := strings.Index(text[from:min(len(text), from+maxLiteral)], three)
		if end < 0 {
			return l, false
		}
		l.inside, l.to = text[from:from+end], from+end+len(three)
		return l, true
	}
	verbatim := open > l.from && strings.ContainsAny(text[l.from:open], "@rR") || l.quote == '`'
	slashes := len(mark) - 1
	run := 0
	for j := i + 1; j < len(text) && j < i+maxLiteral; j++ {
		c := text[j]
		if c == '\\' {
			run++
			continue
		}
		if c == '\n' && l.quote != '`' {
			return l, false
		}
		if c == '\'' && l.quote == c && slashes == 0 && run == 0 && j > i+1 && j+1 < len(text) && text[j+1] == c {
			j++ // '' is one quote in YAML and SQL
			continue
		}
		if c == l.quote && (verbatim && run >= slashes || run == slashes || run > slashes && run%(2*slashes+2) == slashes) {
			if l.quote == '`' && slashes == 0 && strings.Contains(text[i+1:j], "\n\n") {
				return l, false // two pieces of code in different paragraphs
			}
			l.inside, l.to = text[i+1:j-slashes], j+1
			return l, true
		}
		run = 0
	}
	return l, false
}

// maxLiteral is more than any secret has. It bounds the work on a quote without end.
const maxLiteral = 20000

// literalKind is what stands between a name and its literal.
type literalKind int

const (
	assigned literalKind = iota
	compared
	wrapped
	fallback
	argument
	said
)

// literalSecrets finds the literals that a name gives away in ways that the pattern
// for assignments misses.
func literalSecrets(text string) []edit {
	var edits []edit
	for start := 0; start < len(text); {
		at := literalWords.find(text[start:])
		if at < 0 {
			break
		}
		start += strings.LastIndexByte(text[start:start+at], '\n') + 1
		line := firstLine(text[start:])
		if strings.ContainsAny(line, "\"'`<|*_@:=") {
			edits = append(edits, lineLiterals(text, start, len(line))...)
			edits = append(edits, otherLiterals(line, start)...)
		}
		start += len(line)
	}
	return union(edits)
}

// A line with none of these words needs no closer look.
var (
	literalWords = newWordSet("pass", "pwd", "secret", "token", "jwt", "key", "credential", "cookie", "connection", "identified", "auth", "@tcp(", "@unix(", "env:", "environmentvariable", "setx", "set -")
	bareWords    = newWordSet("env:", "setx", "set -", "_pass")
)

// wordSet finds words in lower case in text in any case, by their first letters.
type wordSet [256][]string

func newWordSet(words ...string) *wordSet {
	var set wordSet
	for _, w := range words {
		set[w[0]] = append(set[w[0]], w)
		if w[0] >= 'a' && w[0] <= 'z' {
			set[w[0]-'a'+'A'] = append(set[w[0]-'a'+'A'], w)
		}
	}
	return &set
}

func (set *wordSet) find(text string) int {
	for i := range len(text) {
		for _, w := range set[text[i]] {
			if len(text)-i >= len(w) && (text[i+1]|0x20 == w[1] || text[i+1] == w[1]) && strings.EqualFold(text[i:i+len(w)], w) {
				return i
			}
		}
	}
	return -1
}

// lineLiterals looks at each name in the line text[start:start+size]. What it hides
// may end on a later line.
func lineLiterals(text string, start, size int) []edit {
	var edits []edit
	line := text[start : start+size]
	heading := strings.Contains(line, "|") && tableRuleRe.MatchString(firstLine(text[start+size:]))
	failing := strings.Contains(line, "ail") || strings.Contains(line, "AIL")
	for _, at := range secretEndRe.FindAllStringIndex(line, -1) {
		from, to := start+at[0], start+at[1]
		word := strings.ToLower(text[from:to])
		for to < len(text) && word != "pass" && word != "pwd" && text[to] >= '0' && text[to] <= '9' {
			to++ // password1
		}
		end := to
		for end < len(text) && text[end] == '_' {
			end++
		}
		if end < len(text) && isNameByte(text[end]) {
			continue // token_type, passwordHash
		}
		for from > start && to-from < maxName && (isNameByte(text[from-1]) || text[from-1] == '-' || text[from-1] == '.') {
			from--
		}
		if around := text[to:end]; around != "" && strings.HasPrefix(text[from:to], around) {
			from += len(around) // __Password__ is Markdown
		} else {
			to = end // password_ is a name
		}
		if failing && strings.EqualFold(text[from:to], "pass") {
			continue // the result of a test
		}
		if e, ok := nameLiteral(text, start, from, to, heading); ok {
			edits = append(edits, e)
		}
	}
	return edits
}

// maxName is more than any name has. It bounds the way back to the start of one.
const maxName = 200

// nameLiteral returns the literal that belongs to the name text[from:to]. heading says
// that the line is the first of a table.
func nameLiteral(text string, start, from, to int, heading bool) (edit, bool) {
	name := strings.ToLower(text[from:to])
	short := strings.HasSuffix(name, "pass") || strings.HasSuffix(name, "pwd")
	if short && len(name) > 4 {
		// compass and bypass end like it, too.
		if at := to - 4; at > from && strings.HasSuffix(name, "pass") && text[at-1] != '_' && text[at-1] != '.' && text[at-1] != '-' && text[at] != 'P' {
			return edit{}, false
		}
	}
	i := to
	quote := byte(0) // the quote around the name
	for j := i; j < len(text) && j < i+8; j++ {
		if strings.IndexByte("\"'`", text[j]) >= 0 {
			before := from - (j - i + 1)
			if before >= start && text[before:from] == text[i:j+1] {
				quote, i = text[j], j+1
			}
			break
		} else if text[j] != '\\' {
			break
		}
	}
	if (quote == 0 || quote == '`') && !short && !heading {
		if e, ok := markdownSecret(text, start, from, to, i); ok {
			return e, true
		}
	}
	if from > start && text[from-1] == '<' || from > start && text[from-1] == ':' {
		if e, ok, tag := elementSecret(text, from, to); tag {
			return e, ok
		}
	}
	if n := text[from:to]; n == "PWD" || n == "OLDPWD" {
		return edit{}, false // a directory
	}
	hide := func(l literal, kind literalKind) (edit, bool) {
		if plainLiteral(l, kind, name) || kind != compared && isKey(text, l) {
			return edit{}, false
		}
		return edit{l.from, joinedEnd(text, start, l.from, l.to), redacted}, true
	}

	// "NAME", "value" in a call.
	if quote != 0 && i < len(text) {
		if rest := strings.TrimLeft(text[i:], " \t"); rest != "" && rest[0] == ',' {
			before := from - (i - to)
			m := callRe.FindStringSubmatch(text[max(0, before-80):before])
			at := skipBlank(text, len(text)-len(rest)+1)
			at += len(defaultArgRe.FindString(text[at:min(len(text), at+20)]))
			if l, ok := literalAt(text, at); ok && m != nil && (settingFnRe.MatchString(m[1]) && !messageFnRe.MatchString(m[1]) || !strings.Contains(l.inside, " ")) {
				return hide(l, argument)
			}
			return edit{}, false
		}
	}

	// password.set("x") and setPassword("x")
	if quote == 0 && i < len(text) && text[i] == '(' && setterRe.MatchString(text[from:to]) {
		if l, ok := literalAt(text, skipBlank(text, i+1)); ok {
			return hide(l, argument)
		}
		return edit{}, false
	}

	// Find the first quote that can open the value, and judge what stands before it.
	limit := min(len(text), i+200)
	between := i
	for between < limit && text[between] != '\n' && strings.IndexByte("\"'`", text[between]) < 0 {
		between++
	}
	closers := i
	for closers < limit && closers < i+3 && (text[closers] == ']' || text[closers] == ')') {
		closers++
	}
	for tries := 0; between < limit && tries < 6; tries++ {
		if text[between] == '\n' {
			// The value can stand on the next line.
			next := skipBlank(text, between)
			if next >= limit || strings.IndexByte("\"'`", text[next]) < 0 {
				break
			}
			sign := lastByte(text[i:between])
			if strings.IndexByte("=(|?:", sign) < 0 {
				break
			}
			// A function or a class ends in ":" as well, with its description below.
			if sign == ':' && (closers > i || strings.HasPrefix(text[next:], `"""`) || strings.HasPrefix(text[next:], "'''")) {
				break
			}
			between = next
		}
		at := between
		for at > closers && text[at-1] == '\\' {
			at--
		}
		if before := prefixEndRe.FindString(text[max(closers, at-6):at]); before != "" {
			at -= len(before) // b"x", @"x"
			if at > closers && isNameByte(text[at-1]) {
				at += len(before) // the end of a word
			}
		}
		if l, ok := literalAt(text, at); ok {
			if quote == 0 && from > start && text[from-1] == l.quote && text[at] == l.quote {
				return edit{}, false // this quote closes the text that the name is in
			}
			gap := text[closers:at]
			if strings.Contains(gap, "[REDACTED") {
				return edit{}, false
			}
			switch {
			case assignRe2.MatchString(gap) && at == between && closers == i && !short && l.quote != '`' && l.to-l.from == len(l.inside)+2:
				if joinedEnd(text, start, l.from, l.to) > l.to || strings.ContainsAny(gap, "|?") {
					return hide(l, assigned)
				}
				return edit{}, false // the pattern for assignments knows this one
			case assignRe2.MatchString(gap), typedRe.MatchString(gap), quote == 0 && typedGoRe.MatchString(gap):
				return hide(l, assigned)
			case comparedRe.MatchString(gap):
				return hide(l, compared)
			case wrappedRe.MatchString(gap) && !strings.Contains(gap, "rrors."):
				return hide(l, wrapped)
			case saidRe.MatchString(gap) && !short && !strings.HasSuffix(name, "token"):
				return hide(l, said)
			case strings.TrimSpace(gap) == "" && gap != "" && quote == 0 && saysPassword(name) && !isSentence(l.inside) && (l.quote != '`' || hasDigit(l.inside)):
				return hide(l, said) // SQL, and settings in Ruby
			case fallbackRe.MatchString(gap) && quote != '`':
				return hide(l, fallback)
			}
			between = l.to
		} else {
			between++
		}
		for between < limit && text[between] != '\n' && strings.IndexByte("\"'`", text[between]) < 0 {
			between++
		}
	}
	return edit{}, false
}

var (
	prefixEndRe  = regexp.MustCompile(`(?:&?(?:[brufBRUF]{1,2}|[LNE]|u8)#*|&|[@$]{1,2})$`)
	defaultArgRe = regexp.MustCompile(`^[a-z_]*default[a-z_]*\s*=\s*`)
	setterRe     = regexp.MustCompile(`(?i)^(?:.*\.)?(?:set|with)_?[a-z0-9_]*(?:password|passwd|passphrase|secret|token|key)$`)
	messageFnRe  = regexp.MustCompile(`(?i)error|message|label|title|placeholder|description|hint|help`)
	joinRe       = regexp.MustCompile(`^(?:(?:[ \t]*|[ \t]*\\?\r?\n\+?[ \t]+)(?:\+|\.\.?)[ \t]*(?:\\?\r?\n\+?[ \t]*)?|[ \t]*\\\r?\n\+?[ \t]*|[ \t]+)?`)
	keySignRe    = regexp.MustCompile(`^\\*["'` + "`" + `]?\]?[ \t]*(?:=>|:|=(?:[^=]|$))`)
)

// isKey reports a literal that is the name of another value.
func isKey(text string, l literal) bool {
	return keySignRe.MatchString(text[l.to:min(len(text), l.to+20)])
}

// joinedEnd returns where a text of several literals ends, as in "x" + "y", when the
// first is text[from:i] in the line that begins at start. In a diff, the "+" at the
// start of a line adds nothing to it.
func joinedEnd(text string, start, from, i int) int {
	for n := 0; n < 50; n++ {
		at := i + len(joinRe.FindString(text[i:min(len(text), i+200)]))
		l, ok := literalAt(text, at)
		if !ok || strings.Count(text[start:from], string(l.quote))%2 == 1 || isKey(text, l) || strings.Contains(l.inside, "\n") {
			break // no more, or the end of a text that all of this is in
		}
		i = l.to
	}
	return i
}

var smallHexRe = regexp.MustCompile(`^0x[0-9A-Fa-f]{1,4}$`)

func saysPassword(name string) bool {
	return strings.HasSuffix(name, "password") || strings.HasSuffix(name, "passwd") || strings.HasSuffix(name, "passphrase") || strings.HasSuffix(name, "api_key") || strings.HasSuffix(name, "secret_key")
}

func skipBlank(text string, i int) int {
	for i < len(text) && strings.IndexByte(" \t\r\n", text[i]) >= 0 {
		i++
	}
	return i
}

func lastByte(s string) byte {
	s = strings.TrimRight(s, " \t\r")
	if s == "" {
		return 0
	}
	return s[len(s)-1]
}

// plainLiteral reports a literal that is no secret: a placeholder, a word about the
// value, or the name of a setting.
func plainLiteral(l literal, kind literalKind, name string) bool {
	v := strings.TrimSpace(l.inside)
	if v == "" || strings.HasPrefix(v, "[REDACTED") {
		return true
	}
	if l.quote != '\'' || !strings.HasPrefix(v, "$") || !isWord(v[1:]) {
		// Only fields to fill in, as in `Bearer ${token}`.
		if schemeRe.MatchString(fieldRe.ReplaceAllString(v, "")) || placeholderRe.MatchString(v) && !hasDefault(v) {
			return true
		}
	}
	if kind == assigned && l.quote != '`' {
		return false
	}
	if plainValueRe.MatchString(v) || namesSetting(v) || isLabel(v) {
		return true
	}
	if l.quote == '`' {
		return codeWordRe.MatchString(v) || notSecret(v)
	}
	// A parser compares its tokens with words and signs.
	return kind == compared && strings.HasSuffix(name, "token") && (len(v) < 4 || isLetters(v) && len(v) < 12)
}

// namesSetting reports a value that is itself a name such as "password" or API_KEY.
func namesSetting(v string) bool {
	at := sensitiveNameRe.FindStringIndex(v)
	return at != nil && (at[0] == 0 || strings.IndexByte("_-. ", v[at[0]-1]) >= 0) && isLetters(strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(v))
}

// labelRe matches words without a digit, as on a form: "Forgot password?".
var labelRe = regexp.MustCompile(`(?i)^[a-z .,:?!\'()\-]*` + sensitiveWord + `s?(?:[ .,:?!\'()\-][a-z .,:?!\'()\-]*)?$`)

func isLabel(v string) bool {
	return len(v) < 200 && !hasDigit(v) && labelRe.MatchString(v)
}

func isLetters(s string) bool {
	for i := range len(s) {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return s != ""
}

// Markdown.
var (
	emphasisRe  = regexp.MustCompile(`^(?:[ \t]*\([^()\n]{1,40}\))?(?:[*_]{1,3}[ \t]*:|:[ \t]*[*_]{1,3}|[*_]{1,3}[ \t]*[=–—-]|[*_]{1,3}[ \t]+(?:(?:is|→)[ \t]+)?` + "`" + `)[ \t]*`)
	tableRuleRe = regexp.MustCompile(`^[\s+\->]*\|?[ \t]*:?-{2,}:?[ \t]*(?:[|+][ \t]*:?-{2,}:?[ \t]*)*[|+]?\s*$`)
)

// markdownSecret returns the value behind a name in bold, as in "**Password:** x",
// or in the next cell of a table. The name, with a quote behind it, ends at to.
func markdownSecret(text string, start, from, nameEnd, to int) (edit, bool) {
	eol := to + len(strings.TrimRight(firstLine(text[to:]), "\r\n"))
	rest := text[to:eol]
	if m := emphasisRe.FindString(rest); m != "" && from > start && strings.IndexByte("*_", emphasisBefore(text, start, from-(to-nameEnd))) >= 0 {
		m = strings.TrimSuffix(m, "`")
		at := to + len(m)
		if at == eol {
			return belowLabel(text, eol)
		}
		if marks := len(rest[len(m):]) - len(strings.TrimLeft(rest[len(m):], "*_")); marks > 0 {
			at += marks // the value is bold as well
		}
		if l, ok := literalAt(text[:eol], at); ok {
			if plainLiteral(l, said, "") {
				return edit{}, false
			}
			return edit{l.from, l.to, redacted}, true
		}
		value := strings.TrimRight(text[at:eol], " \t*_")
		if !secretPhrase(value) || plainValueRe.MatchString(value) || plainValueRe.MatchString(strings.TrimRight(bareRe.FindString(value), ".")) || isSentence(value) {
			return edit{}, false
		}
		// The label of another value stays, or that value would lose its name.
		end := beforeName(text, at, at+len(value))
		return edit{at, end, redacted}, end > at
	}
	if at := strings.IndexByte(rest, '|'); at >= 0 && strings.Trim(rest[:at], " \t*_`:") == "" && isCellStart(text[start:from]) {
		e, ok := cellSecret(text, to+at+1, eol, strings.HasSuffix(strings.ToLower(text[from:nameEnd]), "token"))
		if name := text[from:nameEnd]; ok && to > nameEnd && name != strings.ToUpper(name) && isWord(strings.Trim(text[e.from:e.to], "`")) && !hasDigit(text[e.from:e.to]) {
			return edit{}, false // two fields of a program
		}
		return e, ok
	}
	return edit{}, false
}

// belowLabel returns the value on the line after a label, as code or alone in a block
// of code.
func belowLabel(text string, eol int) (edit, bool) {
	at := skipBlank(text, eol)
	block := strings.HasPrefix(text[at:], "```")
	if block {
		at += len(firstLine(text[at:]))
	}
	line := strings.TrimSpace(firstLine(text[at:]))
	at = skipBlank(text, at)
	if line == "" || strings.ContainsAny(line, " \t") {
		return edit{}, false
	}
	if block {
		if next := strings.TrimSpace(firstLine(text[at+len(line):])); next != "" || !strings.HasPrefix(strings.TrimSpace(text[at+len(line):]), "```") {
			return edit{}, false
		}
	} else if len(line) < 3 || line[0] != '`' || line[len(line)-1] != '`' {
		return edit{}, false
	}
	if plainLiteral(literal{quote: '`', inside: strings.Trim(line, "`")}, said, "") {
		return edit{}, false
	}
	return edit{at, at + len(line), redacted}, true
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

// sentenceRe matches a word that a sentence about a secret has and a password rarely.
var sentenceRe = regexp.MustCompile(`(?i)\b(?:the|an?|to|for|of|in|on|by|is|are|be|and|or|as|at|from|with|used?|your|this|that|not|no|must|when|if|via|see|only|optional|required)\b`)

// isSentence reports text that describes a secret, unless it begins with a word that
// only a secret looks like.
func isSentence(value string) bool {
	word, _, ok := strings.Cut(value, " ")
	return ok && isLetters(strings.NewReplacer("-", "", "'", "", ",", "", "(", "", ")", "").Replace(word)) && sentenceRe.MatchString(value)
}

// emphasisBefore returns the sign of the emphasis that a label ends in, or 0. Other
// words can stand in the label, as in "**Admin password:**".
func emphasisBefore(text string, start, from int) byte {
	i := strings.LastIndexAny(text[start:from], "*_|`\"")
	if i < 0 || strings.IndexByte("*_", text[start+i]) < 0 {
		return 0
	}
	return text[start+i]
}

// tablePrefix is what a view, a diff or a quote puts in front of a row.
const tablePrefix = " \t+->0123456789:"

func isCellStart(before string) bool {
	i := strings.LastIndexByte(before, '|')
	if i < 0 {
		return strings.TrimSpace(before) == "" // as psql prints it
	}
	// A line of code can have "|" between names, but does not begin with it.
	return len(before)-i < 40 && strings.Trim(before[:strings.IndexByte(before, '|')], tablePrefix) == ""
}

// cellSecret judges the table cell that starts at from. Cells hold types, numbers and
// descriptions as well, so only one word or a piece of code counts. A word is no
// token, so below that name it can be what a program counts.
func cellSecret(text string, from, eol int, token bool) (edit, bool) {
	end := eol
	for i := from; i < eol; i++ {
		if text[i] == '\\' {
			i++
		} else if text[i] == '|' {
			end = i
			break
		}
	}
	cell := text[from:end]
	value := strings.Trim(cell, " \t*_")
	if value == "" {
		return edit{}, false
	}
	at := from + strings.Index(cell, value)
	code := len(value) > 2 && value[0] == '`' && value[len(value)-1] == '`'
	v := strings.Trim(value, "`\"'")
	if len(v) < 4 || token && isLetters(v) && len(v) < 12 || !code && strings.ContainsAny(v, " \t") || plainValueRe.MatchString(v) || namesSetting(v) || codeWordRe.MatchString(v) || notSecret(v) || strings.HasPrefix(v, "[") {
		return edit{}, false
	}
	return edit{at, at + len(value), redacted}, true
}

// tableColumns finds the values below a heading of a table that names a secret.
func tableColumns(text string) []edit {
	if !strings.Contains(text, "|") || !strings.Contains(text, "--") {
		return nil
	}
	var edits []edit
	type column struct {
		index int
		token bool
	}
	var columns []column
	border := false
	head := ""
	for start := 0; start < len(text); {
		line := firstLine(text[start:])
		switch {
		case strings.Contains(head, "|") && tableRuleRe.MatchString(line):
			columns = nil
			names := cells(head, strings.Trim(head[:strings.IndexByte(head, '|')], tablePrefix) == "")
			border = names[0] == span{}
			for i, cell := range names {
				if name := strings.Trim(head[cell.from:cell.to], " \t*_`\r\n"); name != "" && sensitiveNameRe.MatchString(name) {
					columns = append(columns, column{i, strings.HasSuffix(strings.ToLower(name), "token")})
				}
			}
		case !strings.Contains(line, "|"):
			columns = nil
		case len(columns) > 0:
			all := cells(line, border)
			if all == nil {
				break // not a row of this table
			}
			for _, c := range columns {
				if c.index < len(all) {
					if e, ok := cellSecret(text, start+all[c.index].from, start+all[c.index].to, c.token); ok {
						edits = append(edits, e)
					}
				}
			}
		}
		head = line
		start += len(line)
	}
	return edits
}

// cells splits a line of a table. With a border on the left, what stands in front of it
// is from a view, a diff or a quote and is no cell; the first cell is empty then.
func cells(line string, border bool) []span {
	line = strings.TrimRight(line, " \t\r\n")
	first := strings.IndexByte(line, '|')
	if first < 0 || border != (strings.Trim(line[:first], tablePrefix) == "") && (border || first == 0) {
		return nil
	}
	var found []span
	from := 0
	if border {
		found = append(found, span{})
		from = first + 1
	}
	for i := from; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '|':
			found = append(found, span{from, i})
			from = i + 1
		}
	}
	if from < len(line) {
		found = append(found, span{from, len(line)})
	}
	return found
}

// elementSecret returns the text of an XML element whose tag names a secret.
func elementSecret(text string, from, to int) (e edit, ok, tag bool) {
	open := from
	for open > 0 && (isNameByte(text[open-1]) || strings.IndexByte(":-.", text[open-1]) >= 0) {
		open--
	}
	if open == 0 || text[open-1] != '<' {
		return edit{}, false, false
	}
	if to < len(text) && text[to] == ' ' && !strings.Contains(firstLine(text[to:min(len(text), to+1000)]), "</"+text[open:to]) {
		return edit{}, false, true // only attributes
	}
	limit := min(len(text), to+maxLiteral)
	at := strings.IndexByte(text[to:min(limit, to+300)], '>')
	if at < 0 || text[to+at-1] == '/' || strings.Contains(text[to:to+at], "<") {
		return edit{}, false, false
	}
	at += to + 1
	// Only CDATA can hold "<", so the next one ends the text.
	end := at + len(text[at:limit]) - len(strings.TrimLeft(text[at:limit], " \t\r\n"))
	if strings.HasPrefix(text[end:limit], "<![CDATA[") {
		i := strings.Index(text[end:limit], "]]>")
		if i < 0 {
			return edit{}, false, false
		}
		end += i
	}
	if i := strings.IndexByte(text[end:limit], '<'); i < 0 || !strings.HasPrefix(text[end+i:], "</"+text[open:to]) {
		return edit{}, false, false
	} else {
		end += i
	}
	e, ok = elementText(text, at, end, strings.EqualFold(text[from:to], "token"))
	return e, ok, true
}

func elementText(text string, from, to int, token bool) (edit, bool) {
	inside := text[from:to]
	value := strings.TrimSpace(inside)
	v, data := strings.CutPrefix(value, "<![CDATA[")
	if data {
		value = strings.TrimSuffix(v, "]]>")
	}
	if value == "" || !data && strings.Contains(value, "<") || notSecret(value) || plainValueRe.MatchString(value) || placeholderRe.MatchString(value) || isLabel(value) || token && isLetters(value) && len(value) < 12 {
		return edit{}, false
	}
	at := from + strings.Index(inside, value)
	return edit{at, at + len(value), redacted}, true
}

// Literals that something other than a secret's name gives away. Group 2 is the value.
// powerLiteral has the escapes of PowerShell.
const (
	powerLiteral = `(?:"(?:[^"` + "`" + `\n]|` + "`" + `.|"")*"|'(?:[^'\n]|'')*')`
	anyLiteral   = `(?:"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|` + "`[^`\\n]*`)"
)

var otherLiteralRes = []struct {
	word string // in lower case; the pattern needs it
	re   *regexp.Regexp
}{
	{"identified", regexp.MustCompile(`(?i)(\bidentified\s+(?:with\s+\S+\s+)?(?:by|as)\s+(?:password\s+)?)('(?:[^'\\\n]|''|\\.)*'|"[^"\s]{8,}")`)},
	{"auth", regexp.MustCompile(`(?i)(\b(?:[a-z_.]*basic_?auth(?:entication)?|auth)\s*[=:]?\s*\(\s*` + anyLiteral + `\s*,\s*)(` + anyLiteral + `)`)},
	{"auth", regexp.MustCompile(`(?i)(\b(?:[a-z_.]*basic_?auth(?:entication)?\s*|auth\s*=\s*)\(\s*[a-z_][a-z0-9_.\[\]]*(?:\(\))?\s*,\s*)(` + anyLiteral + `)`)},
	{"@tcp(", regexp.MustCompile(`([A-Za-z0-9_.\-]+:)([^\s"'` + "`" + `/]+)@tcp\(`)},
	{"@unix(", regexp.MustCompile(`([A-Za-z0-9_.\-]+:)([^\s"'` + "`" + `/]+)@unix\(`)},
	// PowerShell and cmd write the environment this way.
	{"env:", regexp.MustCompile(`(?i)(\$\{?env:[a-z_][a-z0-9_()]*\}?\s*\+?=\s*)(` + powerLiteral + `)`)},
	{"environmentvariable", regexp.MustCompile(`(?i)(\]::setenvironmentvariable\(\s*` + anyLiteral + `\s*,\s*)(` + powerLiteral + `)`)},
	{"setx", regexp.MustCompile(`(?i)(\bsetx(?:\.exe)?\s+(?:/m\s+)?[a-z_][a-z0-9_]*\s+)(` + anyLiteral + `)`)},
	{"set -", regexp.MustCompile(`(\bset\s+(?:-[a-zA-Z]\s+)*-[a-zA-Z]*x[a-zA-Z]*(?:\s+-[a-zA-Z])*\s+[A-Za-z_][A-Za-z0-9_]*\s+)(` + anyLiteral + `)`)},
	// <password value="x"/>, <add key="ApiKey" value="x"/>, <property name="password">x</property>
	{"value", regexp.MustCompile(`(?i)(<(?:[\w.\-]+:)?[\w.\-]*` + sensitiveWord + `\s(?:[^<>]*\s)?value\s*=\s*)(` + anyLiteral + `)`)},
	{"value", regexp.MustCompile(`(?i)(<[a-z][^<>]*\b(?:key|name)\s*=\s*["'][^"'<>]*` + sensitiveWord + `["'][^<>]*\bvalue\s*=\s*)(` + anyLiteral + `)`)},
	{"</", regexp.MustCompile(`(?i)(<[a-z][^<>]*\b(?:key|name)\s*=\s*["'][^"'<>]*` + sensitiveWord + `["'][^<>/]*>\s*)([^<>\s][^<>\n]*)</`)},
}

// bareRes are the same without quotes, and smtp_pass=value. They come after all other
// patterns: the word they would hide can be a label such as "Authorization:".
var bareRes = []struct {
	word string
	re   *regexp.Regexp
}{
	{"env:", regexp.MustCompile(`(?i)(\$\{?env:[a-z_][a-z0-9_()]*\}?[ \t]*\+?=[ \t]*)([^\s"'$(;=\\](?:[^\s;"'\\]|\\[^nrt"'])*)`)},
	{"setx", regexp.MustCompile(`(?i)(\bsetx(?:\.exe)?[ \t]+(?:/m[ \t]+)?[a-z_][a-z0-9_]*[ \t]+)((?:[^\s"';&|\\]|\\[^nrt"'])+)`)},
	{"set -", regexp.MustCompile(`(\bset[ \t]+(?:-[a-zA-Z][ \t]+)*-[a-zA-Z]*x[a-zA-Z]*(?:[ \t]+-[a-zA-Z])*[ \t]+[A-Za-z_][A-Za-z0-9_]*[ \t]+)((?:[^\s"';&|\\]|\\[^nrt"'])+)`)},
	{"env:", regexp.MustCompile(`(?i)(\b(?:set-item|si|new-item|ni|set-content|sc)[ \t]+(?:-path[ \t]+)?["']?env:\\?[a-z_][a-z0-9_()]*["']?[ \t]+(?:-value[ \t]+)?)(` + powerLiteral + `|(?:[^\s"';&|\\]|\\[^nrt"'])+)`)},
	{"_pass", regexp.MustCompile(`(?i)(_pass[ \t]*[:=][ \t]*)([^\s"'` + "`" + `,;{}\[\]<>=:()][^\s"'` + "`" + `,;{}<>]*)`)},
}

func bareSettings(text string) []edit {
	if bareWords.find(text) < 0 {
		return nil
	}
	var edits []edit
	lower := strings.ToLower(text)
	for _, p := range bareRes {
		if !strings.Contains(lower, p.word) {
			continue
		}
		for _, at := range p.re.FindAllStringSubmatchIndex(text, -1) {
			v := text[at[4]:at[5]]
			if notEnvValue(v) || p.word == "_pass" && plainPass(text[at[2]:at[3]], v, text[at[5]:]) {
				continue
			}
			edits = append(edits, edit{at[4], at[5], redacted})
		}
	}
	return union(edits)
}

// plainPass reports a value of a name such as render_pass that is part of a program.
func plainPass(name, v, next string) bool {
	spaced := strings.HasSuffix(name, "= ") && strings.Contains(name, " =")
	if !spaced && strings.HasPrefix(next, " ") && !hasDigit(v) {
		return true // forward_pass: computes the logits
	}
	return smallHexRe.MatchString(v) || notSecret(v) || plainValueRe.MatchString(v) ||
		spaced && !hasDigit(v) || strings.HasSuffix(strings.ToLower(v), "pass") || spaced && strings.ContainsAny(v, "(")
}

// plistRe matches a name and its text in a property list, on one line or two, and the
// same in the settings of Java and .NET.
var plistRe = regexp.MustCompile(`(?i)((?:<key>[^<>]*` + sensitiveWord + `</key>|<name>[^<>]*` + sensitiveWord + `</name>|<setting\s+name="[^"<>]*` + sensitiveWord + `"[^<>]*>)\s*(?:\d+[:|\t]\s*)?<(?:string|value)>)([^<>]+)</(?:string|value)>`)

func otherLiterals(line string, start int) []edit {
	var edits []edit
	lower := strings.ToLower(line)
	for _, p := range otherLiteralRes {
		if !strings.Contains(lower, p.word) {
			continue
		}
		for _, at := range p.re.FindAllStringSubmatchIndex(line, -1) {
			v := line[at[4]:at[5]]
			if !notEnvValue(v) && !isPlaceholder(v) && (p.word != "</" && p.word != "value" || !isLabel(strings.Trim(v, "\"'"))) {
				edits = append(edits, edit{start + at[4], start + joinedEnd(line, 0, at[4], at[5]), redacted})
			}
		}
	}
	return edits
}

// plistSecrets finds the texts that a key in a property list gives away.
func plistSecrets(text string) []edit {
	if !strings.Contains(text, "</key>") && !strings.Contains(text, "</name>") && !strings.Contains(text, "<setting") {
		return nil
	}
	var edits []edit
	for _, at := range plistRe.FindAllStringSubmatchIndex(text, -1) {
		if v := text[at[4]:at[5]]; !notSecret(v) && !isLabel(v) {
			edits = append(edits, edit{at[4], at[5], redacted})
		}
	}
	return edits
}
