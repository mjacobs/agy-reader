package testfixture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// ReplayEntry configures the synthetic Connect-RPC responses for one cascade.
type ReplayEntry struct {
	CascadeID             string
	FullJSON              []byte
	DefaultJSON           []byte
	TranscriptBytes       []byte
	TranscriptContentType string
	StaleFullJSON         []byte
	StaleDefaultJSON      []byte
	StatusCode            int
}

// ReplayDaemon serves deterministic Connect-RPC trajectory responses over
// httptest.Server for validation, sync, watch, and audit-sweep tests.
type ReplayDaemon struct {
	Server    *httptest.Server
	BaseURL   string
	CSRFToken string

	mu         sync.Mutex
	entries    map[string]ReplayEntry
	serveStale map[string]bool
	statusByID map[string]int
	listStatus int
	counts     map[string]int
	customHook func(w http.ResponseWriter, r *http.Request, method, cascadeID string) bool
}

// NewReplayDaemon starts an httptest Connect-RPC replay daemon seeded with entries.
func NewReplayDaemon(t testing.TB, entries ...ReplayEntry) *ReplayDaemon {
	t.Helper()
	d := &ReplayDaemon{
		entries:    make(map[string]ReplayEntry, len(entries)),
		serveStale: make(map[string]bool),
		statusByID: make(map[string]int),
		counts:     make(map[string]int),
	}
	for _, e := range entries {
		d.entries[e.CascadeID] = e
	}
	d.Server = httptest.NewServer(http.HandlerFunc(d.handle))
	d.BaseURL = d.Server.URL
	t.Cleanup(d.Server.Close)
	return d
}

// SetEntry replaces or adds a replay entry at runtime.
func (d *ReplayDaemon) SetEntry(e ReplayEntry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries[e.CascadeID] = e
}

// SetStale toggles serving StaleFullJSON/StaleDefaultJSON for cascadeID.
func (d *ReplayDaemon) SetStale(cascadeID string, stale bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.serveStale[cascadeID] = stale
}

// SetStatus overrides the HTTP status code returned for cascadeID (0 clears).
func (d *ReplayDaemon) SetStatus(cascadeID string, code int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if code == 0 {
		delete(d.statusByID, cascadeID)
		return
	}
	d.statusByID[cascadeID] = code
}

// SetListStatus overrides the HTTP status code returned for GetAllCascadeTrajectories.
func (d *ReplayDaemon) SetListStatus(code int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listStatus = code
}

// SetHook installs an optional handler run before default dispatch. Return true
// if the hook already wrote the response.
func (d *ReplayDaemon) SetHook(fn func(w http.ResponseWriter, r *http.Request, method, cascadeID string) bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.customHook = fn
}

// Count returns how many requests were handled for the given key (e.g.
// "LoadTrajectory", "GetCascadeTrajectory", "GetCascadeTrajectory:full",
// "GetCascadeTrajectory:default", "GetAllCascadeTrajectories", or "id:<id>").
func (d *ReplayDaemon) Count(key string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.counts[key]
}

// ResetCounts clears all recorded request counters.
func (d *ReplayDaemon) ResetCounts() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.counts)
}

func (d *ReplayDaemon) handle(w http.ResponseWriter, r *http.Request) {
	const prefix = "/exa.language_server_pb.LanguageServerService/"
	method := strings.TrimPrefix(r.URL.Path, prefix)
	if method == r.URL.Path {
		http.NotFound(w, r)
		return
	}

	d.mu.Lock()
	token := d.CSRFToken
	listStatus := d.listStatus
	hook := d.customHook
	d.counts[method]++
	d.mu.Unlock()

	if token != "" && r.Header.Get("x-codeium-csrf-token") != token {
		http.Error(w, "invalid csrf token", http.StatusUnauthorized)
		return
	}

	if method == "GetAllCascadeTrajectories" {
		if hook != nil && hook(w, r, method, "") {
			return
		}
		if listStatus != 0 {
			http.Error(w, "listing error", listStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		return
	}

	if r.Header.Get("Content-Type") == "application/proto" && method == "GetCascadeTrajectory" {
		d.handleProtoTranscript(w, r, hook)
		return
	}

	var req struct {
		CascadeID          string `json:"cascadeId"`
		Verbosity          string `json:"trajectoryVerbosity"`
		DisableRehydration bool   `json:"disableRehydration"`
		StepOffset         int    `json:"stepOffset"`
		GeneratorOffset    int    `json:"generatorMetadataOffset"`
		ExecutorOffset     int    `json:"executorMetadataOffset"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json request", http.StatusBadRequest)
		return
	}

	d.mu.Lock()
	d.counts["id:"+req.CascadeID]++
	entry, ok := d.entries[req.CascadeID]
	stale := d.serveStale[req.CascadeID]
	status := d.statusByID[req.CascadeID]
	d.mu.Unlock()

	if status == 0 && ok {
		status = entry.StatusCode
	}
	if hook != nil && hook(w, r, method, req.CascadeID) {
		return
	}
	if status != 0 {
		http.Error(w, "injected status error", status)
		return
	}
	if !ok {
		http.Error(w, "unknown conversation", http.StatusNotFound)
		return
	}

	switch method {
	case "LoadTrajectory":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	case "GetCascadeTrajectory":
		isFull := req.Verbosity == "CLIENT_TRAJECTORY_VERBOSITY_FULL" || req.DisableRehydration
		d.mu.Lock()
		if isFull {
			d.counts["GetCascadeTrajectory:full"]++
		} else {
			d.counts["GetCascadeTrajectory:default"]++
		}
		d.mu.Unlock()
		payload := entry.DefaultJSON
		if isFull {
			payload = entry.FullJSON
			if stale && len(entry.StaleFullJSON) > 0 {
				payload = entry.StaleFullJSON
			} else if len(payload) == 0 {
				payload = entry.DefaultJSON
			}
		} else if stale && len(entry.StaleDefaultJSON) > 0 {
			payload = entry.StaleDefaultJSON
		}
		if len(payload) == 0 {
			http.Error(w, "missing replay payload", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trajectory":`))
		_, _ = w.Write(payload)
		_, _ = w.Write([]byte(`}`))
	case "GetCascadeTrajectorySteps":
		d.handlePagedList(w, entry, req.Verbosity == "CLIENT_TRAJECTORY_VERBOSITY_FULL" || req.DisableRehydration, stale, "steps", req.StepOffset)
	case "GetCascadeTrajectoryGeneratorMetadata":
		d.handlePagedList(w, entry, true, stale, "generatorMetadata", req.GeneratorOffset)
	case "GetCascadeTrajectoryExecutorMetadatas":
		d.handlePagedList(w, entry, true, stale, "executorMetadata", req.ExecutorOffset)
	default:
		http.NotFound(w, r)
	}
}

func (d *ReplayDaemon) handleProtoTranscript(w http.ResponseWriter, r *http.Request, hook func(w http.ResponseWriter, r *http.Request, method, cascadeID string) bool) {
	var body []byte
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			body = append(body, buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	id := protoField1String(body)
	d.mu.Lock()
	d.counts["id:"+id]++
	d.counts["GetCascadeTrajectory:proto"]++
	entry, ok := d.entries[id]
	status := d.statusByID[id]
	d.mu.Unlock()

	if status == 0 && ok {
		status = entry.StatusCode
	}
	if hook != nil && hook(w, r, "GetCascadeTrajectory", id) {
		return
	}
	if status != 0 {
		http.Error(w, "injected status error", status)
		return
	}
	if !ok || len(entry.TranscriptBytes) == 0 {
		http.Error(w, "no transcript bytes", http.StatusNotFound)
		return
	}
	ct := entry.TranscriptContentType
	if ct == "" {
		ct = "application/proto"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(entry.TranscriptBytes)
}

func (d *ReplayDaemon) handlePagedList(w http.ResponseWriter, entry ReplayEntry, isFull, stale bool, field string, offset int) {
	src := entry.DefaultJSON
	if isFull {
		src = entry.FullJSON
		if stale && len(entry.StaleFullJSON) > 0 {
			src = entry.StaleFullJSON
		}
	} else if stale && len(entry.StaleDefaultJSON) > 0 {
		src = entry.StaleDefaultJSON
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(src, &obj); err != nil {
		http.Error(w, "invalid entry json", http.StatusInternalServerError)
		return
	}
	srcKey := field
	if field == "executorMetadata" {
		srcKey = "executorMetadatas"
	}
	var rows []json.RawMessage
	if raw, ok := obj[srcKey]; ok {
		_ = json.Unmarshal(raw, &rows)
	}
	if offset < 0 || offset > len(rows) {
		http.Error(w, "offset out of range", http.StatusBadRequest)
		return
	}
	slice := rows[offset:]
	if slice == nil {
		slice = []json.RawMessage{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{field: slice})
}

func protoField1String(data []byte) string {
	if len(data) < 2 || data[0] != 0x0a {
		return ""
	}
	var n uint64
	var shift uint
	i := 1
	for i < len(data) {
		b := data[i]
		i++
		n |= uint64(b&0x7f) << shift
		if b < 0x80 {
			break
		}
		shift += 7
	}
	if uint64(len(data)-i) < n {
		return ""
	}
	return string(data[i : i+int(n)])
}
