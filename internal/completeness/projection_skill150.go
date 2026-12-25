package completeness

import (
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Derive metadata from the saved read only. Each generation applies
// to the entire trajectory, including when checking an older presentation.
type skillRules int

const (
	skillOriginal       skillRules = iota
	skillLiteralNoBlank            // timestamped (agy-reader#yakm)
	skillLiteralAny                // every read (desktop 2.39)
	skillQuoted1530                // quoted fields and trailing directives
	skillUnnumbered161             // lines saved without their numbers
	skillSlashFlag164              // the same with disable-slash-command
	skillFrontmatter164            // Agent Skills metadata keys and folded blocks
)

const skillNewest = skillFrontmatter164

func skillMetadata150(historical proto.Message) proto.Message {
	out, _ := skillMetadata(historical, skillNewest)
	return out
}

// The second result identifies the newest rule used, so a failed comparison
// can skip earlier generations that would produce the same message.
func skillMetadata(historical proto.Message, rules skillRules) (proto.Message, skillRules) {
	var newest skillRules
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
		values, used, ok := skillFrontmatter(tool143Get(view, "content").String(), rules)
		if !ok {
			continue
		}
		newest = max(newest, used)
		metadata := tool143Mutable(view, "skill_metadata")
		for key, value := range values {
			tool143Set(metadata, protoreflect.Name(key), protoreflect.ValueOfString(value))
		}
	}
	return out, newest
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
// Complete reads, with or without the timestamp lines, also accept the
// single-line forms in singleLineSkill1530.
// Since agy 1.6.1 a read keeps its header but no longer numbers the lines. The
// same forms apply to a read whose first line is a bare "---".
// Block lines have no trailing white space, and a block neither starts nor
// ends with a blank line. Any other order, key, form, indentation, escape or
// chomping indicator returns false, so the comparison falls back to the
// presentation without metadata.
func skillFrontmatter150(content string) (map[string]string, bool) {
	values, _, ok := skillFrontmatter(content, skillNewest)
	return values, ok
}

func skillFrontmatter(content string, rules skillRules) (map[string]string, skillRules, bool) {
	var used skillRules
	lines := strings.Split(content, "\n")
	if len(lines) < 2 {
		return nil, used, false
	}
	// The 1.5.5 capture prepends two timestamp lines to a plain skill read.
	// Keep the original content in the trajectory; strip only for extraction.
	timestamped := strings.HasPrefix(lines[0], "Created At: ")
	if timestamped {
		if len(lines) < 4 {
			return nil, used, false
		}
		for i, prefix := range []string{"Created At: ", "Completed At: "} {
			value, ok := strings.CutPrefix(lines[i], prefix)
			if !ok {
				return nil, used, false
			}
			if _, err := time.Parse(time.RFC3339, value); err != nil {
				return nil, used, false
			}
		}
		lines = lines[2:]
	}
	partial := strings.HasPrefix(lines[0], "Partial read (lines 1-")
	if !partial && !strings.HasPrefix(lines[0], "Showing lines 1-") {
		return nil, used, false
	}
	// A partial read can start partway through line 1. Only a byte window
	// that starts at zero shows the file's actual first characters.
	if _, window, ok := strings.Cut(lines[0], "). Showing bytes "); partial && (!ok || !strings.HasPrefix(window, "0-")) {
		return nil, used, false
	}
	if len(lines) < 2 {
		return nil, used, false
	}
	numbered := lines[1] != "---"
	if !numbered {
		if rules < skillUnnumbered161 {
			return nil, used, false
		}
		used = skillUnnumbered161
	}
	line := func(n int) (string, bool) {
		if !numbered {
			return lines[n], true
		}
		return strings.CutPrefix(lines[n], strconv.Itoa(n)+": ")
	}
	var body []string
	closed := 0
	for n := 1; n < len(lines) && closed == 0; n++ {
		text, ok := line(n)
		switch {
		case !ok, n == 1 && text != "---":
			return nil, used, false
		case n > 1 && text == "---":
			closed = n
		case n > 1:
			body = append(body, text)
		}
	}
	// A read cut at the byte limit can end partway through the last line of
	// its window, so a closing "---" there might continue in the file.
	// The next line must also be present, since the limit can stop the text
	// before the window's last line.
	if closed == 0 || len(body) < 2 {
		return nil, used, false
	}
	if partial {
		if !beforeLastPartialLine150(lines[0], closed) || closed+1 >= len(lines) {
			return nil, used, false
		}
		if _, ok := line(closed + 1); !ok {
			return nil, used, false
		}
	}
	header := body
	// The captured swarm monitor skill adds this flag after its folded
	// description. It stays in the saved content, outside the displayed name
	// and description. Other extra frontmatter remains unqualified. agy 1.6.4
	// presents the same metadata for a complete unnumbered read of such a skill.
	if body[1] == "description: >-" && body[len(body)-1] == "disable-slash-command: true" {
		switch {
		case timestamped:
			body = body[:len(body)-1]
		case !numbered && !partial && rules >= skillSlashFlag164:
			body, used = body[:len(body)-1], skillSlashFlag164
		}
	}
	// Desktop retains a single-line argument hint in the read, while the
	// presented skill metadata still carries only its name and description.
	hinted := false
	if !timestamped && !partial && len(body) == 3 {
		if hint, hasHint := strings.CutPrefix(body[2], "argument-hint: "); hasHint {
			if _, ok := flowSkillScalar150(hint); ok {
				body, hinted = body[:2], true
			}
		}
	}
	if values, ok := plainSkillFields150(body); ok && !partial {
		return values, used, true
	}
	// No quoted form was captured together with an argument hint.
	if !partial && !hinted && rules >= skillQuoted1530 {
		if values, ok := singleLineSkill1530(body); ok {
			return values, max(used, skillQuoted1530), true
		}
	}
	// agy 1.5.6 also prepends these timestamps to the captured folded form.
	// The 1.5.12 daemon also presents a complete timestamped literal block.
	// Antigravity desktop presents a timestamped folded read cut at the byte
	// limit as well (observed with 2.38.0 and the build before it).
	if !timestamped || body[1] == "description: >-" || (!partial && body[1] == "description: |") {
		if values, blockUsed, ok := legacyBlockOrFlowSkill(body, partial, timestamped, rules); ok {
			return values, max(used, blockUsed), true
		}
	}
	if !hinted && rules >= skillFrontmatter164 {
		if values, ok := agentSkillFrontmatter164(header, partial); ok {
			return values, max(used, skillFrontmatter164), true
		}
	}
	return nil, used, false
}

func legacyBlockOrFlowSkill(body []string, partial, timestamped bool, rules skillRules) (map[string]string, skillRules, bool) {
	var used skillRules
	name, ok := strings.CutPrefix(body[0], "name: ")
	if !ok || !plainSkillScalar150(name) {
		return nil, used, false
	}
	value, ok := strings.CutPrefix(body[1], "description: ")
	if !ok {
		return nil, used, false
	}
	var description string
	switch {
	case value == ">-":
		description, ok = blockSkillScalar150(body[2:], true)
	case value == "|" && !partial:
		description, ok = blockSkillScalar150(body[2:], false)
		// Antigravity desktop presents a timestamped literal block with no
		// blank line the same way: its lines joined by line breaks, with no
		// final line break (agy-reader#yakm). Untimestamped, it stays
		// unobserved.
		if !ok && (rules >= skillLiteralAny || timestamped && rules >= skillLiteralNoBlank) {
			if timestamped {
				used = max(used, skillLiteralNoBlank)
			} else {
				used = max(used, skillLiteralAny)
			}
			description, ok = literalSkillScalarNoBlank(body[2:])
		}
	case len(body) == 2 && !partial:
		description, ok = flowSkillScalar150(value)
	default:
		ok = false
	}
	if !ok {
		return nil, used, false
	}
	return map[string]string{"name": name, "description": description}, used, true
}

// agentSkillFrontmatter164 parses bounded Agent Skills SKILL.md frontmatter
// with optional standard metadata keys (allowed-tools, version, author,
// license, compatibility, disable-slash-command, and nested metadata blocks),
// single- or multi-line folded description blocks (>- and >), and literal
// description blocks (|). Only name and description contribute to skillMetadata.
//
// agy 1.6.4 parses the header as YAML without its final line break: a ">" or
// "|" description keeps its own final line break only when another key follows.
// A header that is not valid YAML, repeats a key or has metadata other than a
// mapping shows no metadata at all.
func agentSkillFrontmatter164(body []string, partial bool) (map[string]string, bool) {
	seen := make(map[string]bool, len(body))
	var name, description string
	descKind, descLast := "", false
	for i := 0; i < len(body); {
		line := body[i]
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			return nil, false
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok || key == "" || strings.ContainsAny(key, " \t\r") || seen[key] {
			return nil, false
		}
		seen[key] = true
		i++
		switch key {
		case "name":
			if seen["description"] {
				return nil, false
			}
			val, hasSpace := strings.CutPrefix(rest, " ")
			if !hasSpace || !plainSkillScalar150(val) {
				return nil, false
			}
			name = val
		case "description":
			if !seen["name"] {
				return nil, false
			}
			val, hasSpace := strings.CutPrefix(rest, " ")
			if !hasSpace {
				return nil, false
			}
			switch val {
			case ">-", ">":
				start := i
				for i < len(body) && strings.HasPrefix(body[i], "  ") {
					i++
				}
				parsed, ok := foldedSkillBlock164(body[start:i])
				if !ok {
					return nil, false
				}
				description, descKind, descLast = parsed, val, i == len(body)
			case "|":
				if partial {
					return nil, false
				}
				start := i
				for i < len(body) && (body[i] == "" || strings.HasPrefix(body[i], "  ")) {
					i++
				}
				block := body[start:i]
				parsed, ok := blockSkillScalar150(block, false)
				if !ok {
					parsed, ok = literalSkillScalarNoBlank(block)
				}
				if !ok {
					return nil, false
				}
				description, descKind, descLast = parsed, "|", i == len(body)
			default:
				if partial {
					if !plainSkillScalar150(val) || strings.HasSuffix(val, ":") {
						return nil, false
					}
					description, descKind = val, "plain"
				} else {
					parsed, ok := singleLineSkillScalar164(val)
					if !ok {
						return nil, false
					}
					description, descKind = parsed, "scalar"
				}
			}
		case "allowed-tools", "version", "author", "license", "compatibility":
			val, hasSpace := strings.CutPrefix(rest, " ")
			if !hasSpace {
				return nil, false
			}
			if _, ok := singleLineSkillScalar164(val); !ok {
				return nil, false
			}
		case "disable-slash-command":
			if rest != " true" {
				return nil, false
			}
		case "metadata":
			if rest != "" {
				return nil, false
			}
			start := i
			for i < len(body) && strings.HasPrefix(body[i], "  ") {
				i++
			}
			if !skillMetadataBlock164(body[start:i], "  ") {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if !seen["name"] || !seen["description"] {
		return nil, false
	}
	if seen["disable-slash-command"] && descKind == "|" {
		return nil, false
	}
	if !descLast && (descKind == ">" || descKind == "|") {
		description += "\n"
	}
	return map[string]string{"name": name, "description": description}, true
}

// skillMetadataBlock164 reports whether block is a mapping at the given indent,
// each level two spaces deeper than its parent, without repeated keys. A value
// is a single-line scalar, a one-line list of plain scalars or another mapping.
func skillMetadataBlock164(block []string, indent string) bool {
	seen := make(map[string]bool)
	for i := 0; i < len(block); {
		line, ok := strings.CutPrefix(block[i], indent)
		if !ok {
			return false
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok || !plainSkillScalar150(key) || strings.ContainsAny(key, " \"'[]{},#") || seen[key] {
			return false
		}
		seen[key] = true
		i++
		if rest == "" {
			start := i
			for i < len(block) && strings.HasPrefix(block[i], indent+"  ") {
				i++
			}
			if i == start || !skillMetadataBlock164(block[start:i], indent+"  ") {
				return false
			}
			continue
		}
		val, ok := strings.CutPrefix(rest, " ")
		if !ok {
			return false
		}
		if _, ok := singleLineSkillScalar164(val); !ok && !plainSkillList164(val) {
			return false
		}
	}
	return len(block) > 0
}

// plainSkillList164 reports whether s is a list such as "[one, two]".
func plainSkillList164(s string) bool {
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return false
	}
	for _, item := range strings.Split(s[1:len(s)-1], ", ") {
		if !plainSkillScalar150(item) || strings.ContainsAny(item, "[]{},:") {
			return false
		}
	}
	return true
}

// singleLineSkillScalar164 also accepts single quotes, and refuses a plain
// value that ends with a colon, which YAML reads as a key.
func singleLineSkillScalar164(s string) (string, bool) {
	if val, ok := flowSkillScalar150(s); ok && !strings.HasSuffix(s, ":") {
		return val, true
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		if inner == "" || strings.TrimSpace(inner) != inner ||
			strings.ContainsAny(strings.ReplaceAll(inner, "''", ""), "'\r\t") {
			return "", false
		}
		return strings.ReplaceAll(inner, "''", "'"), true
	}
	return "", false
}

func foldedSkillBlock164(block []string) (string, bool) {
	if len(block) < 1 {
		return "", false
	}
	texts := make([]string, len(block))
	for i, line := range block {
		text, ok := strings.CutPrefix(line, "  ")
		if !ok || text == "" || text[0] == ' ' || strings.TrimRight(text, " ") != text || strings.ContainsAny(text, "\r\t") {
			return "", false
		}
		texts[i] = text
	}
	return strings.Join(texts, " "), true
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

// singleLineSkill1530 handles complete reads with single-line fields. Only the
// two observed trailing directives are allowed, in order.
// They remain in the saved content and contribute no metadata.
func singleLineSkill1530(body []string) (map[string]string, bool) {
	name, named := strings.CutPrefix(body[0], "name: ")
	desc, described := strings.CutPrefix(body[1], "description: ")
	if !named || !described {
		return nil, false
	}
	switch len(body) {
	case 4:
		tools, ok := strings.CutPrefix(body[2], "allowed-tools: ")
		if !ok || !plainSkillScalar150(tools) || body[3] != "hidden: true" ||
			!plainSkillScalar150(name) || !plainSkillScalar150(desc) {
			return nil, false
		}
	case 2:
		switch {
		case strings.HasPrefix(desc, `"`):
			var ok bool
			if name, ok = flowSkillScalar150(name); !ok {
				return nil, false
			}
			if desc, ok = flowSkillScalar150(desc); !ok {
				return nil, false
			}
		case len(desc) >= 2 && desc[0] == '\'' && desc[len(desc)-1] == '\'' && plainSkillScalar150(name):
			inner := desc[1 : len(desc)-1]
			if inner == "" || strings.TrimSpace(inner) != inner ||
				strings.ContainsAny(strings.ReplaceAll(inner, "''", ""), "'\r\t") {
				return nil, false
			}
			desc = strings.ReplaceAll(inner, "''", "'")
		default:
			return nil, false
		}
	default:
		return nil, false
	}
	return map[string]string{"name": name, "description": desc}, true
}
