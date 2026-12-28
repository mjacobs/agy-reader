package render_test

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

// attachmentLink is what a Markdown reader makes of one attachment line: the
// link text it shows and the address it opens.
type attachmentLink struct {
	reader, text string
	dest         *url.URL
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// attachmentLinks exports one user attachment through render.Markdown, parses
// the export as CommonMark and as GitHub Flavored Markdown, and returns the
// link on the given line. It fails unless each reader finds exactly one link
// there, with no autolink, image or raw HTML beside it.
func attachmentLinks(t *testing.T, media map[string]string, line string) []attachmentLink {
	t.Helper()
	md := exportAttachment(t, media)
	// WithUnsafe keeps file: destinations, which the renderer otherwise drops.
	// Raw HTML is rejected from the syntax tree below.
	unsafe := goldmark.WithRendererOptions(gmhtml.WithUnsafe())
	var links []attachmentLink
	for _, reader := range []struct {
		name string
		md   goldmark.Markdown
	}{
		{"CommonMark", goldmark.New(unsafe)},
		{"GFM", goldmark.New(unsafe, goldmark.WithExtensions(extension.GFM))},
	} {
		source := []byte(md)
		rendered := func(n ast.Node) string {
			var buf bytes.Buffer
			if err := reader.md.Renderer().Render(&buf, source, n); err != nil {
				t.Fatal(err)
			}
			return buf.String()
		}
		visible := func(n ast.Node) string {
			return strings.TrimSuffix(html.UnescapeString(htmlTag.ReplaceAllString(rendered(n), "")), "\n")
		}
		var found []*ast.Link
		lines := 0
		walkMarkdown(t, reader.md.Parser().Parse(text.NewReader(source)), func(n ast.Node) {
			if (n.Kind() != ast.KindTextBlock && n.Kind() != ast.KindParagraph) || !strings.HasPrefix(visible(n), line+": ") {
				return
			}
			lines++
			walkMarkdown(t, n, func(c ast.Node) {
				switch c := c.(type) {
				case *ast.Link:
					found = append(found, c)
				case *ast.AutoLink, *ast.Image, *ast.RawHTML:
					t.Errorf("%s: %s on the %s line:\n%s", reader.name, c.Kind(), line, md)
				}
			})
		})
		if lines != 1 || len(found) != 1 {
			t.Fatalf("%s: %d %s lines with %d links, want 1 and 1:\n%s", reader.name, lines, line, len(found), md)
		}
		// The rendered href has character references decoded, as a viewer sees it.
		out := rendered(found[0])
		_, href, _ := strings.Cut(out, `href="`)
		href, _, _ = strings.Cut(href, `"`)
		dest, err := url.Parse(html.UnescapeString(href))
		if err != nil {
			t.Fatalf("%s: destination %q: %v", reader.name, href, err)
		}
		links = append(links, attachmentLink{reader.name, visible(found[0]), dest})
	}
	return links
}

func exportAttachment(t *testing.T, media map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(media)
	if err != nil {
		t.Fatal(err)
	}
	return renderString(t, decodeTrajectory(t, `{"steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","userInput":{"media":[`+string(raw)+`]}}]}`))
}

func walkMarkdown(t *testing.T, root ast.Node, visit func(ast.Node)) {
	t.Helper()
	if err := ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			visit(n)
		}
		return ast.WalkContinue, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// wantFile checks that a link opens exactly the file at path: a file: URL reads
// an unencoded "#" or "?" as the start of a fragment or query.
func wantFile(t *testing.T, got attachmentLink, label, host, path string) {
	t.Helper()
	d := got.dest
	if got.text != label {
		t.Errorf("%s: shows %q, want %q", got.reader, got.text, label)
	}
	if d.Scheme != "file" || d.Host != host || d.Path != path || d.RawQuery != "" || d.ForceQuery || d.Fragment != "" {
		t.Errorf("%s: %q opens host %q path %q query %q fragment %q, want host %q path %q", got.reader, d, d.Host, d.Path, d.RawQuery, d.Fragment, host, path)
	}
}

// Each of these locations is "file://" plus the path with nothing escaped, so
// the name is literal and the link must open the saved file. Only the display
// name tells a literal "%20" in a source location from an escaped space.
func TestMarkdownAttachmentFileURLOpensSavedFile(t *testing.T) {
	for _, tc := range []struct{ name, scheme, file string }{
		{"hash", "file://", "a#b.png"},
		{"question mark", "file://", "a?b.png"},
		{"percent escape", "file://", "a%20b.png"},
		{"lone percent", "file://", "a%zz.png"},
		{"reference in name", "file://", "a&#38;b.png"},
		{"reference in folder", "file://", "notes&#38;/photo.png"},
		{"upper case scheme", "FILE://", "a#b.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if filepath.Separator != '/' && strings.Contains(tc.file, "?") {
				t.Skip("Windows forbids '?' in a file name")
			}
			path := filepath.Join(t.TempDir(), tc.file)
			expected := filepath.ToSlash(path)
			if filepath.VolumeName(path) != "" {
				expected = "/" + expected
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("saved"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, field := range []struct{ key, line string }{{"uri", "Stored Media"}, {"sourceUri", "Source File"}} {
				for _, got := range attachmentLinks(t, map[string]string{field.key: tc.scheme + path, "displayName": filepath.Base(path)}, field.line) {
					wantFile(t, got, filepath.Base(path), "", expected)
					if _, err := os.Stat(filepath.FromSlash(got.dest.Path[len(expected)-len(path):])); err != nil {
						t.Errorf("%s: link misses the saved file: %v", got.reader, err)
					}
				}
			}
		})
	}
}

// The scenario reported in agy-reader#vwc5.
func TestMarkdownAttachmentSourceFileWithReferenceInFolder(t *testing.T) {
	media := map[string]string{"uri": "/fixture/copy.png", "sourceUri": "file:///fixture/notes&#38;/photo.png"}
	for _, got := range attachmentLinks(t, media, "Source File") {
		wantFile(t, got, "photo.png", "", "/fixture/notes&#38;/photo.png")
	}
}

// Some file: locations are saved percent-escaped (agy-reader#hhvv). The same
// text can also be a literal name, so each case says which reading applies.
func TestMarkdownAttachmentEscapedFileURL(t *testing.T) {
	const source, stored = "Source File", "Stored Media"
	for _, tc := range []struct{ name, line, uri, display, host, path string }{
		{"display name is decoded", source, "file:///fixture/my%20shot.png", "my shot.png", "", "/fixture/my shot.png"},
		{"display name is literal", source, "file:///fixture/my%20shot.png", "my%20shot.png", "", "/fixture/my%20shot.png"},
		{"escaped percent", source, "file:///fixture/my%2520shot.png", "my%20shot.png", "", "/fixture/my%20shot.png"},
		{"accent, hash and folder", source, "file:///my%20dir/caf%C3%A9%231.png", "café#1.png", "", "/my dir/café#1.png"},
		{"source without display name", source, "file:///fixture/my%20shot.png", "", "", "/fixture/my shot.png"},
		{"source with unrelated display name", source, "file:///fixture/my%20shot.png", "other.png", "", "/fixture/my shot.png"},
		{"source with escaped folder only", source, "file:///my%20dir/shot.png", "shot.png", "", "/my dir/shot.png"},
		{"stored with display name", stored, "file:///fixture/my%20shot.png", "my shot.png", "", "/fixture/my shot.png"},
		{"stored without display name", stored, "file:///fixture/my%20shot.png", "", "", "/fixture/my%20shot.png"},
		{"source with raw space", source, "file:///my dir/a%20b.png", "", "", "/my dir/a%20b.png"},
		{"source with raw accent", source, "file:///fixture/é%20b.png", "", "", "/fixture/é%20b.png"},
		{"source with raw hash", source, "file:///fixture/a%20b#1.png", "", "", "/fixture/a%20b#1.png"},
		{"source with lone percent", source, "file:///fixture/a%20b%zz.png", "", "", "/fixture/a%20b%zz.png"},
		{"source with escaped slash", source, "file:///fixture/a%2Fb.png", "", "", "/fixture/a%2Fb.png"},
		{"localhost source", source, "file://localhost/fixture/scan%20copy.png", "", "localhost", "/fixture/scan copy.png"},
		{"localhost stored", stored, "file://LOCALHOST/fixture/scan%20copy.png", "", "LOCALHOST", "/fixture/scan copy.png"},
		{"bare path", source, "/fixture/my%20shot.png", "my shot.png", "", "/fixture/my%20shot.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			media := map[string]string{"uri": "/fixture/copy.png", "sourceUri": tc.uri, "displayName": tc.display}
			if tc.line == stored {
				media = map[string]string{"uri": tc.uri, "displayName": tc.display}
			}
			for _, got := range attachmentLinks(t, media, tc.line) {
				wantFile(t, got, filepath.Base(tc.path), tc.host, tc.path)
			}
		})
	}
}

// When both fields hold the same location, the export has only the Stored Media
// line, which must read it as it would the source location.
func TestMarkdownAttachmentRepeatedEscapedLocation(t *testing.T) {
	const uri = "file:///fixture/Team%20Photos/shot.png"
	media := map[string]string{"uri": uri, "sourceUri": uri, "displayName": "shot.png"}
	for _, got := range attachmentLinks(t, media, "Stored Media") {
		wantFile(t, got, "shot.png", "", "/fixture/Team Photos/shot.png")
	}
}

func TestMarkdownAttachmentFileURLOtherForms(t *testing.T) {
	for _, got := range attachmentLinks(t, map[string]string{"uri": "file://host/a#b.png"}, "Stored Media") {
		wantFile(t, got, "a#b.png", "host", "/a#b.png")
	}
	// Without the "//" the value is still read as a URL.
	for _, got := range attachmentLinks(t, map[string]string{"uri": "file:/fixture/a.png"}, "Stored Media") {
		wantFile(t, got, "a.png", "", "/fixture/a.png")
	}
}

// A CommonMark reader decodes character references in a link destination, so a
// stored location that holds text such as "&amp;" must still open the same file
// or address (agy-reader#fccf). The test decodes the destination the same way.
func TestMarkdownAttachmentLinkKeepsReferenceLikeText(t *testing.T) {
	for _, tc := range []struct{ uri, label, path, query string }{
		{uri: "/fixture/R&amp;D/photo.png", label: "photo.png", path: "/fixture/R&amp;D/photo.png"},
		{uri: "/fixture/a&lt;b&#38;c&#x26;d.png", label: "a&lt;b&#38;c&#x26;d.png", path: "/fixture/a&lt;b&#38;c&#x26;d.png"},
		{uri: "/fixture/R&D/a&b;.png", label: "a&b;.png", path: "/fixture/R&D/a&b;.png"},
		{uri: "file:///fixture/R&amp;D/a&lt;.png", label: "a&lt;.png", path: "/fixture/R&amp;D/a&lt;.png"},
		{uri: "https://example.test/R&amp;D/p.png?a=1&b=2", label: "p.png", path: "/R&amp;D/p.png", query: "a=1&b=2"},
		{uri: "http://example.test/p.png?a=x&amp;&b=2", label: "p.png", path: "/p.png", query: "a=x&amp;&b=2"},
	} {
		for _, field := range []struct{ key, line string }{{"uri", "Stored Media"}, {"sourceUri", "Source File"}} {
			for _, got := range attachmentLinks(t, map[string]string{field.key: tc.uri}, field.line) {
				if got.text != tc.label {
					t.Errorf("%s %q: shows %q, want %q", field.key, tc.uri, got.text, tc.label)
				}
				// A file: URL's "#" starts a fragment; none of these has one.
				if u := got.dest; u.Path != tc.path || u.RawQuery != tc.query || u.Fragment != "" {
					t.Errorf("%s %q: destination %q opens path %q query %q fragment %q", field.key, tc.uri, u, u.Path, u.RawQuery, u.Fragment)
				}
			}
		}
	}
}

// The link text is the file name itself, whatever Markdown characters it holds
// (agy-reader#k35f).
func TestMarkdownAttachmentLinkShowsFileName(t *testing.T) {
	for _, name := range []string{
		"scan[1].png", "a[.png", "a].png", "a<b>.png", "<script>.png", "](x).png",
		"a`b.png", "`a`.png", "a*b*.png", "_a_.png", "~~a~~.png", "a~b~.png",
		`a\[b.png`, `a\*.png`, "a|b.png", "a&amp;.png", "a&#91;.png", "a&[1];.png",
		"![a](b).png", "www.example.com.png", "me@example.com", "two  spaces.png",
	} {
		for _, uri := range []string{"/fixture/" + name, "file:///fixture/" + name} {
			for _, got := range attachmentLinks(t, map[string]string{"uri": uri}, "Stored Media") {
				wantFile(t, got, name, "", "/fixture/"+name)
			}
		}
	}
}

// A web address can percent-encode a newline into the name that labels it. The
// label must stay on its line and add no block to the export.
func TestMarkdownAttachmentLinkDecodedNewlinesStayInLabel(t *testing.T) {
	blocks := func(uri string) []string {
		var kinds []string
		source := []byte(exportAttachment(t, map[string]string{"uri": uri}))
		walkMarkdown(t, goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser().Parse(text.NewReader(source)), func(n ast.Node) {
			if n.Type() == ast.TypeBlock {
				kinds = append(kinds, n.Kind().String())
			}
		})
		return kinds
	}
	const uri = "https://example.test/a%0A%0A%23%20injected%0D%0A-%20item%09%5Bb%5D.png"
	for _, got := range attachmentLinks(t, map[string]string{"uri": uri}, "Stored Media") {
		if want := "a  # injected  - item [b].png"; got.text != want {
			t.Errorf("%s: shows %q, want %q", got.reader, got.text, want)
		}
		if got.dest.String() != uri {
			t.Errorf("%s: opens %q, want %q", got.reader, got.dest, uri)
		}
	}
	if got, want := blocks(uri), blocks("https://example.test/a.png"); !slices.Equal(got, want) {
		t.Errorf("blocks %v, want %v", got, want)
	}
}
