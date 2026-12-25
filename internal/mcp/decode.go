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
		if !controls {
			break
		}
	}
	return out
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
