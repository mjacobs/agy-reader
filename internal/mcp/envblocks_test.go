package mcp

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// hiddenWord has no shape that a pattern could recognize. "§" stands for it below.
const hiddenWord = "amberwalrus"

func TestEnvBlocksAreHidden(t *testing.T) {
	for name, text := range map[string]string{
		"variable in a value":        `{"env":{"HOME_DIR":"${HOME}","region":"§"}}`,
		"bracket in a value":         `{"env": {"PATTERN": "a}b", "region": "§"}}`,
		"escaped quote":              `{"env":{"A":"say \"}\"","region":"§"}}`,
		"value ends in a slash":      `{"env":{"A":"C:\\","B":"}","region":"§"}}`,
		"nested":                     `{"env":{"production":{"a":"b"},"test":{"region":"§"}}}`,
		"list":                       `"environment":[{"name":"A","value":"[x]"},{"name":"region","value":"§"}]`,
		"list of assignments":        `"Env": ["A={b", "x]", "§"]`,
		"over lines":                 "\"env\": {\n  \"A\": \"${B}\",\n  \"region\": \"§\"\n}",
		"numbered lines":             "1: \"env\": {\n2:   \"A\": \"${B}\",\n3:   \"region\": \"§\"\n4: }",
		"cut short":                  `{"env":{"A":"${B}","region":"§`,
		"cut short, brace":           `{"env":{"A":"a}b","region":"§`,
		"json in a string":           `"{\"env\":{\"A\":\"${B}\",\"region\":\"§\"}}"`,
		"json in a string twice":     `"{\\\"env\\\":{\\\"A\\\":\\\"}\\\",\\\"region\\\":\\\"§\\\"}}"`,
		"dev container":              `{"containerEnv":{"region":"§"}}`,
		"after a hidden block":       `{"env":{"a":"b"},"x":1,"remoteEnv":{"region":"§"}}`,
		"javascript":                 "env: {\n  // don't share\n  region: '§',\n},",
		"template string":            "env: { a: `}`, region: '§' }",
		"go map":                     `Env: map[string]string{"region": "§"}`,
		"toml inline":                `env = { "region" = "§" }`,
		"terraform":                  "environment {\n  variables = {\n    region = \"§\"\n  }\n}",
		"yaml in one line":           "env: { region: § }\nname: x",
		"yaml comment":               "env: # settings\n  region: §\nname: x",
		"yaml anchor":                "environment: &shared\n  region: §\nname: x",
		"yaml anchor, comment":       "environment: &shared # all\n  region: §\nname: x",
		"yaml extension":             "x-env: &env\n  region: §\nname: x",
		"yaml app engine":            "env_variables:\n  region: §\nname: x",
		"yaml quoted name":           "env:\n  \"the region\": §\nname: x",
		"toml":                       "[env]\n  # where\n  region = \"§\"\n[build]\n  x = 1",
		"toml, later line":           "[env]\nA = 1\n\nregion = \"§\"",
		"toml for one stage":         "[env.production.vars]\nregion = '§'",
		"toml over lines":            "[vars]\nregion = [\n  \"a\",\n  \"§\",\n]\n",
		"toml, short assignments":    "[env]\na=1\nb=2\nregion=[\n  \"§\",\n]",
		"toml, short, in grep":       "5:[env]\n6-a=1\n7-b=2\n8-region=[\n9-  \"§\",\n10-]",
		"toml, short, long text":     "[vars]\na=1\nb=2\nregion=\"\"\"\n§\n\"\"\"",
		"behind a hidden block":      "env: [REDACTED], env: {region: '§'}",
		"toml, quoted bracket":       "[env]\nregion = [\n  \"]\",\n  \"§\",\n]",
		"toml, bracket behind quote": "[env]\nregion = [\n  \"a\\\"]\", ']',\n  \"§\",\n]",
		"toml, bracket in a comment": "[env]\nregion = [ # ]\n  \"a\", # ]\n  \"§\",\n]",
		"toml, quotes in long text":  "[env]\nregion = \"\"\"\n ''' \\\"\"\" ]\n §\n\"\"\"\n",
		"toml long text":             "[vars]\nregion = \"\"\"\n a\n §\n\"\"\"\n",
		"toml numbered":              "4: [env]\n5:   region = \"§\"",
		"toml in a diff":             "+[env]\n+region = \"§\"",
		"inventory":                  "[app:vars]\nregion=§",
		"dockerfile":                 "FROM x\nENV region §\n",
		"dockerfile assignment":      "ENV region=§",
		"dockerfile over lines":      "ENV A=1 \\\n    region=§\nRUN x",

		"default":                  `echo "${DB_NAME:-§}"`,
		"default in compose":       "    environment:\n      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD:-§}\n",
		"default outside a block":  "password: ${DB_PASSWORD:-§}",
		"default, lower case":      "password: ${region:-§}",
		"default in quotes":        `password: "${region:-§}"`,
		"default without colon":    "x: ${DB_NAME-§}",
		"default that is assigned": `: "${DB_NAME:=§}"`,
		"default in a default":     "x: ${DB_NAME:-${OTHER_NAME:-§}}",
		"default after a variable": "x: ${DB_NAME:-$USER-§}",
		"default with a brace":     "x: ${DB_NAME:-{a}§}",
		"default like a path":      "x: ${DB_NAME:-/§/A1b2}",
		"default with spaces":      "x: ${DB_NAME:-amber §}",
		"default in a json block":  `"db_password": "${db_password:-§}"`,

		"grep -n -A":                   "5:    environment:\n6-      region: §\n7-      b: c",
		"grep -n -B":                   "5-    environment:\n6-      region: §\n7:      b: c",
		"grep -rn -A":                  "c.yaml:5:    environment:\nc.yaml-6-      region: §",
		"grep, awkward name":           "my-2-docs/a b.yaml:5:    environment:\nmy-2-docs/a b.yaml-6-      region: §",
		"grep on windows":              `C:\w\c.yaml:5:    environment:` + "\n" + `C:\w\c.yaml-6-      region: §`,
		"grep, second match":           "c.yaml:5:    environment:\nc.yaml-6-      a: b\nc.yaml:7:      region: §",
		"grep, no match line":          "c.yaml-5-    environment:\nc.yaml-6-      region: §",
		"grep, password block":         "5:  password: |-\n6-    §\n7-  b: c",
		"grep, password phrase":        "6-  password: amber §",
		"grep, toml":                   "5:[env]\n6-region = \"§\"",
		"grep, after a gap":            "1:x\n--\n5:    environment:\n6-      region: §",
		"grep in crlf":                 "5:    environment:\r\n6-      region: §\r",
		"behind a colour":              "\x1b[33menv: {\x1b[0m region: '§' }",
		"behind a line break":          `a\nenv: { region: '§' }`,
		"dockerfile, coloured":         "\x1b[34mENV region=§",
		"dockerfile, numbered":         "3:ENV region §",
		"grep without numbers":         "a.yaml:    env:\na.yaml-      region: §\nb.yaml-x: y",
		"grep without numbers, before": "a.yaml-    env:\na.yaml-      region: §\na.yaml:      b: c",
		"yaml text block":              "env: |\n  region=§\nz: 1",
		"bracket in a comment":         "\"env\": {\n  \"a\": 1, // x }\n  \"region\": \"§\"\n}",
		"bracket in a yaml comment":    "env: {\n  # it's }\n  region: \"§\"\n}",
		"terraform, one variable":      "env {\n  name = \"A\"\n  value = \"§\"\n}\n",
		"default, quoted bracket":      `x: ${DB_NAME:-"a}§"}`,
		"default, escaped bracket":     `x: ${DB_NAME:-a\}§}`,
		"default, open quote":          `x: ${DB_NAME:-"§} y`,
		"terraform in a diff":          "+  environment {\n+    region = \"§\"\n+  }\n",
		"terraform, numbered":          "     3\tenvironment {\n     4\t  region = \"§\"\n     5\t}\n",
		"terraform in grep":            "main.tf:2:  environment {\nmain.tf-3-    region = \"§\"\nmain.tf-4-  }\n",
		"terraform in json":            `{"text":"x {\n  environment {\n    region = \"§\"\n  }\n}"}`,
		"yaml, outer comment":          "    environment:\n      - A=x\n#      - B=y\n      - region=§\n    ports: 1\n",
		"yaml map, outer comment":      "env:\n  region: a\n#  old: x\n  other: §\n",
		"dockerfile with a comment":    "ENV a=1 \\\n    # note\n\n    region=§\nRUN x\n",
		"yaml item in one line":        "env:\n  - { name: region, value: § }\n",
		"yaml value on its own line":   "env:\n  region:\n    §\n  b: x\n",
		"yaml name with a slash":       "env:\n  a.b/c: §\n",
		"toml, long name":              "[env_vars]\nregion = \"§\"",
		"backquotes in values":         "{\"a\": \"`b\", \"env\": {\"region\": \"`§\"}}",
		"block comment":                "env: { a: /* } */ 'a', region: '§' }",
		"changed first line":           "-  env: {\n+  env: {\n+    region: '§',\n   },\n",
		"grep, assignments":            "4-token: abc\n5-  region=one\n6-zone=amber §\n7:name=x\n",
		"cut short after 5\"":          "5\" env: {\"region\": \"§",
		"bat":                          "   5   │     environment:\n   6   │       region: §",
		"bat -n":                       "   5     environment:\n   6       region: §\n   7     image: x",
	} {
		t.Run(name, func(t *testing.T) {
			got := redactText(strings.ReplaceAll(text, "§", hiddenWord))
			if strings.Contains(got, hiddenWord) {
				t.Errorf("value survived: %q", got)
			}
			if again := redactText(got); again != got {
				t.Errorf("not idempotent:\n%q\n%q", got, again)
			}
		})
	}
}

func TestTextNearEnvBlocksStays(t *testing.T) {
	for _, text := range []string{
		`"env": {}, "name": "x"`,
		"  \"environment\": {",
		"env: production\nname: x",
		"[environment]\n\nThe section above is empty.",
		"[vars]\nplain prose, not a setting",
		"[env] stands for the section",
		"x = [env]",
		"path: ${HOME}/bin",
		"path: ${HOME:-}",
		"work=${TMPDIR:-/tmp}/x",
		"root=${ROOT_DIR:-$HOME/.gemini/cli}",
		"exit ${STATUS_CODE:-0}",
		"Environment=[REDACTED]",
		"env: [REDACTED], env: {}",
		"n: ${count:-0}",
		"on: ${{ github.ref-name }}",
		"5:name: x\n6-image: y",
		"2026-12-28 10:00 region: x",
		"  3 apples\n  4 pears",
		"1. first\n2. second",
		"the environment {dev} is up",
		"ENVIRONMENT is a word",
		"ENV variables are read at start-up.",
		"services:\n  dev-env:\n    image: golang:1.27\n    command: go test\n",
		"Use the `env: {` key to open the block.",
		"env:\n  - HOME\n  # note\n",
		`{"a":{"b":"${C}"},"d":[1]}`,
	} {
		if got := redactText(text); got != text {
			t.Errorf("changed\n in: %q\nout: %q", text, got)
		}
	}
	// A block ends where its bracket closes, and one that is cut short with what holds it.
	for text, want := range map[string]string{
		"a.go:3:\tenv := []string{ a\nb.go:9:func main() {}\nc.go:4:// tests": "a.go:3:\tenv := []string\"[REDACTED]\"\nb.go:9:func main() {}\nc.go:4:// tests",
		"3:\tenv := []string{ a\n--\n9:x":                                     "3:\tenv := []string\"[REDACTED]\"\n--\n9:x",
		"@@ -1,2 +1,2 @@\n   env: {\n     a: 1,\n@@ -50 +50 @@\n+b":           "@@ -1,2 +1,2 @@\n   env: \"[REDACTED]\"\n@@ -50 +50 @@\n+b",
		"-  env: {\n+  env: {\n+    x: 1,\n   },\n   run: 'go',\n":            "-  env: \"[REDACTED]\",\n   run: 'go',\n",
		`{"diff":"@@\n env: {\n a", "summary":"All pass"}`:                    `{"diff":"@@\n env: "[REDACTED]"", "summary":"All pass"}`,
		"Use the `env: { a` key. Then run it.":                                "Use the `env: \"[REDACTED]\"` key. Then run it.",
		"env: {\n  A: 5\" wide,\n}\nfoo: bar":                                 "env: \"[REDACTED]\"\nfoo: bar",
		`{"env":{"a":"${B}"},"name":"x"}`:                                     `{"env":"[REDACTED]","name":"x"}`,
		"[env]\na = [\"[\", '{'] # {\n[build]\nc = 1":                         "[env]\na = [REDACTED]\n[build]\nc = 1",
		"[env]\na = \"b\"\n[build]\nc = \"d\"":                                "[env]\na = [REDACTED]\n[build]\nc = \"d\"",
		"c.yaml:1:env:\nc.yaml-2-  a: b\nc: d":                                "c.yaml:1:env:\nc.yaml-2-  a: [REDACTED]\nc: d",
		"x: ${DB_NAME:-abc} y":                                                "x: ${DB_NAME:-[REDACTED]} y",
		"```\n{\"env\":{\"a\":\"b\n```\nafter it":                             "```\n{\"env\":\"[REDACTED]\"\n```\nafter it",
	} {
		if got := redactText(text); got != want {
			t.Errorf("%q\n got %q\nwant %q", text, got, want)
		}
	}
}

// However a block of variables is written, no value in it may show: with any
// characters in the values, inside other JSON, and cut off at any place.
func TestNoValueOfAnEnvObjectShows(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"{", "}", "[", "]", `"`, `\`, "'", "`", "${A}", ",", ":", " ", "\n", "x", "é"}
	var value func(depth int) any
	value = func(depth int) any {
		if depth > 0 && r.Intn(3) == 0 {
			if r.Intn(2) == 0 {
				return []any{value(depth - 1), value(depth - 1)}
			}
			return map[string]any{"a": value(depth - 1), "b": value(depth - 1)}
		}
		var s strings.Builder
		for range r.Intn(4) {
			s.WriteString(pieces[r.Intn(len(pieces))])
		}
		s.WriteString(hiddenWord)
		for range r.Intn(4) {
			s.WriteString(pieces[r.Intn(len(pieces))])
		}
		return s.String()
	}
	for range 4000 {
		var v any = map[string]any{"env": map[string]any{"a": value(2), "b": value(2), "c": value(2)}, "z": "end"}
		text := ""
		for range 1 + r.Intn(3) {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			text = string(b)
			v = map[string]any{"text": text}
		}
		if r.Intn(2) == 0 {
			text = text[:r.Intn(len(text)+1)]
		}
		if got := redactText(text); strings.Contains(got, hiddenWord) {
			t.Fatalf("value survived\n in: %s\nout: %s", text, got)
		}
	}
}
