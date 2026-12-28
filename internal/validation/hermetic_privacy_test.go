package validation_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

const (
	privacyValidationDir   = "../../testdata/validation"
	privacyCompletenessDir = "../../internal/completeness/testdata"
	privacyRenderDir       = "../../internal/render/testdata"
	privacySyntheticMarker = "FAKE_TEST_"
	privacyHermeticChild   = "AGY_VALIDATION_HERMETIC_CHILD"
)

var (
	privacyLinuxHomeRe = regexp.MustCompile(`/home/([A-Za-z0-9._-]+)`)
	privacyMacHomeRe   = regexp.MustCompile(`/Users/([A-Za-z0-9._-]+)`)
	privacyHostRe      = regexp.MustCompile(`(?i)\b[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.(?:ts\.net|tailnet|local|lan|home\.arpa|internal)\b`)
	privacyIPv4Re      = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)
	privacyEmailRe     = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@(localhost|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})\b`)
	privacyEscapeRe    = regexp.MustCompile(`\\(?:[nrtfb]|u[0-9a-fA-F]{4})`)

	privacyAllowedLinuxHomes = map[string]bool{
		"fixture": true,
		"user":    true,
		"user-a":  true,
		"user-b":  true,
		"alice":   true,
		"bob":     true,
		"runner":  true,
	}
	privacyAllowedMacHomes = map[string]bool{
		"fixture": true,
		"user":    true,
		"alice":   true,
		"bob":     true,
	}
	privacyAllowedEmailDomains = map[string]bool{
		"example.com":              true,
		"example.org":              true,
		"example.test":             true,
		"localhost":                true,
		"noreply.github.com":       true,
		"users.noreply.github.com": true,
	}
	privacyPrivatePrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
	}
	privacyCredentialRules = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"github-token", regexp.MustCompile(`\b(?:gh[pousr]|github_pat)_[A-Za-z0-9_]{8,}`)},
		{"sk-token", regexp.MustCompile(`\bsk-(?:ant-)?[A-Za-z0-9_-]{8,}`)},
		{"prefixed-api-key", regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9_-]{8,}`)},
		{"gitlab-token", regexp.MustCompile(`\bgl(?:pat|dt|rt|cbt|ptt|soat)-[A-Za-z0-9_.-]{16,}`)},
		{"npm-token", regexp.MustCompile(`\bnpm_[A-Za-z0-9_]{20,}`)},
		{"pypi-token", regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}`)},
		{"hf-token", regexp.MustCompile(`\bhf_[A-Za-z0-9_]{20,}`)},
		{"tailscale-key", regexp.MustCompile(`\btskey-[A-Za-z0-9_-]{12,}`)},
		{"google-refresh-token", regexp.MustCompile(`\b1//0[A-Za-z0-9_-]{20,}`)},
		{"aws-access-key", regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z_]{10,}`)},
		{"google-api-key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{12,}`)},
		{"google-oauth-token", regexp.MustCompile(`\bya29\.[A-Za-z0-9_-]{16,}`)},
		{"google-client-secret", regexp.MustCompile(`\bGOCSPX-[A-Za-z0-9_-]{16,}`)},
		{"slack-token", regexp.MustCompile(`\bxox[a-zA-Z]-[A-Za-z0-9_-]{8,}`)},
		{"private-key", regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|$)|-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)},
		{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{5,}`)},
	}
)

type privacyManifest struct {
	Version int `json:"version"`
	Cases   []struct {
		Slug             string `json:"slug"`
		FullFile         string `json:"fullFile"`
		DefaultFile      string `json:"defaultFile"`
		BinaryFile       string `json:"binaryFile"`
		SyntheticSecrets bool   `json:"syntheticSecrets"`
	} `json:"cases"`
}

func privacyLoadSyntheticSecretFiles(validationDir string) (map[string]bool, error) {
	manifestPath := filepath.Join(validationDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestPath, err)
	}
	var m privacyManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	absRoot, err := filepath.Abs(validationDir)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, c := range m.Cases {
		if !c.SyntheticSecrets {
			continue
		}
		for _, rel := range []string{c.FullFile, c.DefaultFile, c.BinaryFile} {
			if rel == "" {
				continue
			}
			full := filepath.Join(absRoot, filepath.FromSlash(rel))
			check, err := filepath.Rel(absRoot, full)
			if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("manifest case %q path %q escapes %s", c.Slug, rel, validationDir)
			}
			allowed[filepath.Clean(full)] = true
		}
	}
	return allowed, nil
}

// privacyScanBytes scans data as it is, again with its JSON escapes turned into
// line breaks, and then each reply that is saved in several text pieces. A value
// still serialized as JSON writes a line break as backslash-n, and that n hides
// the start of whatever follows it.
func privacyScanBytes(path string, data []byte, allowSyntheticSecrets bool) []string {
	var findings []string
	for _, text := range append([][]byte{data}, privacySplitReplies(data)...) {
		views := [][]byte{text}
		if unfolded := privacyEscapeRe.ReplaceAll(text, []byte("\n")); !bytes.Equal(unfolded, text) {
			views = append(views, unfolded)
		}
		for _, view := range views {
			for _, f := range privacyScanText(path, view, allowSyntheticSecrets) {
				if !slices.Contains(findings, f) {
					findings = append(findings, f)
				}
			}
		}
	}
	return findings
}

// privacyFields returns the value of every key of v that spells name, in any
// case as the reader matches keys, in the order of the spellings. Each value
// keeps its bytes, so a key spelled two ways inside it keeps its written order.
func privacyFields(v json.RawMessage, name string) []json.RawMessage {
	var object map[string]json.RawMessage
	_ = json.Unmarshal(v, &object)
	var values []json.RawMessage
	for _, key := range slices.Sorted(maps.Keys(object)) {
		if strings.EqualFold(key, name) {
			values = append(values, object[key])
		}
	}
	return values
}

// privacyItems returns the elements of every list that v holds under name.
func privacyItems(v json.RawMessage, name string) []json.RawMessage {
	var items []json.RawMessage
	for _, value := range privacyFields(v, name) {
		var list []json.RawMessage
		_ = json.Unmarshal(value, &list)
		items = append(items, list...)
	}
	return items
}

// privacyDecodedStrings returns every key and string of the JSON values in data,
// for a value written with escapes.
func privacyDecodedStrings(data []byte) [][]byte {
	var found [][]byte
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			found = append(found, []byte(v))
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for key, value := range v {
				walk(key)
				walk(value)
			}
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // a number like 1e400 does not fit a float64
	for {
		var v any
		if decoder.Decode(&v) != nil {
			return found
		}
		walk(v)
	}
}

// privacySplitReplies returns each reply step of the JSON values in data, joined
// as the reader shows it. A value cut between two pieces of a reply is in none of
// the bytes on their own. Data that is not JSON has none. Only a plannerResponse
// of a step is a reply, with the steps at the top or under "trajectory": a tool
// argument may have the same name. The capture script uses the same rule
// (_iter_split_replies).
func privacySplitReplies(data []byte) [][]byte {
	var replies [][]byte
	walk := func(holder json.RawMessage) {
		for _, step := range privacyItems(holder, "steps") {
			// Decode the step as the reader does: a key spelled twice merges in written order.
			// A value of the wrong type is skipped and the rest still decoded.
			var decoded struct {
				PlannerResponse *daemon.PlannerResponse `json:"plannerResponse"`
			}
			_ = json.Unmarshal(step, &decoded)
			if decoded.PlannerResponse == nil {
				continue
			}
			for _, one := range decoded.PlannerResponse.Steps {
				response := daemon.PlannerResponse{Steps: []daemon.PlannerStep{one}}
				if reply := response.ReplyText(); reply != "" {
					replies = append(replies, []byte(reply))
				}
			}
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var v json.RawMessage
		if decoder.Decode(&v) != nil {
			return replies
		}
		walk(v)
		for _, trajectory := range privacyFields(v, "trajectory") {
			walk(trajectory)
		}
	}
}

func privacyScanText(path string, data []byte, allowSyntheticSecrets bool) []string {
	var findings []string
	normalized := bytes.ReplaceAll(data, []byte(`\/`), []byte(`/`))

	for _, m := range privacyLinuxHomeRe.FindAllSubmatch(normalized, -1) {
		if !privacyAllowedLinuxHomes[string(m[1])] {
			findings = append(findings, fmt.Sprintf("real linux home path: %s", m[0]))
		}
	}
	for _, m := range privacyMacHomeRe.FindAllSubmatch(normalized, -1) {
		if !privacyAllowedMacHomes[string(m[1])] {
			findings = append(findings, fmt.Sprintf("real macOS home path: %s", m[0]))
		}
	}
	for _, m := range privacyHostRe.FindAll(normalized, -1) {
		findings = append(findings, fmt.Sprintf("private or tailnet host: %s", m))
	}
	for _, rule := range privacyCredentialRules {
		for _, m := range rule.re.FindAll(data, -1) {
			if allowSyntheticSecrets && bytes.Contains(m, []byte(privacySyntheticMarker)) {
				continue
			}
			findings = append(findings, fmt.Sprintf("credential pattern (%s) matched (%d bytes)", rule.name, len(m)))
		}
	}

	for _, m := range privacyIPv4Re.FindAllSubmatch(data, -1) {
		addr, err := netip.ParseAddr(string(m[1]))
		if err != nil || !addr.Is4() {
			continue
		}
		for _, pfx := range privacyPrivatePrefixes {
			if pfx.Contains(addr) {
				findings = append(findings, fmt.Sprintf("private/CGNAT IPv4: %s", addr))
				break
			}
		}
	}
	for _, m := range privacyEmailRe.FindAllSubmatch(data, -1) {
		domain := strings.ToLower(string(m[1]))
		if !privacyAllowedEmailDomains[domain] {
			findings = append(findings, fmt.Sprintf("non-placeholder email: %s", m[0]))
		}
	}
	return findings
}

// privacyScanRoots scans every file under roots and returns one line for each
// finding. Only files under validationDir can be listed as synthetic by its
// manifest, and only there is an unlisted FAKE_TEST_ value a finding: the MCP
// redaction test loads the listed cases alone.
func privacyScanRoots(validationDir string, roots []string) (findings []string, scanned int, err error) {
	syntheticFiles, err := privacyLoadSyntheticSecretFiles(validationDir)
	if err != nil {
		return nil, 0, err
	}
	absValidation, err := filepath.Abs(validationDir)
	if err != nil {
		return nil, 0, err
	}
	for _, root := range roots {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return nil, 0, err
		}
		err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			rel := path
			if r, err := filepath.Rel(absRoot, path); err == nil {
				rel = filepath.Join(filepath.ToSlash(root), filepath.ToSlash(r))
			}
			allowSynthetic := syntheticFiles[filepath.Clean(path)]
			if absRoot == absValidation && !allowSynthetic && path != filepath.Join(absValidation, "manifest.json") &&
				slices.ContainsFunc(slices.Concat([][]byte{data}, privacyDecodedStrings(data), privacySplitReplies(data)), func(text []byte) bool {
					return bytes.Contains(text, []byte(privacySyntheticMarker))
				}) {
				findings = append(findings, fmt.Sprintf("%s: holds %s values but no case sets syntheticSecrets for it", rel, privacySyntheticMarker))
			}
			for _, f := range privacyScanBytes(path, data, allowSynthetic) {
				findings = append(findings, fmt.Sprintf("%s: %s", rel, f))
			}
			return nil
		})
		if err != nil {
			return nil, 0, fmt.Errorf("walk %s: %w", root, err)
		}
	}
	return findings, scanned, nil
}

func TestCommittedTestdataPrivacy(t *testing.T) {
	roots := []string{
		privacyValidationDir,
		privacyCompletenessDir,
		privacyRenderDir,
	}
	findings, scanned, err := privacyScanRoots(privacyValidationDir, roots)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Error(f)
	}
	if scanned == 0 {
		t.Fatal("privacy scan visited 0 files")
	}
	t.Logf("privacy scan checked %d files across %d testdata roots", scanned, len(roots))
}

func TestPlantedSecretsRequireSyntheticFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(privacyValidationDir)); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	flag := []byte(`"syntheticSecrets": true`)
	if !bytes.Contains(raw, flag) {
		t.Fatal("manifest has no synthetic case to unflag")
	}
	raw = bytes.ReplaceAll(raw, flag, []byte(`"syntheticSecrets": false`))
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	findings, _, err := privacyScanRoots(dir, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"full.json", "default.json"} {
		want := filepath.Join(dir, "cases", "syn-synthetic-secrets", name) + ": holds " + privacySyntheticMarker
		if !slices.ContainsFunc(findings, func(f string) bool { return strings.HasPrefix(f, want) }) {
			t.Errorf("no finding for the unflagged %s in %d findings", name, len(findings))
		}
	}
}

func TestSplitMarkerRequiresSyntheticFlag(t *testing.T) {
	data := []byte(`{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"API_KEY=FAKE_"}},{"text":{"text":"TEST_API_KEY_1234567890abcdef"}}]}}]}}]}`)
	for _, flagged := range []bool{false, true} {
		t.Run(fmt.Sprintf("flagged=%t", flagged), func(t *testing.T) {
			dir := t.TempDir()
			manifest := fmt.Appendf(nil, `{"version":1,"cases":[{"slug":"split","fullFile":"case.json","syntheticSecrets":%t}]}`, flagged)
			for name, body := range map[string][]byte{"case.json": data, "manifest.json": manifest} {
				if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			findings, _, err := privacyScanRoots(dir, []string{dir})
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(dir, "case.json") + ": holds " + privacySyntheticMarker
			switch {
			case flagged && len(findings) != 0:
				t.Errorf("flagged case refused: %v", findings)
			case !flagged && (len(findings) != 1 || !strings.HasPrefix(findings[0], want)):
				t.Errorf("findings for the unflagged case = %v", findings)
			}
		})
	}
}

// The capture script's test reads the same table.
func TestSplitReplyReadsKeysAsTheReader(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "reply_spellings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Want string
		Step       json.RawMessage
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		replies := privacySplitReplies(fmt.Appendf(nil, `{"steps":[%s]}`, c.Step))
		if len(replies) != 1 || string(replies[0]) != c.Want {
			t.Errorf("%s: replies = %q, want %q", c.Name, replies, c.Want)
		}
	}
}

func TestEscapedMarkerRequiresSyntheticFlag(t *testing.T) {
	for _, body := range []string{`{"note":"FAKE_TEST\u005f1"}`, `{"size":1e400,"note":"FAKE_TEST\u005f1"}`} {
		testEscapedMarker(t, body)
	}
}

func testEscapedMarker(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"case.json": body, "manifest.json": `{"version":1,"cases":[]}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	findings, _, err := privacyScanRoots(dir, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "case.json") + ": holds " + privacySyntheticMarker
	if len(findings) != 1 || !strings.HasPrefix(findings[0], want) {
		t.Errorf("findings = %v", findings)
	}
}

func TestPrivacyScannerRules(t *testing.T) {
	cases := []struct {
		name           string
		path           string
		data           string
		allowSynthetic bool
		wantHit        bool
	}{
		{"allowed linux home", "a.json", `{"p":"/home/fixture/repo"}`, false, false},
		{"allowed mac home", "a.json", `{"p":"/Users/alice/repo"}`, false, false},
		{"real linux home", "a.json", `{"p":"/home/realperson/repo"}`, false, true},
		{"json escaped real home", "a.json", `{"p":"\/home\/realperson\/repo"}`, false, true},
		{"real home in binary", "a.db", "\x00\xff/home/realperson/x\x00", false, true},
		{"tailnet host", "a.json", `https://box.tail123.ts.net/api`, false, true},
		{"rfc1918 10", "a.json", `http://10.1.2.3:8080`, false, true},
		{"rfc1918 172", "a.json", `http://172.16.4.5:8080`, false, true},
		{"rfc1918 192", "a.json", `http://192.168.1.20:8080`, false, true},
		{"cgnat 100", "a.json", `http://100.64.0.10:8080`, false, true},
		{"loopback allowed", "a.json", `http://127.0.0.1:8080`, false, false},
		{"rfc5737 allowed", "a.json", `192.0.2.1 198.51.100.2 203.0.113.3`, false, false},
		{"allowed email", "a.json", `dev@example.com bot@users.noreply.github.com me@localhost`, false, false},
		{"real email", "a.json", `someone@company.io`, false, true},
		{"synthetic token disallowed without flag", "a.json", `ghp_FAKE_TEST_012345`, false, true},
		{"synthetic token allowed with flag", "a.json", `ghp_FAKE_TEST_012345`, true, false},
		{"real token disallowed even with flag", "a.json", `ghp_RealLooking123456`, true, true},
		{"synthetic sk allowed with flag", "a.json", `sk-ant-FAKE_TEST_012345`, true, false},
		{"synthetic pem allowed with flag", "a.json", "-----BEGIN PRIVATE KEY-----\nFAKE_TEST_KEY\n-----END PRIVATE KEY-----", true, false},
		{"real pem disallowed with flag", "a.json", "-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----", true, true},
		{"unmarked jwt disallowed", "a.json", `eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcde12345`, true, true},
		{"synthetic aws allowed with flag", "a.json", `AKIAFAKE_TEST_0001`, true, false},
		{"synthetic gcp allowed with flag", "a.json", `AIzaFAKE_TEST_0001`, true, false},
		{"synthetic slack allowed with flag", "a.json", `xoxb-FAKE_TEST_0001`, true, false},
		{"real home disallowed even with synthetic flag", "a.json", `/home/realperson/file`, true, true},
		{"private ip in binary", "a.db", "\x00\xffconnect to 192.168.1.20\x00", false, true},
		{"real email in binary", "a.db", "\x00\xffperson@company.io\x00", false, true},
		{"orphaned pem end marker", "a.json", "body\n-----END PRIVATE KEY-----", false, true},
		{"local host", "a.json", `http://nas.local/x`, false, true},
		{"lan host", "a.json", `https://box.lan/`, false, true},
		{"github server token", "a.json", "ghs_" + strings.Repeat("a", 36), true, true},
		{"aws session key", "a.json", "ASIA" + strings.Repeat("A", 16), true, true},
		{"gitlab token", "a.json", "glpat-" + strings.Repeat("a", 20), true, true},
		{"huggingface token", "a.json", "hf_" + strings.Repeat("a", 34), true, true},
		{"npm token", "a.json", "npm_" + strings.Repeat("a", 36), true, true},
		{"pypi token", "a.json", "pypi-" + strings.Repeat("a", 24), true, true},
		{"tailscale key", "a.json", "tskey-auth-" + strings.Repeat("a", 20), true, true},
		{"stripe key", "a.json", "sk_live_" + strings.Repeat("a", 24), true, true},
		{"google refresh token", "a.json", "1//0" + strings.Repeat("a", 30), true, true},
		{"google oauth token", "a.json", `{"t":"ya29.` + strings.Repeat("a", 24) + `"}`, true, true},
		{"google client secret", "a.json", `{"t":"GOCSPX-` + strings.Repeat("b", 20) + `"}`, true, true},
		{"real token on a second line", "a.json", `{"c":"first line\nghp_ABCDEFGHIJKLMNOP"}`, false, true},
		{"real token on a second line of serialized arguments", "a.json", `{"argumentsJson":"{\"Content\":\"first line\\nghp_ABCDEFGHIJKLMNOP\"}"}`, false, true},
		{"real token after a unicode escape", "a.json", `{"c":"first\u000aghp_ABCDEFGHIJKLMNOP"}`, false, true},
		{"ip on a second line", "a.json", `{"c":"line\n192.168.1.42"}`, false, true},
		{"home on a second line", "a.json", `{"c":"line\n/home/realperson/file"}`, false, true},
		{"synthetic token on a second line allowed with flag", "a.json", `{"c":"line\nghp_FAKE_TEST_012345"}`, true, false},
		{"token split between two reply pieces", "a.json", `{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}`, false, true},
		{"token split between a reply block and its text", "a.json", `{"steps":[{"plannerResponse":{"steps":[{"modelOutput":{"content":[{"text":{"text":"ghp_ABC"}}]},"text":{"text":"DEFGHIJKLMNOP"}}]}}]}`, false, true},
		{"synthetic token split between pieces allowed with flag", "a.json", `{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_FAKE"}},{"text":{"text":"_TEST_012345"}}]}}]}}]}`, true, false},
		{"token split in a reply under a trajectory", "a.json", `{"trajectory":{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}}`, false, true},
		{"token split in a reply of a second document", "a.jsonl", `{"steps":[]}` + "\n" + `{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}`, false, true},
		{"token split after values of the wrong type", "a.json", `{"steps":[1,{"plannerResponse":"x"},{"plannerResponse":{"steps":[{"text":1},{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}`, false, true},
		{"tool argument named like a reply", "a.json", `{"steps":[{"type":"CORTEX_STEP_TYPE_RPC_ACTION","rpcAction":{"arguments":{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}}}]}`, false, false},
		{"tool argument holding steps with a reply", "a.json", `{"steps":[{"rpcAction":{"arguments":{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}}}]}`, false, false},
		{"token split under a capitalized trajectory", "a.json", `{"Trajectory":{"steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}}`, false, true},
		{"token split under capitalized envelope keys", "a.json", `{"TRAJECTORY":{"Steps":[{"PlannerResponse":{"STEPS":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}}`, false, true},
		{"token split under capitalized reply keys", "a.json", `{"Steps":[{"plannerResponse":{"Steps":[{"Content":{"Content":[{"Text":{"Text":"ghp_ABC"}}]},"MODELOUTPUT":{"content":[{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}]}`, false, true},
		{"token split beside a second spelling of steps", "a.json", `{"Steps":[{"plannerResponse":{"steps":[{"content":{"content":[{"text":{"text":"ghp_ABC"}},{"text":{"text":"DEFGHIJKLMNOP"}}]}}]}}],"steps":[]}`, false, true},
		{"backslash in a path before a token", "a.json", `C:\keys\tskey-auth-` + strings.Repeat("a", 20), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := privacyScanBytes(tc.path, []byte(tc.data), tc.allowSynthetic)
			if tc.wantHit && len(got) == 0 {
				t.Fatalf("expected finding for %q, got none", tc.data)
			}
			if !tc.wantHit && len(got) > 0 {
				t.Fatalf("unexpected finding(s) for %q: %v", tc.data, got)
			}
			if tc.wantHit && (strings.Contains(tc.name, "google ") || strings.Contains(tc.name, "real token")) {
				for _, f := range got {
					if strings.Contains(f, "ya29.") || strings.Contains(f, "GOCSPX-") || strings.Contains(f, "ghp_") {
						t.Fatalf("credential finding leaked matched secret value: %q", f)
					}
				}
			}
		})
	}
}

func TestValidationPackageRunsHermetically(t *testing.T) {
	if os.Getenv(privacyHermeticChild) == "1" {
		t.Skip("already running inside hermetic child")
	}
	binName := "validation.test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "test", "-c", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile validation test binary: %v\n%s", err, out)
	}

	drop := map[string]bool{
		privacyHermeticChild:     true,
		"HOME":                   true,
		"XDG_CONFIG_HOME":        true,
		"XDG_CACHE_HOME":         true,
		"ANTIGRAVITY_DAEMON_URL": true,
		"ANTIGRAVITY_CSRF_TOKEN": true,
		"ANTIGRAVITY_CLI_ROOT":   true,
	}
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if !drop[key] {
			env = append(env, kv)
		}
	}
	env = append(env,
		privacyHermeticChild+"=1",
		"HOME=/nonexistent",
		"XDG_CONFIG_HOME=/nonexistent",
		"XDG_CACHE_HOME="+t.TempDir(),
		"ANTIGRAVITY_DAEMON_URL=",
		"ANTIGRAVITY_CSRF_TOKEN=",
		"ANTIGRAVITY_CLI_ROOT=",
	)

	run := exec.Command(bin, "-test.v", "-test.run=^TestCommittedTestdataPrivacy$")
	run.Env = env
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("hermetic child failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestCommittedTestdataPrivacy") {
		t.Fatalf("hermetic child did not report TestCommittedTestdataPrivacy pass:\n%s", out)
	}
}
