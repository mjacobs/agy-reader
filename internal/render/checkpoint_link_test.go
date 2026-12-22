package render_test

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// A CommonMark reader decodes character references in a link destination, so a
// stored location that holds text such as "&amp;" must still open the same file
// or address (agy-reader#fccf). The test decodes the destination the same way.
func TestMarkdownAttachmentLinkKeepsReferenceLikeText(t *testing.T) {
	destination := regexp.MustCompile(`\]\(([^)\n]*)\)\n`)
	for _, tc := range []struct{ uri, label, path, query string }{
		{uri: "/fixture/R&amp;D/photo.png", label: "photo.png", path: "/fixture/R&amp;D/photo.png"},
		{uri: "/fixture/a&lt;b&#38;c&#x26;d.png", label: "a&lt;b&#38;c&#x26;d.png", path: "/fixture/a&lt;b&#38;c&#x26;d.png"},
		{uri: "/fixture/R&D/a&b;.png", label: "a&b;.png", path: "/fixture/R&D/a&b;.png"},
		{uri: "file:///fixture/R&amp;D/a&lt;.png", label: "a&lt;.png", path: "/fixture/R&amp;D/a&lt;.png"},
		{uri: "https://example.test/R&amp;D/p.png?a=1&b=2", label: "p.png", path: "/R&amp;D/p.png", query: "a=1&b=2"},
		{uri: "http://example.test/p.png?a=x&amp;&b=2", label: "p.png", path: "/p.png", query: "a=x&amp;&b=2"},
	} {
		for _, field := range []struct{ key, line string }{{"uri", "Stored Media"}, {"sourceUri", "Source File"}} {
			media, err := json.Marshal(map[string]string{field.key: tc.uri})
			if err != nil {
				t.Fatal(err)
			}
			md := renderString(t, decodeTrajectory(t, `{"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"media":[`+string(media)+`]}}]}`))
			_, line, found := strings.Cut(md, "- **"+field.line+":** ")
			line, _, _ = strings.Cut(line, "\n")
			m := destination.FindStringSubmatch(line + "\n")
			if !found || m == nil {
				t.Errorf("%s %q: no link in:\n%s", field.key, tc.uri, md)
				continue
			}
			if !strings.HasPrefix(line, "[`"+tc.label+"`](") {
				t.Errorf("%s %q: label in %q, want %q", field.key, tc.uri, line, tc.label)
			}
			// The destinations here hold only full references, each ending in
			// ";", which HTML and CommonMark decode alike.
			decoded := html.UnescapeString(m[1])
			u, err := url.Parse(decoded)
			if err != nil {
				t.Errorf("%s %q: destination %q: %v", field.key, tc.uri, decoded, err)
				continue
			}
			// A file: URL's "#" starts a fragment; none of these has one.
			if u.Path != tc.path || u.RawQuery != tc.query || u.Fragment != "" {
				t.Errorf("%s %q: destination %q opens path %q query %q fragment %q", field.key, tc.uri, m[1], u.Path, u.RawQuery, u.Fragment)
			}
		}
	}
}
