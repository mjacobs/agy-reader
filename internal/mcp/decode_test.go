package mcp

import (
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
)

// escapeAll writes every byte of s as an escape, times times over.
func escapeAll(s string, times int) string {
	for range times {
		var b strings.Builder
		for i := range len(s) {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
		s = b.String()
	}
	return s
}

// readings is text as written and as someone reads it after decoding it.
func readings(text string) []string {
	text = strings.ReplaceAll(text, `\_`, "_") // a link's label escapes it
	out := []string{text}
	for hasEscape(text) {
		p, _ := decodeOnce(tracked(text), false)
		text = p.text
		out = append(out, text)
	}
	return out
}

// A token in an attachment's address is hidden in the link's label and in the
// address, however the address encodes it.
func TestEncodedTokenInAttachmentAddress(t *testing.T) {
	tokens := map[string]string{
		"underscore":            strings.Replace(fakeGH, "_", "%5F", 1),
		"lower-case hex":        strings.Replace(fakeGH, "_", "%5f", 1),
		"underscore twice":      strings.Replace(fakeGH, "_", "%255F", 1),
		"underscore four times": strings.Replace(fakeGH, "_", "%2525255F", 1),
		"digits of the escape":  strings.Replace(fakeGH, "_", "%%35%46", 1),
		"first letter":          "%67" + fakeGH[1:],
		"in the middle":         fakeGH[:12] + escapeAll(fakeGH[12:14], 1) + fakeGH[14:],
		"every character":       escapeAll(fakeGH, 1),
		"every character twice": escapeAll(fakeGH, 2),
		"after an escape":       "%20" + fakeGH,
	}
	addresses := map[string]string{
		"https query":  "https://host.example/f?t=%s",
		"https alone":  "https://host.example?t=%s",
		"https path":   "https://host.example/a/%s",
		"file":         "file:///fixture/%s",
		"file on host": "file://localhost/fixture/%s.png",
		"plain path":   "/fixture/%s",
		"broken":       "https://host.example/%%zz/%s%%5",
	}
	for _, field := range []string{"uri", "sourceUri"} {
		for where, address := range addresses {
			for how, token := range tokens {
				t.Run(field+"/"+where+"/"+how, func(t *testing.T) {
					address := fmt.Sprintf(address, token)
					root, dir := emptyRoot(t)
					call := step("GENERIC", stamp(1), "")
					call = strings.Replace(call, `"metadata":{`, fmt.Sprintf(`"metadata":{"toolCall":{"id":"a","name":"open","argumentsJson":%q},`, fmt.Sprintf(`{"address":%q}`, address)), 1)
					write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{field: address}), call), day(1))
					c := connect(t, root)
					for tool, args := range map[string]map[string]any{
						"get_session":     {"session_id": idNew},
						"get_tool_calls":  {"session_id": idNew, "include_results": true},
						"search_sessions": {"query": "attached"},
					} {
						text, failed := c.call(tool, args)
						if failed {
							t.Fatalf("%s failed: %s", tool, text)
						}
						for _, reading := range readings(text) {
							if strings.Contains(reading, fill[:12]) || strings.Contains(reading, fill[len(fill)-12:]) {
								t.Errorf("%s shows the token: %s", tool, text)
								break
							}
						}
					}
					for _, query := range []string{fakeGH, fakeGH[:12], token} {
						var found searchOutput
						c.decode("search_sessions", map[string]any{"query": query}, &found)
						if len(found.Sessions) != 0 {
							t.Errorf("search confirms %q: %+v", query, found)
						}
					}
				})
			}
		}
	}
}

// Only the secret goes: the address around it keeps its spelling.
func TestEncodedSecretsAreCutFromTheirText(t *testing.T) {
	token := strings.Replace(fakeGH, "_", "%5F", 1)
	for text, want := range map[string]string{
		"https://host.example/a%20b?t=" + token + "&p=%282%29":      "https://host.example/a%20b?t=[REDACTED]&p=%282%29",
		token + " and " + token:                                     "[REDACTED] and [REDACTED]",
		"%zz" + "%20" + token + "%5":                                "%zz%20[REDACTED]%5",
		fakeGH + " then a%20b":                                      "[REDACTED] then a%20b",
		"https://host.example/?api%5Fkey=" + fakeValue + "&p=%28":   "https://host.example/?api%5Fkey=[REDACTED]",
		"https%3A%2F%2Fme%3A" + fakeValue + "%40host.example%2F":    "https%3A%2F%2Fme%3A[REDACTED]%40host.example%2F",
		"Authorization%3A%20Bearer%20" + fakeValue:                  "Authorization%3A%20[REDACTED]",
		"token%0Ais%0A" + fakeValue + "1 a":                         "token%0Ais%0A[REDACTED] a",
		"a%3D1%0Aregion%3Dx%20" + fakeValue + "%0Ab%3D2":            "a%3D[REDACTED]%0Aregion%3D[REDACTED]%0Ab%3D[REDACTED]",
		escapeAll(fakePEM, 1) + "%20after":                          "[REDACTED]%20after",
		"password=" + fakeValue + "%2C" + fakeValue + " next%20one": "password=[REDACTED]", // hidden as written too
		// As written this is an access key id. Decoded, it is not.
		"%" + "AB" + "IA" + "0123456789ABCDEF": "%[REDACTED]",
	} {
		got := redactText(text)
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
		if again := redactText(got); again != got {
			t.Errorf("not idempotent:\n%q\n%q", got, again)
		}
	}
}

func TestOrdinaryEscapesStay(t *testing.T) {
	for _, text := range []string{
		"https://host.example/My%20report%20%28final%29.pdf?page=2&q=a%2Bb#part%201",
		"file:///fixture/r%C3%A9sum%C3%A9_v2%20%5B1%5D.png",
		"/fixture/my%2520shot%252Epng",
		"100%25 of 5%, %zz, %5 and %",
		"it%27s a %22quoted%22 name\nand a line below",
		"fmt.Printf(\"%d%%, %ca, %-5F\\n\", n, c, f)",
		"git%5Fcommit%5F0123456789abcdef.txt",
	} {
		if got := redactText(text); got != text {
			t.Errorf("got %q\nwant %q", got, text)
		}
	}
	root, dir := emptyRoot(t)
	const address = "https://host.example/a/My%20report%20%28final%29.pdf?q=a%2Bb"
	write(t, dir, idNew+sidecarSuffix, session(idNew, "/w", "m", stamp(1), "", attachment(t, map[string]string{"uri": address})), day(1))
	text, _ := connect(t, root).call("get_session", map[string]any{"session_id": idNew})
	if want := "[My report (final).pdf](" + address + ")"; !strings.Contains(text, want) {
		t.Errorf("no %s in %s", want, text)
	}
}

// Encoding a text in any way must not show more of it than its plain form does.
func TestEncodingShowsNoMore(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for name, c := range secretCases {
		for range 40 {
			var b strings.Builder
			for i := range len(c.text) {
				switch random.IntN(6) {
				case 0:
					b.WriteString(escapeAll(c.text[i:i+1], 1))
				case 1:
					b.WriteString(strings.ToLower(escapeAll(c.text[i:i+1], 2)))
				default:
					b.WriteByte(c.text[i])
				}
			}
			got := redactText(b.String())
			for _, reading := range readings(got) {
				if strings.Contains(reading, c.secret) {
					t.Fatalf("%s: %q\nshows the secret as %q", name, b.String(), got)
				}
			}
		}
	}
}

// decodeOnce reads an address as the renderer does.
func TestDecodeOnceMatchesPathUnescape(t *testing.T) {
	for _, s := range []string{"", "a", "%41", "%2541", "a%5fb%C3%A9%00", "%25%34%31", "%7F"} {
		want, err := url.PathUnescape(s)
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := decodeOnce(tracked(s), false); p.text != want || len(p.source) != len(want)+1 {
			t.Errorf("%q: got %q with %d places, want %q", s, p.text, len(p.source), want)
		}
	}
}

// However deep escapes are nested, a text is decoded a fixed number of times.
func TestDeepEscapesAreDecodedInOnePass(t *testing.T) {
	deep := "%" + strings.Repeat("25", 100_000) + "5F"
	if got := decodings(deep); len(got) != 3 || got[2].text != "_" {
		t.Fatalf("%d forms", len(got))
	}
	if got := redactText(strings.Replace(fakeGH, "_", deep, 1)); got != redacted {
		t.Errorf("token shown behind %d bytes of escapes", len(deep))
	}
}
