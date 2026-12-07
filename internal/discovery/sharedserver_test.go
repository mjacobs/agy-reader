package discovery

import "testing"

func TestSameNumericEndpoint(t *testing.T) {
	for _, tc := range []struct {
		pinned, base string
		want         bool
	}{
		{"http://127.0.0.1:46391", "http://127.0.0.1:46391", true},
		{"http://127.0.0.1:46391/", "http://127.0.0.1:46391", true},
		{"http://127.0.0.1:046391", "http://127.0.0.1:46391", true},
		{"http://[0:0:0:0:0:0:0:1]:46391", "http://[::1]:46391", true},
		{"http://localhost:46391", "http://127.0.0.1:46391", false},
		{"http://[localhost]:46391", "http://127.0.0.1:46391", false},
		{"http://[::1]:46391", "http://127.0.0.1:46391", false},
		{"http://127.0.0.1:33057", "http://127.0.0.1:46391", false},
		{"https://127.0.0.1:46391", "http://127.0.0.1:46391", false},
		{"http://127.0.0.1:46391/other", "http://127.0.0.1:46391", false},
		{"http://user@127.0.0.1:46391", "http://127.0.0.1:46391", false},
		{"http://10.0.0.1:46391", "http://10.0.0.1:46391", false},
	} {
		if got := SameNumericEndpoint(tc.pinned, tc.base); got != tc.want {
			t.Errorf("SameNumericEndpoint(%q, %q) = %v", tc.pinned, tc.base, got)
		}
	}
}
