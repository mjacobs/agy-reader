package render

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

func renderCheckpoint(buf *bytes.Buffer, cp *daemon.Checkpoint) {
	buf.WriteString("### Checkpoint / Compaction State\n")
	if len(cp.UserRequests) > 0 {
		fmt.Fprintf(buf, "**User Requests:** %s\n", strings.Join(cp.UserRequests, ", "))
	}
	if len(cp.CapturedUserRequests) > 0 {
		buf.WriteString("\n**Captured User Requests:**\n\n")
		for i, request := range cp.CapturedUserRequests {
			fmt.Fprintf(buf, "#### Captured Request %d\n\n", i+1)
			if request.Text != "" {
				writeFence(buf, "", request.Text)
			} else {
				buf.WriteString("*No request text stored.*\n\n")
			}
			for j, media := range request.Media {
				fmt.Fprintf(buf, "**Attachment %d:**\n", j+1)
				renderMedia(buf, media)
				buf.WriteString("\n")
			}
		}
	}
	if len(cp.CapturedParentMessages) > 0 {
		buf.WriteString("\n**Captured Parent Messages:**\n\n")
		for i, message := range cp.CapturedParentMessages {
			fmt.Fprintf(buf, "#### Captured Parent Message %d\n\n", i+1)
			if message.Text != "" {
				writeFence(buf, "", message.Text)
			} else {
				buf.WriteString("*No message text stored.*\n\n")
			}
			for j, media := range message.Media {
				fmt.Fprintf(buf, "**Attachment %d:**\n", j+1)
				renderMedia(buf, media)
				buf.WriteString("\n")
			}
		}
	}
	if cp.SessionSummary != "" {
		fmt.Fprintf(buf, "\n%s\n\n", cp.SessionSummary)
	}
}

func renderMedia(buf *bytes.Buffer, m daemon.Media) {
	for _, field := range []struct{ label, value string }{
		{"Display Name", m.DisplayName}, {"Media Type", m.MimeType},
		{"Description", m.Description}, {"Media ID", m.MediaID},
	} {
		if field.value != "" {
			fmt.Fprintf(buf, "- **%s:** %s\n", field.label, inlineCode(field.value))
		}
	}
	if m.URI != "" {
		// A location that repeats the source gets no line of its own below, so it
		// is read as a source location here.
		fmt.Fprintf(buf, "- **Stored Media:** %s\n", checkpointMediaReference(m.URI, m.DisplayName, m.URI == m.SourceURI))
	}
	if m.SourceURI != "" && m.SourceURI != m.URI {
		fmt.Fprintf(buf, "- **Source File:** %s\n", checkpointMediaReference(m.SourceURI, m.DisplayName, true))
	}
	if m.Blobref != nil && m.Blobref.BlobID != "" {
		fmt.Fprintf(buf, "- **Blob ID:** %s (reference only)\n", inlineCode(m.Blobref.BlobID))
	}
	if m.StartPage != nil {
		fmt.Fprintf(buf, "- **Start Page:** %d\n", *m.StartPage)
	}
	if m.EndPage != nil {
		fmt.Fprintf(buf, "- **End Page:** %d\n", *m.EndPage)
	}
	if m.InlineData != "" {
		fmt.Fprintf(buf, "- **Inline Data:** embedded, not shown (%d base64 characters)\n", len(m.InlineData))
	}
	if m.Thumbnail != "" {
		fmt.Fprintf(buf, "- **Thumbnail:** embedded, not shown (%d base64 characters)\n", len(m.Thumbnail))
	}
	if m.URI == "" && m.SourceURI == "" && (m.Blobref == nil || m.Blobref.BlobID == "") {
		buf.WriteString("- *No stored attachment reference.*\n")
	}
}

// Keep references useful without letting a stored URI introduce executable
// schemes, HTML, new Markdown blocks, or an inline binary payload. displayName
// and escaped help read a file: location; see fileURLPath.
func checkpointMediaReference(uri, displayName string, escaped bool) string {
	if summary, ok := summariseDataURI(strings.TrimSpace(uri)); ok {
		return inlineCode(summary)
	}
	if strings.IndexFunc(uri, unicode.IsControl) >= 0 {
		return inlineCode(uri)
	}
	if rest, ok := cutFileScheme(uri); ok {
		path := fileURLPath(rest, displayName, escaped)
		return checkpointLink(uri, path, filePathLinkTarget(path, true))
	}
	var u *url.URL
	if strings.HasPrefix(uri, "/") {
		// Native checkpoints store materialized attachments as absolute POSIX
		// paths. Treat the whole value as a path, including literal # and %.
		u = &url.URL{Scheme: "file", Path: uri}
	} else {
		var err error
		u, err = url.Parse(uri)
		if err != nil {
			return inlineCode(uri)
		}
	}
	switch strings.ToLower(u.Scheme) {
	case "file", "https", "http":
	default:
		return inlineCode(uri)
	}
	if (u.Scheme == "https" || u.Scheme == "http") && u.Host == "" {
		return inlineCode(uri)
	}
	// Encode delimiters that Markdown could treat as the end of the target.
	target := strings.NewReplacer("(", "%28", ")", "%29", "[", "%5B", "]", "%5D", "<", "%3C", ">", "%3E", "\\", "%5C", " ", "%20", "\"", "%22").Replace(u.String())
	// CommonMark decodes character references such as &amp; in a destination, so
	// one that is part of the stored value gets its "&" written as a reference.
	// A plain "&" stays: in a web address it separates query parameters.
	target = entityRef.ReplaceAllString(target, "&amp;$1")
	return checkpointLink(uri, u.Path, target)
}

// cutFileScheme returns the text after "file://". A drive path comes back with
// forward slashes, so that a location and its masked copy are read alike.
func cutFileScheme(uri string) (rest string, ok bool) {
	const scheme = "file://"
	if len(uri) < len(scheme) || !strings.EqualFold(uri[:len(scheme)], scheme) {
		return uri, false
	}
	return driveURLPath(uri[len(scheme):]), true
}

// MaskMediaLocations writes masked, a copy of m in which parts of the values
// are replaced by a marker such as [HIDDEN], so that what is left of its
// locations is shown as it would be in m. The brackets of a marker would
// otherwise turn a percent-escaped path into a plain one, and a web address with
// a user name into one that does not parse. Both show their file name with its
// escapes. The marker is escaped where the location is read as escaped.
func MaskMediaLocations(m, masked daemon.Media) daemon.Media {
	masked.URI = maskedLocation(m.URI, masked.URI, m.DisplayName, m.URI == m.SourceURI)
	masked.SourceURI = maskedLocation(m.SourceURI, masked.SourceURI, m.DisplayName, true)
	return masked
}

func maskedLocation(uri, masked, displayName string, escaped bool) string {
	if uri == masked {
		return masked
	}
	marked := strings.NewReplacer("[", "%5B", "]", "%5D", "\"", "%22").Replace(masked)
	if rest, ok := cutFileScheme(uri); ok {
		if fileURLPath(rest, displayName, escaped) != rest {
			return marked // read as escaped, so it had no brackets of its own
		}
		return masked
	}
	if _, err := url.Parse(uri); err != nil {
		return masked
	}
	if _, err := url.Parse(masked); err == nil {
		return masked
	}
	if _, err := url.Parse(marked); err != nil {
		return masked
	}
	return marked
}

// fileURLPath returns the path that rest, the text after "file://", names.
//
// agy writes some of these locations percent-escaped and others as the plain
// path, so "a%20b.png" can mean "a b.png" or a file with that literal name:
//
//   - Text that escaping would have changed, such as a space, "#" or a lone
//     "%", is a plain path.
//   - Otherwise the record's display name decides when it matches one reading of
//     the file name. agy saves it unescaped beside the source location.
//   - With no such match, escaped says how agy writes this field. A location
//     with an explicit localhost is a real URL, so it is always escaped.
func fileURLPath(rest, displayName string, escaped bool) string {
	decoded, ok := unescapeFilePath(rest)
	if !ok || decoded == rest {
		return rest
	}
	plainName, decodedName := rest[strings.LastIndex(rest, "/")+1:], decoded[strings.LastIndex(decoded, "/")+1:]
	if plainName != decodedName {
		switch displayName {
		case plainName:
			return rest
		case decodedName:
			return decoded
		}
	}
	const host = "localhost/"
	if escaped || (len(rest) >= len(host) && strings.EqualFold(rest[:len(host)], host)) {
		return decoded
	}
	return rest
}

// unescapeFilePath decodes a percent-escaped path. It reports false for text
// that no path escaper writes: a character it would have escaped, an invalid
// escape, or an escaped "/" or NUL, which a file name cannot hold.
func unescapeFilePath(s string) (string, bool) {
	if strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r > '~' || strings.ContainsRune("#?\"<>[]\\^`{|}", r)
	}) {
		return "", false
	}
	decoded, err := url.PathUnescape(s)
	if err != nil || strings.Count(decoded, "/") != strings.Count(s, "/") || strings.Contains(decoded, "\x00") {
		return "", false
	}
	return decoded, true
}

// checkpointLink labels the link with the last segment of path, or with the
// whole stored location when there is none. target must already be encoded.
func checkpointLink(uri, path, target string) string {
	label := uri
	if i := strings.LastIndex(path, "/"); i >= 0 && i+1 < len(path) {
		label = path[i+1:]
	}
	return fmt.Sprintf("[%s](%s)", attachmentLabel(label), target)
}

// attachmentLabel writes a file name as plain link text that reads back as the
// name itself. It is not a code span, where Markdown would show the references
// below as they are written. Control characters become spaces, so a name cannot
// break out of the link or start a new block.
func attachmentLabel(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	name = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "~", "\\~").Replace(name)
	// A reference that is part of the name must not be decoded. This runs before
	// the references below are added.
	name = entityRef.ReplaceAllString(name, `\&$1`)
	// Brackets delimit links in some Markdown readers, and "<" can start HTML.
	return strings.NewReplacer("[", "&#91;", "]", "&#93;", "<", "&lt;", ">", "&gt;").Replace(name)
}
