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
