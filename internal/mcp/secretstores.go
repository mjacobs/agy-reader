package mcp

import (
	"regexp"
	"slices"
	"strings"
)

// secretStore is a program that can print a secret. It does when its words hold
// those of one call in order: options may stand between them, as in
// "kubectl -n prod get secret".
type secretStore struct {
	programs string
	calls    []string // each a list of patterns, one for each word
	// valued are options whose value is a word of its own, which says nothing
	// about what the program does.
	valued string
}

var secretStores = compileStores([]secretStore{
	{"kubectl|oc|k|kubecolor|k3s|microk8s|minikube", []string{`get|describe|edit (?:\S*,)?secrets?(?:[/,.].*)?`, `config view --raw`, `create token`}, "-n|--namespace|--context|--cluster|--user|--kubeconfig|-l|--selector|-f|--filename|-c|--container"},
	{"aws", []string{
		`secretsmanager (?:batch-)?get-(?:secret|random).*`, `ssm get-param.*`, `sts assume.*|get-.*-token`, `configure get|export.*`,
		`ecr|ecr-public|codeartifact get-(?:login|auth).*`, `iam create-access-key`, `eks get-token`, `rds generate-db-auth-token`,
	}, "--profile|--region|--output|--query|--endpoint-url"},
	{"gcloud", []string{`secrets versions access`, `auth print-.*`, `config config-helper`, `iam service-accounts keys create`}, "--project|--account|--format"},
	{"az", []string{
		`keyvault secret show|download`, `account get-access-token`, `keys? list|show|renew`, `ad sp create-for-rbac|credential`,
		`credentials? show|list`, `appsettings list|show`, `.*show-connection-string|connection-string.*`,
	}, "-n|--name|-g|--resource-group|--query|-o|--output"},
	{"op", []string{`read`, `item|document get`}, "--account|--vault|--session"},
	{"bw|rbw", []string{`get|list|export|unlock|login`}, "--session"},
	{"vault|bao", []string{`kv get`, `read|unwrap|login`, `token create`}, "-address|-namespace"},
	{"sops", []string{`-d|--decrypt|decrypt`}, ""},
	{"age|rage", []string{`-d|--decrypt`}, ""},
	{"ansible-vault", []string{`view|decrypt|edit`}, ""},
	{"security", []string{`find-(?:generic|internet)-password|dump-keychain`}, ""},
	{"secret-tool", []string{`lookup|search`}, ""},
	{"keyring|chamber", []string{`get|read|export|env`}, ""},
	{"gopass|lpass|prs|passage", []string{`show|cat|otp`}, ""},
	{"terraform|tofu|terragrunt", []string{`output`, `state pull|show`, `show -?-json`}, ""},
	{"pulumi", []string{`config get`, `.* --show-secrets`}, "-s|--stack|-C|--cwd"},
	{"helm", []string{`get values|all|manifest`}, "-n|--namespace|--kube-context"},
	{"heroku", []string{`config(?::get)?|auth:token`}, "-a|--app|-r|--remote"},
	{"fly|flyctl", []string{`auth token`, `tokens? create|attenuate`}, "-a|--app|-c|--config|-o|--org"},
	{"railway", []string{`variables?`}, ""},
	{"doppler", []string{`secrets`}, "-p|--project|-c|--config|-t|--token"},
	{"infisical", []string{`secrets|export|run`}, ""},
	{"npm|pnpm|yarn", []string{`config get .*(?:auth|token|password).*`, `token create`}, "--registry"},
	{"gh", []string{`auth token`, `auth status -t|--show-token`}, "--hostname|-h|-R|--repo"},
	{"glab", []string{`config get (?:.*token|password)`, `auth status -t|--show-token`}, "--hostname|-h|-R|--repo"},
	{"git", []string{`config .*(?:token|password|secret|extraheader)`, `credential fill`}, "-C|-c"},
	{"docker|podman|nerdctl", []string{`inspect`, `container|service|config|stack|swarm inspect|config`, `compose config|convert`, `secret`}, "-H|--host|-c|--context|-f|--file|-p|--project-name|--profile|--env-file"},
	{"docker-compose|podman-compose", []string{`config|convert`}, "-f|--file|-p|--project-name|--profile|--env-file"},
})

type compiledStore struct {
	programs, valued *regexp.Regexp
	calls            [][]*regexp.Regexp
	nested           bool // the first word of a call can follow others, as in "az storage account keys list"
}

func compileStores(stores []secretStore) []compiledStore {
	whole := func(pattern string) *regexp.Regexp { return regexp.MustCompile(`(?i)^(?:` + pattern + `)$`) }
	out := make([]compiledStore, len(stores))
	for i, s := range stores {
		out[i] = compiledStore{programs: whole(s.programs), valued: whole(s.valued), nested: s.programs == "az"}
		for _, call := range s.calls {
			var words []*regexp.Regexp
			for word := range strings.SplitSeq(call, " ") {
				words = append(words, whole(word))
			}
			out[i].calls = append(out[i].calls, words)
		}
	}
	return out
}

// programName is the program a word runs, without its folder.
func programName(word string) string {
	name := word[strings.LastIndexAny(word, `/\`)+1:]
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

// storePrints reports words that make a secret store print what it holds. Other
// words may come first, as in "ssh host kubectl get secret app".
func storePrints(words []string) bool {
	const enough = 100 // more names than any command has, so no need to read on
	seen := 0
	if onlyNames(words) {
		return false
	}
	for i, word := range words {
		name := programName(word)
		if name == "" {
			continue
		}
		if i == 0 && (name == "pass" || name == "gopass") && passPrints(words[1:]) {
			return true
		}
		for _, s := range secretStores {
			if !s.programs.MatchString(name) {
				continue
			}
			if seen++; seen > enough || slices.ContainsFunc(s.calls, func(call []*regexp.Regexp) bool { return s.holds(words[i+1:], call) }) {
				return true
			}
		}
	}
	return false
}

func (s compiledStore) holds(words []string, call []*regexp.Regexp) bool {
	first := !s.nested && !strings.HasPrefix(call[0].String(), "(?i)^(?:-")
	for i := 0; i < len(words) && len(call) > 0; i++ {
		word := words[i]
		switch {
		case call[0].MatchString(word):
			call, first = call[1:], false
		case s.valued.MatchString(word):
			i++
		case first && !strings.HasPrefix(word, "-") && word != "alpha" && word != "beta" && (i == 0 || !strings.HasPrefix(words[i-1], "-")):
			return false // the program does something else, as in "docker logs secret"
		}
	}
	return len(call) == 0
}

// onlyNames reports words of a program that searches or prints its arguments
// instead of running them.
func onlyNames(words []string) bool {
	if len(words) == 0 {
		return true
	}
	switch programName(words[0]) {
	case "grep", "egrep", "fgrep", "rg", "ag", "ack", "echo", "printf", "man", "which", "ls":
		return true
	}
	return programName(words[0]) == "git" && len(words) > 1 && words[1] == "grep"
}

// passPrints reports arguments of pass that name an entry to print. It does so
// without a command of its own: "pass web/shop".
func passPrints(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		switch arg {
		case "ls", "list", "find", "search", "init", "insert", "add", "edit", "rm", "remove", "delete", "mv", "rename", "cp", "copy", "git", "help", "version":
			return false
		}
		return true
	}
	return false
}

// bareSecretRe matches the name of a file that holds one secret and nothing else,
// as a daemon or a container writes it. The word is too common to look for it in
// any place of a command.
var bareSecretRe = regexp.MustCompile(`(?i)(?:^|/)(?:[a-z0-9_.\-]*[_.\-])?(?:token|api[_\-]?key|password|passwd|secret|secret[_\-]?key|access[_\-]?key)$`)

func isBareSecretPath(path string) bool {
	return inAnyForm(strings.TrimRight(path, "*"), func(s string) bool { return bareSecretRe.MatchString(strings.ReplaceAll(s, `\`, "/")) })
}

// inputRe matches the file that a command or "$(<token)" reads.
var inputRe = regexp.MustCompile(`(^|[^<])<[ \t]*["']?([^\s"'<>()&;|]+)`)

// readsBareInput is readsBareSecret for a file behind "<".
func readsBareInput(command string) bool {
	for _, at := range inputRe.FindAllStringSubmatchIndex(command, -1) {
		if isBareSecretPath(command[at[4]:at[5]]) && (strings.HasSuffix(strings.TrimRight(command[:at[3]], " \t"), "$(") || readerRe.MatchString(command)) {
			return true
		}
	}
	return false
}

var readerRe = regexp.MustCompile(`\b(?:cat|tac|head|tail|base64|xxd|od|tr|cut|sed|awk|jq|read|mapfile|tee)\b`)

// readsBareSecret reports words that print such a file.
func readsBareSecret(words []string) bool {
	if onlyNames(words) {
		return false
	}
	for i, word := range words {
		switch programName(word) {
		case "cat", "tac", "less", "more", "head", "tail", "bat", "batcat", "nl", "strings", "xxd", "od", "hexdump", "base64", "base32", "type", "gc", "get-content", "cut", "tr", "rev", "sed", "awk", "gawk", "jq":
			args := slices.DeleteFunc(slices.Clone(words[i+1:]), func(w string) bool { return strings.HasPrefix(w, "-") })
			switch programName(word) {
			case "sed", "awk", "gawk", "jq":
				args = args[min(1, len(args)):] // the script
			}
			return slices.ContainsFunc(args, isBareSecretPath)
		}
	}
	return false
}

// readsBareSecretFile is readsBareSecret for what its words do not show: a file
// behind "<", or a path as Windows writes it, whose backslashes a POSIX shell drops.
func readsBareSecretFile(command string) bool {
	return readsBareInput(command) || strings.Contains(command, `\`) && slices.ContainsFunc(shellCommands(strings.ReplaceAll(command, `\`, "/"), 0), readsBareSecret)
}
