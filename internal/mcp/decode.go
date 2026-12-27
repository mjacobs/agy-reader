package mcp

import (
	"regexp"
	"slices"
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
// lists the parts of the other text that the patterns hid.
type passage struct {
	text   string
	source []int
	hidden []edit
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
// such as a link's label, so text that has one is returned in both forms.
func decodings(s string) []passage {
	var out []passage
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
			last := &out[len(out)-1]
			last.hidden = cutValues(s, *last)
		}
		if !controls {
			break
		}
	}
	return out
}

// How a value without quotes ends, and the first characters that make it a
// reference rather than a secret. namedValue follows assignmentRe and
// envAssignRe, queryValue urlQueryRe.
var (
	namedValue = valueEnd{" \t\r\n\v\f\"'`,;)}]", "$<{=*"}
	queryValue = valueEnd{" \t\r\n\v\f&\"'<>#\\", ""}
)

type valueEnd struct{ ends, kept string }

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
		return true // x-amz-security-token is a name that namesSecret knows
	}
	return false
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
	var named, query [maxDepth]span
	cut := func(at *span, end valueEnd, from, level int) bool {
		if from >= at.to {
			at.lastCut = -1
			for at.to = from; at.to < len(p.text); at.to++ {
				if strings.IndexByte(end.ends, p.text[at.to]) < 0 {
					continue
				}
				if depth(at.to) <= level {
					break
				}
				at.lastCut = at.to
			}
		}
		if strings.IndexByte(end.kept, p.text[from]) < 0 {
			return at.lastCut >= from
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
		to := 0
		if sign == '=' && cut(&query[level], queryValue, from, level) && namesQueryKey(p.text[:i]) {
			to = query[level].to
		} else if cut(&named[level], namedValue, from, level) && namesSecret(p.text[:i], sign) {
			to = named[level].to
		}
		if to > 0 {
			// Blanks stay, however they are written: with a marker in their place, the
			// next pass would not find a value after them.
			start := from + len(p.text[from:]) - len(strings.TrimLeft(p.text[from:], " \t\r\n\v\f"))
			to = max(to, start+quotedSize(p.text[start:]))
			// Printed JSON writes a line break as \n, which does not end a value. The
			// patterns judge a value that looks like a reference only there.
			if to < len(p.text) && strings.IndexByte("\t\r\n\v\f", p.text[to]) >= 0 && notSecret(bareRe.FindString(p.text[start:min(start+256, len(p.text))])) {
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

// quotedSize is the length of the quoted string that value starts with, or 0 if it
// starts with none. A quote that nothing in the text closes may be closed by one
// beside this text once it is rendered, so it counts up to the end.
func quotedSize(value string) int {
	quoted := strings.TrimLeft(value, `\`)
	if quoted == "" || quoted[0] != '"' && quoted[0] != '\'' {
		return 0
	}
	before := len(value) - len(quoted)
	if before > 0 {
		if at := strings.Index(quoted[1:], `\`+quoted[:1]); at >= 0 {
			return before + 1 + at + 2
		}
		return len(value)
	}
	for i := 1; i < len(quoted); i++ {
		switch quoted[i] {
		case quoted[0]:
			return i + 1
		case '\\':
			i++
		}
	}
	return len(value)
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
