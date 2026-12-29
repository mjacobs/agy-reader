package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Fake credentials are assembled here so that no file in the repository holds
// a string a secret scanner would flag.
var (
	fill      = strings.Repeat("a1B2c3D4", 6)
	fakeJWT   = "eyJ" + fill + "." + fill + "." + fill
	fakeGH    = "gh" + "p_" + fill
	fakeAWS   = "AK" + "IA" + "ABCDEFGHIJKLMNOP"
	fakePEM   = "-----BEGIN RSA PRIVATE " + "KEY-----\nMIIE" + fill + "\n" + fill + "\n-----END RSA PRIVATE " + "KEY-----"
	fakeValue = "correct-horse-battery"
)

func TestRedactTextHidesSecrets(t *testing.T) {
	for name, c := range secretCases {
		t.Run(name, func(t *testing.T) {
			got := redactText(c.text)
			if strings.Contains(got, c.secret) {
				t.Errorf("secret survived: %q", got)
			}
			if !strings.Contains(got, redacted) {
				t.Errorf("no marker in %q", got)
			}
			if again := redactText(got); again != got {
				t.Errorf("not idempotent:\n%q\n%q", got, again)
			}
		})
	}
}

// Choosing patterns by line must hide what running every pattern over the whole
// text hides.
func TestPatternGroupsMissNothing(t *testing.T) {
	filler := "plain line one\n"
	for name, c := range secretCases {
		text := filler + c.text + "\n" + filler
		want := text
		if strings.Contains(want, "PRIVATE KEY") {
			want = privateKeyRe.ReplaceAllString(want, redacted)
		}
		p := passage{text: want}
		p.apply(envObjects(p.text))
		p.apply(variableDefaults(p.text))
		p.apply(tableColumns(p.text))
		p.apply(plistSecrets(p.text))
		p.text = redactLines(p.text)
		p.apply(literalSecrets(p.text))
		p.applyPatterns(allGroups)
		want = p.text
		if got := redactText(text); got != want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}

var secretCases = map[string]struct{ text, secret string }{
	"jwt":                 {"got " + fakeJWT + " back", fill},
	"github":              {"remote: " + fakeGH, fill},
	"github fine-grained": {"github" + "_pat_" + fill, fill},
	"gitlab":              {"gl" + "pat-" + fill, fill},
	"anthropic":           {"s" + "k-ant-" + fill, fill},
	"openai":              {"s" + "k-" + fill, fill},
	"stripe":              {"s" + "k_live_" + fill, fill},
	"slack":               {"xo" + "xb-" + fill, fill},
	"slack webhook":       {"https://hooks.slack." + "com/services/T0/B0/" + fill, fill},
	"google":              {"AI" + "za" + fill, fill},
	"aws id":              {"id " + fakeAWS + " ok", fakeAWS},
	"hugging face":        {"h" + "f_" + fill, fill},
	"pem":                 {"key:\n" + fakePEM + "\nafter", fill},
	"pem cut short":       {strings.Split(fakePEM, "\n-----END")[0], fill},
	"pem in a diff":       {"+" + strings.ReplaceAll(fakePEM, "\n", "\n+"), fill},
	"pem in json":         {strings.ReplaceAll(fakePEM, "\n", `\n`), fill},
	"bearer":              {"Authorization: Bearer " + fakeValue, fakeValue},
	"basic in json":       {`{"authorization": "Basic ` + fakeValue + `"}`, fakeValue},
	"bearer alone":        {"curl -H 'X: bearer " + fakeValue + "'", fakeValue},
	"cookie":              {"Set-Cookie: sid=" + fakeValue + "; Path=/", fakeValue},
	"cookie quoted":       {`Set-Cookie: sid="` + fakeValue + `"; Path=/`, fakeValue},
	"second cookie":       {`Cookie: a="b"; sid="` + fakeValue + `"`, fakeValue},
	"cookie all quoted":   {`Cookie: "sid=` + fakeValue + `"`, fakeValue},
	"cookie in json text": {`"Set-Cookie: sid=\"` + fakeValue + `\"; Path=/"`, fakeValue},
	"cookie in curl":      {`curl -H 'Cookie: sid="` + fakeValue + `"' https://x`, fakeValue},
	"url password":        {"postgres://app:" + fakeValue + "@db/app", fakeValue},
	"url token":           {"https://" + fill + "@github.com/x/y", fill},
	"url signature":       {"https://x/y?a=1&sig=" + fakeValue + "&b=2", fakeValue},
	"json password":       {`{"password": "` + fakeValue + ` with spaces"}`, "with spaces"},
	"escaped json":        {`{\"client_secret\": \"` + fakeValue + `\"}`, fakeValue},
	"yaml api key":        {"api_key: " + fakeValue, fakeValue},
	"go assignment":       {`apiKey := "` + fakeValue + `"`, fakeValue},
	"camel case":          {`accessToken='` + fakeValue + `'`, fakeValue},
	"flag":                {"tool --password " + fakeValue + " run", fakeValue},
	"flag with equals":    {"tool --auth-token=" + fakeValue, fakeValue},
	"curl user":           {"curl -s -" + "u me:" + fakeValue + " https://x", fakeValue},
	"sshpass":             {"sshpass -p " + fakeValue + " ssh h", fakeValue},
	"env assignment":      {"FOO_MODE=" + fakeValue + " make", fakeValue},
	"env export":          {`export EDITOR_HINT="` + fakeValue + ` two"`, "two"},
	"env docker flag":     {"docker run -e REGION_NAME=" + fakeValue + " img", fakeValue},
	"env list item":       {`"Env": ["region=a ` + fakeValue + `", "x=y"]`, fakeValue},
	"env json object":     {`{"env": {"region": "` + fakeValue + `"}}`, fakeValue},
	"env escaped object":  {`{\"env\": {\"region\": \"` + fakeValue + `\"}}`, fakeValue},
	"env yaml block":      {"services:\n  web:\n    environment:\n      region: " + fakeValue + "\n    image: x", fakeValue},
	"env yaml list":       {"env:\n- name: region\n  value: " + fakeValue + "\nimage: x", fakeValue},
	"dotenv":              {"a=1\nregion=x " + fakeValue + "\nhttp_proxy=z", fakeValue},
	"dotenv with numbers": {"1: a=1\n2: region=x " + fakeValue + "\n3: b=z", fakeValue},
	"dotenv from cat -n":  {"     1\ta=1\n     2\tregion=x " + fakeValue + "\n     3\tb=z", fakeValue},
	"unlisted vendor":     {"key file holds zz_us_" + fill, fill},
	"uuid key":            {"set the key `0f9a8b7c-1234-4abc-8def-0123456789ab`", "0f9a8b7c"},
	"prose":               {"use the token 0f9a8b7c-1234-4abc-8def-0123456789ab for it", "0f9a8b7c"},
	"flag on next line":   {"tool --password \\\n  " + fakeValue, fakeValue},
	"session key":         {"session_key: " + fakeValue, fakeValue},
	"value on two lines":  {"password = \"first\n" + fakeValue + "\"", fakeValue},
	"value on next line":  {"api_key:\n  " + fakeValue, fakeValue},
	"yaml block":          {"db:\n  password: |-\n    one\n\n    " + fakeValue + "\n  port: 1", fakeValue},
	"yaml folded list":    {"- api_key: >\n    one\n    " + fakeValue + "\n- name: x", fakeValue},
	"yaml block numbered": {" 9: secret: |\n10:   one\n11:   " + fakeValue + "\n12: x: y", fakeValue},
	"yaml block in diff":  {"-    token: |\n-      one\n-      " + fakeValue + "\n     x: y", fakeValue},
	"env yaml value":      {"environment:\n  region: |-\n    one\n    " + fakeValue + "\nimage: x", fakeValue},
	"env yaml plain":      {"environment:\n  region: one\n    " + fakeValue + "\nimage: x", fakeValue},
	"env yaml list block": {"env:\n- name: region\n  value: |\n    one\n    " + fakeValue + "\nimage: x", fakeValue},
	"yaml phrase":         {"db:\n  password: amber " + fakeValue + "\n  port: 1", fakeValue},
	"yaml phrase wrapped": {"db:\n  password: amber cedar\n    quiet " + fakeValue + "\n  port: 1", fakeValue},
	"yaml word wrapped":   {"password: amber\n  " + fakeValue + "\nport: 1", fakeValue},
	"yaml phrase below":   {"password:\n  amber " + fakeValue + "\nport: 1", fakeValue},
	"yaml phrase, type":   {"password: string " + fakeValue, fakeValue},
	"yaml phrase, comma":  {"- password: amber, " + fakeValue, fakeValue},
	"yaml phrase in diff": {"+  password: amber\n+    quiet " + fakeValue + "\n+  port: 1", fakeValue},
	"yaml phrase, lines":  {"2:  password: amber " + fakeValue + "\n3:  port: 1", fakeValue},
	"yaml single quotes":  {"password: 'it''s " + fakeValue + "'", fakeValue},
	"credential phrase":   {"credential: amber " + fakeValue, fakeValue},
	"ini phrase":          {"password = amber " + fakeValue, fakeValue},
	"digest":              {`Authorization: Digest username="u", realm="lab", uri="/a", response="` + fakeValue + `", opaque="o"`, fakeValue},
	"digest in curl":      {`curl -H 'Authorization: Digest username="u", nc=1, response="` + fakeValue + `"' https://x`, fakeValue},
	"digest in json text": {`"Authorization: Digest username=\"u\", response=\"` + fakeValue + `\""`, fakeValue},
	"proxy digest":        {"Proxy-Authorization: Digest username=u, response=" + fakeValue, fakeValue},
	"aws signature":       {"Authorization: AWS4-HMAC-SHA256 Credential=a/b, SignedHeaders=host;date, Signature=" + fakeValue, fakeValue},
	"quoted percent":      {"password: '%" + fakeValue + "'", fakeValue},
	"quoted dollar":       {`"password": "$` + fakeValue + `"`, fakeValue},
	"quoted brace":        {`password="{` + fakeValue + `"`, fakeValue},
	"quoted dollar name":  {"password: '$fixtureWord'", "fixtureWord"},
	"bare percent":        {"password: %" + fakeValue, fakeValue},
	"env single quotes":   {"HINT_TEXT='$fixtureWord' make", "fixtureWord"},
	"negotiate":           {"Authorization: Negotiate " + fakeValue, fakeValue},
	"unknown scheme":      {"Authorization: Custom-1 " + fakeValue, fakeValue},
	"signed path":         {"GET /download?sig=" + fakeValue + " HTTP/1.1", fakeValue},
	"signed path, second": {"GET /d?a=1&x-amz-signature=" + fakeValue + " HTTP/1.1", fakeValue},
	"yaml brackets":       {"db_password: sample[orchid42]", "orchid42"},
	"yaml plain brackets": {"db_password: sample[orchid]", "orchid"},
	"yaml parentheses":    {"a:\n  db_password: sample(orchid)\n  port: 1", "orchid"},
	"yaml brackets below": {"db_password:\n  sample[orchid]", "orchid"},
	"bracket, no name":    {"password=p@ss[orchid", "orchid"},
	"brackets in a line":  {"use password=sample[orchid42] here", "orchid42"},
	"digits and bracket":  {"password: Tr0ub4dor(orchid", "orchid"},
	"env object on lines": {"\"env\": {\n  \"region\": \"" + fakeValue + "\"\n}", fakeValue},
}

// A filter that hides everything would pass the test above.
func TestRedactTextKeepsOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"The health check returns 200 even when the database is down.",
		"commit 7fdc3005334abae495e90947b1f210ec3b3df870",
		"session 22222222-2222-2222-2222-222222222222",
		"inputTokens: 4096, outputTokens: 12",
		"if err != nil {\n\treturn err\n}",
		"token := os.Getenv(\"NAME\")",
		"token = cfg.Auth.Token",
		"the token is missing_from_the_configuration",
		"test_renders_a_transcript_with_several_steps",
		"drop the --no-token\nand rerun",
		"password: string",
		"curl -H \"X-Key: $KEY\" https://example.com/a?b=c",
		"PATH=$PATH make",
		"see https://example.com:8080/path and file:///workspace/a.go",
		"key: value\nname: thing",
		"- Env: production is down\n- Next: fix it",
		"password: string | undefined",
		"def login(user: str, token: Optional[str] = None):",
		"password: list[str]",
		"password: list[str] # one for each user",
		"password: sample(input), # checked above",
		"password: hashPassword(input)",
		"password: sample(input),",
		"token = generate_token(user)",
		"password = args[i]",
		"token := parts[1]",
		"password: \"$DB_PASSWORD\"",
		"password: \"${DB_PASSWORD}\"",
		"password: '{{ .Password }}'",
		"password = '%s'",
		"password: \"<your password>\"",
		"password: string, // the login password",
		"token = strings.TrimSpace(line) + suffix",
		"if token == other.Token {\n\treturn\n}",
		"WWW-Authenticate: Digest realm=\"lab\"",
		"description: |\n  first line\n  second line\nname: x",
	} {
		if got := redactText(text); got != text {
			t.Errorf("changed ordinary text\n in: %q\nout: %q", text, got)
		}
	}
}

func TestRevealingCommand(t *testing.T) {
	for command, want := range map[string]bool{
		"printenv HOME":                             true,
		"env":                                       true,
		"env | sort":                                true,
		"env LC_ALL=C":                              true,
		"env -0":                                    true,
		"env -u HOME A=b | sort":                    true,
		`env A="b c" B='d e'`:                       true,
		"env -i PATH=/bin printf":                   false,
		"env --null # show the environment":         true,
		`env LC_ALL=C "/usr/bin/make" test`:         false,
		`bash -c "cd /w; env | sort"`:               true,
		`ssh host 'env'`:                            true,
		"/usr/bin/env":                              true,
		"/usr/bin/printenv X":                       true,
		`printf '%s\n' "$(env)"`:                    true,
		"printf '%s' \"`env`\"":                     true,
		`cat "<(env)"`:                              true,
		"env --split-string=LC_ALL=C":               true,
		`env -S "LC_ALL=C"`:                         true,
		`sh -c 'env "$@"'`:                          true,
		"env $EMPTY":                                true,
		"env 2>/dev/null | grep '^X='":              true,
		"env 2>&1":                                  true,
		"env -S ' -u TERM'":                         true,
		"env A=1 ./run.sh 2>&1":                     false,
		"env A=1 python3.12 -m x":                   false,
		`env A=1 "" `:                               true,
		"echo $(env)":                               true,
		"env > /tmp/out && cat /tmp/out":            true,
		"env \\\n  A=b":                             true,
		"#!/usr/bin/env python3\nprint('x')":        false,
		"env -u HOME make":                          false,
		"cd /x && env":                              true,
		"ssh host env":                              true,
		"set":                                       true,
		"export -p":                                 true,
		"cat /proc/self/environ":                    true,
		"systemctl --user show-environment":         true,
		`python3 -c "import os; print(os.environ)"`: true,
		`node -e "console.log(process.env)"`:        true,
		"echo $REGION":                              true,
		`printf '%s' "${API_KEY}"`:                  true,
		"cat .env":                                  true,
		"cat config/.env.local":                     true,
		"cat ~/.aws/credentials":                    true,
		"cat ~/.ssh/id_ed25519":                     true,
		"cat notes/vendor_api_key_Mine.txt":         true,
		"gh auth token":                             true,
		"kubectl get secret app -o yaml":            true,
		"infisical secrets":                         true,

		"env GOOS=linux go build":              false,
		"go test ./internal/env/...":           false,
		"grep -rn process.env src":             false,
		`echo "$db_password"`:                  true,
		"echo $region":                         true,
		"printf '%s\\n' \"${region}\"":         true,
		"n=1; echo $n $region":                 true,
		`n=1; echo "n; $n $region"`:            true,
		"token=$(cat x); echo $token":          true,
		`cat <<< "$region"`:                    true,
		"ssh host 'echo $region'":              true,
		"n=1; echo $n":                         false,
		"for f in *; do echo \"$f: ok\"; done": false,
		"while read -r a b; do echo $b; done":  false,
		"make; echo \"exit $?\"":               false,
		"awk '{print $1}' x":                   false,
		"out=$(ls); grep a <<< \"$out\"":       false,
		"N=1; echo $N":                         false,
		"for F in a b; do echo $F; done":       false,
		"set -euo pipefail; make":              false,
		"cat environment.go":                   false,
		"git status":                           false,
		"ls ~/.ssh":                            false,

		// Adding to a variable keeps the value it came with.
		`SESSION_ID+=-preview; echo "$SESSION_ID"`:      true,
		`REGION="$REGION-b"; echo "$REGION"`:            true,
		"REGION=${REGION:-west}; echo $REGION":          true,
		"out=; for f in *; do out+=$f; done; echo $out": false,
		"out=a; out=\"$out b\"; echo $out":              false,
		"n=0; n=$((n+1)); echo $n":                      false,
		"REGION=$(hostname -s); echo $REGION":           false,
		// Escaped quotes and line ends do not end what is printed.
		"echo \"Profile \\\"$PROFILE\\\" \\\nfor the build\"": true,
		"echo \"Profile \\\"$PROFILE\\\" \\\nfor the build":   true,
		"echo one \\\n  $PROFILE":                             true,
		"echo \\\"$PROFILE\\\"":                               true,
		`bash -c "echo \"a; $PROFILE\""`:                      true,
		"p=a; echo \"Profile \\\"$p\\\" \\\nfor the build\"":  false,
		// A pipe gives its command a copy of the variables.
		`printf 'a b' | read -r region REGION; echo $REGION`:                             true,
		"cat f | IFS=, read -r REGION && echo $REGION":                                   true,
		"cat f |& read REGION\necho $REGION":                                             true,
		"cat f | while read REGION; do :; done; echo $REGION":                            true,
		"cat f | while read a; do for b in 1; do :; done; REGION=$a; done; echo $REGION": true,
		"cat f | { read REGION; }; echo $REGION":                                         true,
		"cat f | (read REGION); echo $REGION":                                            true,
		"cat f | if read REGION; then :; fi; echo $REGION":                               true,
		"cat f | while read -r a b; do echo $b; done":                                    false,
		"cat f | while read a; do for b in 1; do :; done; echo $a; done":                 false,
		"cat f | { read -r a; echo $a; }":                                                false,
		"cat f | (read -r a; echo \"${a}\")":                                             false,
		"awk '{print it}' f | while read -r a; do printf '%s' \"$a\"; done":              false,
		`echo "REGION=$REGION"`:                                                          true,
		// Found by the last reviews.
		"test -f x || read -r a; echo $a":                                                      true,
		`PROFILE=${PROFILE:-PROFILE=default}; echo "$PROFILE"`:                                 true,
		`PROFILE=$(printf "{\"profile\":\"%s\"}" "$PROFILE"); echo "$PROFILE"`:                 true,
		`echo "$(printf 'local\n' | IFS="," read -r PROFILE; echo "$PROFILE")"`:                true,
		"printf x | read -r PROFILE # only the pipe's shell\necho \"$PROFILE\" # the parent's": true,
		"printf x | # first line\n  read -r PROFILE\necho \"$PROFILE\"":                        true,
		`echo "$PROFILE"; PROFILE=default`:                                                     true,
		`printf x | if read -r a; then if test "$a" = x; then :; fi; echo "$a"; fi`:            false,
		// Set only sometimes, only for one command, or only elsewhere.
		"false && X=1; echo $X":                      true,
		"cd /w && x=$(ls) && echo $x":                false,
		"cd /w && x=1 || echo $x":                    true,
		"true || x=1 && echo $x":                     true,
		"if test -f x; then X=1; fi; echo $X":        true,
		"if test -f x; then x=1; echo $x; fi":        false,
		"if x=$(ls); then echo $x; else echo no; fi": false,
		"for X in *; do :; done; echo $X":            true,
		"while read -r X; do :; done < f; echo $X":   true,
		"X=1 make; echo $X":                          true,
		"X=1 & echo $X":                              true,
		"(X=1); echo $X":                             true,
		"{ X=1; } | cat; echo $X":                    true,
		"read -r X < missing; echo $X":               true,
		"x=1; unset x; . ./f; echo $x":               true,
		"x=1; eval \"$(cat f)\"; echo $x":            true,
		"f() { X=1; }; echo $X":                      true,
		"case $1 in a) X=1;; esac; echo $X":          true,
		"x=1; ssh host 'echo $x'":                    true,
		"x=1; ssh host \"echo \\$x\"":                true,
		// Set to an inherited value.
		"x=$REGION; echo $x":                           true,
		"x=1; y=$x; x=$REGION; echo $x":                true,
		"x=$REGION; y=$x; echo $y":                     true,
		"for x in $REGIONS; do echo $x; done":          true,
		"x=1; x+=$REGION; echo $x":                     true,
		"n=REGION; echo ${!n}":                         true,
		"x=1; export x=$REGION; echo $x":               true,
		"local x=1; echo $x":                           false,
		"x=1; y=\"$x b\"; echo $y":                     false,
		"cat <<EOF\nregion $REGION\nEOF":               true,
		"cat <<-EOF | sort\n\tregion ${REGION}\n\tEOF": true,
		"x=1\ncat <<EOF\nregion $x\nEOF":               false,
		"cat <<'EOF'\nregion $REGION\nEOF":             false,
		"cat <<EOF\nplain\nEOF\nls $REGION":            false,
		// A script given to another shell.
		"bash <<'E'\nx=1; echo $x\nE":                                         false,
		"bash <<'E'\necho $REGION\nE":                                         true,
		"bash <<E\nx=1; echo $x\nE":                                           true,
		"bash -c 'x=1; echo $x'":                                              false,
		"bash -c 'echo $REGION'":                                              true,
		"x=1 # it's one\necho \"$x\"":                                         false,
		"x=1; echo a \\\n  $x":                                                false,
		"cat > f <<'E'\nit's a file\nE\nx=1; echo $x":                         false,
		"x=1; echo $x 'open":                                                  true,
		"test -f x || { read -r a; echo $a; }":                                false,
		`bash -c "echo \"\\\"name; \$PROFILE\\\"\""`:                          true,
		`cat f | IFS=';' read -r a REGION; printf '%s' "$REGION"`:             true,
		`cat f | IFS='|' read -r a REGION; printf '%s' "$REGION"`:             true,
		`bash -c "cat f | read -r REGION"; echo "$REGION"`:                    true,
		`bash -c "cat f | IFS=\";\" read -r REGION; echo \$REGION"`:           true,
		`cat f | (read -r a; printf '1) %s' "$a")`:                            false,
		`cat f | (read -r a; echo "$(date) ${a}"); echo "$a"`:                 true,
		`cat f | { read -r a; echo "} ${a}"; }`:                               false,
		`REGION=$(printf '%s-%s' "$(hostname -s)" "$REGION"); echo "$REGION"`: true,
		`REGION="$(id -u) $(echo "$REGION")"; echo "$REGION"`:                 true,
		`a=$(printf '%s' "$(hostname -s)"); echo "$a $a"`:                     false,
		`a=$(printf '(%s' x); b=$a; echo "$b"`:                                false,
		"read -r a < <(ls | head -1); echo $a":                                false,
		"ls | wc -l; n=1; echo $n":                                            false,
		"n=$(ls | wc -l); echo $n":                                            false,
		"case $1 in a|b) n=1;; esac; echo $n":                                 true,
	} {
		if got := revealingCommand(command); got != want {
			t.Errorf("revealingCommand(%q) = %v, want %v", command, got, want)
		}
	}
}

// The value of an option of env is not a program, however the option is written.
func TestEnvOptionValues(t *testing.T) {
	for command, want := range map[string]bool{
		"env -vu TERM":                       true,
		"env -iu TERM":                       true,
		"env -0u TERM | sort -z":             true,
		"env -vu TERM 2>/dev/null | grep hi": true,
		"env -v -u TERM -u HOME":             true,
		"env -vuTERM":                        true,
		"env -vC /tmp":                       true,
		"env -C/tmp":                         true,
		"env -va name":                       true,
		"env --uns TERM":                     true,
		"env --uns=TERM":                     true,
		"env --ch /tmp":                      true,
		"env --arg name":                     true,
		"env -P /bin":                        true, // BSD
		"env -L staff":                       true,
		"env -vU staff":                      true,
		"genv -vu TERM":                      true,
		"/opt/x/gnubin/env -vu TERM":         true,
		"sudo -E env -vu TERM":               true,
		`bash -c "cd /w; env -vu TERM"`:      true,
		"env -vu":                            true,
		// Split strings hold more options.
		"env -S -vu TERM":            true,
		"env -vS '-u TERM'":          true,
		"env -vS-u TERM":             true,
		"env -S'-u' TERM":            true,
		"env --split-string=-u TERM": true,
		"env --spl '-u' TERM":        true,
		`env -S "A='b TERM c'"`:      true,
		`env -S 'A=b # make'`:        true,
		`env -S '${X}' TERM`:         true,
		// A variable may hold options, or nothing.
		"env $OPTIONS TERM":  true,
		`env "$X" TERM`:      true,
		"env -u $X make":     true,
		"env $NAME=b TERM":   true,
		"env -vu TERM $PROG": true,

		"env -vu TERM make":               false,
		"env -vuTERM make":                false,
		"env -i -u X make":                false,
		"env -iv PATH=/bin make":          false,
		"env -vu TERM A=b make test":      false,
		"env -C /x make":                  false,
		`env -C "$ROOT" make`:             false,
		"env --chdir=/x make":             false,
		"env --ignore-signal=INT ./run":   false,
		"env -- make":                     false,
		"env - make":                      false,
		"env A=$B make":                   false,
		"env -S 'A=b make' test":          false,
		"env -vS make":                    false,
		"genv -u X make":                  false,
		"grep env -r src":                 false,
		"grep env -rn src":                false,
		"rg env -C 3 src":                 false,
		"go test ./env -run X":            false,
		"python3 -m venv .venv && ls env": true, // as before: unclear
	} {
		if got := revealingCommand(command); got != want {
			t.Errorf("revealingCommand(%q) = %v, want %v", command, got, want)
		}
	}
	for args, want := range map[string]bool{
		`{"command":["env","-vu","TERM"]}`:        true,
		`{"command":["env","-vu","TERM","make"]}`: false,
	} {
		v, err := decodeJSON([]byte(args))
		if err != nil {
			t.Fatal(err)
		}
		if got := revealingArgs(v); got != want {
			t.Errorf("%s: %v", args, got)
		}
	}
}

func TestShellCommandsThatPrintVariables(t *testing.T) {
	for command, want := range map[string]bool{
		"declare -p region":                  true,
		"declare -px region":                 true,
		"declare -x -p region":               true,
		"cd /w && declare -p region | cat":   true,
		"declare | grep region":              true,
		"typeset -p region":                  true,
		"typeset -xp":                        true,
		"readonly -p":                        true,
		"bash -c 'declare -p region'":        true,
		"bash -c set":                        true,
		"bash -lc 'set | grep region'":       true,
		"docker exec web sh -c 'export -p'":  true,
		"sudo sh -ec 'export'":               true,
		"ps e":                               true,
		"ps axe | grep server":               true,
		"ps auxe":                            true,
		"ps auxeww":                          true,
		"ps evww":                            true,
		"ps ww e":                            true,
		"ps -p 12 -o pid e":                  true,
		"ps -auxe":                           true,
		"ps -auxeww | grep server":           true,
		"ps -ef -ax":                         true,
		"ps -Eww":                            true,
		"/bin/ps axe":                        true,
		"ssh host ps axe":                    true,
		"docker compose exec web ps axe":     true,
		"ps $OPTIONS":                        true,
		"ps -e":                              false,
		"ps -eww":                            false,
		"ps -eo pid,etime,cmd":               false,
		"ps -C server -o etime":              false,
		"ps -fu me":                          false,
		"ps axo etime":                       false,
		"ps aux --sort etime":                false,
		"docker ps e":                        false,
		"grep ps notes":                      false,
		"declare -A seen":                    false,
		"declare -r x=1; make":               false,
		"typeset -x FOO=1; make":             false,
		"mkdir -p declare":                   false,
		"ps -ef":                             false,
		"ps aux | grep e":                    false,
		"ps -p 12 -o etime=":                 false,
		"docker compose ps web":              false,
		"docker compose ps server":           false,
		"bash -c 'set -e; make'":             false,
		"bash -c 'make'":                     false,
		`grep -rn "export" src`:              false,
		"bash scripts/set":                   false,
		"git commit -m 'declare the params'": false,
	} {
		if got := revealingCommand(command); got != want {
			t.Errorf("revealingCommand(%q) = %v, want %v", command, got, want)
		}
	}
}

// agy can save one reply in pieces, and a cut may fall inside a secret.
func TestSecretSavedInPieces(t *testing.T) {
	for name, pieces := range map[string][]string{
		"token":    {"the key is " + fakeGH[:24], fakeGH[24:] + " ok"},
		"password": {`password: "amber`, ` cedar meadow" ok`},
		"three":    {"key " + fakeGH[:24], fakeGH[24:30], fakeGH[30:]},
	} {
		var items []string
		for _, p := range pieces {
			b, _ := json.Marshal(p)
			items = append(items, `{"text":{"text":`+string(b)+`}}`)
		}
		last := len(items) - 1
		for layout, planner := range map[string]string{
			"one block":  `{"content":{"content":[` + strings.Join(items, ",") + `]}}`,
			"two blocks": `{"content":{"content":[` + strings.Join(items[:last], ",") + `]},"modelOutput":{"content":[` + items[last] + `]}}`,
		} {
			text := transcript{steps: []json.RawMessage{json.RawMessage(step("PLANNER_RESPONSE", stamp(1), `"plannerResponse":{"steps":[`+planner+`]}`))}}.markdown(0)
			if strings.Contains(text, "D4") || strings.Contains(text, "cedar") || !strings.Contains(text, redacted) {
				t.Errorf("%s, %s: %s", name, layout, text)
			}
		}
	}
}

// The part of a value after a space has no name beside it to give it away.
func TestEnvWithCombinedFlagsShowsNoValue(t *testing.T) {
	root, dir := emptyRoot(t)
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "",
		step("RUN_COMMAND", stamp(1), `"runCommand":{"commandLine":"env -vu TERM | grep HINT","combinedOutput":{"full":"HINT=amber cedar"}}`)), day(1))
	c := connect(t, root)
	for tool, args := range map[string]map[string]any{
		"get_session":     {"session_id": idNew},
		"get_tool_calls":  {"session_id": idNew, "include_results": true},
		"search_sessions": {"query": "hint"},
	} {
		text, failed := c.call(tool, args)
		if failed || !strings.Contains(text, "env -vu TERM") || strings.Contains(text, "cedar") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	var found searchOutput
	c.decode("search_sessions", map[string]any{"query": "cedar"}, &found)
	if len(found.Sessions) != 0 {
		t.Errorf("search confirmed a hidden value: %+v", found)
	}
}

// bare has no shape a pattern could recognize: only its context gives it away.
const bare = "plainword"

func TestRedactStepWithholdsOutput(t *testing.T) {
	call := func(args string) string {
		b, _ := json.Marshal(args)
		return `"metadata":{"toolCall":{"name":"t","argumentsJson":` + string(b) + `}}`
	}
	for name, step := range map[string]string{
		"printenv":       `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"printenv REGION","combinedOutput":{"full":"` + bare + `"}}}`,
		"proposed only":  `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"proposedCommandLine":"env","combinedOutput":"` + bare + `"}}`,
		"view dotenv":    `{"type":"CORTEX_STEP_TYPE_VIEW_FILE","viewFile":{"absolutePathUri":"file:///w/.env","content":"` + bare + `"}}`,
		"view key":       `{"type":"CORTEX_STEP_TYPE_VIEW_FILE","viewFile":{"absolutePathUri":"file:///w/tls/server.key","content":"` + bare + `"}}`,
		"edit dotenv":    `{"type":"CORTEX_STEP_TYPE_CODE_ACTION","codeAction":{"actionSpec":{"command":{"file":{"absoluteUri":"file:///w/.env"},"replacementChunks":[{"replacementContent":"` + bare + `"}]}},"actionResult":{"edit":{"diff":{"unifiedDiff":{"lines":[{"text":"` + bare + `"}]}}}}}}`,
		"write argument": `{"type":"CORTEX_STEP_TYPE_GENERIC",` + call(`{"TargetFile":"/w/.env","CodeContent":"`+bare+`"}`) + `}`,
		"generic result": `{"type":"CORTEX_STEP_TYPE_GENERIC",` + call(`{"CommandLine":"env"}`) + `,"generic":{"result":{"result":"` + bare + `"}}}`,
		"env argument":   `{"type":"CORTEX_STEP_TYPE_MCP_TOOL",` + call(`{"env":{"REGION":"`+bare+`"}}`) + `}`,
		"secret field":   `{"type":"CORTEX_STEP_TYPE_MCP_TOOL","mcpTool":{"clientSecret":{"nested":["` + bare + `"]}}}`,
		"mcp result":     `{"type":"CORTEX_STEP_TYPE_MCP_TOOL",` + call(`{"Path":"/w/.env"}`) + `,"mcpTool":{"resultString":"` + bare + `"}}`,
		"nested call":    `{"type":"CORTEX_STEP_TYPE_MCP_TOOL","mcpTool":{"toolCall":{"argumentsJson":"{\"Path\":\"/w/.env\"}"},"resultString":"` + bare + `"}}`,
		"list of paths":  `{"type":"CORTEX_STEP_TYPE_MCP_TOOL",` + call(`{"paths":["/w/README.md","/w/.env"]}`) + `,"mcpTool":{"resultString":"` + bare + `"}}`,
		"command words":  `{"type":"CORTEX_STEP_TYPE_MCP_TOOL",` + call(`{"command":["printenv","REGION"]}`) + `,"mcpTool":{"resultString":"` + bare + `"}}`,
		"unknown field":  `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"printenv REGION","combinedOutput":{"text":"` + bare + `"},"newField":["` + bare + `"]}}`,
		"planner call":   `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","plannerResponse":{"toolCalls":[{"name":"write","argumentsJson":"{\"TargetFile\":\"/w/.env\",\"CodeContent\":\"` + bare + `\"}"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := redactStep([]byte(step))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(got), bare) {
				t.Errorf("value survived: %s", got)
			}
			tr := transcript{steps: []json.RawMessage{json.RawMessage(step)}}
			text := tr.markdown(0)
			if strings.Contains(text, bare) {
				t.Errorf("value rendered: %s", text)
			}
			if strings.Contains(text, "could not be decoded") {
				t.Error("redacted step no longer decodes")
			}
		})
	}
}

func TestRedactStepKeepsOrdinaryOutput(t *testing.T) {
	step := `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","runCommand":{"commandLine":"go test ./...","cwd":"/w","exitCode":0,"combinedOutput":{"full":"ok  example.com/app 0.01s"}}}`
	text := transcript{steps: []json.RawMessage{json.RawMessage(step)}}.markdown(0)
	for _, want := range []string{"go test ./...", "ok  example.com/app 0.01s", "**Exit Code:** `0`"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
}

func TestBracketedPasswordBeforeComment(t *testing.T) {
	for text, want := range map[string]string{
		"db_password: sample[orchid] # local database\nport: 5432":    "db_password: [REDACTED]\nport: 5432",
		"db_password: sample(orchid)\t# local\nport: 5432":            "db_password: [REDACTED]\nport: 5432",
		"db_password: sample[orchid]#extra # local\nport: 5432":       "db_password: [REDACTED]\nport: 5432",
		"db_password: sample[orchid]; # local\nport: 5432":            "db_password: [REDACTED]\nport: 5432",
		"db_password:\n  sample[orchid] # local database\nport: 5432": "db_password:\n  [REDACTED]\nport: 5432",
	} {
		if got := redactText(text); got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	}
}

// Only the value's own lines are hidden, not the settings after it.
func TestYAMLBlockEndsWithItsValue(t *testing.T) {
	got := redactText("db:\n  password: |-\n    one\n    two\n  port: 5432\nname: walrus")
	if want := "db:\n  password: [REDACTED]\n    [REDACTED]\n    [REDACTED]\n  port: 5432\nname: walrus"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestRedactStepHidesYAMLBlockInArguments(t *testing.T) {
	raw := step("CODE_ACTION", stamp(1), "")
	args, err := json.Marshal(`{"CodeContent":"db:\n  password: |-\n    one\n    fixture line\n"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw = strings.Replace(raw, `"metadata":{`, `"metadata":{"toolCall":{"id":"a","name":"write_to_file","argumentsJson":`+string(args)+`},`, 1)
	got, err := redactStep(json.RawMessage(raw))
	if err != nil || strings.Contains(string(got), "fixture line") {
		t.Errorf("got %s, err %v", got, err)
	}
}

// Neither fix may swallow what comes after the secret.
func TestPhrasesAndHeadersEndWithTheSecret(t *testing.T) {
	for text, want := range map[string]string{
		"db:\n  password: amber cedar\n    quiet meadow\n  port: 5432":             "db:\n  password: [REDACTED]\n    [REDACTED]\n  port: 5432",
		`curl -H 'Authorization: Digest username="u", response="abc"' https://x/y`: `curl -H 'Authorization: [REDACTED]' https://x/y`,
	} {
		if got := redactText(text); got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	}
}

// Every "Bearer+" of a long run without "=" once read the rest of the line again:
// 37 seconds for this one. A padded token after the run is still hidden.
func TestRedactLongRunOfUnpaddedBearerTokens(t *testing.T) {
	line := strings.Repeat("Bearer+ABCDEF01234567A/", 8000)
	start := time.Now()
	got := redactText(line + " see https://x.example/a?h=Bearer+QWERTYUIOP12345A==&p=1")
	if spent := time.Since(start); spent > 5*time.Second {
		t.Errorf("took %s", spent)
	}
	if strings.Contains(got, "QWERTYUIOP12345A") {
		t.Errorf("a padded token shows: %s", got[len(got)-80:])
	}
}
