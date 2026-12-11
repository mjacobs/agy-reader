package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// The enum value of an ordinary web search. It is left unsaid; any other search
// type is shown.
const searchTypeWeb = "SEARCH_WEB_TYPE_WEB"

// renderSearchWeb renders a native SEARCH_WEB step: the query and any domain
// filter, the summary the provider returned, and the sources it cited. A failed
// search keeps its query; the step's own error is printed after it by
// renderStepError. The summary is printed in a fence because it is text from
// another model and may hold Markdown that would otherwise reshape the
// transcript. A payload this renderer cannot decode is printed raw, and so is
// any stored field it does not show, so nothing stored is silently dropped.
func renderSearchWeb(buf *bytes.Buffer, s daemon.Step) {
	w, err := s.SearchWebDetails()
	if err != nil {
		if len(s.SearchWeb) > 0 {
			buf.WriteString("### Web Search\n*(The stored search is not in a shape this reader understands; it is shown as stored.)*\n\n")
		}
		renderRawPayload(buf, s.SearchWeb)
		return
	}
	extra := searchWebUnrendered(s.SearchWeb)

	var lines []string
	var blocks [][2]string // label, body of a value that does not fit on one line
	text := func(label, value string) {
		switch {
		case value == "":
		case value == oneLine(value):
			lines = append(lines, fmt.Sprintf("- **%s:** %s\n", label, inlineCode(value)))
		default:
			blocks = append(blocks, [2]string{label, value})
		}
	}
	text("Query", w.Query)
	text("Domain", w.Domain)
	if w.SearchType != "" && w.SearchType != searchTypeWeb {
		lines = append(lines, fmt.Sprintf("- **Search Type:** %s\n", inlineCode(string(w.SearchType))))
	}
	if w.ThirdPartyConfig != nil && w.ThirdPartyConfig.Provider != "" {
		lines = append(lines, fmt.Sprintf("- **Provider:** %s\n", inlineCode(string(w.ThirdPartyConfig.Provider))))
	}
	if w.WebSearchURL != "" {
		lines = append(lines, fmt.Sprintf("- **Search URL:** %s\n", webSourceLink("", w.WebSearchURL)))
	}

	if len(lines) == 0 && len(blocks) == 0 && w.Summary == "" && len(w.WebDocuments) == 0 && extra == nil {
		buf.WriteString(noDetails)
		return
	}
	buf.WriteString("### Web Search\n")
	for _, l := range lines {
		buf.WriteString(l)
	}
	if len(lines) > 0 {
		buf.WriteString("\n")
	}
	for _, b := range blocks {
		fmt.Fprintf(buf, "**%s:**\n", b[0])
		writeFence(buf, "", b[1])
	}
	if w.Summary != "" {
		buf.WriteString("**Summary:**\n")
		writeFence(buf, "", w.Summary)
	}
	switch {
	case len(w.WebDocuments) > 0:
		buf.WriteString("**Sources:**\n")
		for i, d := range w.WebDocuments {
			item := webSourceLink(d.Title, d.URL)
			if d.DocumentID != "" && d.DocumentID != d.URL {
				// The ID is shown only when it says something the link does not.
				item += " (ID " + inlineCode(d.DocumentID) + ")"
			}
			fmt.Fprintf(buf, "%d. %s\n", i+1, item)
		}
		buf.WriteString("\n")
	case w.Summary != "":
		buf.WriteString("**Sources:** *(none stored)*\n\n")
	}
	if extra != nil {
		buf.WriteString("**Other stored search fields (not shown above):**\n")
		renderRawPayload(buf, extra)
	}
}

// webSourceLink renders one cited source. A clean http or https URL becomes a
// Markdown link labelled with the title (or the URL when there is none). Any
// other value stays visible as inline code and is not made a link: another
// scheme could run script when clicked, and spaces or control characters would
// end the link early.
func webSourceLink(title, rawURL string) string {
	label := oneLine(title)
	if rawURL == "" {
		if label == "" {
			return "*(no title or URL stored)*"
		}
		return inlineCode(label)
	}
	if summary, ok := summariseDataURI(rawURL); ok {
		return withLabel(label, summary)
	}
	if target, ok := webLinkTarget(rawURL); ok {
		if label == "" {
			label = rawURL
		}
		return fmt.Sprintf("[%s](%s)", escapeLinkLabel(label), target)
	}
	return withLabel(label, inlineCode(rawURL))
}

// withLabel puts the title, as code, before an already formatted value.
func withLabel(label, shown string) string {
	if label == "" {
		return shown
	}
	return inlineCode(label) + ": " + shown
}

// webLinkTarget returns rawURL as a Markdown link destination when it is an
// absolute http or https URL with no whitespace, control characters or
// character references. The brackets, parentheses and similar characters that
// can end or reshape a link destination are percent-encoded, which names the
// same address. The one exception is the pair of brackets around an IP literal
// host, such as http://[::1]:8080/guide: they are part of the address, so they
// stay. A bracket anywhere else in the authority is not part of one, and what
// url.Parse makes of it depends on the Go version (1.25.0 accepts the host
// "exa[mple.org"), so the address is not made a link. Brackets in the path,
// query and fragment are still encoded.
func webLinkTarget(rawURL string) (string, bool) {
	if strings.IndexFunc(rawURL, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 ||
		entityRef.MatchString(rawURL) {
		// A character reference such as &copy; in a link destination is decoded
		// by Markdown, which would change the address.
		return "", false
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	// url.Parse reads a host only after "scheme://". The authority ends at the
	// first slash, question mark or number sign.
	start := len(u.Scheme) + len("://")
	if !strings.HasPrefix(rawURL[len(u.Scheme):], "://") {
		return "", false
	}
	end := len(rawURL)
	if i := strings.IndexAny(rawURL[start:], "/?#"); i >= 0 {
		end = start + i
	}
	if !authorityBracketsAreIPLiteral(rawURL[start:end]) {
		return "", false
	}
	return rawURL[:start] + authorityEscaper.Replace(rawURL[start:end]) + destinationEscaper.Replace(rawURL[end:]), true
}

// authorityBracketsAreIPLiteral reports whether every bracket of an authority
// (user information, host and port) belongs to one IP literal that starts the
// host: "[", something that holds no bracket, "]", and then nothing or a port
// of digits. An authority with no bracket qualifies.
func authorityBracketsAreIPLiteral(authority string) bool {
	if !strings.ContainsAny(authority, "[]") {
		return true
	}
	at := strings.LastIndex(authority, "@")
	hostPort := authority[at+1:]
	if strings.ContainsAny(authority[:at+1], "[]") || !strings.HasPrefix(hostPort, "[") {
		return false
	}
	end := strings.Index(hostPort, "]")
	if end < 2 || strings.Contains(hostPort[1:end], "[") {
		return false
	}
	rest := hostPort[end+1:]
	if rest == "" {
		return true
	}
	if rest[0] != ':' {
		return false
	}
	for _, r := range rest[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

var (
	// authorityEscaper encodes what could end a link destination early inside
	// the authority, leaving an IP literal host's brackets alone.
	authorityEscaper = strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\\", "%5C", "`", "%60")
	// destinationEscaper does the same after the authority, brackets included.
	destinationEscaper = strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\\", "%5C", "[", "%5B", "]", "%5D", "`", "%60")
)

// searchWebUnrendered returns what is left of a stored searchWeb payload once
// every field renderSearchWeb prints is removed: unknown top-level fields, the
// parts of the provider config other than its name, and any field of a source
// other than its ID, URL and title. Sources keep their stored order, with an
// empty object for one that has nothing left. It returns nil when nothing is
// left, or when the payload is not a JSON object.
func searchWebUnrendered(raw json.RawMessage) json.RawMessage {
	v, err := decodeJSONValue(raw)
	if err != nil {
		return nil
	}
	fields, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	for _, k := range []string{"query", "domain", "summary", "searchType", "webSearchUrl"} {
		delete(fields, k)
	}
	if config, ok := fields["thirdPartyConfig"].(map[string]any); ok {
		delete(config, "provider")
		if len(config) == 0 {
			delete(fields, "thirdPartyConfig")
		}
	}
	if docs, ok := fields["webDocuments"].([]any); ok {
		left := false
		for _, d := range docs {
			if doc, ok := d.(map[string]any); ok {
				for _, k := range []string{"documentId", "url", "title"} {
					delete(doc, k)
				}
				left = left || len(doc) > 0
			} else {
				left = true
			}
		}
		if !left {
			delete(fields, "webDocuments")
		}
	}
	if len(fields) == 0 {
		return nil
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return b
}
