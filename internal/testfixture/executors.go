package testfixture

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// A conversation whose executor records exceed the reader's source budget.
const (
	LargeID           = "11111111-1111-4111-8111-111111111111"
	largeFull         = `{"cascadeId":"` + LargeID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_GENERIC","generic":{"result":{"result":"outer-only result","fullOutputUri":"scratch://output","payload":{"@type":"type.googleapis.com/gemini_coder.Step","type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}}}}]}`
	largePresentation = `{"cascadeId":"` + LargeID + `","metadata":{},"steps":[{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":"echo fixture"}}]}`
)

// LargeShape is a conversation with N executor records of about Size bytes, in
// texts of about Text bytes. Many short texts take the most memory to decode,
// few long ones the least time.
type LargeShape struct{ N, Size, Text int }

// Large is just over the budget, and quick to decode.
var Large = LargeShape{N: 34, Size: 2 << 20, Text: 1 << 20}

// Record is the RPC JSON of record i.
func (l LargeShape) Record(i int) string { return l.record(i, l.Size) }

// Oversized is record i with more JSON than the reader accepts for one.
func (l LargeShape) Oversized(i int) string { return l.record(i, 20<<20) }

func (l LargeShape) record(i, size int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"terminationReason":"EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL","lastStepIdx":%d,"executionId":"run-%d","segmentRecords":[`, i, i)
	text := strings.Repeat("synthetic words ", l.Text/16)
	for n := 0; n < size; n += len(text) {
		if n > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"entry %d %s"}`, n, text)
	}
	b.WriteString("]}")
	return b.String()
}

// Write stores the conversation at path.
func (l LargeShape) Write(t testing.TB, path string) {
	t.Helper()
	db := Source(t, path, []byte(largeFull))
	for i := range l.N {
		m := Message(t, "exa.cortex_pb.ExecutorMetadata", []byte(l.Record(i)))
		Exec(t, db, "INSERT INTO executor_metadata VALUES(?,?)", i, Binary(t, m.ProtoReflect()))
	}
	Exec(t, db, "PRAGMA journal_mode=WAL")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// SetCommand changes the transcript at path: its one command becomes command.
func (l LargeShape) SetCommand(t testing.TB, path, command string) {
	t.Helper()
	m := Message(t, "gemini_coder.Trajectory", []byte(withCommand(largeFull, command))).ProtoReflect()
	db := OpenSource(t, path)
	Exec(t, db, "BEGIN") // a reader sees one transcript or the other
	Exec(t, db, "DELETE FROM steps")
	InsertStep(t, db, 0, m.Get(m.Descriptor().Fields().ByName("steps")).List().Get(0).Message())
	Exec(t, db, "COMMIT")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func withCommand(src, command string) string {
	if command == "" {
		return src
	}
	return strings.Replace(src, "echo fixture", command, 1)
}

// LargeDaemon answers for a LargeShape as agy does: the request for executor
// records has an offset and no page size. Change its fields before Serve or in
// Set, since a reply that the reader gave up on may still be running.
type LargeDaemon struct {
	Total, Page int
	// Command is the transcript's command, if it changed (SetCommand).
	Command string
	// Generators is the RPC JSON of the generator records it serves.
	Generators []string
	// Record is the i-th record it serves; an empty one is left out.
	Record func(i int) string
	// CutPage ends that page, counted from 1, in the middle of its second record.
	CutPage int
	// Drop closes the connection there instead.
	Drop bool
	// Head goes before the list of records in a page, and Tail ends the page
	// instead of a brace.
	Head, Tail string
	// OnPage runs before a page is served.
	OnPage func(offset int)
	// Stall never answers a request for a page after OnPage.
	Stall bool

	mu    sync.Mutex
	pages []int
}

// Daemon serves exactly what Write stores, page records at a time.
func (l LargeShape) Daemon(page int) *LargeDaemon {
	return &LargeDaemon{Total: l.N, Page: page, Record: func(i int) string {
		if i >= l.N {
			return ""
		}
		return l.Record(i)
	}}
}

// Set changes d while it serves.
func (d *LargeDaemon) Set(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
}

// Asked returns the offsets asked for since the last call.
func (d *LargeDaemon) Asked() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	pages := d.pages
	d.pages = nil
	return pages
}

// Serve starts the daemon and returns its URL.
func (d *LargeDaemon) Serve(t testing.TB) string {
	t.Helper()
	srv := httptest.NewServer(d.Handler(t))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Handler serves the same RPCs in memory or over HTTP.
func (d *LargeDaemon) Handler(t testing.TB) http.Handler {
	t.Helper()
	header := Binary(t, Message(t, "gemini_coder.Trajectory", []byte(`{"cascadeId":"`+LargeID+`","metadata":{}}`)).ProtoReflect())
	envelope := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), header)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		var req struct {
			TrajectoryVerbosity    string
			ExecutorMetadataOffset int
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		switch filepath.Base(r.URL.Path) {
		case "GetAllCascadeTrajectories":
			_, _ = io.WriteString(w, `{"trajectorySummaries":{}}`)
		case "LoadTrajectory":
			_, _ = io.WriteString(w, `{}`)
		case "GetCascadeTrajectory":
			if r.Header.Get("Content-Type") == "application/json" {
				_, _ = fmt.Fprintf(w, `{"trajectory":{"cascadeId":%q,"metadata":{}},"numTotalSteps":1,"numTotalGeneratorMetadata":%d,"numTotalExecutorMetadata":%d}`, LargeID, len(d.Generators), d.Total)
				return
			}
			b := envelope[:len(envelope):len(envelope)]
			for i, v := range []int{1, len(d.Generators), d.Total} {
				b = protowire.AppendVarint(protowire.AppendTag(b, protowire.Number(3+i), protowire.VarintType), uint64(v))
			}
			_, _ = w.Write(b)
		case "GetCascadeTrajectorySteps":
			src := largePresentation
			if req.TrajectoryVerbosity != "" {
				src = largeFull
			}
			var full struct{ Steps json.RawMessage }
			_ = json.Unmarshal([]byte(withCommand(src, d.Command)), &full)
			_, _ = fmt.Fprintf(w, `{"steps":%s}`, full.Steps)
		case "GetCascadeTrajectoryGeneratorMetadata":
			_, _ = fmt.Fprintf(w, `{"generatorMetadata":[%s]}`, strings.Join(d.Generators, ","))
		case "GetCascadeTrajectoryExecutorMetadatas":
			d.page(w, req.ExecutorMetadataOffset)
			if d.Stall {
				d.mu.Unlock()
				<-r.Context().Done()
				d.mu.Lock()
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func (d *LargeDaemon) page(w http.ResponseWriter, offset int) {
	if d.OnPage != nil {
		d.OnPage(offset)
	}
	d.pages = append(d.pages, offset)
	if d.Stall {
		return
	}
	_, _ = io.WriteString(w, "{"+d.Head+`"executorMetadata":[`)
	sep := ""
	for i := offset; i < offset+d.Page; i++ {
		record := d.Record(i)
		if record == "" {
			continue
		}
		if d.CutPage == len(d.pages) && i == offset+1 {
			_, _ = io.WriteString(w, sep+record[:len(record)/2])
			if d.Drop {
				panic(http.ErrAbortHandler)
			}
			return
		}
		_, _ = io.WriteString(w, sep+record)
		sep = ","
	}
	_, _ = io.WriteString(w, "]"+cmp.Or(d.Tail, "}"))
}
