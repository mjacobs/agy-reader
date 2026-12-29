package mcp

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// edit replaces text[from:to].
type edit struct {
	from, to int
	with     string
}

// passage is text on its way through the redaction patterns. If source is set,
// the text was made from another one: source holds, for each byte and for the
// end of the text, the place in the other text that it came from. hidden then
// lists the parts of the other text that the patterns hid, and pieces, if
// it is not nil, what they judged one by one.
type passage struct {
	text   string
	source []int
	hidden []edit
	pieces []piece
}

// piece is a part of a text that came from [from:to] of the other text.
type piece struct {
	text     string
	from, to int
}

// tracked is s as its own source.
func tracked(s string) passage {
	p := passage{text: s, source: make([]int, len(s)+1)}
	for i := range p.source {
		p.source[i] = i
	}
	return p
}

// apply makes edits, which are in order and do not overlap.
func (p *passage) apply(edits []edit) {
	if len(edits) == 0 {
		return
	}
	var b strings.Builder
	var source []int
	if p.source != nil {
		source = make([]int, 0, len(p.source))
	}
	last := 0
	for _, e := range edits {
		b.WriteString(p.text[last:e.from])
		b.WriteString(e.with)
		if p.source != nil {
			source = append(source, p.source[last:e.from]...)
			for range len(e.with) {
				source = append(source, p.source[e.from])
			}
			p.hidden = append(p.hidden, edit{p.source[e.from], p.source[e.to], e.with})
		}
		last = e.to
	}
	b.WriteString(p.text[last:])
	if p.source != nil {
		p.source = append(source, p.source[last:]...)
	}
	p.text = b.String()
}

// hide replaces each match of re, except its first group and its last tail
// bytes.
func (p *passage) hide(re *regexp.Regexp, with string, tail int) {
	var edits []edit
	for _, at := range re.FindAllStringSubmatchIndex(p.text, -1) {
		from := at[0]
		if len(at) > 2 {
			from = at[3]
		}
		edits = append(edits, edit{from, at[1] - tail, with})
	}
	p.apply(edits)
}

func (p *passage) hideValues(re *regexp.Regexp, keep func(string) bool) {
	p.apply(valueEdits(re, p.text, keep))
}

// hideAlso hides the decoded edits of s besides those that written, which is s
// after redaction, already holds. It hides the union: applying one set after the
// other would not do, because a value that is partly hidden no longer matches
// the pattern that hides the rest.
func hideAlso(s string, written passage, decoded []edit) string {
	have := union(written.hidden)
	all := union(append(slices.Clone(have), decoded...))
	if slices.EqualFunc(have, all, func(a, b edit) bool { return a.from == b.from && a.to == b.to }) {
		return written.text
	}
	p := passage{text: s}
	p.apply(all)
	return p.text
}

// union merges edits that touch or overlap. The longest one of each group
// decides what is shown instead.
func union(edits []edit) []edit {
	edits = slices.DeleteFunc(slices.Clone(edits), func(e edit) bool { return e.from >= e.to })
	slices.SortStableFunc(edits, func(a, b edit) int { return a.from - b.from })
	var out []edit
	longest := 0
	for _, e := range edits {
		size := e.to - e.from
		if len(out) == 0 || e.from > out[len(out)-1].to {
			out = append(out, e)
			longest = size
			continue
		}
		last := &out[len(out)-1]
		last.to = max(last.to, e.to)
		if size > longest {
			last.with, longest = e.with, size
		}
	}
	return out
}

// decodings returns the forms in which someone may read s once its percent
// escapes are decoded: once, twice, and until no escape is left. That limit
// keeps the work in proportion to the text, however deep its escapes are nested.
// An escaped line break ends a line in some readers and is a space in others,
// such as a link's label, so text that has one is returned in both forms. A form
// with a border that a key can follow comes with borders as well.
func decodings(s string) []passage {
	var out []passage
	full := 0
	for _, flat := range []bool{false, true} {
		p, controls := decodeOnce(tracked(s), flat)
		out = append(out, p)
		if hasEscape(p.text) {
			twice, more := decodeOnce(p, flat)
			out = append(out, twice)
			controls = controls || more
			if hasEscape(twice.text) {
				all, more := decodeAll(twice, flat)
				out = append(out, all)
				controls = controls || more
			}
		}
		if !flat { // the last form reads every name decoded
			full = len(out) - 1
			out[full].hidden = cutValues(s, out[full])
		}
		if !controls {
			break
		}
	}
	for i, p := range out {
		for _, b := range withBorders(p) {
			if i == full {
				b.hidden = cutValues(s, b)
			}
			out = append(out, b)
		}
	}
	return out
}

// borderRe matches what stands between two words though it ends in a letter or a
// digit: a terminal code, real or written as in \u001b[1m, ^[[1m or #033[1m, any other
// control character that is written as an escape, and \u0026 or \x26 for "&" or another
// character but a letter, a digit or "_". JSON inside JSON adds backslashes. Borders
// in a row are one. A letter that is itself a terminal code counts only after a real
// ESC: a key can start with it.
var borderRe = regexp.MustCompile(`^(?:(?:\x1b|\\+(?:[eE]|x1[bB]|u001[bB]|0{0,2}33|[ux]\{0*1[bB]\})|\^\[|#033)(?:\[[0-?]*[ -/]*[@-~]|[ -/][0-~]|[78])` +
	`|\x1b[0-~]|\x{9b}[0-?]*[ -/]*[@-~]|#0[0-3][0-7]|\\+(?:[abefnrtv]|00?[0-3][0-7]|[1-3][0-7]|0` +
	`|(?:x|u00)(?:[0-289a-fA-F][0-9a-fA-F]|3[a-fA-F]|40|5[b-eB-E]|60|7[b-fB-F])|u(?:0[1-9a-fA-F]|[1-9a-fA-F][0-9a-fA-F])[0-9a-fA-F]{2}))+`)

// nextBorder finds the first border in text[from:]. It tries borderRe only where one can
// start, which takes a fraction of the time of a search with it.
func nextBorder(text string, from int) []int {
	for ; from < len(text); from++ {
		switch text[from] {
		case '\\', '\x1b', '\xc2', '^', '#':
			if at := borderRe.FindStringIndex(text[from:]); at != nil {
				return []int{from, from + at[1]}
			}
			for text[from] == '\\' && from+1 < len(text) && text[from+1] == '\\' {
				from++ // the run was read whole
			}
		}
	}
	return nil
}

// withBorders returns p as it reads for the patterns if a key can start directly
// after such a border: with marks in its place. It returns nothing if none has the
// start of a key behind it, since most have none and need no second look. The text as
// written must be checked too: \token= can also be a name behind a backslash.
//
// If codes hide a line that is an assignment from the rules for whole lines, a form
// without them follows. It comes besides the first: those rules hide a quoted value
// only to the end of its line, and with its first quote gone the rest would show.
func withBorders(p passage) (forms []passage) {
	if !strings.ContainsAny(p.text, "\\\x1b\u009b") && !strings.Contains(p.text, "^[[") && !strings.Contains(p.text, "#0") {
		return nil
	}
	var keys, lines []byte
	keyed, listed := false, false
	const signs = " \t\r+->|"       // envLineRe passes over them
	line, last, front := 0, 0, true // front: the line has only signs and borders so far
	for at := nextBorder(p.text, 0); at != nil; at = nextBorder(p.text, at[1]) {
		if i := strings.LastIndexByte(p.text[last:at[0]], '\n'); i >= 0 {
			line, last, front = last+i+1, last+i+1, true
		}
		front = front && strings.Trim(p.text[last:at[0]], signs) == ""
		last = at[1]
		end := at[1]
		for end < len(p.text) && isNameByte(p.text[end]) {
			end++
		}
		// The rules for whole lines need a line that is an assignment without its codes.
		assigns := false
		rest := strings.TrimLeft(p.text[at[1]:], signs)
		if front && rest != "" && isNameByte(rest[0]) && strings.ContainsAny(p.text[at[0]:at[1]], "[\x1b\u009b") {
			assigns = envLineRe.MatchString(strings.TrimSuffix(firstLine(rest), "\n"))
		}
		// The rest of proxy-authorization, the longest start with other signs, fits.
		start := p.text[at[1]:min(end+20, len(p.text))]
		key := end > at[1] && (groupsIn(start) != 0 || envNameRe.MatchString(start))
		if keyed, listed = keyed || key, listed || assigns; key || assigns {
			if lines == nil {
				keys, lines = []byte(p.text), []byte(p.text)
			}
			mark := "\f" // a blank, which also ends a value in front of the border
			border := p.text[at[0]:at[1]]
			if i := strings.LastIndexByte(border, '\\') + 1; i < len(border) && (border[i] == 'u' || border[i] == 'x') {
				// A value goes on over a sign, and "&" or "?" opens a parameter.
				if c, err := strconv.ParseInt(border[i+1:], 16, 32); err == nil && c >= ' ' {
					if mark = "#"; c == '&' || c == '?' {
						mark = "&"
					}
				}
			}
			mark = strings.Repeat(mark, at[1]-at[0])
			copy(lines[at[0]:], mark)
			if key {
				copy(keys[at[0]:], mark)
			}
			for i := line; assigns && i < at[0]; i++ {
				if strings.IndexByte(signs, lines[i]) < 0 {
					lines[i] = '\f'
				}
			}
		}
	}
	if keyed {
		forms = append(forms, passage{text: string(keys), source: p.source})
	}
	if listed && string(lines) != string(keys) {
		forms = append(forms, passage{text: string(lines), source: p.source})
	}
	return forms
}

// How a value without quotes ends, the first characters that make it a reference
// rather than a secret, and the characters at which a pattern cuts it short.
// namedValue follows assignmentRe and envAssignRe, queryValue urlQueryRe. Both
// match a security token in an address, which ends where its parameter does.
var (
	namedValue = valueEnd{" \t\r\n\v\f\"'`,;)}]", "$<{=*", " \t\r\n\v\f\"'`,;)}]"}
	queryValue = valueEnd{" \t\r\n\v\f&\"'<>#\\", "", " \t\r\n\v\f&\"'<>#\\"}
	tokenValue = valueEnd{" \t\r\n\v\f&\"'#\\", "", namedValue.cuts + "&<>#\\"}
)

type valueEnd struct{ ends, kept, cuts string }

// namesSecret reports text before a sign, "=" or ":", that names a secret or, for
// "=", an environment variable.
func namesSecret(before string, sign byte) bool {
	name := strings.TrimRight(before[max(0, len(before)-32):], " \t\"'`\\:")
	if name == "" {
		return false
	}
	// The window holds every name that sensitiveNameRe knows. Most text fails on
	// its last letters, which spares the pattern.
	name = name[max(0, len(name)-20):]
	last := strings.ToLower(name[max(0, len(name)-3):])
	switch last {
	case "ord", "swd", "ase", "ode", "ret", "ken", "jwt", "key", "yid", "_id", "-id", ".id", " id", "ial", "als", "kie", "ing":
		if sensitiveNameRe.MatchString(name) {
			return true
		}
	}
	// As in envAssignRe.
	size := 0
	for size < len(before) && isNameByte(before[len(before)-1-size]) {
		if c := before[len(before)-1-size]; 'a' <= c && c <= 'z' || size == 64 {
			return false
		}
		size++
	}
	return sign == '=' && size >= 2 && before[len(before)-size] > '9'
}

// namesQueryKey reports text that ends with a name urlQueryRe knows.
func namesQueryKey(before string) bool {
	before = before[max(0, len(before)-24):]
	at := strings.LastIndexAny(before, "?&")
	if at < 0 {
		return false
	}
	switch strings.ToLower(before[at+1:]) {
	case "key", "sig", "signature", "auth", "code", "x-amz-signature", "x-amz-credential", "x-goog-signature":
		return true
	}
	return false
}

// namesQueryToken reports text that ends with the one name that urlQueryRe and
// assignmentRe both know.
func namesQueryToken(before string) bool {
	const name = "x-amz-security-token"
	at := len(before) - len(name)
	return at > 0 && (before[at-1] == '?' || before[at-1] == '&') && strings.EqualFold(before[at:], name)
}

// maxDepth is where cutValues stops telling nested escapes apart.
const maxDepth = 3

// cutValues finds the values that decoding cuts short. In api%5Fkey=one%2Ctwo
// the name shows only once it is decoded, and then the comma ends the value. But
// an escape deeper than the sign before the value is part of the value: whoever
// splits the text at that sign has not decoded it yet. p is s fully decoded.
func cutValues(s string, p passage) []edit {
	depth := func(i int) int {
		if p.source[i+1]-p.source[i] == 1 {
			return 0
		}
		return escapeDepth(s[p.source[i]:p.source[i+1]])
	}
	// The last value looked at, by the depth of its sign. Many signs can lie in
	// one value, so it is read once.
	type span struct{ to, lastCut int }
	var named, query, token [maxDepth]span
	cut := func(at *span, end valueEnd, from, level int) bool {
		if from >= at.to {
			at.lastCut = -1
			for at.to = from; at.to < len(p.text); at.to++ {
				ends, cuts := strings.IndexByte(end.ends, p.text[at.to]) >= 0, strings.IndexByte(end.cuts, p.text[at.to]) >= 0
				if !ends && !cuts {
					continue
				}
				if deeper := depth(at.to) > level; ends && !deeper {
					break
				} else if cuts && deeper {
					at.lastCut = at.to
				}
			}
		}
		if strings.IndexByte(end.kept, p.text[from]) < 0 {
			return at.lastCut >= from || p.text[from] == '=' && depth(from) > level && at.to > from
		}
		// Whoever reads the value sees an escape here, not the start of a reference.
		return depth(from) > level && at.to > from
	}
	// Rendering an address can escape a marker and what follows it. As after a
	// plain name, both are then one value, which is not masked yet.
	masked := func(i, level int) bool {
		return strings.HasPrefix(p.text[i:], "[REDACTED") && depth(i) <= level
	}
	var edits []edit
	var lines struct{ from, to int } // the last value that went on over a line break
	for i := 0; i < len(p.text); i++ {
		sign := p.text[i]
		if sign != '=' && sign != ':' {
			continue
		}
		level := depth(i)
		if level >= maxDepth {
			continue
		}
		from := i + 1
		if sign == '=' && from < len(p.text) && p.text[from] == '>' {
			from++
		}
		for from < len(p.text) && (p.text[from] == ' ' || p.text[from] == '\t') && depth(from) <= level {
			from++
		}
		if from == len(p.text) || masked(from, level) {
			continue
		}
		// The names come last: they cost the most to check, and few values are cut.
		to, whole := 0, false // whole: the value certainly does not go on
		if sign == '=' && namesQueryToken(p.text[:i]) {
			if cut(&token[level], tokenValue, from, level) {
				to = token[level].to
			}
			// Another secret behind it stays hidden, however it is written, also when "&amp;"
			// hides its name from this look.
			if end := token[level].to; cut(&named[level], namedValue, from, level) && end < named[level].to {
				if rest := p.text[end:named[level].to]; strings.HasSuffix(rest, "amp") || namesAny(rest) || rest[0] == '\\' && !strings.HasPrefix(rest, `\u0026`) {
					to = named[level].to
				}
			}
			whole = to != named[level].to
		} else if sign == '=' && cut(&query[level], queryValue, from, level) && namesQueryKey(p.text[:i]) {
			to = query[level].to
		} else if cut(&named[level], namedValue, from, level) && namesSecret(p.text[:i], sign) {
			to = named[level].to
		}
		if to > 0 {
			// Blanks stay, however they are written: with a marker in their place, the
			// next pass would not find a value after them.
			start := from + len(p.text[from:]) - len(strings.TrimLeft(p.text[from:], " \t\r\n\v\f"))
			size, closed := quotedSize(p.text[start:])
			if size > 0 && !closed {
				if end := linkEnd(p.text, i, start, level, depth); end > 0 && !namesAny(p.text[start:]) {
					size, whole = end-start, true
				}
			}
			to = max(to, start+size)
			if past := pastSigns(p.text, start, to, depth); past > to {
				to, whole = past, true
			}
			// Printed JSON writes a line break as \n, which does not end a value. The
			// patterns judge a value that looks like a reference only there.
			if !whole && to < len(p.text) && strings.IndexByte("\t\r\n\v\f", p.text[to]) >= 0 && notSecret(bareRe.FindString(p.text[start:min(start+256, len(p.text))])) {
				if to != lines.from {
					size := strings.IndexAny(p.text[to:], " \"'`,;)}]")
					if size < 0 {
						size = len(p.text) - to
					}
					lines.from, lines.to = to, to+size
				}
				to = lines.to
			}
			if start < to && !masked(start, level) {
				edits = append(edits, edit{p.source[start], p.source[beforeName(p.text, start, to)], redacted})
			}
			if to == len(p.text) {
				break
			}
			// Go on inside the value: a name in it can have a longer value.
		}
	}
	return edits
}

// namesAny reports text with a name that can have a secret as its value. The
// patterns do not know every way to write that value.
func namesAny(text string) bool {
	for i := range len(text) {
		if text[i] == '=' || text[i] == ':' {
			before := strings.TrimRight(text[max(0, i-32):i], " \t\"'`\\")
			if namesSecret(before, '=') || anyKeyRe.MatchString(before) {
				return true
			}
		}
	}
	return false
}

// anyKeyRe matches the names in urlQueryRe behind any sign, headers, and a variable
// behind an "&" as JSON writes it.
var anyKeyRe = regexp.MustCompile(`(?i)(?:^|[^a-z]|u0026)(?:key|sig|signature|auth|code|credential|authorization|bearer.*)$|(?-i:u0026[A-Z_][A-Z0-9_]+)$`)

// pastSigns returns the end of the value text[from:to], which goes on if it holds
// only signs so far, as in ="one two" and ""one two"": what counts is then in the
// quotes behind it. Quotes that nothing closes are left alone.
func pastSigns(text string, from, to int, depth func(int) int) int {
	const signs = "\"'`\\=:,;(){}[]<>$* "
	if to == len(text) || strings.Trim(text[from:to], signs) != "" {
		return to
	}
	next := to
	if to-from >= 2 && text[to-1] == text[to-2] && strings.IndexByte("\"'", text[to-1]) >= 0 {
		if depth(to-1) == depth(to-2) {
			return to // an empty value
		}
		next-- // two quotes written differently are no pair: the second one opens the value
	}
	for next > from && text[next-1] == '\\' {
		next--
	}
	size, closed := quotedSize(text[next:])
	if !closed || next+size <= to || strings.Trim(text[next:next+size], signs) == "" {
		return to
	}
	end := next + size
	for depth(end-1) > depth(next) { // that quote is encoded, so it is part of the value
		more, closed := quotedSize(text[end-1:])
		if !closed {
			break
		}
		end += more - 1
	}
	return end
}

// linkEnd returns where the web address around text[sign] ends, if the value that
// starts at start opens with an encoded quote: such a quote is part of the
// address, and so is all that it can hold. It returns 0 for a plain quote or
// without an address. level is the depth of the sign.
func linkEnd(text string, sign, start, level int, depth func(int) int) int {
	quote := start + len(text[start:]) - len(strings.TrimLeft(text[start:], `\`))
	level = min(level, depth(quote)-1)
	if level < 0 {
		return 0
	}
	ends := func(i int) bool {
		return strings.IndexByte(" \t\r\n\v\f\"<>", text[i]) >= 0 && depth(i) <= level
	}
	from := sign
	for from > 0 && !ends(from-1) {
		from--
	}
	if !strings.Contains(text[from:sign], "://") {
		return 0
	}
	to := start
	for to < len(text) && !ends(to) {
		to++
	}
	if to < len(text) && text[to] == '"' {
		for to > quote+1 && text[to-1] == '\\' && depth(to-1) <= level {
			to--
		}
	}
	// What closes a sign that was opened in front of the address is not part of it.
	if open := strings.LastIndexAny(text[from:sign], "(['`"); open >= 0 {
		closing := map[byte]byte{'(': ')', '[': ']', '\'': '\'', '`': '`'}[text[from+open]]
		at := quote + 1 + strings.LastIndexByte(text[quote+1:to], closing)
		if at > quote && depth(at) <= level && strings.Trim(text[at+1:to], ".,;:!?)]'`*_") == "" {
			to = at
		}
	}
	return to
}

// quotedSize is the length of the quoted string that value starts with, or 0 if it
// starts with none. A quote that nothing in the text closes may be closed by one
// beside this text once it is rendered, so it counts up to the end.
func quotedSize(value string) (size int, closed bool) {
	quoted := strings.TrimLeft(value, `\`)
	if quoted == "" || quoted[0] != '"' && quoted[0] != '\'' {
		return 0, false
	}
	before := len(value) - len(quoted)
	if before > 0 {
		if at := strings.Index(quoted[1:], `\`+quoted[:1]); at >= 0 {
			return before + 1 + at + 2, true
		}
		return len(value), false
	}
	for i := 1; i < len(quoted); i++ {
		switch quoted[i] {
		case quoted[0]:
			return i + 1, true
		case '\\':
			i++
		}
	}
	return len(value), false
}

// escapeDepth is how many times written must be decoded to be one character, up
// to maxDepth.
func escapeDepth(written string) int {
	size := len(written)
	if size == 1 {
		return 0
	}
	// Nearly always "%", then any number of "25", then two digits.
	if inner := written[1 : size-2]; strings.Count(inner, "25")*2 == len(inner) {
		return min(1+len(inner)/2, maxDepth)
	}
	p := tracked(written)
	for n := range maxDepth {
		if len(p.text) == 1 {
			return n
		}
		p, _ = decodeOnce(p, false)
	}
	return maxDepth
}

func hasEscape(s string) bool {
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			return false
		}
		if _, ok := escapedByte(s[i:]); ok {
			return true
		}
		s = s[i+1:]
	}
}

// escapedByte decodes the escape, such as %5F, that s starts with.
func escapedByte[T string | []byte](s T) (byte, bool) {
	if len(s) < 3 || s[0] != '%' {
		return 0, false
	}
	high, ok1 := hexDigit(s[1])
	low, ok2 := hexDigit(s[2])
	return high<<4 | low, ok1 && ok2
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func isControlByte(c byte) bool { return c < ' ' || c == 0x7f }

// decodeOnce decodes each escape in p once and leaves broken ones, such as %5
// or %zz, as they are. With flat, a decoded control character becomes a space.
// It reports whether it decoded one.
func decodeOnce(p passage, flat bool) (decoded passage, controls bool) {
	text := make([]byte, 0, len(p.text))
	source := make([]int, 0, len(p.source))
	for i := 0; i < len(p.text); i++ {
		c := p.text[i]
		source = append(source, p.source[i])
		if d, ok := escapedByte(p.text[i:]); ok {
			c = d
			i += 2
			if isControlByte(c) {
				controls = true
				if flat {
					c = ' '
				}
			}
		}
		text = append(text, c)
	}
	source = append(source, p.source[len(p.text)])
	return passage{text: string(text), source: source}, controls
}

// decodeAll decodes p until no escape is left, in one pass: a decoded character
// can complete an escape only with what is already written before it, or with
// what comes later.
func decodeAll(p passage, flat bool) (decoded passage, controls bool) {
	text := make([]byte, 0, len(p.text))
	source := make([]int, 0, len(p.source))
	for i := range len(p.text) {
		text = append(text, p.text[i])
		source = append(source, p.source[i])
		for len(text) >= 3 {
			start := len(text) - 3
			c, ok := escapedByte(text[start:])
			if !ok {
				break
			}
			if isControlByte(c) {
				controls = true
				if flat {
					c = ' '
				}
			}
			text, source = append(text[:start], c), source[:start+1]
		}
	}
	source = append(source, p.source[len(p.text)])
	return passage{text: string(text), source: source}, controls
}
