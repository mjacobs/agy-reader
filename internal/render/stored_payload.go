package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// storedView renders a native step payload that has no typed form in the
// reader: the JSON object the daemon stored, shown field by field. Each method
// that shows a field also removes it from fields, so what is left at the end is
// exactly what was not shown, and finish prints that as JSON under a note. A
// field of an unexpected type is never taken, so it ends up in that JSON too:
// no stored field is dropped without a word (agy-reader#tdwv).
type storedView struct {
	title  string // the step's heading
	noun   string // what the step is called in notes: "find", "URL read"
	fields map[string]any
	head   bytes.Buffer // the "- **Label:** value" lines
	body   bytes.Buffer // fenced blocks and lists, after the lines
}

// openStoredView starts the view of a step's payload. It returns nil, after
// writing everything the step shows, when there is nothing to take apart: no
// payload at all, or one that is not a JSON object, which is printed as stored
// under a note.
func openStoredView(buf *bytes.Buffer, raw json.RawMessage, title, noun string) *storedView {
	if len(raw) == 0 {
		buf.WriteString(noDetails)
		return nil
	}
	v, err := decodeJSONValue(raw)
	if err == nil && v == nil {
		buf.WriteString(noDetails) // a stored null
		return nil
	}
	fields, ok := v.(map[string]any)
	if err != nil || !ok {
		fmt.Fprintf(buf, "### %s\n*(The stored %s is not in a shape this reader understands; it is shown as stored.)*\n\n", title, noun)
		renderRawPayload(buf, raw)
		return nil
	}
	return &storedView{title: title, noun: noun, fields: fields}
}

// text takes the string stored at key. A value of another type is left in place.
func (v *storedView) text(key string) (string, bool) {
	s, ok := v.fields[key].(string)
	if ok {
		delete(v.fields, key)
	}
	return s, ok
}

// oneLineText takes a text field that fits on one line. A value with line
// breaks or repeated spaces is left in place, so it is printed as stored in
// the closing JSON and not squeezed into a line.
func (v *storedView) oneLineText(key string) string {
	if s, ok := v.fields[key].(string); ok && s == oneLine(s) {
		delete(v.fields, key)
		return s
	}
	return ""
}

// code shows a text field as a labelled line, or as a fenced block when it
// does not fit on one line. An empty value shows nothing.
func (v *storedView) code(label, key string) {
	s, ok := v.text(key)
	switch {
	case !ok || s == "":
	case s == oneLine(s):
		fmt.Fprintf(&v.head, "- **%s:** %s\n", label, inlineCode(s))
	default:
		v.block(label, s)
	}
}

// line adds a labelled line whose value is already formatted.
func (v *storedView) line(label, value string) {
	fmt.Fprintf(&v.head, "- **%s:** %s\n", label, value)
}

// block adds a labelled fenced block. The text may come from a model, a web
// page or a tool server, so a fence keeps it from reshaping the transcript.
func (v *storedView) block(label, body string) {
	if body == "" {
		return
	}
	fmt.Fprintf(&v.body, "**%s:**\n", label)
	writeFence(&v.body, "", body)
}

// textBlock takes a text field and shows it as a fenced block.
func (v *storedView) textBlock(label, key string) {
	if s, ok := v.text(key); ok {
		v.block(label, s)
	}
}

// number shows a numeric field, followed by unit.
func (v *storedView) number(label, key, unit string) {
	if n, ok := v.fields[key].(json.Number); ok {
		delete(v.fields, key)
		v.line(label, string(n)+unit)
	}
}

// flag shows a true boolean field. A false one is the default and shows nothing.
func (v *storedView) flag(label, key string) {
	if b, ok := v.fields[key].(bool); ok {
		delete(v.fields, key)
		if b {
			v.line(label, "yes")
		}
	}
}

// list shows a field that is a list of text values as one line of code spans.
// A list holding anything else, or a value a code span would change (an empty
// one, or one with a line break or repeated spaces, which a pattern may
// depend on), is left in place and printed as stored in the closing JSON.
func (v *storedView) list(label, key string) {
	items, ok := v.fields[key].([]any)
	if !ok {
		return
	}
	shown := make([]string, 0, len(items))
	for _, item := range items {
		s, isText := item.(string)
		if !isText || s == "" || s != oneLine(s) {
			return
		}
		shown = append(shown, inlineCode(s))
	}
	delete(v.fields, key)
	if len(shown) > 0 {
		v.line(label, strings.Join(shown, ", "))
	}
}

// jsonBlock shows a field of any type as indented JSON, with inline media
// bytes replaced by their length as everywhere else.
func (v *storedView) jsonBlock(label, key string) {
	val, ok := v.fields[key]
	if !ok {
		return
	}
	delete(v.fields, key)
	// An address in the arguments keeps its "&": the default encoding would
	// print it as \u0026.
	var pretty bytes.Buffer
	enc := json.NewEncoder(&pretty)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(redactInlineBytes(val)); err != nil {
		v.fields[key] = val // keep it for the closing JSON
		return
	}
	fmt.Fprintf(&v.body, "**%s:**\n", label)
	writeFence(&v.body, "json", strings.TrimSuffix(pretty.String(), "\n"))
}

// object takes the stored object at key for a nested view that shares this
// view's storage: what it takes leaves the object, and finishObject removes
// the object once taking emptied it. An object that was already empty stays.
func (v *storedView) object(key string) (*storedView, bool) {
	m, ok := v.fields[key].(map[string]any)
	if !ok || len(m) == 0 {
		return nil, false
	}
	return &storedView{fields: m}, true
}

func (v *storedView) finishObject(key string, nested *storedView) {
	if len(nested.fields) == 0 {
		delete(v.fields, key)
	}
}

// finish writes the step: the heading, the lines, the blocks, and then every
// stored field that was not shown, as JSON. A step that shows nothing and has
// nothing left says that nothing more was stored.
func (v *storedView) finish(buf *bytes.Buffer) {
	var rest json.RawMessage
	if len(v.fields) > 0 {
		b, err := json.Marshal(v.fields)
		if err != nil {
			fmt.Fprintf(buf, "### %s\n*(Stored fields could not be re-encoded.)*\n\n", v.title)
			return
		}
		rest = b
	}
	if v.head.Len() == 0 && v.body.Len() == 0 && rest == nil {
		buf.WriteString(noDetails)
		return
	}
	fmt.Fprintf(buf, "### %s\n", v.title)
	buf.Write(v.head.Bytes())
	if v.head.Len() > 0 {
		buf.WriteString("\n")
	}
	buf.Write(v.body.Bytes())
	if rest != nil {
		fmt.Fprintf(buf, "**Other stored %s fields (not shown above):**\n", v.noun)
		renderRawPayload(buf, rest)
	}
}

// renderFind renders a native FIND step (find_by_name): what was searched for
// and the files it found. The full list of results is printed, as the saved
// step carries it.
func renderFind(buf *bytes.Buffer, s daemon.Step) {
	v := openStoredView(buf, s.Find, "Find Files", "find")
	if v == nil {
		return
	}
	v.code("Directory", "searchDirectory")
	v.code("Pattern", "pattern")
	if kind, ok := v.fields["type"].(string); ok && kind == "FIND_RESULT_TYPE_UNSPECIFIED" {
		delete(v.fields, "type")
	}
	v.code("Type", "type")
	v.number("Max Depth", "maxDepth", "")
	v.list("Excludes", "excludes")
	v.list("Extensions", "extensions")
	v.list("Includes", "includes")
	v.flag("Full Path", "fullPath")
	v.number("Total Results", "totalResults", "")
	v.number("Results In Truncated Output", "truncatedTotalResults", "")
	v.code("Command Run", "commandRun")
	v.code("Find Error", "findError")
	all, _ := v.text("rawOutput")
	truncated, _ := v.text("truncatedOutput")
	v.block("Output", all)
	if truncated != all {
		v.block("Truncated Output", truncated)
	}
	v.finish(buf)
}

// renderReadURLContent renders a native READ_URL_CONTENT step: the address
// that was read, where it resolved, and the document the daemon fetched, with
// its summary and the text of each content chunk. Page text is fenced because
// it is not the transcript's own.
func renderReadURLContent(buf *bytes.Buffer, s daemon.Step) {
	v := openStoredView(buf, s.ReadURLContent, "Read URL Content", "URL read")
	if v == nil {
		return
	}
	address, _ := v.text("url")
	resolved, _ := v.text("resolvedUrl")
	if address != "" {
		v.line("URL", webSourceLink("", address))
	}
	if resolved != "" && resolved != address {
		v.line("Resolved URL", webSourceLink("", resolved))
	}
	v.number("Latency", "latencyMs", " ms")
	v.flag("User Rejected", "userRejected")
	v.code("Content Path", "contentPath")

	if doc, ok := v.object("webDocument"); ok {
		docURL, _ := doc.text("url")
		id, _ := doc.text("documentId")
		doc.code("Title", "title")
		if docURL != "" && docURL != address && docURL != resolved {
			doc.line("URL", webSourceLink("", docURL))
		}
		if id != "" && id != docURL && id != address && id != resolved {
			doc.line("ID", inlineCode(id))
		}
		doc.textBlock("Summary", "summary")
		doc.chunks("Content", "chunks")
		if doc.head.Len() > 0 || doc.body.Len() > 0 {
			v.body.WriteString("**Document:**\n")
			v.body.Write(doc.head.Bytes())
			if doc.head.Len() > 0 {
				v.body.WriteString("\n")
			}
			v.body.Write(doc.body.Bytes())
		}
		v.finishObject("webDocument", doc)
	}
	v.finish(buf)
}

// chunks shows the text of each content chunk of a fetched document: a chunk
// that is plain text or a markdown chunk holding only text, with the position
// it names. A chunk of any other shape stays in the closing JSON, in its place
// among empty objects that stand for the chunks shown.
func (v *storedView) chunks(label, key string) {
	items, ok := v.fields[key].([]any)
	if !ok || len(items) == 0 {
		return
	}
	left := make([]any, len(items))
	anyLeft := false
	for i, item := range items {
		text, position, ok := plainChunk(item)
		if !ok {
			left[i] = item
			anyLeft = true
			continue
		}
		left[i] = map[string]any{}
		if text == "" {
			continue
		}
		name := label
		if len(items) > 1 || position != "" {
			name = fmt.Sprintf("%s, chunk %d of %d", label, i+1, len(items))
			if position != "" {
				name += ", position " + position
			}
		}
		v.block(name, text)
	}
	if anyLeft {
		v.fields[key] = left
	} else {
		delete(v.fields, key)
	}
}

// plainChunk reads a chunk that holds only text and, optionally, its position.
func plainChunk(item any) (text, position string, ok bool) {
	m, isMap := item.(map[string]any)
	if !isMap {
		return "", "", false
	}
	for k, val := range m {
		switch k {
		case "text":
			if text, ok = val.(string); !ok {
				return "", "", false
			}
		case "markdownChunk":
			inner, isObject := val.(map[string]any)
			if !isObject || len(inner) != 1 {
				return "", "", false
			}
			if text, ok = inner["text"].(string); !ok {
				return "", "", false
			}
		case "position":
			n, isNumber := val.(json.Number)
			if !isNumber {
				return "", "", false
			}
			position = string(n)
		default:
			return "", "", false
		}
	}
	_, hasText := m["text"]
	_, hasMarkdown := m["markdownChunk"]
	if hasText == hasMarkdown {
		return "", "", false // neither, or both: not one chunk of text
	}
	return text, position, true
}

// renderListResources renders a native LIST_RESOURCES step: the MCP server
// asked and the resources it listed.
func renderListResources(buf *bytes.Buffer, s daemon.Step) {
	v := openStoredView(buf, s.ListResources, "List Resources", "resource listing")
	if v == nil {
		return
	}
	v.code("Server", "serverName")
	if cursor, ok := v.text("cursor"); ok {
		if cursor == "" {
			v.line("Cursor", "*(empty)*")
		} else {
			v.line("Cursor", inlineCode(cursor))
		}
	}
	v.code("Next Cursor", "nextCursor")
	items, isList := v.fields["resources"].([]any)
	_, stored := v.fields["resources"]
	switch {
	case isList && len(items) > 0:
		v.resources(items)
	case (!stored || isList) && s.Error == nil:
		delete(v.fields, "resources")
		v.body.WriteString("**Resources:** *(none stored)*\n\n")
	case isList:
		delete(v.fields, "resources")
	}
	v.finish(buf)
}

// resources lists the resources of a listing, each with the fields it stored.
// A field the list does not show, or an entry that is not an object, stays in
// the closing JSON in its place among empty objects.
func (v *storedView) resources(items []any) {
	v.body.WriteString("**Resources:**\n")
	left := make([]any, len(items))
	anyLeft := false
	for i, item := range items {
		entry, isMap := item.(map[string]any)
		if !isMap {
			fmt.Fprintf(&v.body, "%d. *(not an object; shown below)*\n", i+1)
			left[i] = item
			anyLeft = true
			continue
		}
		r := &storedView{fields: entry}
		name, uri := r.oneLineText("name"), r.oneLineText("uri")
		mime, description := r.oneLineText("mimeType"), r.oneLineText("description")
		first := "*(no name stored)*"
		if name != "" {
			first = inlineCode(name)
		}
		marker := fmt.Sprintf("%d. ", i+1)
		fmt.Fprintf(&v.body, "%s%s\n", marker, first)
		// The bullets belong to the item only when they are indented as far as
		// its text starts, which moves right as the number gains digits.
		indent := strings.Repeat(" ", len(marker))
		if uri != "" {
			fmt.Fprintf(&v.body, "%s- **URI:** %s\n", indent, inlineCode(uri))
		}
		if mime != "" {
			fmt.Fprintf(&v.body, "%s- **Type:** %s\n", indent, inlineCode(mime))
		}
		if description != "" {
			fmt.Fprintf(&v.body, "%s- **Description:** %s\n", indent, inlineCode(description))
		}
		if len(entry) > 0 {
			left[i] = entry
			anyLeft = true
		} else {
			left[i] = map[string]any{}
		}
	}
	v.body.WriteString("\n")
	if anyLeft {
		v.fields["resources"] = left
	} else {
		delete(v.fields, "resources")
	}
}

// renderRPCAction renders a native RPC_ACTION step: the service and method
// called, its arguments and its result as stored, and any error message.
func renderRPCAction(buf *bytes.Buffer, s daemon.Step) {
	v := openStoredView(buf, s.RPCAction, "RPC Action", "RPC action")
	if v == nil {
		return
	}
	v.code("Service", "serviceName")
	v.code("Method", "methodName")
	v.code("Error Message", "errorMessage")
	v.jsonBlock("Arguments", "arguments")
	v.jsonBlock("Result", "result")
	v.finish(buf)
}
