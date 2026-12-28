package validation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mjacobs/agy-reader/internal/testfixture"
)

type secretItem struct {
	name  string
	value string
}

type mcpSummary struct {
	ID         string   `json:"id"`
	Title      string   `json:"title,omitempty"`
	Workspaces []string `json:"workspaces,omitempty"`
	Models     []string `json:"models,omitempty"`
	Steps      int      `json:"steps"`
	ParentID   string   `json:"parent_id,omitempty"`
	Surface    string   `json:"surface,omitempty"`
	Source     string   `json:"source"`
}

type mcpListOutput struct {
	Sessions   []mcpSummary `json:"sessions"`
	Total      int          `json:"total"`
	NextOffset int          `json:"next_offset,omitempty"`
	Warnings   []string     `json:"warnings,omitempty"`
}

type mcpSearchHit struct {
	mcpSummary
	MatchingSteps int `json:"matching_steps"`
	Matches       []struct {
		Step    int    `json:"step"`
		Type    string `json:"type,omitempty"`
		Snippet string `json:"snippet"`
	} `json:"matches"`
}

type mcpSearchOutput struct {
	Sessions   []mcpSearchHit `json:"sessions"`
	NextOffset int            `json:"next_offset,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
}

type mcpToolCall struct {
	Step      int    `json:"step"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	Result    string `json:"result,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type mcpCallsOutput struct {
	SessionID  string        `json:"session_id"`
	Calls      []mcpToolCall `json:"calls"`
	Total      int           `json:"total"`
	NextOffset int           `json:"next_offset,omitempty"`
	Warning    string        `json:"warning,omitempty"`
}

type mcpE2EClient struct {
	t         *testing.T
	session   *sdk.ClientSession
	responses []labeledResponse
}

type labeledResponse struct {
	label string
	text  string
}

func (c *mcpE2EClient) call(label, tool string, args map[string]any) (string, bool) {
	c.t.Helper()
	res, err := c.session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		c.t.Fatalf("%s (%s): %v", label, tool, err)
	}
	if len(res.Content) == 0 {
		c.t.Fatalf("%s (%s): empty content", label, tool)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	c.responses = append(c.responses, labeledResponse{label: label, text: text})
	return text, res.IsError
}

func (c *mcpE2EClient) decode(label, tool string, args map[string]any, out any) {
	c.t.Helper()
	text, isErr := c.call(label, tool, args)
	if isErr {
		c.t.Fatalf("%s (%s) returned error: %s", label, tool, text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		c.t.Fatalf("%s (%s) invalid JSON: %v\n%s", label, tool, err, text)
	}
}

func fakeFill(tag string) string {
	return strings.Repeat(tag+"7kP2", 6)
}

func stepJSON(kind, at, members string) string {
	if members != "" {
		members = "," + members
	}
	return fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_%s","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q}%s}`, kind, at, members)
}

func sessionJSON(id, workspace, model, created, extra string, steps ...string) string {
	return fmt.Sprintf(`{"cascadeId":%q,"metadata":{"createdAt":%q,"workspaces":[{"workspaceFolderAbsoluteUri":"file://%s"}]%s},`+
		`"generatorMetadata":[{"chatModel":{"modelDisplayName":%q}}],"steps":[%s]}`,
		id, created, workspace, extra, model, strings.Join(steps, ","))
}

func writeFileAt(t *testing.T, dir, name, content string, mod time.Time) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return path
}

func fixtureDay(d int) time.Time { return time.Date(2026, 3, d, 12, 0, 0, 0, time.UTC) }
func fixtureStamp(d int) string  { return fixtureDay(d).Format(time.RFC3339Nano) }

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func extractTranscriptBody(t *testing.T, text string) string {
	t.Helper()
	_, afterHeader, ok := strings.Cut(text, "- Steps: ")
	if !ok {
		t.Fatalf("get_session missing Steps header: %q", text)
	}
	_, rest, ok := strings.Cut(afterHeader, "\n\n")
	if !ok {
		t.Fatalf("get_session missing blank line after header: %q", text)
	}
	body, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatalf("get_session missing footer separator: %q", text)
	}
	return body
}

func assertNoSecrets(t *testing.T, label, text string, secrets []secretItem) {
	t.Helper()
	for _, s := range secrets {
		if s.value != "" && strings.Contains(text, s.value) {
			t.Errorf("%s leaked synthetic secret %s", label, s.name)
		}
	}
}

func assertSnapshotsEqual(t *testing.T, label string, before, after map[string]testfixture.FileDigest) {
	t.Helper()
	for rel, want := range before {
		got, ok := after[rel]
		if !ok {
			t.Errorf("%s: entry removed: %s", label, rel)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: entry mutated: %s\n before: %+v\n  after: %+v", label, rel, want, got)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			t.Errorf("%s: unexpected entry created: %s", label, rel)
		}
	}
}

func extractCorpusSecrets(slug string, raw []byte) []secretItem {
	// A marker cut between two reply pieces is whole only in the joined reply.
	text := string(bytes.Join(append([][]byte{raw}, privacySplitReplies(raw)...), []byte("\n")))
	seen := map[string]bool{}
	var out []secretItem
	add := func(kind, val string) {
		if val == "" || seen[val] {
			return
		}
		seen[val] = true
		out = append(out, secretItem{name: fmt.Sprintf("corpus/%s/%s", slug, kind), value: val})
	}

	// Match realistic synthetic token shapes without writing literal prefixes verbatim.
	prefixes := []string{
		"gh" + "p_[A-Za-z0-9]{16,}",
		"gith" + "ub_pat_[A-Za-z0-9_]{16,}",
		"s" + "k-[A-Za-z0-9_\\-]{16,}",
		"s" + "k_live_[A-Za-z0-9]{12,}",
		"AK" + "IA[A-Z0-9]{16}",
		"AI" + "za[A-Za-z0-9_\\-]{30,}",
		"xo" + "xb-[A-Za-z0-9\\-]{10,}",
		"ey" + "J[A-Za-z0-9_\\-]{8,}\\.[A-Za-z0-9_\\-]{8,}\\.[A-Za-z0-9_\\-]*",
		"gl" + "pat-[A-Za-z0-9_\\-.]{16,}",
		"h" + "f_[A-Za-z0-9]{20,}",
		"np" + "m_[A-Za-z0-9]{20,}",
	}
	tokenShapeRe := regexp.MustCompile(`\b(?:` + strings.Join(prefixes, "|") + `)`)
	for i, m := range tokenShapeRe.FindAllString(text, -1) {
		add(fmt.Sprintf("token-%d", i), m)
	}

	// Match FAKE_TEST_ values that sit on the RHS of "=" or ":" so env/config key names are skipped.
	rhsFakeRe := regexp.MustCompile(`(?:=|:[\t ]*["']?)(FAKE_TEST_[A-Za-z0-9_\-]{4,})`)
	for i, m := range rhsFakeRe.FindAllStringSubmatch(text, -1) {
		add(fmt.Sprintf("fake-%d", i), m[1])
	}
	return out
}

func TestExtractCorpusSecretsReadsSplitReplies(t *testing.T) {
	raw := []byte(`{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"API_KEY=FAKE_"}},{"text":{"text":"TEST_API_KEY_SPLIT_4827"}}]}}]}}]}`)
	got := extractCorpusSecrets("split", raw)
	if !slices.ContainsFunc(got, func(s secretItem) bool { return s.value == privacySyntheticMarker+"API_KEY_SPLIT_4827" }) {
		t.Fatalf("split secret not extracted, got %d values", len(got))
	}
}

func TestMCPSessionStdioRedactionAndImmutability(t *testing.T) {
	// Build the real agy-reader-mcp binary once for this test.
	binPath := filepath.Join(t.TempDir(), "agy-reader-mcp")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/agy-reader-mcp")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build agy-reader-mcp: %v\n%s", err, out)
	}

	// Runtime-assembled synthetic secrets so static scanners see zero secret-like literals.
	splitFill := fakeFill("sP")
	modelFill := fakeFill("mO")
	jwtFillA := fakeFill("jA")
	jwtFillB := fakeFill("jB")
	argFill := fakeFill("aT")
	walFill := fakeFill("wL")
	pageFill := fakeFill("pG")

	secEnvVal := "FAKE_TEST_ENV_VAL_" + "7391kQp"
	secPrintenv := "FAKE_TEST_PRINTENV_" + "3174dLs"
	secDotEnvVal := "FAKE_TEST_DOTENV_" + "4820mNr"
	secYAMLEnvVal := "FAKE_TEST_YAML_ENV_" + "6152vBt"
	secGrepYAML := "FAKE_TEST_GREP_YAML_" + "2948wCx"
	secSplitPart1 := "gh" + "p_" + splitFill[:10] // shorter than tokenRe min alone
	secSplitPart2 := splitFill[10:]               // no prefix alone
	secSplitFull := secSplitPart1 + secSplitPart2
	secSplitFrag := splitFill[6:16]
	secModelPart1 := "s" + "k-test-" + modelFill[:6] // shorter than tokenRe min alone
	secModelPart2 := modelFill[6:]                   // no prefix alone
	secModelFull := secModelPart1 + secModelPart2
	secArgToken := "s" + "k-test-" + argFill
	secArgPass := "FAKE_TEST_ARG_PASS_" + "8503jHz"
	secJWT := "ey" + "J" + jwtFillA[:20] + "." + jwtFillB[:20] + "." + jwtFillA[20:]
	secActiveWAL := "s" + "k-ant-" + walFill
	secLegacy := "AK" + "IA" + "FAKETEST00001234"
	secStaleDB := "FAKE_TEST_STALE_DB_" + "5519qWr"
	secStaleOld := "FAKE_TEST_STALE_OLD_" + "9042nKp"
	secPageToken := "s" + "k-test-" + pageFill

	secrets := []secretItem{
		{name: "env-val", value: secEnvVal},
		{name: "env-suffix", value: "7391kQp"},
		{name: "printenv-val", value: secPrintenv},
		{name: "printenv-suffix", value: "3174dLs"},
		{name: "dotenv-val", value: secDotEnvVal},
		{name: "dotenv-suffix", value: "4820mNr"},
		{name: "yaml-env-val", value: secYAMLEnvVal},
		{name: "yaml-env-suffix", value: "6152vBt"},
		{name: "grep-yaml-val", value: secGrepYAML},
		{name: "grep-yaml-suffix", value: "2948wCx"},
		{name: "split-full", value: secSplitFull},
		{name: "split-part1", value: secSplitPart1},
		{name: "split-part2", value: secSplitPart2},
		{name: "split-boundary", value: secSplitFrag},
		{name: "model-split-full", value: secModelFull},
		{name: "model-split-part1", value: secModelPart1},
		{name: "model-split-part2", value: secModelPart2},
		{name: "arg-token", value: secArgToken},
		{name: "arg-token-fill", value: argFill},
		{name: "arg-pass", value: secArgPass},
		{name: "arg-pass-suffix", value: "8503jHz"},
		{name: "jwt-full", value: secJWT},
		{name: "jwt-part1", value: jwtFillA[:20]},
		{name: "jwt-part2", value: jwtFillB[:20]},
		{name: "wal-token", value: secActiveWAL},
		{name: "wal-fill", value: walFill},
		{name: "legacy-aws", value: secLegacy},
		{name: "stale-db", value: secStaleDB},
		{name: "stale-db-suffix", value: "5519qWr"},
		{name: "stale-old", value: secStaleOld},
		{name: "stale-old-suffix", value: "9042nKp"},
		{name: "page-token", value: secPageToken},
		{name: "page-fill", value: pageFill},
	}

	cliRoot := t.TempDir()
	ideRoot := t.TempDir()
	testfixture.MarkCLIRoot(t, cliRoot)
	testfixture.MarkIDERoot(t, ideRoot)
	cliConv := filepath.Join(cliRoot, "conversations")
	ideConv := filepath.Join(ideRoot, "conversations")

	const (
		idParent          = "11111111-1111-4111-8111-111111111111"
		idChild           = "22222222-2222-4222-8222-222222222222"
		idWAL             = "33333333-3333-4333-8333-333333333333"
		idLegacy          = "44444444-4444-4444-8444-444444444444"
		idStaleReadable   = "55555555-5555-4555-8555-555555555555"
		idStaleUnreadable = "66666666-6666-4666-8666-666666666666"
	)

	// 1. Synced parent sidecar exercising every redaction vector.
	proposedArgs := mustJSONString(t, fmt.Sprintf(`{"api_token":%q,"endpoint":"https://api.example.invalid/v1"}`, secArgToken))
	envArgs := mustJSONString(t, `{"CommandLine":"env"}`)
	passArgs := mustJSONString(t, fmt.Sprintf(`{"CommandLine":"echo staging-ok","password":%q,"target":"staging-check"}`, secArgPass))
	printenvArgs := mustJSONString(t, `{"CommandLine":"printenv CUSTOM_BARE_VAR"}`)
	envOut := mustJSONString(t, "APP_MODE=prod\nCUSTOM_SECRET="+secEnvVal+"\nEXTRA_VAR=hidden-sibling\n")
	dotEnvContent := mustJSONString(t, "SERVICE_URL=https://example.invalid\nAPP_TOKEN="+secDotEnvVal+"\n")
	yamlContent := mustJSONString(t, "services:\n  api:\n    image: example/app:1\n    environment:\n      REGION_SECRET: "+secYAMLEnvVal+"\n    ports:\n      - \"8080:8080\"\n")
	grepResults, err := json.Marshal([]map[string]any{
		{
			"relativePath": "deploy/app.yaml",
			"absolutePath": "/workspace/fixture/deploy/app.yaml",
			"content":      "      api_endpoint_auth: " + secGrepYAML,
			"lineNumber":   11,
		},
		{
			"relativePath": "notes.md",
			"absolutePath": "/workspace/fixture/notes.md",
			"content":      "plain harbor beacon note",
			"lineNumber":   3,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	longPageText := strings.Repeat("é"+secPageToken+" ", 30) + "page-end-marker"

	parentSidecar := sessionJSON(idParent, "/workspace/fixture/alpha", "Gemini Pro", fixtureStamp(10), "",
		stepJSON("USER_INPUT", fixtureStamp(10), `"userInput":{"userResponse":`+mustJSONString(t, "beacon-parent token "+secJWT)+`}`),
		stepJSON("PLANNER_RESPONSE", fixtureStamp(10),
			`"plannerResponse":{"steps":[`+
				`{"content":{"content":[{"text":{"text":`+mustJSONString(t, "Token preview: "+secSplitPart1)+`}},{"text":{"text":`+mustJSONString(t, secSplitPart2+" done\n"+secModelPart1)+`}}]},`+
				`"modelOutput":{"content":[{"text":{"text":`+mustJSONString(t, secModelPart2+" complete")+`}}]}}`+
				`],"toolCalls":[{"id":"prop-api-1","name":"call_remote_api","argumentsJson":`+proposedArgs+`}]}`),
		stepJSON("RUN_COMMAND", fixtureStamp(10),
			`"metadata":{"createdAt":`+mustJSONString(t, fixtureStamp(10))+`,"toolCall":{"id":"cmd-env-1","name":"run_command","argumentsJson":`+envArgs+`}},`+
				`"runCommand":{"commandLine":"env","cwd":"/workspace/fixture","exitCode":0,"combinedOutput":{"full":`+envOut+`}}`),
		stepJSON("RUN_COMMAND", fixtureStamp(10),
			`"metadata":{"createdAt":`+mustJSONString(t, fixtureStamp(10))+`,"toolCall":{"id":"cmd-printenv-1","name":"run_command","argumentsJson":`+printenvArgs+`}},`+
				`"runCommand":{"commandLine":"printenv CUSTOM_BARE_VAR","cwd":"/workspace/fixture","exitCode":0,"combinedOutput":{"full":`+mustJSONString(t, secPrintenv)+`}}`),
		stepJSON("VIEW_FILE", fixtureStamp(10),
			`"viewFile":{"absolutePathUri":"file:///workspace/fixture/.env","startLine":1,"endLine":5,"content":`+dotEnvContent+`}`),
		stepJSON("VIEW_FILE", fixtureStamp(10),
			`"viewFile":{"absolutePathUri":"file:///workspace/fixture/docker-compose.yaml","startLine":1,"endLine":10,"content":`+yamlContent+`}`),
		stepJSON("GREP_SEARCH", fixtureStamp(10),
			`"grepSearch":{"query":"beacon","searchPathUri":"file:///workspace/fixture","matchPerLine":true,"results":`+string(grepResults)+`}`),
		stepJSON("USER_INPUT", fixtureStamp(10), `"userInput":{"userResponse":`+mustJSONString(t, longPageText)+`}`),
		stepJSON("RUN_COMMAND", fixtureStamp(10),
			`"metadata":{"createdAt":`+mustJSONString(t, fixtureStamp(10))+`,"toolCall":{"id":"cmd-pass-1","name":"run_command","argumentsJson":`+passArgs+`}},`+
				`"runCommand":{"commandLine":"echo staging-ok","cwd":"/workspace/fixture","exitCode":0,"combinedOutput":{"full":"staging-ok\n"}}`),
	)
	// Replace the duplicate metadata key generated by stepJSON on steps 3 and 4.
	parentSidecar = strings.ReplaceAll(parentSidecar, `"metadata":{"createdAt":"2026-03-10T12:00:00Z"},"metadata":`, `"metadata":`)
	writeFileAt(t, cliConv, idParent+".trajectory.json", parentSidecar, fixtureDay(10))

	// 2. Synced subagent child sidecar linked to idParent.
	childSidecar := sessionJSON(idChild, "/workspace/fixture/alpha", "Gemini Flash", fixtureStamp(9),
		`,"parentConversationId":"`+idParent+`","subagentSpec":{"initialPrompt":"Inspect harbor child task"}`,
		stepJSON("SYSTEM_MESSAGE", fixtureStamp(9), `"systemMessage":{"message":"Inspect harbor child task"}`),
	)
	writeFileAt(t, cliConv, idChild+".trajectory.json", childSidecar, fixtureDay(9))

	// 3. Unsynced active WAL .db (no sidecar; keep handle open so -wal stays active).
	walPath := filepath.Join(cliConv, idWAL+".db")
	walPayload := fmt.Sprintf(`{"trajectoryId":%q,"cascadeId":%q,"trajectoryType":"CORTEX_TRAJECTORY_TYPE_CASCADE","source":"CORTEX_TRAJECTORY_SOURCE_CLI",`+
		`"metadata":{"createdAt":%q},`+
		`"steps":[`+
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":%q}},`+
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":"wal-deleted-ghost"}}`+
		`]}`,
		idWAL, idWAL, fixtureStamp(8), fixtureStamp(8), "wal-walrus-marker key "+secActiveWAL, fixtureStamp(8))
	walDB := testfixture.SourceWAL(t, walPath, []byte(walPayload))
	testfixture.Exec(t, walDB, "DELETE FROM steps WHERE idx=1")
	if info, err := os.Stat(walPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty active WAL file for %s: %v", idWAL, err)
	}

	// 4. Unsynced legacy encrypted .pb in ideRoot.
	legacyPayload := fmt.Sprintf(`{"trajectoryId":%q,"cascadeId":%q,"trajectoryType":"CORTEX_TRAJECTORY_TYPE_CASCADE","source":"CORTEX_TRAJECTORY_SOURCE_CLI",`+
		`"metadata":{"createdAt":%q},`+
		`"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":%q}}]}`,
		idLegacy, idLegacy, fixtureStamp(7), fixtureStamp(7), "legacy-ide-marker key "+secLegacy)
	testfixture.LegacySourceDeterministic(t, filepath.Join(ideConv, idLegacy+".pb"), []byte(legacyPayload), testfixture.FixedTestNonce)

	// 5. Stale sidecar behind a newer readable .db in ideRoot.
	staleOldSidecar := sessionJSON(idStaleReadable, "/workspace/fixture/ide", "Gemini Flash", fixtureStamp(3), "",
		stepJSON("USER_INPUT", fixtureStamp(3), `"userInput":{"userResponse":`+mustJSONString(t, "stale-sidecar-marker password: "+secStaleOld)+`}`),
	)
	writeFileAt(t, ideConv, idStaleReadable+".trajectory.json", staleOldSidecar, fixtureDay(3))

	staleFreshPath := filepath.Join(ideConv, idStaleReadable+".db")
	staleFreshPayload := fmt.Sprintf(`{"trajectoryId":%q,"cascadeId":%q,"trajectoryType":"CORTEX_TRAJECTORY_TYPE_CASCADE","source":"CORTEX_TRAJECTORY_SOURCE_CLI",`+
		`"metadata":{"createdAt":%q},`+
		`"steps":[`+
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"source":"CORTEX_STEP_SOURCE_USER_EXPLICIT"},"userInput":{"userResponse":%q}},`+
		`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"createdAt":%q,"toolCall":{"id":"stale-c1","name":"fresh_db_tool","argumentsJson":"{\"note\":\"fresh-db-arg\"}"}},"runCommand":{"commandLine":"echo fresh-tool-ok","cwd":"/workspace/fixture/ide","exitCode":0}}`+
		`]}`,
		idStaleReadable, idStaleReadable, fixtureStamp(12), fixtureStamp(12), "fresh-db-marker password: "+secStaleDB, fixtureStamp(12))
	staleDB := testfixture.Source(t, staleFreshPath, []byte(staleFreshPayload))
	if err := staleDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(staleFreshPath, fixtureDay(12), fixtureDay(12)); err != nil {
		t.Fatal(err)
	}

	// 6. Stale sidecar behind a newer unreadable .db in ideRoot.
	staleFallbackSidecar := sessionJSON(idStaleUnreadable, "/workspace/fixture/ide", "Gemini Flash", fixtureStamp(2), "",
		stepJSON("USER_INPUT", fixtureStamp(2), `"userInput":{"userResponse":"fallback-sidecar-marker"}`),
	)
	writeFileAt(t, ideConv, idStaleUnreadable+".trajectory.json", staleFallbackSidecar, fixtureDay(2))
	writeFileAt(t, ideConv, idStaleUnreadable+".db", "not a sqlite database", fixtureDay(15))

	// 7. Automatically include any corpus case marked syntheticSecrets: true.
	const corpusDir = "../../testdata/validation"
	manifest := testfixture.LoadCorpus(t, corpusDir)
	var corpusSecretCases []testfixture.MaterializedCase
	for _, cc := range manifest.Cases {
		if !cc.SyntheticSecrets {
			continue
		}
		targetRoot := cliRoot
		if cc.Surface == "ide" {
			targetRoot = ideRoot
		}
		mc := testfixture.MaterializeCase(t, corpusDir, targetRoot, cc)
		corpusSecretCases = append(corpusSecretCases, mc)
		secrets = append(secrets, extractCorpusSecrets(cc.Slug, mc.FullJSON)...)
	}

	// Snapshot every root and isolated TMPDIR before spawning MCP.
	mcpHome := t.TempDir()
	mcpTmp := t.TempDir()
	// Set explicit directory timestamps after the last fixture write.
	for _, d := range []string{cliConv, ideConv} {
		if err := os.Chtimes(d, fixtureDay(1), fixtureDay(1)); err != nil {
			t.Fatal(err)
		}
	}
	beforeCLI := testfixture.SnapshotTree(t, cliRoot)
	beforeIDE := testfixture.SnapshotTree(t, ideRoot)
	beforeTMP := testfixture.SnapshotTree(t, mcpTmp)

	cmd := exec.Command(binPath, "--root", cliRoot, "--root", ideRoot)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + mcpHome,
		"TMPDIR=" + mcpTmp,
		"TEMP=" + mcpTmp, "TMP=" + mcpTmp, "USERPROFILE=" + mcpHome,
		"XDG_CONFIG_HOME=" + filepath.Join(mcpHome, "config"),
		"XDG_DATA_HOME=" + filepath.Join(mcpHome, "data"),
	}
	ctx := context.Background()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "pvs-ws-e", Version: "1"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect agy-reader-mcp over stdio: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	c := &mcpE2EClient{t: t, session: session}

	// Exercise list_sessions.
	var list mcpListOutput
	c.decode("list_sessions", "list_sessions", map[string]any{"limit": 100}, &list)
	byID := map[string]mcpSummary{}
	for _, s := range list.Sessions {
		byID[s.ID] = s
	}
	for _, id := range []string{idParent, idChild, idWAL, idLegacy, idStaleReadable, idStaleUnreadable} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("list_sessions missing %s; got %+v", id, list.Sessions)
		}
	}
	if p := byID[idParent]; p.Source != "sidecar" || p.Surface != "cli" || !strings.Contains(p.Title, "beacon-parent") || !strings.Contains(p.Title, "[REDACTED]") {
		t.Errorf("parent summary = %+v", p)
	}
	if ch := byID[idChild]; ch.ParentID != idParent || ch.Source != "sidecar" || ch.Surface != "cli" {
		t.Errorf("child summary = %+v", ch)
	}
	if w := byID[idWAL]; w.Source != "offline" || w.Surface != "cli" || !strings.Contains(w.Title, "wal-walrus-marker") {
		t.Errorf("wal summary = %+v", w)
	}
	if l := byID[idLegacy]; l.Source != "offline" || l.Surface != "ide" || !strings.Contains(l.Title, "legacy-ide-marker") {
		t.Errorf("legacy summary = %+v", l)
	}
	if sr := byID[idStaleReadable]; sr.Source != "stale-sidecar" || sr.Surface != "ide" || !strings.Contains(sr.Title, "stale-sidecar-marker") {
		t.Errorf("stale-readable summary = %+v", sr)
	}
	if su := byID[idStaleUnreadable]; su.Source != "stale-sidecar" || su.Surface != "ide" {
		t.Errorf("stale-unreadable summary = %+v", su)
	}

	// Exercise search_sessions and stale freshness honesty.
	checkCLI := searchCLIParity(t, cliRoot, ideRoot, secrets)
	for query, wantID := range map[string]string{
		"beacon-parent":     idParent,
		"wal-walrus-marker": idWAL,
		"legacy-ide-marker": idLegacy,
		"harbor":            idParent,
	} {
		var out mcpSearchOutput
		c.decode("search_sessions/"+query, "search_sessions", map[string]any{"query": query, "matches_per_session": 20}, &out)
		checkCLI(query, out)
		found := slices.ContainsFunc(out.Sessions, func(h mcpSearchHit) bool { return h.ID == wantID })
		if !found {
			t.Errorf("search_sessions(%q) did not include %s: %+v", query, wantID, out.Sessions)
		}
	}

	var staleSearch mcpSearchOutput
	c.decode("search_sessions/stale-sidecar-marker", "search_sessions", map[string]any{"query": "stale-sidecar-marker"}, &staleSearch)
	checkCLI("stale-sidecar-marker", staleSearch)
	if len(staleSearch.Sessions) != 1 || staleSearch.Sessions[0].ID != idStaleReadable || staleSearch.Sessions[0].Source != "stale-sidecar" {
		t.Errorf("stale search hit = %+v", staleSearch.Sessions)
	}
	if !slices.ContainsFunc(staleSearch.Warnings, func(w string) bool { return strings.Contains(w, "older than the session file") }) {
		t.Errorf("stale search missing freshness warning: %q", staleSearch.Warnings)
	}

	var freshSearch mcpSearchOutput
	c.decode("search_sessions/fresh-db-marker", "search_sessions", map[string]any{"query": "fresh-db-marker"}, &freshSearch)
	checkCLI("fresh-db-marker", freshSearch)
	if len(freshSearch.Sessions) != 0 {
		t.Errorf("search_sessions read newer .db behind stale sidecar: %+v", freshSearch.Sessions)
	}

	// Search-oracle defense: every planted secret and fragment must return 0 hits.
	for _, s := range secrets {
		var out mcpSearchOutput
		c.decode("search_oracle/"+s.name, "search_sessions", map[string]any{"query": s.value, "matches_per_session": 20}, &out)
		checkCLI(s.value, out)
		if len(out.Sessions) != 0 {
			t.Errorf("search oracle hit for %s: returned %d session(s)", s.name, len(out.Sessions))
		}
	}

	// Exercise get_session on idParent (full read + tiny-page pagination).
	fullText, isErr := c.call("get_session/parent-full", "get_session", map[string]any{"session_id": idParent, "max_chars": 100000})
	if isErr {
		t.Fatalf("get_session(parent-full) failed: %s", fullText)
	}
	for _, want := range []string{
		"beacon-parent",
		"example/app:1",
		"deploy/app.yaml",
		"api_endpoint_auth:",
		"plain harbor beacon",
		"echo staging-ok",
		"page-end-marker",
		"[REDACTED]",
	} {
		if !strings.Contains(fullText, want) {
			t.Errorf("get_session(parent-full) missing %q", want)
		}
	}
	fullBody := extractTranscriptBody(t, fullText)

	nextRe := regexp.MustCompile(`start_step=(\d+)(?:, step_offset=(\d+))?\n$`)
	paginate := func(label string, startStep, maxSteps, maxChars int) string {
		t.Helper()
		args := map[string]any{
			"session_id": idParent,
			"start_step": startStep,
			"max_steps":  maxSteps,
			"max_chars":  maxChars,
		}
		var joined strings.Builder
		pages := 0
		for {
			pageLabel := fmt.Sprintf("%s/page-%d", label, pages+1)
			text, failed := c.call(pageLabel, "get_session", args)
			if failed || pages > 200 {
				t.Fatalf("%s failed or exceeded page limit: %s", pageLabel, text)
			}
			pages++
			joined.WriteString(extractTranscriptBody(t, text))
			m := nextRe.FindStringSubmatch(text)
			if m == nil {
				if !strings.HasSuffix(text, "End of session.\n") {
					t.Fatalf("%s missing end marker: %s", pageLabel, text)
				}
				break
			}
			nextStep, _ := strconv.Atoi(m[1])
			nextOffset, _ := strconv.Atoi(m[2])
			if maxSteps == 1 && nextStep > startStep {
				break
			}
			args["start_step"] = nextStep
			args["step_offset"] = nextOffset
		}
		if pages < 2 {
			t.Errorf("%s expected multiple pages, got %d", label, pages)
		}
		return joined.String()
	}

	if got := paginate("get_session/parent-tiny-120", 1, 2, 120); got != fullBody {
		t.Errorf("joined paginated transcript (max_chars=120) differs from single-page read (len %d vs %d)", len(got), len(fullBody))
	}

	step8Full, isErr := c.call("get_session/parent-step8-full", "get_session", map[string]any{"session_id": idParent, "start_step": 8, "max_steps": 1, "max_chars": 100000})
	if isErr {
		t.Fatalf("get_session(parent-step8-full) failed: %s", step8Full)
	}
	step8Body := extractTranscriptBody(t, step8Full)
	for _, size := range []int{73, 89, 137} {
		if got := paginate(fmt.Sprintf("get_session/parent-step8-%d", size), 8, 1, size); got != step8Body {
			t.Errorf("step 8 joined pagination (max_chars=%d) differs from full step 8 (len %d vs %d)", size, len(got), len(step8Body))
		}
	}

	// Exercise get_session on WAL, legacy .pb, stale-readable, stale-unreadable.
	walText, isErr := c.call("get_session/wal", "get_session", map[string]any{"session_id": idWAL})
	if isErr || !strings.Contains(walText, "wal-walrus-marker") || !strings.Contains(walText, "- Source: offline") || strings.Contains(walText, "wal-deleted-ghost") {
		t.Errorf("get_session(wal) = %q (err=%v)", walText, isErr)
	}

	legacyText, isErr := c.call("get_session/legacy", "get_session", map[string]any{"session_id": idLegacy})
	if isErr || !strings.Contains(legacyText, "legacy-ide-marker") || !strings.Contains(legacyText, "- Source: offline") {
		t.Errorf("get_session(legacy) = %q (err=%v)", legacyText, isErr)
	}

	staleReadText, isErr := c.call("get_session/stale-readable", "get_session", map[string]any{"session_id": idStaleReadable})
	if isErr || !strings.Contains(staleReadText, "fresh-db-marker") || !strings.Contains(staleReadText, "- Source: offline") || strings.Contains(staleReadText, "stale-sidecar-marker") {
		t.Errorf("get_session(stale-readable) did not upgrade from .db: %q (err=%v)", staleReadText, isErr)
	}

	staleUnreadText, isErr := c.call("get_session/stale-unreadable", "get_session", map[string]any{"session_id": idStaleUnreadable})
	if isErr || !strings.Contains(staleUnreadText, "fallback-sidecar-marker") || !strings.Contains(staleUnreadText, "- Source: stale-sidecar") || !strings.Contains(staleUnreadText, "Warning: this transcript may miss the most recent steps") {
		t.Errorf("get_session(stale-unreadable) = %q (err=%v)", staleUnreadText, isErr)
	}

	// Exercise error responses.
	for _, badID := range []string{"nonexistent-id", "../../etc/passwd"} {
		if text, failed := c.call("get_session/err-"+badID, "get_session", map[string]any{"session_id": badID}); !failed {
			t.Errorf("get_session(%q) unexpectedly succeeded: %s", badID, text)
		}
	}

	// Exercise get_tool_calls.
	var parentCallsNoRes mcpCallsOutput
	c.decode("get_tool_calls/parent-args", "get_tool_calls", map[string]any{"session_id": idParent, "max_chars": 20000}, &parentCallsNoRes)
	if !slices.ContainsFunc(parentCallsNoRes.Calls, func(tc mcpToolCall) bool {
		return tc.Name == "call_remote_api" && strings.Contains(tc.Arguments, "https://api.example.invalid/v1")
	}) {
		t.Errorf("get_tool_calls(parent-args) missing call_remote_api endpoint: %+v", parentCallsNoRes.Calls)
	}

	var parentCalls mcpCallsOutput
	c.decode("get_tool_calls/parent-results", "get_tool_calls", map[string]any{"session_id": idParent, "include_results": true, "max_chars": 20000}, &parentCalls)
	if !slices.ContainsFunc(parentCalls.Calls, func(tc mcpToolCall) bool {
		return tc.ID == "cmd-env-1" && tc.Name == "run_command" && strings.Contains(tc.Result, "[REDACTED: output withheld")
	}) {
		t.Errorf("get_tool_calls(parent-results) missing redacted env run_command: %+v", parentCalls.Calls)
	}
	if !slices.ContainsFunc(parentCalls.Calls, func(tc mcpToolCall) bool {
		return tc.ID == "cmd-pass-1" && tc.Name == "run_command" && strings.Contains(tc.Arguments, "staging-check") && strings.Contains(tc.Arguments, `"password":"[REDACTED]"`)
	}) {
		t.Errorf("get_tool_calls(parent-results) missing redacted password argument on non-revealing run_command: %+v", parentCalls.Calls)
	}

	var staleCalls mcpCallsOutput
	c.decode("get_tool_calls/stale-readable", "get_tool_calls", map[string]any{"session_id": idStaleReadable, "include_results": true, "max_chars": 20000}, &staleCalls)
	if staleCalls.Warning != "" || !slices.ContainsFunc(staleCalls.Calls, func(tc mcpToolCall) bool { return tc.Name == "fresh_db_tool" }) {
		t.Errorf("get_tool_calls(stale-readable) did not upgrade from .db: %+v", staleCalls)
	}

	var staleUnreadCalls mcpCallsOutput
	c.decode("get_tool_calls/stale-unreadable", "get_tool_calls", map[string]any{"session_id": idStaleUnreadable, "include_results": true}, &staleUnreadCalls)
	if !strings.Contains(staleUnreadCalls.Warning, "this transcript may miss the most recent steps") {
		t.Errorf("get_tool_calls(stale-unreadable) missing stale warning: %+v", staleUnreadCalls)
	}

	// Exercise any syntheticSecrets: true cases loaded from testdata/validation/manifest.json.
	for _, mc := range corpusSecretCases {
		wantOK := mc.Case.ExpectedVerdict == "verified" || mc.Case.ExpectedVerdict == "verified-source-only"
		text, failed := c.call("get_session/corpus-"+mc.Case.Slug, "get_session", map[string]any{"session_id": mc.Case.ID, "max_chars": 100000})
		if wantOK && failed {
			t.Errorf("corpus case %s get_session failed: %s", mc.Case.Slug, text)
		}
		callsText, callsFailed := c.call("get_tool_calls/corpus-"+mc.Case.Slug, "get_tool_calls", map[string]any{"session_id": mc.Case.ID, "include_results": true, "max_chars": 20000})
		if wantOK && callsFailed {
			t.Errorf("corpus case %s get_tool_calls failed: %s", mc.Case.Slug, callsText)
		}
	}

	// Confirm zero planted secrets appeared in ANY response, snippet, header, or error.
	for _, r := range c.responses {
		assertNoSecrets(t, r.label, r.text, secrets)
	}

	// Close server cleanly before checking disk immutability and temp cleanup.
	if err := session.Close(); err != nil {
		t.Errorf("server did not exit cleanly: %v", err)
	}

	assertSnapshotsEqual(t, "cliRoot", beforeCLI, testfixture.SnapshotTree(t, cliRoot))
	assertSnapshotsEqual(t, "ideRoot", beforeIDE, testfixture.SnapshotTree(t, ideRoot))
	assertSnapshotsEqual(t, "mcpTmp", beforeTMP, testfixture.SnapshotTree(t, mcpTmp))
}
