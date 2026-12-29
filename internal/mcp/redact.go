package mcp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
)

// Redaction errs toward hiding too much. Transcripts hold command output and
// file contents, and the reader is usually a model whose context may be logged
// elsewhere, so a value that only looks like a secret is worth losing.
//
// It works in two layers. redactStep walks a step's JSON, where field names
// say what a value is and a command or path says what its output holds.
// redactText then runs over every string the server returns, whatever produced
// it. Both must run before text is cut to a page or matched against a search:
// half a token no longer looks like one, and a search that matched hidden text
// would confirm guesses about it.
//
// Text with percent escapes is judged as written and as it reads decoded, since
// a link's label, or whoever opens the link, shows the decoded form. See
// decodings in decode.go.

const (
	redacted = "[REDACTED]"
	withheld = "[REDACTED: output withheld, it may hold environment variables or secrets]"
)

// quotedRun is a quoted value on one line, closed or not. cookiePart is a piece
// of a cookie header that may hold one.
const (
	quotedRun  = `(?:\\?"[^"\r\n]*"?|\\?'[^'\r\n]*'?)`
	cookiePart = `=` + quotedRun + `|[^\r\n"']`
)

// authParam is one name=value of an authorization header.
const authParam = `[a-z][a-z0-9_\-]*[ \t]*=[ \t]*(?:` + quotedRun + `|[^\s"',\\]+)`

// sensitiveWord ends the name of a setting that holds a secret. Plurals such
// as "tokens" are left out: they count things.
const sensitiveWord = `(?:password|passwd|passphrase|passcode|secret|token|jwt|api[_\-. ]?key|apikey|access[_\-. ]?key(?:[_\-. ]?id)?|secret[_\-. ]?key|private[_\-. ]?key|signing[_\-. ]?key|encryption[_\-. ]?key|master[_\-. ]?key|auth[_\-. ]?key|session[_\-. ]?key|skey|service[_\-. ]?key|credentials?|cookie|connection[_\-. ]?string|pre[_\-. ]?shared[_\-. ]?key|secret_key_base|password[0-9])`

// quotedOrBare matches a double-quoted, single-quoted or JSON-escaped quoted
// value, or a bare run. An unterminated quote falls through to the bare run.
const quotedOrBare = `(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.|'')*'|\\"(?:[^"\\]|\\[^"])*\\"|[^\s"'` + "`" + `,;)}\]]+)`

var (
	sensitiveNameRe = regexp.MustCompile(`(?i)` + sensitiveWord + `$`)

	// An unterminated block is hidden to the end of the text.
	privateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)

	// Values recognizable by their own shape, wherever they appear.
	tokenRe = regexp.MustCompile(strings.Join([]string{
		`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]*)*`, // JWT
		`\b(?:sk|rk|pk)[_\-](?:live|test|ant|proj|or|svcacct|admin)[A-Za-z0-9_\-]{12,}`,
		`\bsk-[A-Za-z0-9_\-]{16,}`,
		`\bgh[pousr]_[A-Za-z0-9]{16,}`,
		`\bgithub_pat_[A-Za-z0-9_]{16,}`,
		`\bgl(?:pat|dt|rt|cbt|ptt|soat)-[A-Za-z0-9_\-.]{16,}`,
		`\bxox[a-z]-[A-Za-z0-9\-]{10,}`,
		`\bxapp-[A-Za-z0-9\-]{10,}`,
		`\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}\b`,
		`\bAIza[A-Za-z0-9_\-]{30,}`,
		`\bya29\.[A-Za-z0-9_\-]{16,}`,
		`\bGOCSPX-[A-Za-z0-9_\-]{16,}`,
		`\b1//0[A-Za-z0-9_\-]{20,}`,
		`\bnpm_[A-Za-z0-9]{20,}`,
		`\bpypi-[A-Za-z0-9_\-]{20,}`,
		`\bhf_[A-Za-z0-9]{20,}`,
		`\bSG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}`,
		`\bwhsec_[A-Za-z0-9+/=]{16,}`,
		`\bhv[sbr]\.[A-Za-z0-9_\-]{16,}`,
		`\bdo[opr]_v1_[a-f0-9]{32,}`,
		`\btskey-[A-Za-z0-9\-]{12,}`,
		`\bglsa_[A-Za-z0-9_]{20,}`,
		`\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{20,}`,
		`\blin_api_[A-Za-z0-9]{20,}`,
		`\bAGE-SECRET-KEY-1[A-Z0-9]{20,}`,
		`\b[0-9]{8,10}:AA[A-Za-z0-9_\-]{30,}`, // Telegram bot
		`https://hooks\.slack\.com/(?:services|workflows)/[A-Za-z0-9/_\-]+`,
		`https://(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks/[0-9]+/[A-Za-z0-9_\-]+`,
	}, "|"))

	// A vendor prefix and a long opaque run, for services not listed above.
	opaqueRe = regexp.MustCompile(`\b([A-Za-z][A-Za-z0-9]{1,11}_(?:[A-Za-z0-9]{1,11}_){0,2})([A-Za-z0-9]{32,})\b`)
	// "the token is abc123...", with no sign between name and value.
	proseRe = regexp.MustCompile(`(?i)(\b(?:token|api[ _\-]?key|secret|password|passphrase)(?:\s+(?:is|was))?[\s:"'` + "`" + `*]+)([A-Za-z0-9_\-+/=.]{16,})`)

	// Some services issue UUIDs as API keys.
	uuidKeyRe = regexp.MustCompile(`(?i)(\bkey(?:\s+(?:is|was))?[\s:="'` + "`" + `*]+)([0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})\b`)

	// Cookie headers run to the end of the line or the quote around them. The
	// whole value, or the part after an equals sign, may have quotes of its own.
	cookieRe = regexp.MustCompile(`(?i)\b((?:set-)?cookie\s*:\s*)(?:` + quotedRun + `(?:` + cookiePart + `)*|(?:` + cookiePart + `)+)`)
	authRe   = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\\?["']?\s*[:=]\s*\\?["'` + "`" + `]?)(?:(?:basic|bearer|token|digest|apikey|negotiate|ntlm)\s+|[a-z][a-z0-9\-]*[ \t]+)?[^\s"',\\]+`)
	// Digest, AWS and similar schemes: a list of name=value after the scheme.
	authParamsRe = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\\?["']?\s*[:=]\s*\\?["']?)(?:[a-z][a-z0-9\-]*[ \t]+)?` + authParam + `(?:[ \t]*,?[ \t]*` + authParam + `)*`)
	bearerRe     = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9_\-.~+/]{12,}=*`)
	// The query of a web address writes the space as "+". This runs last, and
	// beforeName applies: a token can hold "+" too, so it can seem to go on up to
	// the name of the next secret.
	bearerPlusRe  = regexp.MustCompile(`(?i)\b(bearer\+\s*)[A-Za-z0-9_\-.~+/]{12,}=*`)
	paddedTokenRe = regexp.MustCompile(`^\+(\s*)[A-Za-z0-9_\-.~+/]{12,}=+`)
	// The variable behind a token, which envAssignRe misses after "==".
	envAfterRe = regexp.MustCompile(`^[&?;]([A-Z_][A-Z0-9_]+=)(` + quotedOrBare + `)`)
	// A name whose value follows. Group 1 is one that only counts right before it.
	lastNameRe = regexp.MustCompile(`[^A-Za-z0-9_]?(?:(?i:` + sensitiveWord + `|authorization)\\?["'` + "`" + `]?\s*[:=]\s*|\b([A-Z_][A-Z0-9_]+=))$`)

	// scheme://user:password@host, and a bare token in the user position.
	urlPasswordRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://[^\s/:@"'<>]*:)[^\s/@"'<>]+@`)
	urlTokenRe    = regexp.MustCompile(`(https?://)[A-Za-z0-9_\-]{16,}@`)
	urlQueryRe    = regexp.MustCompile(`(?i)([?&](?:key|sig|signature|auth|code|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature)=)[^\s&"'<>#\\]+`)

	// name = value, "name": "value", name => value.
	assignmentRe = regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*` + sensitiveWord + `\\?["'` + "`" + `]?\s*(?::=|=>|=|:)\s*)(` + quotedOrBare + `)`)
	// --password value, also continued after a backslash.
	secretFlagRe = regexp.MustCompile(`(?i)(--?[a-z0-9\-]*` + sensitiveWord + `(?:[ \t]*\\\n\s*|[ \t]+))(` + quotedOrBare + `)`)
	curlUserRe   = regexp.MustCompile(`(\bcurl\b[^\n]*?\s(?:-u|--user)[\s=]*)(` + quotedOrBare + `)`)
	sshpassRe    = regexp.MustCompile(`(\bsshpass\s+-p\s*)(` + quotedOrBare + `)`)

	// A shell or dotenv assignment to an upper-case name. Its value is an
	// environment variable whether or not the name sounds secret.
	envAssignRe = regexp.MustCompile(`\b([A-Z_][A-Z0-9_]+=)(` + quotedOrBare + `)`)
	// The same inside one quoted list item, as docker inspect prints it.
	envItemRe = regexp.MustCompile(`(\\?["'][A-Za-z_][A-Za-z0-9_]*=)[^"'\\\n]+`)
	// A whole line that is an assignment, behind a diff, quote or grep prefix.
	envLineRe = regexp.MustCompile(`^([\s+\->|]*(?:[^\s=]*\d+[:\-|\t]\s*)?(?:export\s+|declare\s+-\w+\s+|set\s+)?[A-Za-z_][A-Za-z0-9_]*=)(.+)$`)

	// A name and its value inside a YAML block of variables.
	yamlPairRe = regexp.MustCompile(`^([\s+\-|>]*(?:\d+:\s)?\s*(?:- )?(?:"[^"]+"|'[^']+'|["']?[A-Za-z0-9_.\-]+["']?)\s*[:=]\s*)(\S.*)$`)

	// A line there with no value: a name whose value follows, or only the name of a
	// variable to pass on.
	envNameLineRe = regexp.MustCompile(`^[\s+\-|>]*(?:\d+:\s)?\s*(?:- *(?:[A-Za-z_][A-Za-z0-9_]*)?|(?:- *)*(?:[^\s:{\[]+:|"[^"]+":)\s*(?:[&!]\S+\s*)*)\s*(?:#.*)?$`)

	// A secret whose value is a YAML block on the lines below it.
	secretBlockRe = regexp.MustCompile(`(?i)^\s*(?:- +)*["']?[A-Za-z0-9_.\-]*` + sensitiveWord + `["']?\s*:\s*(?:[!&]\S+\s+)*[|>][+\-0-9]*\s*(?:#.*)?$`)
	// A secret name at the start of a line, and an unquoted value to its end.
	secretLineRe = regexp.MustCompile(`(?i)^(\s*(?:- +)*(?:export\s+)?["']?[A-Za-z0-9_.\-]*` + sensitiveWord + `["']?[ \t]*(:(?:[ \t]+|\r?$)|=[ \t]*))(|[^\s"'` + "`" + `|>].*)$`)
	bareRe       = regexp.MustCompile(`^[^\s"'` + "`" + `,;)}\]]+`)
	yamlNameRe   = regexp.MustCompile(`^(?:- |["']|[A-Za-z0-9_.\-]+\s*:(?:\s|$))`)
	// What a file viewer or a diff puts before a line.
	gutterRe = regexp.MustCompile(`^(?:\s*\d+[:|\t]\s?|[+\-])`)
	numberRe = regexp.MustCompile(`^\s*\d+[:|\t]\s?`)

	envKeyRe = regexp.MustCompile(`(?i)^(?:env|environ|environment|environment_?variables|env_?vars?)$`)
)

// placeholderRe matches a variable, a template field, a format verb, a masked
// value or a <description>.
var placeholderRe = regexp.MustCompile(`^(?:\$[A-Za-z_][A-Za-z0-9_]*|\$?\{[^{}]*\}|\$?\{\{.*\}\}|\$\([^()]*\)|<[^<>]*>|%[sdvqw]|%\([a-z_]+\)s|%[A-Za-z_]+%|\*+)$`)

// isPlaceholder judges a quoted value. The shell expands no bare $name between
// single quotes, so there it is a literal.
func isPlaceholder(value string) bool {
	v := strings.Trim(value, "\"'\\")
	if value[0] == '\'' && strings.HasPrefix(v, "$") && isWord(v[1:]) {
		return false
	}
	return placeholderRe.MatchString(v) && !hasDefault(v)
}

// notSecret reports a matched value that is a reference, a placeholder or a
// piece of code rather than a secret. Keeping these leaves code readable.
func notSecret(value string) bool {
	v := strings.Trim(value, "\"'\\")
	if v == "" || strings.HasPrefix(v, "[REDACTED") {
		return true
	}
	if v != value { // quoted: a literal, unless all of it is a placeholder
		return isPlaceholder(value)
	}
	switch v[0] {
	case '$', '<', '{', '=', '*':
		return !hasDefault(v)
	case '%':
		return placeholderRe.MatchString(v)
	}
	switch strings.ToLower(v) {
	case "true", "false", "null", "nil", "none", "undefined", "string", "str", "bytes", "bool", "int", "number", "any", "optional", "required":
		return true
	}
	if strings.ContainsAny(v, "([") {
		return isExpression(v)
	}
	// cfg.Token, self.password: a selector, not a literal.
	return strings.Contains(v, ".") && !strings.ContainsAny(v, "0123456789/+=@-")
}

// maySetSecret is a cheap test that a line can match secretLineRe: the name
// before its first sign ends like one of the sensitive words.
func maySetSecret(line string) bool {
	i := strings.IndexAny(line, ":=")
	if i < 0 {
		return false
	}
	name := strings.TrimRight(line[:i], "\"' \t")
	return name != "" && strings.IndexByte("dDeEgGlLnNsStTyY0123456789", name[len(name)-1]) >= 0 && sensitiveNameRe.MatchString(name[max(0, len(name)-24):])
}

// exprRe matches the start of a call, an index expression or a generic type,
// up to the first quote or closing bracket.
var exprRe = regexp.MustCompile(`^[&!*]*([A-Za-z_][A-Za-z0-9_.]*)?[(\[](.*)$`)

// isExpression reports a bare value with a bracket that reads as code. A
// password can hold a bracket too: one part of it then mixes letters and digits,
// or is not a name at all.
func isExpression(v string) bool {
	m := exprRe.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	for _, part := range strings.FieldsFunc(m[1]+" "+m[2], func(r rune) bool { return strings.ContainsRune(" .([&*", r) }) {
		if !isWord(part) || !notOpaque(part) {
			return false
		}
	}
	return true
}

// typeRe matches a type such as list[str], and plainIndexRe two plain words, the
// second in brackets.
var (
	typeRe       = regexp.MustCompile(`^(?:list|dict|tuple|set|type|map|chan)\[`)
	commentRe    = regexp.MustCompile(`[ \t]#`)
	plainIndexRe = regexp.MustCompile(`^[a-z]+[(\[][A-Za-z]+[)\]]?\S*$`)
)

// secretPhrase reports an unquoted value that is a secret to the end of its
// line. A first word such as "string" is a type unless more words follow it.
func secretPhrase(value string) bool {
	word := bareRe.FindString(value)
	if word == "" {
		return false
	}
	if !notSecret(word) {
		return true
	}
	rest := strings.TrimLeft(value[len(word):], " \t")
	return isWord(word) && rest != "" && isNameByte(rest[0])
}

// yamlSecret reports a value after a colon that could be code but, filling its
// line as it does in a settings file, is more likely a password.
func yamlSecret(value string) bool {
	if at := commentRe.FindStringIndex(value); at != nil {
		value = value[:at[0]]
	}
	value = strings.TrimSpace(value)
	return plainIndexRe.MatchString(value) && !typeRe.MatchString(value) && !strings.HasSuffix(value, ",")
}

func isWord(s string) bool {
	for i := range len(s) {
		if !isNameByte(s[i]) {
			return false
		}
	}
	return true
}

// notOpaque keeps words, paths and numbers: a generated token mixes digits
// and letters.
func notOpaque(v string) bool {
	return !strings.ContainsAny(v, "0123456789") || !strings.ContainsAny(strings.ToLower(v), "abcdefghijklmnopqrstuvwxyz")
}

// valueEdits hides what follows group 1 in each match of re, unless keep accepts
// group 2, the value.
func valueEdits(re *regexp.Regexp, s string, keep func(string) bool) []edit {
	var edits []edit
	for _, at := range re.FindAllStringSubmatchIndex(s, -1) {
		if !keep(s[at[4]:at[5]]) {
			to := at[1]
			if strings.HasSuffix(s[at[3]:to], "[REDACTED") && strings.HasPrefix(s[to:], "]") {
				to++ // a value that is hidden in part ends with the whole marker
			}
			edits = append(edits, edit{at[3], to, redacted})
		}
	}
	return edits
}

func replaceValue(re *regexp.Regexp, s string, keep func(string) bool) string {
	p := passage{text: s}
	p.apply(valueEdits(re, s, keep))
	return p.text
}

// Groups of patterns, so that text runs only those it can match.
const (
	groupToken = 1 << iota
	groupHeader
	groupURL
	groupEnvAssign
	groupName
	groupCommand
	allGroups = 1<<iota - 1
)

// triggers are lower-case literals, at least one of which is in any text a
// group's patterns match. Go's regexp engine manages about a megabyte a second
// on these patterns; looking for literals first makes long output affordable.
var triggers = []struct {
	group    int
	literals []string
}{
	{groupToken, []string{
		"eyj", "sk-", "sk_", "rk-", "rk_", "pk-", "pk_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_",
		"glpat-", "gldt-", "glrt-", "glcbt-", "glptt-", "glsoat-", "xox", "xapp-", "akia", "asia", "abia", "acca",
		"aiza", "ya29.", "gocspx-", "1//0", "npm_", "pypi-", "hf_", "sg.", "whsec_", "hvs.", "hvb.", "hvr.",
		"doo_v1_", "dop_v1_", "dor_v1_", "tskey-", "glsa_", "shpat_", "shpca_", "shppa_", "shpss_", "lin_api_",
		"age-secret-key-", ":aa", "hooks.slack.com", "/api/webhooks/",
	}},
	{groupHeader, []string{"cookie", "authorization", "bearer"}},
	{groupURL, []string{"://", "key=", "sig=", "signature=", "auth=", "code=", "credential=", "token="}},
	{groupName, []string{"pass", "secret", "token", "jwt", "key", "credential", "cookie", "connection"}},
	{groupCommand, []string{"curl", "sshpass"}},
}

func groupsIn(line string) int {
	groups := 0
	lower := strings.ToLower(line)
	for _, t := range triggers {
		if groups&t.group != 0 {
			continue
		}
		for _, literal := range t.literals {
			if strings.Contains(lower, literal) {
				groups |= t.group
				break
			}
		}
	}
	if groups&groupToken == 0 && hasOpaqueRun(line) {
		groups |= groupToken
	}
	// NAME= or "name=
	for rest, base := line, 0; ; {
		i := strings.IndexByte(rest, '=')
		if i < 0 {
			return groups
		}
		start := base + i
		upper := true
		for start > 0 && isNameByte(line[start-1]) {
			start--
			upper = upper && (line[start] < 'a' || line[start] > 'z')
		}
		if start < base+i && (upper || (start > 0 && (line[start-1] == '"' || line[start-1] == '\''))) {
			return groups | groupEnvAssign
		}
		// "lowerUPPER=" holds no word boundary, so no pattern matches there.
		base += i + 1
		rest = line[base:]
	}
}

// hasOpaqueRun reports an underscore followed by 32 letters and digits.
func hasOpaqueRun(line string) bool {
	run, after := 0, false
	for i := range len(line) {
		switch c := line[i]; {
		case c == '_':
			run, after = 0, true
		case isNameByte(c):
			if run++; after && run >= 32 {
				return true
			}
		default:
			run, after = 0, false
		}
	}
	return false
}

func isNameByte(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// maxSpan is how many lines a quoted value or an env object may cover.
const maxSpan = 400

// redactText hides secrets and environment variables in free text. Text may pass
// through it at more than one layer: another pass changes nothing or, in rare
// tangles of quotes, hides more.
func redactText(s string) string {
	escaped := hasEscape(s)
	forms := withBorders(passage{text: s})
	if !escaped && len(forms) == 0 && (!strings.Contains(s, "+") || !strings.Contains(strings.ToLower(s), "bearer+")) {
		p := passage{text: s}
		p.redact(nil)
		return p.text
	}
	written := tracked(s)
	decoded := paddedTokens(written)
	if escaped || len(forms) > 0 {
		written.pieces = []piece{}
	}
	written.redact(nil)
	for i := range forms {
		forms[i].source = tracked(s).source
	}
	if escaped {
		forms = append(forms, decodings(s)...)
	}
	for _, p := range forms {
		decoded = append(decoded, paddedTokens(p)...)
		p.redact(written.pieces)
		decoded = append(decoded, p.hidden...)
	}
	return hideAlso(s, written, decoded)
}

func isSecretPath(s string) bool {
	// Session paths and commands can come from a different OS than the reader.
	return secretFileRe.MatchString(strings.ReplaceAll(s, `\`, "/"))
}

// redact applies every pattern to the text in the form it has now. It passes over
// the pieces that are the same in seen, in order, from another form of the text:
// the patterns hid the same there. They then stay as they are in p.text.
func (p *passage) redact(seen []piece) {
	if strings.Contains(p.text, "PRIVATE KEY") {
		p.hide(privateKeyRe, redacted, 0)
	}
	p.apply(envObjects(p.text))
	p.apply(variableDefaults(p.text))
	p.apply(tableColumns(p.text))
	p.apply(plistSecrets(p.text))
	// Sections go first: the other rules hide the bracket that opens a longer value.
	p.apply(lineEdits(p.text, redactNumbered(p.text, hideEnvSections)))
	p.apply(lineEdits(p.text, redactLines(p.text)))
	p.apply(lineEdits(p.text, redactNumbered(p.text, hideLines)))
	p.apply(literalSecrets(p.text)) // a line of a settings file has gone whole by now
	s := p.text
	var b strings.Builder
	b.Grow(len(s))
	for start := 0; start < len(s); {
		for len(seen) > 0 && seen[0].from < p.source[start] {
			seen = seen[1:]
		}
		if len(seen) > 0 && seen[0].from == p.source[start] && strings.HasPrefix(s[start:], seen[0].text) && seen[0].to == p.source[start+len(seen[0].text)] {
			b.WriteString(seen[0].text)
			start += len(seen[0].text)
			continue
		}
		chunk := firstLine(s[start:])
		groups := groupsIn(chunk)
		// A value can continue on later lines: take lines until the quotes
		// and brackets this one opens are closed.
		for n := 1; groups != 0 && n < maxSpan && start+len(chunk) < len(s) && openEnded(chunk); n++ {
			more := firstLine(s[start+len(chunk):])
			groups |= groupsIn(more)
			chunk = s[start : start+len(chunk)+len(more)]
		}
		part := passage{text: chunk}
		if p.source != nil {
			part.source = p.source[start : start+len(chunk)+1]
		}
		if p.pieces != nil {
			p.pieces = append(p.pieces, piece{chunk, part.source[0], part.source[len(chunk)]})
		}
		part.applyPatterns(groups)
		b.WriteString(part.text)
		p.hidden = append(p.hidden, part.hidden...)
		start += len(chunk)
	}
	p.text, p.source = b.String(), nil
}

// lineEdits lists what redactLines did: it only ever hides the end of a line.
func lineEdits(before, after string) []edit {
	if before == after {
		return nil
	}
	var edits []edit
	start := 0
	for line := range strings.SplitSeq(after, "\n") {
		old, _, _ := strings.Cut(before[start:], "\n")
		if line != old {
			kept := len(line) - len(redacted)
			if kept < 0 || !strings.HasPrefix(old, line[:kept]) {
				kept = 0
			}
			edits = append(edits, edit{start + kept, start + len(old), line[kept:]})
		}
		start += len(old) + 1
	}
	return edits
}

// firstLine returns the first line of s with its line end.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i+1]
	}
	return s
}

func openEnded(chunk string) bool {
	// The value is on the next line, after "name:" or "--name \\".
	if t := strings.TrimRight(chunk, " \t\r\n"); t != "" && strings.IndexByte("=:>\\", t[len(t)-1]) >= 0 {
		return true
	}
	return strings.Count(chunk, `"`)%2 == 1 || strings.Count(chunk, "'")%2 == 1
}

// hideToName hides what re finds after its first group, but not the name of the next
// value: something between them that ended the match before can be hidden by now.
func (p *passage) hideToName(re *regexp.Regexp) {
	var edits []edit
	for _, at := range re.FindAllStringSubmatchIndex(p.text, -1) {
		to := beforeName(p.text, at[3], at[1])
		if to == at[1] && to-at[3] > len(redacted) && strings.Contains(p.text[at[3]:to], redacted) {
			// The same for an option such as -p, but then its value goes, too.
			start := strings.LastIndexByte(p.text[:at[2]], '\n') + 1
			if l, ok := literalAt(p.text, to); ok && strings.Count(p.text[start:at[3]], string(l.quote))%2 == 0 && !isKey(p.text, l) {
				to = l.to
			}
		}
		if to > at[3] && !allHiddenRe.MatchString(p.text[at[3]:to]) {
			edits = append(edits, edit{at[3], to, redacted})
		}
	}
	p.apply(union(edits))
}

var allHiddenRe = regexp.MustCompile(`^\[REDACTED\](?:[ \-]*[A-Za-z0-9_\-]+=\[REDACTED\])*$`)

func (p *passage) applyPatterns(groups int) {
	if groups&groupToken != 0 {
		p.hide(tokenRe, redacted, 0)
		p.hideValues(opaqueRe, notOpaque)
	}
	if groups&groupHeader != 0 {
		p.hideToName(cookieRe)
		p.hide(authParamsRe, redacted, 0)
		p.hide(authRe, redacted, 0)
		p.hide(bearerRe, redacted, 0)
	}
	if groups&groupURL != 0 {
		p.hide(urlPasswordRe, redacted, len("@"))
		p.hide(urlTokenRe, redacted, len("@"))
		p.hide(urlQueryRe, redacted, 0)
	}
	if groups&groupEnvAssign != 0 {
		p.hideToName(envItemRe)
		p.hideValues(envAssignRe, notEnvValue)
	}
	if groups&groupName != 0 {
		p.hideValues(assignmentRe, notSecret)
		p.hideValues(secretFlagRe, notSecret)
		p.hideValues(proseRe, notOpaque)
		p.hide(uuidKeyRe, redacted, 0)
	}
	if groups&groupCommand != 0 {
		p.hideValues(curlUserRe, notSecret)
		p.hideValues(sshpassRe, notSecret)
	}
	if groups&groupHeader != 0 {
		var edits []edit
		for _, at := range bearerPlusRe.FindAllStringSubmatchIndex(p.text, -1) {
			if to := beforeName(p.text, at[3], at[1]); to > at[3] {
				edits = append(edits, edit{at[3], to, redacted})
			}
		}
		p.apply(edits)
	}
	p.apply(bareSettings(p.text))
}

// paddedTokens finds the tokens after "Bearer+" that end in "=" and that the
// patterns can take for the name of an environment variable, where the text shows
// that they are not. They are hidden besides what the patterns hide, because a
// marker inside a longer value would end that value early.
func paddedTokens(p passage) []edit {
	var edits []edit
	done := 0
	for i := range len(p.text) {
		if p.text[i] != '+' || i < max(done, 6) || !strings.EqualFold(p.text[i-6:i], "bearer") || i > 6 && isNameByte(p.text[i-7]) {
			continue
		}
		at := paddedTokenRe.FindStringSubmatchIndex(p.text[i:])
		if at == nil {
			// No later start in this run of token characters can match either, but
			// for its last "+", which blanks can follow.
			end := i + 1
			for end < len(p.text) && (isNameByte(p.text[end]) || strings.IndexByte("-.~+/", p.text[end]) >= 0) {
				end++
			}
			done = end - 1
			continue
		}
		from, to := i+at[3], i+at[1]
		done = to
		if p.text[to-2] == '=' {
			if m := envAfterRe.FindStringSubmatchIndex(p.text[to:]); m != nil && !notEnvValue(p.text[to+m[4]:to+m[5]]) {
				edits = append(edits, edit{p.source[to+m[4]], p.source[to+m[5]], redacted})
				done = to + m[5]
			}
		} else if name := lastNameRe.FindStringSubmatchIndex(p.text[max(from, to-100):to]); name == nil || name[2] < 0 || !endsAddress(p.text, i, to) {
			continue
		}
		edits = append(edits, edit{p.source[from], p.source[to], redacted})
	}
	return edits
}

// endsAddress reports text[end:] that goes on with a sign that separates parts of
// an address or ends one, or with a quote that can close one: at the end, in front of
// a bracket or comma, or with a quote like it before start.
func endsAddress(text string, start, end int) bool {
	rest := text[end:]
	if rest == "" {
		return false
	}
	if strings.IndexByte("&#/?+<>|*.!:~@^]}", rest[0]) >= 0 {
		return true
	}
	quote := strings.TrimLeft(rest, `\`)
	if quote == "" || strings.IndexByte("\"'`", quote[0]) < 0 {
		return rest[0] == '\\' // as in \u0026 and \n
	}
	return len(quote) == 1 || strings.IndexByte(",)]}", quote[1]) >= 0 || strings.LastIndexByte(text[:start], quote[0]) >= 0
}

// beforeName returns the end of the value text[from:to] without the name of
// another secret that it runs into, as in one/api_key=two. The name must stay:
// masked text is masked again once it is rendered, and that can hide more of
// what follows the name.
func beforeName(text string, from, to int) int {
	end := to
	if sign := strings.TrimLeft(text[to:], " \t\r\n"); sign != "" && (sign[0] == ':' || sign[0] == '=') {
		end = len(text) - len(sign) + 1
	}
	if end == len(text) {
		return to
	}
	from = max(from, end-100) // more than any name, so that a long value costs no more
	name := lastNameRe.FindStringSubmatchIndex(text[from:end])
	// "=" can also be padding at the end of a token.
	if name == nil || name[2] >= 0 && strings.IndexByte(" \t\r\n&#,;)%<>", text[end]) >= 0 {
		return to
	}
	return from + name[0]
}

// notEnvValue keeps only references and empty or already hidden values. Unlike
// a sensitive name, NAME=value needs no judgement about the value.
func notEnvValue(value string) bool {
	v := strings.Trim(value, "\"'\\")
	if v == "" || strings.HasPrefix(v, "[REDACTED") {
		return true
	}
	if v != value && value[0] == '\'' {
		return isPlaceholder(value)
	}
	return (v[0] == '$' || v[0] == '=') && !hasDefault(v)
}

// redactNumbered applies rules to lines behind numbers that they do not know.
func redactNumbered(s string, rules func(lines []string)) string {
	if !strings.ContainsAny(s, "=:") && !strings.Contains(s, "ENV") {
		return s
	}
	lines := strings.Split(s, "\n")
	hideNumberedLines(lines, rules)
	return strings.Join(lines, "\n")
}

// redactLines handles the layouts that only show across lines: a run of
// assignments, where values may contain spaces (the output of env, a dotenv
// file), YAML, where an env block or a value can cover several lines, and
// sections of variables in TOML.
func redactLines(s string) string {
	if !strings.ContainsAny(s, "=:") && !strings.Contains(s, "ENV") {
		return s
	}
	lines := strings.Split(s, "\n")
	hideLines(lines)
	return strings.Join(lines, "\n")
}

func hideLines(lines []string) {
	hideEnvSections(lines)
	for i := 0; i < len(lines); {
		end := i
		for end < len(lines) && envLineRe.MatchString(lines[end]) {
			end++
		}
		if end-i >= 3 {
			for ; i < end; i++ {
				lines[i] = replaceValue(envLineRe, lines[i], func(v string) bool { return strings.HasPrefix(v, "[REDACTED") })
			}
			continue
		}
		i = max(end, i+1)
	}
	for i := 0; i < len(lines); i++ {
		if !strings.ContainsAny(lines[i], "|>") || !secretBlockRe.MatchString(lines[i][len(gutterRe.FindString(lines[i])):]) {
			continue
		}
		for key := column(lines[i], true); i+1 < len(lines) && continues(lines[i+1], key); i++ {
			lines[i+1] = hideLine(lines[i+1])
		}
	}
	for i := 0; i < len(lines); i++ {
		gutter := ""
		if c := lines[i]; c != "" && c[0] <= '9' { // only then can it have one
			gutter = gutterRe.FindString(c)
		}
		if !maySetSecret(lines[i][len(gutter):]) {
			continue
		}
		g := secretLineRe.FindStringSubmatch(lines[i][len(gutter):])
		if g == nil {
			continue
		}
		key, more := column(lines[i], true), g[2][0] == ':'
		if g[3] == "" { // the value may start on the next line
			if !more || i+1 == len(lines) || !continues(lines[i+1], key) {
				continue
			}
			next := strings.TrimSpace(lines[i+1][len(gutterRe.FindString(lines[i+1])):])
			if yamlNameRe.MatchString(next) || (!secretPhrase(next) && !yamlSecret(next)) {
				continue
			}
		} else if secretPhrase(g[3]) || (more && yamlSecret(g[3])) {
			lines[i] = gutter + g[1] + redacted
		} else {
			continue
		}
		for ; more && i+1 < len(lines) && continues(lines[i+1], key); i++ {
			lines[i+1] = hideLine(lines[i+1])
		}
	}
	for i := 0; i < len(lines); i++ {
		number := numberRe.FindString(lines[i])
		g := envBlockRe.FindStringSubmatch(lines[i][len(number):])
		if g == nil {
			continue
		}
		indent := len(g[1])
		key := -1 // the column of the last name that has a value
		for i+1 < len(lines) {
			// In a numbered block, indentation starts after the number.
			gutter, next := "", lines[i+1]
			if number != "" {
				gutter = numberRe.FindString(next)
				next = next[len(gutter):]
			}
			rest := strings.TrimLeft(next, " \t+-|>0123456789:")
			deeper := len(next)-len(strings.TrimLeft(next, " \t+|>")) > indent
			item := strings.HasPrefix(strings.TrimLeft(next, " \t"), "- ")
			comment := strings.HasPrefix(rest, "#")
			if rest != "" && !deeper && !item && !comment {
				break
			}
			i++
			if comment && !deeper {
				continue
			}
			if key >= 0 && continues(next, key) {
				lines[i] = gutter + hideLine(next)
				continue
			}
			key = -1
			if yamlPairRe.MatchString(next) {
				key = column(next, true)
			} else if rest != "" && !comment && !envNameLineRe.MatchString(next) {
				lines[i] = gutter + hideLine(next)
				continue
			}
			lines[i] = gutter + replaceValue(yamlPairRe, next, notEnvValue)
		}
	}
}

// column is where a line's text starts, not counting its gutter. With key, list
// dashes before the text are skipped too.
func column(line string, key bool) int {
	line = line[len(gutterRe.FindString(line)):]
	text := strings.TrimLeft(line, " \t")
	for key && strings.HasPrefix(text, "- ") {
		text = strings.TrimLeft(text[1:], " \t")
	}
	return len(line) - len(text)
}

// continues reports a line that belongs to the YAML value of a name at column
// key: a blank line, or one that is indented further.
func continues(line string, key int) bool {
	return strings.TrimSpace(line[len(gutterRe.FindString(line)):]) == "" || column(line, false) > key
}

func hideLine(line string) string {
	start := len(gutterRe.FindString(line)) + column(line, false)
	if strings.TrimSpace(line[start:]) == "" {
		return line
	}
	return line[:start] + redacted
}

var (
	// Commands whose output is the environment. envPrints handles env itself, and
	// psPrints most forms of ps.
	envDumpRe = regexp.MustCompile(`(?m)(?:^|[\s;&|("'` + "`" + `/])printenv\b` +
		`|(?:^|[;&|({]\s*)(?:set|export|declare|typeset|readonly|(?:export|declare|typeset)\s+-[a-z]*[xp][a-z]*|compgen\s+-[ve])\s*(?:$|[|;&>)])` +
		// With -p these print the variables they name, too.
		`|(?:^|[\s;&|({"'` + "`" + `])(?:declare|typeset|readonly|export|local)\s+(?:[-+][A-Za-z]+\s+)*-[A-Za-z]*p[A-Za-z]*\b` +
		`|/proc/[^/\s]+/environ\b|\bshow-environment\b|\bps\s+[a-z]*e[a-z]*ww|\bdocker\s+(?:compose\s+)?(?:inspect|config)\b`)
	// Scripts that can print it.
	envScriptRe = regexp.MustCompile(`(?s)\b(?:python[0-9.]*|node|bun|deno|ruby|perl|php)\b.*(?:os\.environ|os\.getenv|process\.env|Deno\.env|\bENV\b|%ENV|getenv)`)
	// Commands whose output is a secret.
	secretCommandRe = regexp.MustCompile(`\b(?:gh\s+auth\s+(?:token|status\s+.*-t)|gcloud\s+auth\s+(?:application-default\s+)?print-|aws\s+(?:configure\s+(?:get|export)|sts\s+(?:assume|get-session)|secretsmanager\s+get|ssm\s+get-param|ecr\s+get-login)|az\s+account\s+get-access-token|infisical\s+(?:secrets|export|run)|secrets\s+(?:get|show|run|sync|export)|(?:bw|rbw)\s+(?:get|list|export|unlock)|op\s+(?:read|item\s+get)|pass\s+show|secret-tool\s+(?:lookup|search)|security\s+find-(?:generic|internet)-password|vault\s+(?:kv\s+get|read)|kubectl\s+(?:get|describe)\s+secrets?|sops\s+(?:-d|--decrypt|decrypt)|age\s+(?:-d|--decrypt)|gpg\s+.*(?:-d\b|--decrypt|--export-secret)|openssl\s+rand|docker\s+secret)`)
	// Files that exist to hold secrets or environment variables.
	secretFileRe = regexp.MustCompile(`(?i)(?:^|[/\s"'=:@<])(?:\.env(?:rc|[.*{][a-z0-9_.\-*{},]*|[\-_][a-z0-9_\-]+(?:\.(?:bak|local|old|enc))?\*?)?|\.en?\*|[a-z0-9_.\-]+\.env|\.secrets?(?:/[^\s"'` + "`" + `;|&)>]+)?|(?:[^\s"'=:@<]*/)?run/secrets/[^\s"'` + "`" + `;|&)>]+|\.dev\.vars(?:\.[a-z0-9_.\-]+)?|\.netrc|_netrc|\.pgpass|\.npmrc|\.pypirc|\.git-credentials|\.htpasswd|\.my\.cnf|\.vault-token|id_(?:rsa|dsa|ecdsa|ed25519)(?:_sk)?|credentials(?:\.(?:json|ya?ml|toml|db))?|secrets?\.(?:json|ya?ml|toml|env|txt)|[a-z0-9_.\-]*(?:api[_\-]?key|password|credential|private[_\-]?key)[a-z0-9_.\-]*\.(?:txt|json|ya?ml|csv|toml)|[a-z0-9_.\-]*token\.txt|auth\.json|oauth_creds\.json|rclone\.conf|\.s3cfg|[a-z0-9_.\-]+\.tfstate(?:\.backup)?|hosts\.yml|service[_\-]?account[a-z0-9_\-]*\.json|kubeconfig|[a-z0-9_.\-]+\.(?:pem|key|p12|pfx|jks|keystore|kdbx|age))(?:$|[\s"'` + "`" + `;|&)>?#*{])|/\.(?:aws|kube)/config\b|/\.docker/config\.json\b`)
)

// programRe matches a plain program name or path. A file descriptor, a variable
// or text with spaces is not one.
var programRe = regexp.MustCompile(`^[A-Za-z_./~][A-Za-z0-9_./~+\-]*$`)

// isEnv reports the env program by name or path. GNU's is genv on macOS.
func isEnv(word string) bool {
	return word == "env" || word == "genv" || strings.HasSuffix(word, "bin/env") || strings.HasSuffix(word, "bin/genv")
}

// envPrints reports words that run env without a program, which makes it print
// the environment. Other words may come first, as in "ssh host env". Only a word
// that is certainly a program clears the command; anything unclear counts as
// printing.
func envPrints(words []string) bool {
	for i, word := range words {
		if isEnv(word) && !envRunsProgram(words[i+1:]) {
			return true
		}
	}
	return false
}

// envRunsProgram reports arguments of env that certainly name a program. An
// option's value is not one, however the option is written: "-u X", "-vu X" and
// "--uns X" all leave out X.
func envRunsProgram(args []string) bool {
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		option, value, attached := envOption(word)
		if option == 0 {
			if at := strings.IndexByte(word, '='); at > 0 && !strings.Contains(word[:at], "$") {
				continue // an assignment
			}
			// The shell may expand this to nothing, or to more options.
			if strings.Contains(word, "$") {
				return false
			}
			if programRe.MatchString(word) {
				return true
			}
			continue
		}
		if option == '-' { // takes no value
			continue
		}
		if !attached {
			if len(args) == 0 {
				return false
			}
			value, args = args[0], args[1:]
		}
		switch option {
		case 'S': // more arguments, in one string with its own quotes and escapes
			if strings.ContainsAny(value, "\"'\\$#") {
				return false
			}
			args = append(strings.Fields(value), args...)
		case 'u':
			// Without quotes, an empty variable leaves the next word as the name.
			if strings.Contains(value, "$") {
				return false
			}
		}
	}
	return false
}

// envOption reads one word as an option of the GNU, BSD or BusyBox env. It
// returns the letter of an option that takes a value, with the value if the word
// holds that too, '-' for any other option, and 0 for a word that is none.
func envOption(word string) (option byte, value string, attached bool) {
	if !strings.HasPrefix(word, "-") {
		return 0, "", false
	}
	if long, ok := strings.CutPrefix(word, "--"); ok {
		name, value, attached := strings.Cut(long, "=")
		// GNU accepts any start of a name that fits only one option.
		for full, letter := range map[string]byte{"unset": 'u', "chdir": 'C', "split-string": 'S', "argv0": 'a'} {
			if name != "" && strings.HasPrefix(full, name) {
				return letter, value, attached
			}
		}
		return '-', "", false
	}
	// Letters may share a dash. The first one that takes a value ends them: its
	// value is the rest of the word or, if nothing is left, the next word.
	if at := strings.IndexAny(word, "uCSaPLU"); at > 0 {
		return word[at], word[at+1:], at+1 < len(word)
	}
	return '-', "", false
}

// psPrints reports words that run ps with the option that adds each program's
// environment: "e" without a dash, as in "ps axe" or "ps evww", or -E on macOS.
// With a dash, e selects every program, but when Linux can't read the options
// that way, as in "ps -auxe" or "ps -ef -ax", it drops the dashes.
func psPrints(words []string) bool {
	for i, word := range words {
		if word[strings.LastIndexByte(word, '/')+1:] == "ps" && (i == 0 || !listsContainers(words[i-1])) && psShowsEnv(words[i+1:]) {
			return true
		}
	}
	return false
}

func psShowsEnv(args []string) bool {
	value := false                // the word before takes this one as its value
	all, undashed := false, false // -e is there; the dashes may be dropped
	for _, arg := range args {
		letters, dash := strings.CutPrefix(arg, "-")
		if value && dash { // the value is missing, so the options can mean anything
			return true
		}
		switch {
		case value:
			value = false
		case strings.HasPrefix(letters, "-"):
			value = psLongValueRe.MatchString(letters)
		case strings.Contains(arg, "$"): // it may hold any option
			return true
		case dash:
			if strings.Contains(letters, "E") {
				return true
			}
			all = all || strings.Contains(letters, "e")
			undashed = undashed || strings.ContainsAny(letters, "gOux")
			at := strings.IndexAny(letters, "CGNOUgopqstu")
			value = at >= 0 && at == len(letters)-1
		default:
			// These letters take the rest of the word, or the next one.
			at := strings.IndexAny(letters, "NOUkopqt")
			options := letters
			if at >= 0 {
				options = letters[:at]
			}
			if isWord(options) && strings.Contains(options, "e") {
				return true
			}
			value = at >= 0 && at == len(letters)-1
		}
	}
	return value || all && undashed
}

// psLongValueRe matches a long option of ps whose value is the next word.
var psLongValueRe = regexp.MustCompile(`^-(?:cols|columns|format|[gG]roup|lines|pid|ppid|quick-pid|rows|sid|sort|tty|[uU]ser|width)$`)

// listsContainers reports a word before ps that makes it list containers, as in
// "docker compose ps".
func listsContainers(word string) bool {
	switch word {
	case "docker", "podman", "nerdctl", "compose", "docker-compose", "podman-compose":
		return true
	}
	return false
}

// shellPrints reports words that run a shell on a script, as in "bash -c set",
// where the script prints the environment.
func shellPrints(words []string) bool {
	for i, word := range words {
		switch word[strings.LastIndexByte(word, '/')+1:] {
		case "sh", "bash", "zsh", "dash", "ksh":
		default:
			continue
		}
		for j := i + 1; j+1 < len(words); j++ {
			if option := words[j]; strings.HasPrefix(option, "-") && !strings.HasPrefix(option, "--") && strings.Contains(option, "c") {
				if envDumpRe.MatchString(words[j+1]) {
					return true
				}
				break
			}
		}
	}
	return false
}

// shellCommands splits shell text into commands and those into words. It knows
// quotes, escapes, comments and operators, which is enough to find a program's
// arguments. A quoted word that holds a command itself, as after "bash -c", is
// split as well.
func shellCommands(text string, depth int) [][]string {
	var commands [][]string
	var words []string
	var word strings.Builder
	var nested []string
	inWord, quoted := false, false
	endWord := func() {
		if inWord {
			if quoted && strings.ContainsAny(word.String(), " \t\n;|&()<>`") {
				nested = append(nested, word.String())
			}
			words = append(words, word.String())
		}
		word.Reset()
		inWord, quoted = false, false
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			commands = append(commands, words)
		}
		words = nil
	}
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case ' ', '\t', '\r':
			endWord()
		case '\n', ';', '&', '|', '(', ')', '<', '>', '`':
			endCommand()
		case '#':
			if inWord {
				word.WriteByte(c)
				continue
			}
			if end := strings.IndexByte(text[i:], '\n'); end >= 0 {
				i += end - 1
			} else {
				i = len(text)
			}
		case '\\':
			if i++; i < len(text) && text[i] != '\n' {
				inWord = true
				word.WriteByte(text[i])
			}
		case '"', '\'':
			inWord, quoted = true, true
			for i++; i < len(text) && text[i] != c; i++ {
				if c == '"' && text[i] == '\\' && i+1 < len(text) {
					i++
				}
				word.WriteByte(text[i])
			}
		default:
			inWord = true
			word.WriteByte(c)
		}
	}
	endCommand()
	if depth < 3 {
		for _, inner := range nested {
			commands = append(commands, shellCommands(inner, depth+1)...)
		}
	}
	return commands
}

// revealingCommand reports a command whose output cannot be filtered by shape:
// "printenv X" prints a bare value with nothing around it to recognize.
func revealingCommand(command string) bool {
	if command == "" {
		return false
	}
	commands := shellCommands(command, 0)
	if slices.ContainsFunc(commands, envPrints) || slices.ContainsFunc(commands, shellPrints) || slices.ContainsFunc(commands, psPrints) || slices.ContainsFunc(commands, storePrints) || slices.ContainsFunc(commands, readsBareSecret) || readsBareSecretFile(command) || envDumpRe.MatchString(command) || envScriptRe.MatchString(command) || secretCommandRe.MatchString(command) {
		return true
	}
	return inAnyForm(command, namesSecretFile) || printsInherited(command) || printsEnvironment(command, commands)
}

// namesSecretFile reports a command that names a secrets file. JavaScript's
// process.env is spelled like a dotenv file.
func namesSecretFile(command string) bool {
	return isSecretPath(strings.NewReplacer("process.env", "", "meta.env", "").Replace(command))
}

// inAnyForm reports text that matches as written or once its percent escapes are
// decoded: file:///w/%2Eenv is a dotenv file to whoever opens it.
func inAnyForm(text string, matches func(string) bool) bool {
	return matches(text) || hasEscape(text) &&
		slices.ContainsFunc(decodings(text), func(p passage) bool { return matches(p.text) })
}

// A revealing step hides every string except the fields that say what it did.
// Payloads differ by tool and by agy release, so an unknown field counts as
// output.
func namesAction(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "type", "status", "createdat", "source", "id", "name", "originalname", "toolname", "servername", "cwd", "cmd", "query", "pattern":
		return true
	}
	for _, suffix := range []string{"commandline", "command", "path", "uri", "directory", "file"} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

// withheldKeys hold output or file contents. In a revealing step each is
// replaced whole, and none of them can mark a step as revealing.
var withheldKeys = map[string]bool{
	"combinedoutput": true, "output": true, "stdout": true, "stderr": true, "full": true,
	"content": true, "codecontent": true, "rawcontent": true, "contents": true, "filecontent": true,
	"actionresult": true, "result": true, "results": true, "response": true, "matchperline": true,
	"replacementcontent": true, "targetcontent": true, "replacementchunks": true, "unifieddiff": true, "diff": true,
	"error": true, "steprenderinfo": true, "payload": true,
}

// redactStep redacts one step object. The result has the same shape, so it
// still decodes as a daemon.Step.
func redactStep(raw json.RawMessage) (json.RawMessage, error) {
	v, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	step, ok := v.(map[string]any)
	if !ok {
		return nil, errNotObject
	}
	joinReplyPieces(step)
	redactGrepResults(step)
	return json.Marshal(redactValue(step, revealingStep(step)))
}

// redactGrepResults turns the matches of a file search into one text without the
// values they hold. One search can cover many files, so each match is first
// judged by its own path.
func redactGrepResults(step map[string]any) {
	grep, _ := step["grepSearch"].(map[string]any)
	delete(grep, "matches") // only this function writes it
	results, _ := grep["results"].([]any)
	if len(results) == 0 {
		return
	}
	var kept []grepResult
	var all []int
	files := map[string][]int{}
	for _, r := range results {
		var match grepResult
		raw, err := json.Marshal(r)
		if err != nil || json.Unmarshal(raw, &match) != nil {
			continue
		}
		if match.Content = strings.TrimRight(match.Content, "\r\n"); match.Content != "" {
			if revealingArgs(r) {
				match.Content = withheld
			} else {
				all = append(all, len(kept))
				files[match.path()] = append(files[match.path()], len(kept))
			}
		}
		kept = append(kept, match)
	}
	// A value can cover lines that are separate matches, and assignments give
	// each other away. Line numbers and file names between them would hide both.
	for _, matches := range files {
		redactTogether(kept, matches)
	}
	redactTogether(kept, all)
	// A lone line does not show the block it came from. In a settings file that
	// can be an env block, so no value there is safe to show.
	searched, _ := grep["searchPathUri"].(string)
	for _, i := range all {
		match := &kept[i]
		if match.Content != withheld && (configFileRe.MatchString(match.RelativePath) || configFileRe.MatchString(match.AbsolutePath) ||
			match.path() == "" && configFileRe.MatchString(searched)) {
			match.Content = hideSettings(match.Content)
		}
	}
	grep["results"] = []any{}
	grep["matches"] = grepText(kept)
}

var (
	// Files that can hold an env block, also as a template or a spare copy.
	configFileRe = regexp.MustCompile(`(?i)\.(?:ya?ml|json[c5]?|code-workspace|toml|ini|cfg|cnf|conf|config|properties|service|timer|socket|container|pod|tf|tfvars|hcl|plist)(?:\.(?:j2|tmpl|tpl|template|dist|example|sample|local|bak|old|orig))*~?$`)
	// name: value, name = value or "name":"value". Without a space after the
	// colon, an unquoted name can be half a value, as in user:password.
	settingRe = regexp.MustCompile(`^(\s*(?:(?:#|;|//)+\s*)?(?:- +)*(?:(?:"[^"\\]+"|'[^'\\]+')\s*[:=]\s*|[A-Za-z0-9_.\-/]+(?:\s*=\s*|\s*:\s+)))([^\s=].*)$`)
	// Lines without a value: a name alone, a section, brackets and comments.
	settingFrameRe = regexp.MustCompile(`^\s*(?:(?:- +)*(?:"[^"\\]+"|'[^'\\]+'|[A-Za-z0-9_.\-/]+)\s*:|\[\[?[A-Za-z0-9_.\-]+\]\]?|[\s{}\[\](),;\-]*|(?:#|;|//).*)\s*$`)
	// Values that only open a block or name a variable.
	settingOpenRe = regexp.MustCompile(`^(?:[{\[(]|[|>][+\-]?|["']?\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\}|\{\{[A-Za-z0-9_.\- ]+\}\})["']?,?)\s*$`)
)

// hideSettings hides the values on lines of a settings file. It keeps names,
// headings and comments, which say where a setting is.
func hideSettings(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if settingRe.MatchString(line) {
			lines[i] = replaceValue(settingRe, line, settingOpenRe.MatchString)
		} else if !settingFrameRe.MatchString(line) {
			// Not hideLine: a line that starts like a diff or a number is text here.
			lines[i] = line[:len(line)-len(strings.TrimLeft(line, " \t"))] + redacted
		}
	}
	return strings.Join(lines, "\n")
}

// redactTogether redacts the text of some matches as if they were one file. When
// it can't tell afterwards which line came from which match, it withholds all.
func redactTogether(results []grepResult, matches []int) {
	var text []string
	for _, i := range matches {
		text = append(text, results[i].Content)
	}
	joined := strings.Join(text, "\n")
	lines := strings.Split(redactText(joined), "\n")
	known := len(lines) == strings.Count(joined, "\n")+1
	for n, i := range matches {
		if !known {
			results[i].Content = withheld
			continue
		}
		size := strings.Count(text[n], "\n") + 1
		results[i].Content = strings.Join(lines[:size], "\n")
		lines = lines[size:]
	}
}

// joinReplyPieces moves the text of a reply that agy saved in pieces into its
// first piece, in the order ReplyText joins them. A cut can fall inside a secret,
// and neither half then looks like one.
func joinReplyPieces(step map[string]any) {
	planner, _ := step["plannerResponse"].(map[string]any)
	replies, _ := planner["steps"].([]any)
	for _, r := range replies {
		reply, _ := r.(map[string]any)
		var pieces []map[string]any
		var text strings.Builder
		add := func(v any) {
			piece, _ := v.(map[string]any)
			if s, ok := piece["text"].(string); ok {
				pieces = append(pieces, piece)
				text.WriteString(s)
			}
		}
		for _, name := range []string{"content", "modelOutput"} {
			block, _ := reply[name].(map[string]any)
			items, _ := block["content"].([]any)
			for _, v := range items {
				item, _ := v.(map[string]any)
				add(item["text"])
			}
		}
		add(reply["text"])
		for i, piece := range pieces {
			if piece["text"] = ""; i == 0 {
				piece["text"] = text.String()
			}
		}
	}
}

func decodeJSON(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// revealingStep reports a step that ran a revealing command or touched a
// secrets file. A planner step proposes many calls, so its calls are judged one
// by one in redactValue instead.
func revealingStep(step map[string]any) bool {
	for key, v := range step {
		if key == "plannerResponse" {
			continue
		}
		if revealingField(key, v) {
			return true
		}
	}
	return false
}

// revealingArgs looks for a revealing command or a secrets path among the
// fields that name what a tool acts on.
func revealingArgs(v any) bool { return revealingField("", v) }

// revealingField judges the value of one field. A list is judged by the name of
// the field that holds it, as in "paths": [...].
func revealingField(key string, v any) bool {
	k := strings.ToLower(key)
	isCommand := strings.Contains(k, "command") || k == "cmd" || k == "script" || k == "argv"
	switch t := v.(type) {
	case map[string]any:
		for name, child := range t {
			if k == "workspaceuristorelativepaths" {
				// A secrets path can span both the workspace and the file.
				if rel, ok := child.(string); ok && inAnyForm(filepath.Join(name, rel), isSecretPath) {
					return true
				}
			}
			if !withheldKeys[strings.ToLower(name)] && revealingField(name, child) {
				return true
			}
		}
	case []any:
		var words []string
		for _, child := range t {
			// "command": ["env", "A=b", "make"] is one command in words, while
			// "commands" lists whole ones.
			word, isWord := child.(string)
			if isWord {
				words = append(words, word)
			}
			if isWord && isCommand && !strings.HasSuffix(k, "s") {
				continue
			}
			if revealingField(key, child) {
				return true
			}
		}
		return isCommand && (envPrints(words) || shellPrints(words) || psPrints(words) || revealingCommand(strings.Join(words, " ")))
	case string:
		switch {
		case k == "argumentsjson":
			parsed, err := decodeJSON([]byte(t))
			return err == nil && revealingArgs(parsed)
		case isCommand:
			return revealingCommand(t)
		case strings.Contains(k, "path"), strings.Contains(k, "file"), strings.Contains(k, "uri"), strings.Contains(k, "directory"):
			// A folder can be called token too, as in a source tree.
			folder := strings.Contains(k, "dir") || strings.Contains(k, "search") || strings.Contains(k, "workspace")
			return inAnyForm(t, isSecretPath) || !folder && isBareSecretPath(t)
		}
	}
	return false
}

// redactPaths masks a map from workspace folders to paths inside them. The keys
// are folders, not setting names: one called design-token holds no token.
func redactPaths(v any) any {
	paths, ok := v.(map[string]any)
	if !ok {
		return redactValue(v, false)
	}
	out := make(map[string]any, len(paths))
	for dir, rel := range paths {
		out[redactText(dir)] = redactValue(rel, false)
	}
	return out
}

func redactValue(v any, hide bool) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for key, child := range t {
			list, isList := child.([]any)
			switch {
			case strings.EqualFold(key, "workspaceUrisToRelativePaths"):
				// Like absoluteUri, these paths name the action itself.
				out[key] = redactPaths(child)
			case namesSecretValue(key, child):
				out[redactText(key)] = blank(child, redacted)
			case hide && withheldKeys[strings.ToLower(key)]:
				out[redactText(key)] = blank(child, withheld)
			case strings.EqualFold(key, "argumentsJson"):
				out[key] = redactArguments(child, hide)
			case key == "media" && isList: // text under this name is no attachment
				out[key] = redactMedia(list, hide)
			default:
				if text, ok := child.(string); ok && hide && text != "" && !namesAction(key) {
					out[redactText(key)] = withheld
					continue
				}
				out[redactText(key)] = redactValue(child, hide)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			if _, ok := child.(string); ok && hide {
				child = withheld
			}
			out[i] = redactValue(child, hide)
		}
		return out
	case string:
		return redactText(t)
	}
	return v
}

// redactMedia redacts a list of attachments. A secret in one part of an address
// must not change how the renderer reads the other parts, such as the file name.
func redactMedia(media []any, hide bool) any {
	clean := redactValue(media, hide)
	after, _ := clean.([]any)
	for i := range after {
		item, _ := media[i].(map[string]any)
		masked, _ := after[i].(map[string]any)
		if masked == nil {
			continue
		}
		text := func(m map[string]any, key string) string { s, _ := m[key].(string); return s }
		located := func(m map[string]any) daemon.Media {
			return daemon.Media{URI: text(m, "uri"), SourceURI: text(m, "sourceUri"), DisplayName: text(m, "displayName")}
		}
		shown := render.MaskMediaLocations(located(item), located(masked))
		for key, location := range map[string]string{"uri": shown.URI, "sourceUri": shown.SourceURI} {
			if text(masked, key) != "" {
				masked[key] = location
			}
		}
	}
	return clean
}

// redactArguments redacts a tool call's arguments, which are JSON in a string.
func redactArguments(v any, hide bool) any {
	s, ok := v.(string)
	if !ok {
		return redactValue(v, hide)
	}
	parsed, err := decodeJSON([]byte(s))
	if err != nil {
		if hide {
			return withheld
		}
		return redactText(s)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(redactValue(parsed, hide || revealingArgs(parsed))) != nil {
		return redacted
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// namesSecretValue reports a field that holds environment variables or a secret.
func namesSecretValue(key string, v any) bool {
	return envKeyRe.MatchString(key) || sensitiveNameRe.MatchString(key) && !isScalarFlag(v)
}

// isScalarFlag keeps counters and switches such as "maxToken": 4096.
func isScalarFlag(v any) bool {
	switch v.(type) {
	case bool, json.Number, nil:
		return true
	}
	return false
}

// blank replaces every string under v and empties lists, keeping objects so
// the typed decoders still accept the payload.
func blank(v any, marker string) any {
	switch t := v.(type) {
	case map[string]any:
		if marker == redacted { // the names in an env object are dropped too
			return map[string]any{redacted: redacted}
		}
		out := make(map[string]any, len(t))
		for key, child := range t {
			under := marker
			if namesSecretValue(key, child) {
				under = redacted
			}
			out[redactText(key)] = blank(child, under)
		}
		return out
	case []any:
		return []any{}
	case string:
		if t == "" {
			return t
		}
		return marker
	case json.Number:
		if marker == redacted {
			return json.Number("0")
		}
	}
	return v
}
