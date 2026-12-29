package mcp

import (
	"regexp"
	"slices"
	"strings"
)

// More ways to print the environment: tools with a language of their own, and
// PowerShell and cmd on Windows.
var (
	envToolRe = regexp.MustCompile(`(?s)\b[gmn]?awk\b.*\bENVIRON\b` +
		`|\b(?:tsx|ts-node|lua|luajit|pypy3?|Rscript|julia|elixir|pwsh|powershell)\b.*(?:process\.env|getenv|os\.environ|\bENV\b|get_env)` +
		`|\bpython[0-9.]*\b.*(?:\bimport\s+[\w, ]*\benviron\b|\benviron\s*(?:[\[(]|\.(?:get|items|copy|values)\b))|\b[bB]un\b.*Bun\.env|\bgo\s+run\b.*os\.(?:Getenv|Environ|LookupEnv)\b` +
		`|\bpsql\b.*\\getenv\b|\bnu\b.*\$env\b|\blaunchctl\s+(?:getenv|export)\b|\bdirenv\s+export\b`)
	systemctlRe = regexp.MustCompile(`\bsystemctl\b[^\n;|&]*\sshow\b([^\n;|&]*)`)
	propertyRe  = regexp.MustCompile(`(?:^|\s)(?:-p|-P|--property|--value\s+-p)(?:\s+|=)?\S`)

	// The Env: drive as the argument of a command that lists or reads. "$env:" is a
	// variable, and Test-Path says only whether there is one.
	envDriveRe = regexp.MustCompile(`(?im)(?:^|[\s;|&("'{=@])(?:get-childitem|get-item|get-itemproperty|get-content|gci|gi|gp|gc|dir|ls|cat|type)\b[^\n;|]*?[\s"',(]env:`)
	envClassRe = regexp.MustCompile(`(?i)\]::(?:getenvironmentvariables?|expandenvironmentvariables)\(|\bwmic\s+environment\b|\bwin32_environment\b|\b(?:set-location|cd|sl|pushd|push-location)\s+env:|\breg(?:\.exe)?\s+query\b[^\n]*\\environment\b|\bhk(?:cu|lm|ey_[a-z_]+):?\\[^\n]*\\?environment\b`)
	// "set" and "set NAME" print in cmd, "set NAME=x" does not.
	cmdSetRe = regexp.MustCompile(`(?i)\bcmd(?:\.exe)?["']?\s+(?:/{1,2}[a-z:]+\s+)*/{1,2}[ck]\s+["']?(?:[^"'\n]*[&|])?\s*@?(?:call\s+)?set(?:\s+[a-z_][a-z0-9_]*)?\s*(?:$|["'&|>\n]|\d>)`)
	// Two capitals or three letters: %Y%m%d is a date, and %C3%A9 a letter in an address.
	cmdEchoRe    = regexp.MustCompile(`\b(?i:echo)\b[^\n]*?(?:%((?i:[a-z][a-z_][a-z0-9_()]+)|[A-Z_][A-Z][A-Z0-9_]+)|[\s="']%([A-Z][A-Z]))(?::[^%\n]*)?%`)
	cmdDelayedRe = regexp.MustCompile(`(?i)\bcmd(?:\.exe)?\s[^\n]*/v\b[^\n]*!([a-z_][a-z0-9_]*)!`)

	powerVarRe    = regexp.MustCompile(`(?i)\$(?:\{env:[^}\n]+\}|env:[a-z_][a-z0-9_]*)`)
	powerPathRe   = regexp.MustCompile(`(?i)^\$\{?env:(?:temp|tmp|userprofile|home|homepath|appdata|localappdata|programdata|programfiles(?:\(x86\))?|systemroot|windir)\}?[\\/]`)
	powerCastRe   = regexp.MustCompile(`^(?:\[[A-Za-z.\[\]]+\]\s*)+`)
	powerIfRe     = regexp.MustCompile(`(?i)(?:^|[;\n])\s*(\$[a-z_][a-z0-9_]*\s*\+?=\s*)(?:if|switch|try)\b[^;\n]*$`)
	powerSetRe    = regexp.MustCompile(`^\s*(?:[+*/%-]|\?\?)?=`)
	powerAssignRe = regexp.MustCompile(`(?i)(?:^|[\s;{(])(\$[a-z_][a-z0-9_]*)\s*\+?=\s*[^;\n|]*$`)
	powerPrintRe  = regexp.MustCompile(`(?i)^(?:write(?:-(?:output|host|error|warning|verbose|debug|information))?|echo|out-(?:string|host|default)|\[(?:system\.)?console\]::)\b`)
	powerStartRe  = regexp.MustCompile(`(?i)^(?:\S*[/\\])?(?:pwsh|powershell)(?:\.exe)?["']?\s+(?:(?:-[a-z]+(?:\s+[^\s"'$-]\S*)?\s+)*?-c(?:ommand)?\s+)?`)
)

// harmlessVars are set by cmd itself.
var harmlessVars = map[string]bool{"errorlevel": true, "date": true, "time": true, "random": true, "cd": true, "cmdextversion": true}

func printsEnvironment(command string, commands [][]string) bool {
	if envToolRe.MatchString(command) || envDriveRe.MatchString(command) || envClassRe.MatchString(command) || cmdSetRe.MatchString(command) {
		return true
	}
	for _, m := range systemctlRe.FindAllStringSubmatch(command, -1) {
		if strings.Contains(m[1], "Environment") || !propertyRe.MatchString(m[1]) {
			return true
		}
	}
	for _, re := range []*regexp.Regexp{cmdEchoRe, cmdDelayedRe} {
		for _, m := range re.FindAllStringSubmatch(command, -1) {
			if !harmlessVars[strings.ToLower(m[1])] { // m[1] is empty for two capitals
				return true
			}
		}
	}
	return slices.ContainsFunc(commands, jqPrints) || powershellPrints(command)
}

// jqEnvRe matches jq's env and $ENV in a program. ".env" is a field.
var (
	jqEnvRe = regexp.MustCompile(`\$ENV\b|(?:^|[^.\w"$@])env(?:$|[^\w":])`)

	// {name, env} takes the field.
	jqFieldRe = regexp.MustCompile(`[{,]\s*env\s*[,}]`)
)

// jqPrints reports words that run jq with a program that reads the environment. The
// other words of jq are files, which can be called env.json.
func jqPrints(words []string) bool {
	for i, word := range words {
		switch programName(word) {
		case "jq", "gojq", "jaq", "yq":
		default:
			continue
		}
		for args := words[i+1:]; len(args) > 0; args = args[1:] {
			switch arg := args[0]; {
			case arg == "--arg" || arg == "--argjson" || arg == "--slurpfile" || arg == "--rawfile":
				args = args[min(2, len(args)-1):]
			case arg == "--indent" || arg == "-L" || arg == "-f" || arg == "--from-file" || arg == "-o" || arg == "-p":
				args = args[min(1, len(args)-1):]
			case strings.HasPrefix(arg, "-") || i+1 < len(words) && (arg == "eval" || arg == "e" || arg == "ea" || arg == "eval-all"):
			default:
				arg = jqFieldRe.ReplaceAllStringFunc(arg, func(field string) string {
					return strings.Replace(field, "env", "", 1)
				})
				return jqEnvRe.MatchString(arg) || strings.Contains(arg, "strenv(")
			}
		}
	}
	return false
}

// powershellPrints reports a command that prints $env:NAME: a statement that is only
// a value prints it, and so does Write-Output. It follows a value into one variable.
func powershellPrints(command string) bool {
	if !strings.Contains(strings.ToLower(command), "env:") {
		return false
	}
	var holders []string
	found := powerVarRe.FindAllStringIndex(command, -1)
	if len(found) > 300 {
		return true // more than anyone writes, and slow to follow
	}
	for _, at := range found {
		if m := powerPathRe.FindString(command[at[0]:]); m != "" {
			// $env:TEMP\x.log is a path.
			continue
		}
		if powerSetRe.MatchString(command[at[1]:]) {
			continue
		}
		before := statementStart(command, at[0])
		if printsValue(before) {
			return true
		}
		if m := powerAssignRe.FindStringSubmatch(before); m != nil && len(holders) < 20 && !slices.Contains(holders, m[1]) {
			holders = append(holders, m[1])
		}
	}
	for _, name := range holders {
		for from := 0; ; {
			i := strings.Index(command[from:], name)
			if i < 0 {
				break
			}
			at := from + i
			from = at + len(name)
			if from < len(command) && isNameByte(command[from]) || powerSetRe.MatchString(command[from:]) {
				continue
			}
			if printsValue(statementStart(command, at)) {
				return true
			}
		}
	}
	return false
}

// statementStart returns the statement that command[at] is in, up to there. It is short
// where there is no sign that ends one, since only its start matters.
func statementStart(command string, at int) string {
	before := command[max(0, at-2000):at]
	if m := powerIfRe.FindStringSubmatch(before); m != nil {
		return m[1] // $x = if (a) { b } else { c } prints nothing
	}
	from, quote := 0, byte(0)
	depth := 0 // of the values in @{ }
	for i := 0; i < len(before); i++ {
		switch c := before[i]; {
		case c == '`':
			i++
		case c == '\n':
			from, quote, depth = i+1, 0, 0
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && !powerStartRe.MatchString(strings.TrimLeft(before[from:i], " \t")+" "):
			quote = c
		case c == '{' && i > 0 && before[i-1] == '@':
			depth++
		case c == '}' && depth > 0:
			depth--
		case depth > 0:
		case strings.IndexByte(";|{}", c) >= 0:
			from = i + 1
		case c == '&' && i > 0 && before[i-1] == '&':
			from = i + 1
		}
	}
	return strings.TrimLeft(before[from:], " \t\r")
}

// printsValue reports the start of a statement after which a value is printed.
func printsValue(before string) bool {
	if n := len(powerStartRe.FindString(before)); n > 0 {
		before = strings.TrimLeft(before[n:], " \t")
		if before != "" && (before[0] == '"' || before[0] == '\'') {
			before = before[1:]
		}
	}
	before = strings.TrimLeft(before, " \t(@")
	if !strings.Contains(before, "]::") {
		before = strings.TrimLeft(powerCastRe.ReplaceAllString(before, ""), "(@")
	}
	if strings.HasPrefix(before, "{") {
		return true // the values of @{ } alone
	}
	return before == "" || before[0] == '"' || before[0] == '\'' || powerPrintRe.MatchString(before)
}
