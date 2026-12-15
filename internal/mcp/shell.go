package mcp

import (
	"regexp"
	"strings"
)

// A command that prints a variable may print one it inherited from the
// environment. printsInherited clears only commands that certainly set every
// variable they print: it reads the simple parts of shell syntax, and whatever
// it can't follow counts as printing an inherited value.

var (
	// What a command prints from its own arguments, and the variables in that. A
	// backslash may escape a quote or a line end, inside quotes or out. The rest
	// of the line counts as printed too, in case nested quotes end a match early.
	printsRe  = regexp.MustCompile(`(?:\b(?:echo|printf|print)\b|<<<)(?:"(?:[^"\\]|\\[\s\S])*"|'[^']*'|\\"(?:\\{3}"|[^"\\]|\\[^"])*\\"|\\[\s\S]|[^;|&\n"'\\])*(?:"(?:[^"\\\n]|\\[\s\S])*|'[^'\n]*)?`)
	varRe     = regexp.MustCompile(`\$(?:\{[!#]?)?([A-Za-z_][A-Za-z0-9_]*)`)
	heredocRe = regexp.MustCompile(`<<-?[ \t]*([A-Za-z_][A-Za-z0-9_]*)[^\n]*\n`)
	// ${!name} prints the variable that another one names.
	indirectRe = regexp.MustCompile(`\$\{[!(]`)
	assignRe   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]=]*\])?(\+?)=`)
	nameRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// An option of read that takes the next word as its value.
	readOptionRe = regexp.MustCompile(`^-[a-zA-Z]*[dinNptu]$`)
)

// shellVars are set by the shell itself, not inherited from the environment.
var shellVars = map[string]bool{"RANDOM": true, "SECONDS": true, "LINENO": true, "BASHPID": true, "PIPESTATUS": true, "EPOCHSECONDS": true, "EPOCHREALTIME": true, "status": true, "pipestatus": true}

func printsInherited(command string) bool {
	var s *shellScript
	for _, printed := range printedText(command) {
		text := command[printed.from:printed.to]
		if indirectRe.MatchString(text) {
			return true
		}
		for _, m := range varRe.FindAllStringSubmatchIndex(text, -1) {
			if s == nil {
				s = readShell(command)
			}
			if !s.local(text[m[2]:m[3]], printed.from+m[0]) {
				return true
			}
		}
	}
	return false
}

// printedText finds the parts of a command that it may print.
func printedText(command string) []span {
	var found []span
	done := 0
	for _, at := range printsRe.FindAllStringIndex(command, -1) {
		end := at[1]
		if i := strings.IndexByte(command[end:], '\n'); i >= 0 {
			end += i
		} else {
			end = len(command)
		}
		if start := max(at[0], done); start < end {
			found = append(found, span{start, end})
			done = end
		}
	}
	// A here-document whose delimiter has no quotes.
	for _, at := range heredocRe.FindAllStringSubmatchIndex(command, -1) {
		from, end := at[1], at[1]
		for end < len(command) {
			line := firstLine(command[end:])
			if strings.TrimSpace(line) == command[at[2]:at[3]] {
				break
			}
			end += len(line)
		}
		found = append(found, span{from, end})
	}
	return found
}

// span is part of a command, from its first byte to just after its last.
type span struct{ from, to int }

func (s span) has(i int) bool { return s.from <= i && i < s.to }

type shellScript struct {
	text string
	// failed means that the text was not understood, so nothing is known.
	failed bool
	// sets holds, for each variable, where the value that the command gave it is
	// certain to be there.
	sets map[string][]span
	// values holds the text that each assignment takes its value from.
	values map[string][]span
	// quoted spans belong to another program: the shell does not expand them.
	quoted []span
	blocks []*block
	pos    int
	tries  int
}

// block is a list of commands that run in order: a script, a loop body, a
// branch, a group.
type block struct {
	kind  string // the word that opened it
	sets  []pending
	chain []pending // set after "&&", certain only until this list ends

	words  []word // of the current command
	piped  bool   // the current command comes after a pipe
	either bool   // "||" came earlier in this list
	and    bool   // "&&" did
	input  bool   // the current command reads a file, which may be missing
	lists  int    // lists finished so far

	// header names the variables that a loop or condition sets for the block
	// after it.
	header []string
}

type pending struct {
	name string
	from int
}

type word struct {
	span
	text string
}

func readShell(text string) *shellScript {
	s := &shellScript{text: text, sets: map[string][]span{}, values: map[string][]span{}}
	s.script(span{0, len(text)})
	if s.failed {
		return s
	}
	// A value that uses an inherited variable is as good as inherited, and so is
	// one that uses such a value in turn.
	for changed := true; changed; {
		changed = false
		for name, values := range s.values {
			for _, value := range values {
				if s.sets[name] != nil && s.inherits(value) {
					delete(s.sets, name)
					changed = true
				}
			}
		}
	}
	return s
}

func (s *shellScript) inherits(value span) bool {
	text := s.text[value.from:value.to]
	if indirectRe.MatchString(text) {
		return true
	}
	for _, m := range varRe.FindAllStringSubmatchIndex(text, -1) {
		if !s.local(text[m[2]:m[3]], value.from+m[0]) {
			return true
		}
	}
	return false
}

// local reports a variable that at this offset certainly holds a value the
// command gave it.
func (s *shellScript) local(name string, at int) bool {
	if shellVars[name] {
		return true
	}
	if s.failed || sensitiveNameRe.MatchString(name) || at > 0 && s.text[at-1] == '\\' {
		return false
	}
	inner := span{0, len(s.text)}
	for _, q := range s.quoted {
		if q.has(at) && q.to-q.from <= inner.to-inner.from {
			inner = q
		}
	}
	for _, set := range s.sets[name] {
		if set.has(at) && inner.has(set.from) {
			return true
		}
	}
	return false
}

func (s *shellScript) fail() { s.failed = true }

func (s *shellScript) top() *block { return s.blocks[len(s.blocks)-1] }

func (s *shellScript) open(kind string) { s.blocks = append(s.blocks, &block{kind: kind}) }

// close ends the innermost block. Its variables may not be set after it.
func (s *shellScript) close() *block {
	b := s.top()
	s.endCommand("")
	s.endList()
	s.keep(b.sets)
	s.blocks = s.blocks[:len(s.blocks)-1]
	return b
}

func (s *shellScript) keep(sets []pending) {
	for _, p := range sets {
		if p.from < s.pos {
			s.sets[p.name] = append(s.sets[p.name], span{p.from, s.pos})
		}
	}
}

// script reads the commands in one span, which may be a quoted script.
func (s *shellScript) script(in span) {
	if s.tries++; s.tries > 20 {
		s.fail()
		return
	}
	outerText, outerPos, outerBlocks := s.text, s.pos, s.blocks
	s.text, s.pos, s.blocks = s.text[:in.to], in.from, nil
	s.open("")
	s.commands()
	if len(s.blocks) != 1 {
		s.fail()
	}
	if !s.failed {
		s.close()
	}
	s.text, s.pos, s.blocks = outerText, outerPos, outerBlocks
}

func (s *shellScript) commands() {
	type heredoc struct {
		delimiter         string
		tabs, quoted, run bool
	}
	var heredocs []heredoc
	for !s.failed && s.pos < len(s.text) {
		b := s.top()
		switch c := s.text[s.pos]; c {
		case ' ', '\t', '\r':
			s.pos++
		case '\\':
			if s.at("\\\n") {
				s.pos += 2
				continue
			}
			s.command(s.word())
		case '#':
			if i := strings.IndexByte(s.text[s.pos:], '\n'); i >= 0 {
				s.pos += i
			} else {
				s.pos = len(s.text)
			}
		case '\n':
			s.pos++
			// After "a |" or "a &&" the list goes on.
			if len(b.words) > 0 {
				s.endCommand("")
				s.endList()
			} else if !b.piped && !b.and && !b.either {
				s.endList()
			}
			for _, h := range heredocs {
				from := s.pos
				for {
					if s.pos >= len(s.text) {
						s.fail()
						return
					}
					start := s.pos
					line := firstLine(s.text[s.pos:])
					s.pos += len(line)
					line = strings.TrimRight(line, "\r\n")
					if h.tabs {
						line = strings.TrimLeft(line, "\t")
					}
					if line == h.delimiter {
						body := span{from, start}
						if h.quoted {
							s.quoted = append(s.quoted, body)
						}
						if h.run {
							s.script(body)
						}
						break
					}
				}
			}
			heredocs = nil
		case ';':
			s.pos++
			if s.at(";") { // only in case
				s.fail()
			}
			s.endCommand("")
			s.endList()
		case '&':
			switch {
			case s.at("&&"):
				s.pos += 2
				s.endCommand("&&")
				b.and, b.piped = true, false
			case s.at("&>"):
				s.pos++
			default:
				s.pos++
				s.endCommand("&")
				s.endList()
			}
		case '|':
			switch {
			case s.at("||"):
				s.pos += 2
				s.endCommand("||")
				s.keep(b.chain)
				b.chain, b.either, b.piped = nil, true, false
			default:
				s.pos++
				if s.at("&") {
					s.pos++
				}
				s.endCommand("|")
				b.piped = true
			}
		case '(':
			if s.at("((") {
				if len(b.words) > 0 {
					s.fail()
				}
				from := s.pos
				s.skipBrackets()
				b.words = append(b.words, word{span{from, s.pos}, "(("})
				continue
			}
			s.pos++
			s.open("(")
		case ')':
			if b.kind != "(" {
				s.fail()
				return
			}
			s.close()
			s.pos++
			s.top().words = append(s.top().words, word{span{s.pos, s.pos}, ")"})
		case '<', '>':
			if s.at("<(") || s.at(">(") {
				s.pos++
				s.skipBrackets()
				continue
			}
			if s.at("<<") && !s.at("<<<") {
				s.pos += 2
				h := heredoc{tabs: s.at("-")}
				if h.tabs {
					s.pos++
				}
				s.blanks()
				w := s.word()
				h.delimiter = strings.Trim(w.text, `"'`)
				// Without quotes, this shell expands the text before the other
				// one runs it.
				h.quoted = w.text != h.delimiter
				h.run = h.quoted && len(b.words) > 0 && runsShell(b.words)
				if h.delimiter == "" || strings.ContainsAny(h.delimiter, "\\\"'$`") {
					s.fail()
				}
				heredocs = append(heredocs, h)
				continue
			}
			here := s.at("<<<")
			b.input = b.input || c == '<' && !here && !strings.HasPrefix(strings.TrimLeft(s.text[s.pos+1:], " \t"), "<(")
			for s.pos < len(s.text) && strings.IndexByte("<>&|", s.text[s.pos]) >= 0 {
				if s.at("<(") || s.at(">(") {
					break
				}
				s.pos++
			}
			s.blanks()
			if s.at("<(") || s.at(">(") {
				continue
			}
			s.word() // the file or the text
		default:
			s.command(s.word())
		}
	}
	if len(heredocs) > 0 {
		s.fail()
	}
}

// command takes the next word of a command, which may be a shell keyword.
func (s *shellScript) command(w word) {
	b := s.top()
	if s.failed {
		return
	}
	if len(b.words) > 0 {
		b.words = append(b.words, w)
		return
	}
	// next closes the block before a keyword and opens the one after it.
	next := func(kind string, after ...string) {
		for _, opener := range after {
			if b.kind == opener {
				header := s.close().header
				s.open(kind)
				if kind == "then" || kind == "do" {
					for _, name := range header {
						s.top().sets = append(s.top().sets, pending{name, s.pos})
					}
				}
				return
			}
		}
		s.fail()
	}
	end := func(opener string) {
		if b.kind != opener {
			s.fail()
			return
		}
		s.close()
		s.top().words = append(s.top().words, w)
	}
	switch w.text {
	case "!", "time":
	case "if", "while", "until", "{":
		s.open(w.text)
	case "then":
		next("then", "if")
	case "elif":
		next("if", "then")
	case "else":
		next("else", "then")
	case "do":
		next("do", "while", "until", "for")
	case "fi":
		if b.kind == "else" {
			end("else")
		} else {
			end("then")
		}
	case "done":
		end("do")
	case "}":
		end("{")
	case "for":
		s.forHeader()
	case "[[":
		i := strings.Index(s.text[s.pos:], " ]]")
		if i < 0 {
			s.fail()
			return
		}
		s.pos += i + len(" ]]")
		b.words = append(b.words, w)
	case "case", "select", "function", "eval", "source", ".", "coproc", "unset", "trap", "alias":
		s.fail()
	default:
		b.words = append(b.words, w)
	}
}

// forHeader reads "name in words" after "for", up to its "do".
func (s *shellScript) forHeader() {
	s.blanks()
	name := s.word()
	s.blanks()
	in := s.word()
	if !nameRe.MatchString(name.text) || in.text != "in" {
		s.fail()
		return
	}
	from := s.pos
	for !s.failed {
		s.blanks()
		if s.pos >= len(s.text) || s.text[s.pos] == ';' || s.text[s.pos] == '\n' {
			break
		}
		if strings.IndexByte("&|()<>", s.text[s.pos]) >= 0 {
			s.fail()
		}
		s.word()
	}
	s.values[name.text] = append(s.values[name.text], span{from, s.pos})
	s.open("for")
	s.top().header = []string{name.text}
}

// endCommand notes which variables the command that ends here has set.
func (s *shellScript) endCommand(operator string) {
	b := s.top()
	words, input := b.words, b.input
	b.words, b.input = nil, false
	names := s.assigned(words, input)
	if b.piped || b.either || operator == "|" || operator == "&" {
		return
	}
	if len(b.header) == 0 && b.lists == 0 && !b.and && (b.kind == "if" || b.kind == "while" || b.kind == "until") {
		b.header = names
	}
	for _, name := range names {
		if b.and {
			b.chain = append(b.chain, pending{name, s.pos})
		} else {
			b.sets = append(b.sets, pending{name, s.pos})
		}
	}
}

func (s *shellScript) endList() {
	b := s.top()
	s.keep(b.chain)
	b.chain, b.and, b.either, b.piped = nil, false, false, false
	b.lists++
}

// assigned returns the variables that a command sets in this shell. It also
// notes every value the command gives a variable, whether or not it lasts.
func (s *shellScript) assigned(words []word, input bool) []string {
	var names []string
	i := 0
	assign := func(w word) bool {
		m := assignRe.FindStringSubmatch(w.text)
		if m == nil {
			return false
		}
		s.values[m[1]] = append(s.values[m[1]], span{w.from + len(m[0]), w.to})
		if m[2] == "" && strings.HasPrefix(w.text, m[1]+"=") {
			names = append(names, m[1])
		}
		return true
	}
	for i < len(words) && assign(words[i]) {
		i++
	}
	if i == len(words) {
		return names
	}
	names = nil // set only for the command that follows
	switch words[i].text {
	case "export", "readonly", "local", "declare", "typeset":
		for _, w := range words[i+1:] {
			assign(w)
		}
		return names
	case "read":
		for i++; i < len(words); i++ {
			switch w := words[i].text; {
			case readOptionRe.MatchString(w):
				i++
			case nameRe.MatchString(w):
				names = append(names, w)
			}
		}
		if input { // a missing file leaves them as they were
			return nil
		}
	case "bash", "sh", "zsh":
		if last := words[len(words)-1]; i+1 < len(words) && strings.HasPrefix(words[len(words)-2].text, "-") && strings.HasSuffix(words[len(words)-2].text, "c") &&
			len(last.text) > 1 && last.text[0] == '\'' && strings.IndexByte(last.text[1:], '\'') == len(last.text)-2 {
			s.script(span{last.from + 1, last.to - 1})
		}
	}
	return names
}

// runsShell reports a shell that reads its script from its input.
func runsShell(words []word) bool {
	switch words[0].text {
	case "bash", "sh", "zsh":
	default:
		return false
	}
	for _, w := range words[1:] {
		if !strings.HasPrefix(w.text, "-") || strings.HasSuffix(w.text, "c") {
			return false
		}
	}
	return true
}

func (s *shellScript) at(prefix string) bool { return strings.HasPrefix(s.text[s.pos:], prefix) }

func (s *shellScript) blanks() {
	for s.pos < len(s.text) && (s.text[s.pos] == ' ' || s.text[s.pos] == '\t' || s.at("\\\n")) {
		if s.text[s.pos] == '\\' {
			s.pos++
		}
		s.pos++
	}
}

// word reads one word, with its quotes.
func (s *shellScript) word() word {
	from := s.pos
	for !s.failed && s.pos < len(s.text) {
		c := s.text[s.pos]
		if c == '(' && s.pos > from && s.text[s.pos-1] == '=' { // a list
			s.skipBrackets()
			continue
		}
		if strings.IndexByte(" \t\r\n;&|()<>", c) >= 0 {
			break
		}
		s.skip()
	}
	if s.pos == from {
		s.fail()
	}
	return word{span{from, s.pos}, s.text[from:min(s.pos, len(s.text))]}
}

// skip moves past one character, quoted string, or expansion.
func (s *shellScript) skip() {
	switch c := s.text[s.pos]; {
	case c == '\\':
		s.pos = min(s.pos+2, len(s.text))
	case c == '\'':
		end := strings.IndexByte(s.text[s.pos+1:], '\'')
		if end < 0 {
			s.fail()
			return
		}
		s.quoted = append(s.quoted, span{s.pos + 1, s.pos + 1 + end})
		s.pos += end + 2
	case c == '"':
		for s.pos++; !s.failed; {
			if s.pos >= len(s.text) {
				s.fail()
				return
			}
			switch s.text[s.pos] {
			case '"':
				s.pos++
				return
			case '\'':
				s.pos++ // an ordinary character here
			default:
				s.skip()
			}
		}
	case c == '`':
		for s.pos++; ; s.pos++ {
			if s.pos >= len(s.text) {
				s.fail()
				return
			}
			switch s.text[s.pos] {
			case '\\':
				s.pos++
			case '`':
				s.pos++
				return
			}
		}
	case s.at("$'"):
		s.fail()
	case s.at("$(") || s.at("${"):
		s.pos++
		s.skipBrackets()
	default:
		s.pos++
	}
}

// skipBrackets moves past a bracket, what is inside it and its closing bracket.
func (s *shellScript) skipBrackets() {
	opening := s.text[s.pos]
	closing := byte(')')
	if opening == '{' {
		closing = '}'
	}
	for s.pos++; !s.failed; {
		if s.pos >= len(s.text) {
			s.fail()
			return
		}
		switch c := s.text[s.pos]; {
		case c == closing:
			s.pos++
			return
		case c == opening:
			s.skipBrackets()
		case opening == '(' && strings.IndexByte(" \t\n;(", s.text[s.pos-1]) >= 0 && (c == '#' || s.at("case ") || s.at("<<")):
			// A comment, a pattern's lone bracket or a here-document.
			s.fail()
		default:
			s.skip()
		}
	}
}
