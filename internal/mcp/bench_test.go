package mcp

import (
	"strings"
	"testing"
)

func BenchmarkRedactText(b *testing.B) {
	line := "2026-01-01 12:00:00 INFO handler.go:42: served /api/items?id=3 in 12ms, status: ok, size=512 bytes (cache hit)\n"
	text := strings.Repeat(line, 1000)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		redactText(text)
	}
}

// BenchmarkPrefilterMiss is the byte filter on a session without the word, the
// usual case in a search.
func BenchmarkPrefilterMiss(b *testing.B) {
	reply := `{"text":{"text":"Ran the tests and they all pass now."}},{"thought":{"summary":[{"text":{"text":"Look at the new row"}}]}},`
	data := []byte(strings.Repeat(reply, 5000))
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if holdsRuns(data, []string{"walrus"}) {
			b.Fatal("passed")
		}
	}
}
