package mcp

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// envNames is what a block of environment variables is called. A longer name can
// end with it, as in containerEnv, x-app-env or build_env, but build-env is the
// name of a job or a service.
const envNames = `(?:x-(?:[a-z0-9_.\-]*[_.\-])?|[a-z0-9_]*_|container|remote|build|extra|process\.)?(?:env|environ|environment|environment_?variables?|env_?var(?:iable)?s?)`

var (
	// The name of an object or list of variables, in JSON, escaped or not, in
	// code, in YAML's one-line form or in TOML. Group 1 is the name, 2 the bracket.
	envObjectRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_.\-"'\\]|\\*["'])(` + envNames + `\\*["']?\s*(?::=|=>|[:=])\s*(?:[&!]\S+\s+)?(?:map\[string\]string|\[\]string)?)([{\[])|(?:^|\n|\\n)((?:[^\s{}"']*\d[:\-|\t]|[ \t]*\d+[ \t]*[|│┃]?|[+\-|>])?[ \t]*env(?:ironment)?[ \t]+)(\{)`)
	// The start of such a name or of ENV in a Dockerfile, for text behind a border.
	envNameRe = regexp.MustCompile(`(?i)^["'\\]*` + envNames + `\\*["']?\s*[:=]|^(?-i:ENV)[ \t]+[A-Za-z_]`)
	// env: or environment: opening a YAML block. An anchor, a tag or a comment can
	// follow the name.
	envBlockRe = regexp.MustCompile(`(?i)^([\s+\-|>]*(?:\d+:\s)?\s*)(?:- )?["']?` + envNames + `["']?\s*:\s*(?:[&!]\S+\s*)*(?:[|>][+\-0-9]*\s*)?(?:#.*)?$`)

	// [env] and [env.production] in TOML, [app:vars] in an inventory.
	envSectionRe = regexp.MustCompile(`(?i)^\s*\[\[?(?:[^\[\]]*[.:])?["']?(?:env|environment|vars|(?:env|environment)[_\-]?var(?:iable)?s)["']?(?:\.[^\[\]]*)?\]\]?\s*(?:#.*)?$`)
	sectionRe    = regexp.MustCompile(`^\s*\[\[?[^\[\],=]+\]\]?\s*(?:#.*)?$`)
	sectionSetRe = regexp.MustCompile(`^(\s*(?:"[^"]+"|'[^']+'|[A-Za-z0-9_.\-]+)\s*=\s*)(\S.*)$`)
	blankLineRe  = regexp.MustCompile(`^\s*(?:[#;].*)?$`)

	// ENV in a Dockerfile, with one name and its value or a list of assignments.
	// A sentence can start with ENV as well, so a name of small letters without "="
	// has one word as its value.
	dockerEnvRe  = regexp.MustCompile(`^(\s*ENV[ \t]+(?:[A-Za-z_][A-Za-z0-9_]*[ \t]*=[ \t]*|[A-Z_][A-Z0-9_]*[ \t]+))(\S.*)$`)
	dockerWordRe = regexp.MustCompile(`^(\s*ENV[ \t]+[A-Za-z_][A-Za-z0-9_]*[ \t]+)(\S+\s*\\?\s*)$`)

	// ${NAME:-default} and its other forms.
	defaultRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*):?[\-=]`)

	// Defaults that a script needs to be understood: a count, a switch or a folder.
	plainDefaultRe = regexp.MustCompile(`^(?:[0-9]{1,5}|true|false|yes|no|on|off|unset|none|null|(?:~|\$HOME|\$\{HOME\}|\$PWD|\$\{PWD\}|\.)?(?:/[a-z_.\-]{1,20})+/?)$`)

	// A match as grep -n prints it, with the file's name or without, and what a
	// line looks like that is numbered in another way.
	matchLineRe    = regexp.MustCompile(`^(?:(.+?):)?(\d+):`)
	numberedLineRe = regexp.MustCompile(`^(?:\S*?-)?(\d+)-|^\s*(\d+)[ \t]*[|│┃][ \t]?|^\s*(\d+)[ \t]`)
)

// envObjects finds objects and lists of environment variables, up to the bracket
// that closes them. A bracket inside a string closes nothing: one "${HOME}" must
// not show the rest of the block.
func envObjects(text string) []edit {
	if !strings.ContainsAny(text, "{[") {
		return nil
	}
	var edits []edit
	var places *blocks
	for from, name := 0, 0; ; {
		// The pattern is slow, so it only sees the places where it can match.
		if name = nextEnv(text, name); name < 0 {
			return edits
		}
		size, sign := envSign(text[name:])
		if !sign {
			name += len("env")
			continue
		}
		first := max(from, name-200)
		if i := strings.LastIndexByte(text[first:name], '\n'); i >= 0 {
			first += i
		}
		at := envObjectRe.FindStringSubmatchIndex(text[first:min(name+size+200, len(text))])
		if at == nil {
			name += len("env")
			continue
		}
		start := first + max(at[4], at[8])
		if strings.HasPrefix(text[start:], redacted) {
			from, name = start+len(redacted), start+len(redacted)
			continue
		}
		if places == nil {
			places = newBlocks(text)
		}
		end := places.end(start)
		if inside := strings.TrimRight(strings.TrimSpace(text[start+1:end]), "]}"); strings.TrimSpace(inside) != "" {
			edits = append(edits, edit{start, end, `"` + redacted + `"`})
		}
		from, name = end, end
	}
}

// nextEnv returns the next place from which text reads "env" in any case, or -1.
func nextEnv(text string, from int) int {
	for i := from; i+3 <= len(text); i++ {
		if text[i]|0x20 == 'e' && text[i+1]|0x20 == 'n' && text[i+2]|0x20 == 'v' {
			return i
		}
	}
	return -1
}

// envSign reports text that starts with the end of a name and then has the sign
// before its value or the bracket itself, and how far that is.
func envSign(text string) (size int, ok bool) {
	i := 0
	for i < len(text) && (isNameByte(text[i]) || strings.IndexByte("\\\"'", text[i]) >= 0) {
		i++
	}
	for i < len(text) && strings.IndexByte(" \t\r\n\f", text[i]) >= 0 {
		i++
	}
	if i == len(text) || strings.IndexByte(":={", text[i]) < 0 {
		return 0, false
	}
	for i++; i < len(text) && strings.IndexByte(" \t\r\n\f=>", text[i]) >= 0; i++ {
	}
	return i, true
}

// blocks finds where the blocks of one text end, from the first to the last. It
// keeps what it learned about the text, since that can hold many blocks.
type blocks struct {
	text        string
	line, eol   int // the line of the last block
	read        int // up to where that line was read
	ticks, open bool
	hunk        int // the next part of a diff, at or after eol
	firstHunk   int
	run         int // the end of the lines that grep printed from one place
	cut         int // how many blocks had no end of their own
}

func newBlocks(text string) *blocks {
	b := &blocks{text: text, eol: -1, hunk: -1, firstHunk: strings.Index(text, "\n@@ ")}
	if strings.HasPrefix(text, "@@ ") {
		b.firstHunk = 0
	}
	return b
}

// moveTo reads the line up to from: whether it is inside "`" and inside a JSON string.
func (b *blocks) moveTo(from int) {
	if from >= b.eol {
		b.line = strings.LastIndexByte(b.text[:from], '\n') + 1
		b.eol = from + len(firstLine(b.text[from:]))
		b.read, b.ticks, b.open = b.line, false, false
	}
	for ; b.read < from; b.read++ {
		switch b.text[b.read] {
		case '\\':
			b.read++
		case '`':
			b.ticks = !b.ticks
		case '"':
			b.open = !b.open
		}
	}
	if b.hunk < from {
		b.hunk = len(b.text)
		if at := hunkRe.FindStringIndex(b.text[from:]); at != nil {
			b.hunk = from + at[0]
		}
	}
}

// end returns the end of the object or list that starts at from. One that is cut
// short goes on to the end of what it stands in: a file in the output of grep, a
// part of a diff, a code block, a string, or else the text.
func (b *blocks) end(from int) int {
	b.moveTo(from)
	text, line := b.text, b.line
	limit := b.hunk
	if b.ticks {
		// Such a piece of code holds no value yet if it has no quote.
		if i := strings.IndexAny(text[from:min(b.eol, from+4000)], "`\"'"); i >= 0 && text[from+i] == '`' {
			limit = min(limit, from+i)
		}
	}
	if line >= b.run {
		b.run = b.grepEnd()
	}
	if b.run > from {
		limit = min(limit, b.run)
	}
	// In a diff, a changed line stands there twice.
	skip := byte(0)
	switch {
	case text[line] == '-':
		skip = '+'
	case text[line] == '+' || b.firstHunk >= 0 && b.firstHunk < line:
		skip = '-'
	}
	if b.cut > 50 {
		return limit // each one takes a look at all that follows
	}
	if end, ok := closingBracket(text[:limit], from, skip, false); ok {
		return end
	}
	b.cut++
	if end, ok := closingBracket(text[:limit], from, skip, true); ok {
		return end
	}
	if i := strings.Index(text[from:limit], "\n```"); i >= 0 {
		return from + i
	}
	if b.open {
		// The string that holds the block ends here, if it has escapes as JSON does.
		for i := from; i < limit; i++ {
			if text[i] == '\\' {
				i++
			} else if text[i] == '"' {
				if strings.Contains(text[from:i], `\`) {
					return i
				}
				break
			}
		}
	}
	return limit
}

// grepEnd returns the end of the lines from this one on that grep printed from one
// place in a file, or 0 if this line has no number in front.
func (b *blocks) grepEnd() int {
	head := b.text[b.line:min(b.eol, b.line+1000)]
	m := matchLineRe.FindStringSubmatchIndex(head)
	if m == nil {
		return 0
	}
	path := ""
	if m[2] >= 0 {
		path = head[m[2]:m[3]]
	}
	number, _ := strconv.Atoi(head[m[4]:m[5]])
	for next := b.eol; next < len(b.text); {
		number++
		l := firstLine(b.text[next:])
		if strings.TrimSpace(l) == "--" || grepGutter(l, path, number) == 0 && matchLineRe.MatchString(l) {
			return next - 1 // another place or file
		}
		next += len(l)
	}
	return len(b.text)
}

var hunkRe = regexp.MustCompile(`\n(?:@@ -\d|diff --git )`)

// closingBracket returns the end of the object or list that starts at from, if it
// has one. It passes over lines that start with skip. If short is set, a quote that
// its line does not close opens no string.
func closingBracket(text string, from int, skip byte, short bool) (end int, ok bool) {
	depth := 0
	quote, level := byte(0), 0 // the open string, and the backslashes before its quote
	run := 0                   // the backslashes just before this byte
	for i := from; i < len(text); i++ {
		c := text[i]
		if c == '\\' {
			run++
			continue
		}
		blank := i > 0 && strings.IndexByte(" \t\n", text[i-1]) >= 0
		switch {
		case c == '\n' && skip != 0 && i+1 < len(text) && text[i+1] == skip:
			i += len(strings.TrimSuffix(firstLine(text[i+1:]), "\n"))
		case quote == 0 && blank && (c == '#' || strings.HasPrefix(text[i:], "//")):
			// A bracket in a comment closes nothing either.
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		case quote == 0 && blank && strings.HasPrefix(text[i:], "/*") && strings.Contains(text[i:], "*/"):
			i += strings.Index(text[i:], "*/") + 1
		case quote != 0:
			// In JSON text inside a string, \" ends a string and \\\" does not.
			if c == quote && run%(2*level+2) == level || c == '\n' && (quote == '\'' || short && quote == '"') {
				quote = 0
			}
		case c == '"' || c == '`' && run == 0 || c == '\'' && !isNameByte(text[i-1]): // not the one in don't
			quote, level = c, run
			if level&(level+1) != 0 { // no number of backslashes that JSON writes
				level = 0
			}
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			if depth--; depth == 0 {
				return i + 1, true
			}
		}
		run = 0
	}
	return 0, false
}

// hideEnvSections hides the values of a TOML or INI section that holds variables,
// and those after ENV in a Dockerfile.
func hideEnvSections(lines []string) {
	hide := func(i, gutter int, re *regexp.Regexp) {
		lines[i] = lines[i][:gutter] + replaceValue(re, lines[i][gutter:], func(v string) bool { return strings.HasPrefix(v, "[REDACTED") })
	}
	for i := 0; i < len(lines); i++ {
		gutter := len(gutterRe.FindString(lines[i]))
		line := lines[i][gutter:]
		docker := dockerEnvRe
		if !docker.MatchString(line) {
			docker = dockerWordRe
		}
		if strings.Contains(line, "ENV") && docker.MatchString(line) {
			more := strings.HasSuffix(strings.TrimSpace(line), `\`)
			hide(i, gutter, docker)
			for more && i+1 < len(lines) {
				i++
				if blankLineRe.MatchString(lines[i][len(gutterRe.FindString(lines[i])):]) {
					continue // Docker passes over it
				}
				more = strings.HasSuffix(strings.TrimSpace(lines[i]), `\`)
				lines[i] = hideLine(lines[i])
			}
			continue
		}
		if !strings.Contains(line, "[") || !envSectionRe.MatchString(line) {
			continue
		}
		for i+1 < len(lines) {
			gutter := len(gutterRe.FindString(lines[i+1]))
			line := lines[i+1][gutter:]
			m := sectionSetRe.FindStringSubmatch(line)
			if m == nil && !blankLineRe.MatchString(line) || sectionRe.MatchString(line) {
				break // the next section, or text that is no settings file
			}
			i++
			if m == nil {
				continue
			}
			open := valueOpen{}
			open.read(m[2])
			hide(i, gutter, sectionSetRe)
			for open.more() && i+1 < len(lines) {
				i++
				open.read(lines[i])
				lines[i] = hideLine(lines[i])
			}
		}
	}
}

// valueOpen tells whether a TOML value goes on after its line.
type valueOpen struct {
	brackets int
	quote    string // the quotes of a text over several lines that is open
}

// read takes in one more line. A bracket in a string or a comment counts for nothing.
func (v *valueOpen) read(line string) {
	quote := v.quote
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != "":
			if c == '\\' && quote[0] == '"' {
				i++
			} else if strings.HasPrefix(line[i:], quote) {
				i += len(quote) - 1
				quote = ""
			}
		case c == '"' || c == '\'':
			quote = line[i : i+1]
			if three := strings.Repeat(quote, 3); strings.HasPrefix(line[i:], three) {
				quote = three
				i += 2
			}
		case c == '#':
			i = len(line)
		case c == '[' || c == '{':
			v.brackets++
		case c == ']' || c == '}':
			v.brackets--
		}
	}
	v.quote = ""
	if len(quote) == 3 {
		v.quote = quote
	}
}

func (v *valueOpen) more() bool { return v.quote != "" || v.brackets > 0 }

// hasDefault reports a reference that also gives a value, as in ${NAME:-value}.
func hasDefault(value string) bool {
	at := defaultRe.FindStringIndex(value)
	return at != nil && at[1] < len(value) && value[at[1]] != '}' && value[at[1]] != '$' && !strings.HasPrefix(value[at[1]:], "[REDACTED")
}

// variableDefaults finds the values that ${NAME:-value} gives to environment
// variables and to names that sound secret.
func variableDefaults(text string) []edit {
	var edits []edit
	nested := 0
	for from := 0; ; {
		at := defaultRe.FindStringSubmatchIndex(text[from:])
		if at == nil {
			return edits
		}
		name, start := text[from+at[2]:from+at[3]], from+at[1]
		from = start
		if name != strings.ToUpper(name) && !sensitiveNameRe.MatchString(name) {
			continue
		}
		end := defaultEnd(text, start)
		value := text[start:end]
		if nested < 20 && isReference(value) {
			nested++
			continue // that variable's default is judged by itself
		}
		nested = 0
		if value == "" || strings.HasPrefix(value, redacted) || plainDefaultRe.MatchString(value) && !sensitiveNameRe.MatchString(name) {
			continue
		}
		edits = append(edits, edit{start, end, redacted})
		from = end
	}
}

// defaultEnd returns the end of the default that starts at start: its bracket, one
// that is not quoted or escaped, or the end of the line.
func defaultEnd(text string, start int) int {
	depth, last := 1, 0
	var quote byte
	for i := start; i < len(text) && text[i] != '\n'; i++ {
		switch c := text[i]; {
		case c == '\\' && i+1 < len(text) && text[i+1] == '}':
			i++
		case c == quote:
			quote = 0
		case quote == 0 && i == start && (c == '"' || c == '\''):
			quote = c
		case c == '{':
			depth++
		case c == '}':
			if depth--; depth <= 0 && last == 0 {
				last = i // where it ends if nothing closes the quote
			}
			if depth <= 0 && quote == 0 {
				return i
			}
			if quote != 0 {
				depth = max(depth, 1)
			}
		}
	}
	if last > 0 {
		return last
	}
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		return start + i
	}
	return len(text)
}

var referenceRe = regexp.MustCompile(`^["']?\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*(?:\}|:?[\-=].*\}))["']?$`)

// isReference reports a value that is one variable and nothing else.
func isReference(value string) bool {
	if !referenceRe.MatchString(value) {
		return false
	}
	depth, ends := 0, 0
	for i := range len(value) {
		switch value[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				ends++
			}
		}
	}
	return ends <= 1
}

// hideNumberedLines runs rules on lines without what grep -A, bat and others put
// before them. There "6-" stands before a line and "5:" before the
// one that matched, so neither the block nor its indentation shows.
func hideNumberedLines(lines []string, rules func(lines []string)) {
	judge := func(first int, gutters []int) {
		texts := make([]string, len(gutters))
		for i, g := range gutters {
			texts[i] = lines[first+i][g:]
		}
		rules(texts)
		for i, text := range texts {
			lines[first+i] = lines[first+i][:gutters[i]] + text
		}
	}
	hideNamedLines(lines, judge)
	for i := 0; i < len(lines); {
		if !strings.ContainsAny(lines[i], "0123456789") {
			i++
			continue
		}
		// A match gives the file's name, which can hold spaces and numbers.
		if m := matchLineRe.FindStringSubmatchIndex(lines[i]); m != nil {
			path := ""
			if m[2] >= 0 {
				path = lines[i][m[2]:m[3]]
			}
			number, _ := strconv.Atoi(lines[i][m[4]:m[5]])
			first, gutters, context := i, []int{m[1]}, false
			for first > 0 && number-(i-first)-1 > 0 {
				g := grepGutter(lines[first-1], path, number-(i-first)-1)
				if g == 0 {
					break
				}
				first, gutters, context = first-1, append(gutters, g), true
			}
			slices.Reverse(gutters)
			next := i + 1
			for next < len(lines) {
				g := grepGutter(lines[next], path, number+next-i)
				if g == 0 {
					break
				}
				context = context || lines[next][g-1] == '-'
				gutters, next = append(gutters, g), next+1
			}
			if context || path != "" {
				judge(first, gutters)
			}
			i = next
			continue
		}
		// Without one, take lines whose numbers follow each other.
		var gutters []int
		last, spaced := 0, false
		for j := i; j < len(lines) && !matchLineRe.MatchString(lines[j]); j++ {
			m := numberedLineRe.FindStringSubmatchIndex(lines[j])
			if m == nil {
				break
			}
			at := max(m[2], m[4], m[6])
			number, err := strconv.Atoi(lines[j][at:max(m[3], m[5], m[7])])
			if err != nil || len(gutters) > 0 && number != last+1 {
				break
			}
			last, spaced = number, spaced || m[6] >= 0
			gutters = append(gutters, m[1])
		}
		// A number and a space can start any line of text.
		if len(gutters) > 0 && (!spaced || len(gutters) > 1) {
			judge(i, gutters)
		}
		i += max(len(gutters), 1)
	}
}

// grepGutter returns the length of what grep puts before line number of a file,
// or 0 if this is not that line.
func grepGutter(line, path string, number int) int {
	rest := line
	if path != "" {
		var ok bool
		if rest, ok = strings.CutPrefix(line, path); !ok || rest == "" || rest[0] != ':' && rest[0] != '-' {
			return 0
		}
		rest = rest[1:]
	}
	rest, ok := strings.CutPrefix(rest, strconv.Itoa(number))
	if !ok || rest == "" || rest[0] != ':' && rest[0] != '-' {
		return 0
	}
	return len(line) - len(rest) + 1
}

// hideNamedLines does the same for grep -A without -n, which puts only the name of
// the file in front: "a.yaml:" before a match and "a.yaml-" before other lines.
func hideNamedLines(lines []string, judge func(first int, gutters []int)) {
	gutter := func(i int, path string) bool {
		return i >= 0 && i < len(lines) && len(lines[i]) > len(path) && strings.HasPrefix(lines[i], path) && strings.IndexByte(":-", lines[i][len(path)]) >= 0
	}
	for i := 0; i < len(lines); i++ {
		size := strings.IndexByte(lines[i], ':')
		if size <= 0 || size == len(lines[i])-1 && i+1 == len(lines) {
			continue
		}
		path := lines[i][:size]
		if !strings.ContainsAny(path, "./") || !gutter(i+1, path) && !gutter(i-1, path) {
			continue
		}
		first, end := i, i+1
		for gutter(first-1, path) && lines[first-1][size] == '-' {
			first--
		}
		for gutter(end, path) {
			end++
		}
		gutters := make([]int, end-first)
		for j := range gutters {
			gutters[j] = size + 1
		}
		judge(first, gutters)
		i = end - 1
	}
}
