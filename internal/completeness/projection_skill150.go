package completeness

import (
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// skillMetadata150 qualifies the skill name and description agy 1.5.0 adds to a
// modern skill read that starts at line one. It reads the persisted, numbered
// tool result, never the filesystem or incoming RPC (skillFrontmatter150).
func skillMetadata150(historical proto.Message) proto.Message {
	return skillMetadata(historical, literalAny)
}

// literalForm names which literal descriptions without a blank line yield
// metadata. Each later rule added one, and a response the earlier rule matched
// must still verify.
type literalForm int

const (
	literalBlank literalForm = iota // none: a blank line is required
	literalTimed                    // timestamped reads (agy-reader#yakm)
	literalAny                      // every read (desktop 2.39)
)

// skillMetadataBeforeYakm derives metadata as before agy-reader#yakm, without
// the literal block that has no blank line. A presentation that
// matched it then still verifies (compareProjections147).
func skillMetadataBeforeYakm(historical proto.Message) proto.Message {
	return skillMetadata(historical, literalBlank)
}

func skillMetadata(historical proto.Message, literal literalForm) proto.Message {
	out := proto.Clone(historical)
	steps := tool143Get(out.ProtoReflect(), "steps").List()
	for i := 0; i < steps.Len(); i++ {
		step := steps.Get(i).Message()
		viewField := step.Descriptor().Fields().ByName("view_file")
		if !step.Has(viewField) {
			continue
		}
		view := step.Get(viewField).Message()
		if !tool143Get(view, "is_skill_file").Bool() || tool143Get(view, "start_line").Uint() != 0 || view.Has(view.Descriptor().Fields().ByName("skill_metadata")) {
			continue
		}
		values, ok := skillFrontmatter(tool143Get(view, "content").String(), literal)
		if !ok {
			continue
		}
		metadata := tool143Mutable(view, "skill_metadata")
		for key, value := range values {
			tool143Set(metadata, protoreflect.Name(key), protoreflect.ValueOfString(value))
		}
	}
	return out
}

// skillFrontmatter150 returns the name and description of the frontmatter at
// the top of a numbered read result. The read starts at line one, under the
// header "Showing lines 1-" or, for a read cut at the byte limit, "Partial read
// (lines 1-", and numbered line 1 is "---".
//
// The skill150 form is unchanged: under "Showing lines 1-", exactly two plain
// single-line fields (plainSkillScalar150), name and description in either
// order, then the closing "---".
//
// The frontmatter150 forms accept only the layouts observed in the 1.5.0
// audit's 499 saved responses: line 2 is "name: " and a plain single-line
// scalar, then the description and a closing "---". The description takes one
// of these forms, with the value agy presented for it:
//
//   - a single-line double-quoted scalar without backslashes, inner quotes or
//     white space just inside the quotes, presented without its quotes;
//   - a folded block, ">-", of at least two lines indented by two spaces,
//     without blank lines, presented as its lines joined by single spaces;
//   - a literal block, "|", indented by two spaces and holding at least one
//     blank line, presented as its lines joined by line breaks with the blank
//     lines kept and no final line break (one without a blank line joined
//     the list later; see literalSkillScalarNoBlank).
//
// A read cut at the byte limit was observed only with a folded description,
// with or without the two timestamp lines.
// Block lines have no trailing white space, and a block neither starts nor
// ends with a blank line. Any other order, key, form, indentation, escape or
// chomping indicator returns false, so the comparison falls back to the
// presentation without metadata.
func skillFrontmatter150(content string) (map[string]string, bool) {
	return skillFrontmatter(content, literalAny)
}

func skillFrontmatter(content string, literal literalForm) (map[string]string, bool) {
	lines := strings.Split(content, "\n")
	if len(lines) < 2 {
		return nil, false
	}
	// The 1.5.5 capture prepends two timestamp lines to a plain skill read.
	// Keep the original content in the trajectory; strip only for extraction.
	timestamped := strings.HasPrefix(lines[0], "Created At: ")
	if timestamped {
		if len(lines) < 4 {
			return nil, false
		}
		for i, prefix := range []string{"Created At: ", "Completed At: "} {
			value, ok := strings.CutPrefix(lines[i], prefix)
			if !ok {
				return nil, false
			}
			if _, err := time.Parse(time.RFC3339, value); err != nil {
				return nil, false
			}
		}
		lines = lines[2:]
	}
	partial := strings.HasPrefix(lines[0], "Partial read (lines 1-")
	if !partial && !strings.HasPrefix(lines[0], "Showing lines 1-") {
		return nil, false
	}
	// A partial read can start partway through line 1. Only a byte window
	// that starts at zero shows the file's actual first characters.
	if _, window, ok := strings.Cut(lines[0], "). Showing bytes "); partial && (!ok || !strings.HasPrefix(window, "0-")) {
		return nil, false
	}
	var body []string
	closed := 0
	for n := 1; n < len(lines) && closed == 0; n++ {
		text, ok := strings.CutPrefix(lines[n], strconv.Itoa(n)+": ")
		switch {
		case !ok, n == 1 && text != "---":
			return nil, false
		case n > 1 && text == "---":
			closed = n
		case n > 1:
			body = append(body, text)
		}
	}
	// A read cut at the byte limit can end partway through the last line of
	// its window, so a closing "---" there might continue in the file.
	// The next numbered line must also be present, since the limit can stop
	// the text before the window's last line.
	if closed == 0 || (partial && (!beforeLastPartialLine150(lines[0], closed) || closed+1 >= len(lines) ||
		!strings.HasPrefix(lines[closed+1], strconv.Itoa(closed+1)+": "))) || len(body) < 2 {
		return nil, false
	}
	// The captured swarm monitor skill adds this flag after its folded
	// description. It stays in the saved content, outside the displayed name
	// and description. Other extra frontmatter remains unqualified.
	if timestamped && body[1] == "description: >-" && body[len(body)-1] == "disable-slash-command: true" {
		body = body[:len(body)-1]
	}
	// Desktop retains a single-line argument hint in the read, while the
	// presented skill metadata still carries only its name and description.
	if !timestamped && !partial && len(body) == 3 {
		if hint, hasHint := strings.CutPrefix(body[2], "argument-hint: "); hasHint {
			if _, ok := flowSkillScalar150(hint); ok {
				body = body[:2]
			}
		}
	}
	if values, ok := plainSkillFields150(body); ok && !partial {
		return values, true
	}
	// agy 1.5.6 also prepends these timestamps to the captured folded form.
	// The 1.5.12 daemon also presents a complete timestamped literal block.
	// Antigravity desktop presents a timestamped folded read cut at the byte
	// limit as well (observed with 2.38.0 and the build before it).
	if timestamped && body[1] != "description: >-" && (partial || body[1] != "description: |") {
		return nil, false
	}
	name, ok := strings.CutPrefix(body[0], "name: ")
	if !ok || !plainSkillScalar150(name) {
		return nil, false
	}
	value, ok := strings.CutPrefix(body[1], "description: ")
	if !ok {
		return nil, false
	}
	var description string
	switch {
	case value == ">-":
		description, ok = blockSkillScalar150(body[2:], true)
	case value == "|" && !partial:
		description, ok = blockSkillScalar150(body[2:], false)
		// Antigravity desktop presents a literal block with no blank line the
		// same way: its lines joined by line breaks, with no final line break
		// (agy-reader#yakm). Desktop 2.39 reads without timestamps do too.
		if !ok && (literal == literalAny || (timestamped && literal == literalTimed)) {
			description, ok = literalSkillScalarNoBlank(body[2:])
		}
	case len(body) == 2 && !partial:
		description, ok = flowSkillScalar150(value)
	default:
		ok = false
	}
	if !ok {
		return nil, false
	}
	return map[string]string{"name": name, "description": description}, true
}

// plainSkillFields150 reads the skill150 form: exactly two lines, a name and a
// description in either order, each a plain single-line scalar.
func plainSkillFields150(body []string) (map[string]string, bool) {
	if len(body) != 2 {
		return nil, false
	}
	values := make(map[string]string)
	for _, line := range body {
		key, value, ok := strings.Cut(line, ": ")
		if !ok || (key != "name" && key != "description") || values[key] != "" || !plainSkillScalar150(value) {
			return nil, false
		}
		values[key] = value
	}
	return values, len(values) == 2
}

// blockSkillScalar150 returns the presented value of a folded (">-") or
// literal ("|") block; see skillFrontmatter150 for its bounds.
func blockSkillScalar150(block []string, folded bool) (string, bool) {
	if len(block) < 2 || block[0] == "" || block[len(block)-1] == "" {
		return "", false
	}
	texts := make([]string, len(block))
	blank := false
	for i, line := range block {
		if line == "" {
			blank = true
			continue
		}
		text, ok := strings.CutPrefix(line, "  ")
		if !ok || text == "" || text[0] == ' ' || strings.TrimRight(text, " ") != text || strings.ContainsAny(text, "\r\t") {
			return "", false
		}
		texts[i] = text
	}
	if folded {
		if blank {
			return "", false
		}
		return strings.Join(texts, " "), true
	}
	if !blank {
		return "", false
	}
	return strings.Join(texts, "\n"), true
}

// literalSkillScalarNoBlank returns the presented value of a literal block of
// at least two lines without blank lines, under blockSkillScalar150's other
// bounds.
func literalSkillScalarNoBlank(block []string) (string, bool) {
	for _, line := range block {
		if line == "" {
			return "", false
		}
	}
	// A folded read of the same lines passes the same per-line checks.
	if _, ok := blockSkillScalar150(block, true); !ok {
		return "", false
	}
	return strings.Join(trimSkillIndent(block), "\n"), true
}

func trimSkillIndent(block []string) []string {
	out := make([]string, len(block))
	for i, line := range block {
		out[i] = strings.TrimPrefix(line, "  ")
	}
	return out
}

// flowSkillScalar150 returns the presented value of a single-line description:
// a plain one, or a double-quoted one without escapes, inner quotes or white
// space just inside the quotes.
func flowSkillScalar150(s string) (string, bool) {
	if plainSkillScalar150(s) {
		return s, true
	}
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	inner := s[1 : len(s)-1]
	if inner == "" || strings.TrimSpace(inner) != inner || strings.ContainsAny(inner, "\"\\\r\t") {
		return "", false
	}
	return inner, true
}

func plainSkillScalar150(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\r\t") || strings.Contains(s, ": ") || strings.Contains(s, " #") {
		return false
	}
	if strings.ContainsRune("-?:,[]{}#&*!|>'\"%@`", rune(s[0])) {
		return false
	}
	switch strings.ToLower(s) {
	case "true", "false", "null", "~":
		return false
	}
	return true
}

// beforeLastPartialLine150 reports whether line n precedes the last line of the
// window a "Partial read (lines 1-K of M)" header names.
func beforeLastPartialLine150(header string, n int) bool {
	rest, ok := strings.CutPrefix(header, "Partial read (lines 1-")
	last, _, found := strings.Cut(rest, " of ")
	k, err := strconv.Atoi(last)
	return ok && found && err == nil && strconv.Itoa(k) == last && n < k
}
