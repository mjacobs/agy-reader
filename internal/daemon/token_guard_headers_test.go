package daemon

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestIdentificationHeaderBudget(t *testing.T) {
	for _, tc := range []struct {
		name            string
		header, padding int
		wantOK          bool
	}{
		{"ordinary listing", 10, 0, true},
		{"large body", 10, 70 << 10, true},
		{"large header", 64 << 10, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			go func() {
				defer server.Close()
				req, err := http.ReadRequest(bufio.NewReader(server))
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, req.Body)
				_ = req.Body.Close()
				body := `{"trajectorySummaries":{}}` + strings.Repeat(" ", tc.padding)
				_, _ = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nX-Test: %s\r\nContent-Length: %d\r\n\r\n%s", strings.Repeat("a", tc.header), len(body), body)
			}()
			err := identifyConn(t.Context(), client, &url.URL{Scheme: "http", Host: "example.test"})
			if (err == nil) != tc.wantOK {
				t.Fatalf("identifyConn returned %v, want success=%v", err, tc.wantOK)
			}
		})
	}
}
