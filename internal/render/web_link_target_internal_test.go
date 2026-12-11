package render

import "testing"

// webLinkTarget keeps the brackets that delimit an IP literal host, percent-encodes
// every bracket after the authority, and refuses any other bracket in the
// authority whatever the Go version's URL parser makes of it (agy-reader#2nt5).
func TestWebLinkTarget(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string // "" means the address is not made a link
	}{
		{"hostname", "https://example.org/guide", "https://example.org/guide"},
		{"hostname with port", "https://example.org:8443/guide", "https://example.org:8443/guide"},
		{"hostname without path", "http://example.org", "http://example.org"},
		{"IPv4", "http://192.0.2.1/guide", "http://192.0.2.1/guide"},
		{"IPv4 with port", "http://192.0.2.1:8080/guide", "http://192.0.2.1:8080/guide"},
		{"IPv6", "http://[::1]/guide", "http://[::1]/guide"},
		{"IPv6 with port", "http://[::1]:8080/guide", "http://[::1]:8080/guide"},
		{"IPv6 without path", "http://[2001:db8::1]", "http://[2001:db8::1]"},
		{"IPv6 with port, no path", "https://[2001:db8::1]:8443", "https://[2001:db8::1]:8443"},
		{"IPv6 with query only", "http://[::1]?q=1", "http://[::1]?q=1"},
		{"IPv6 with zone", "http://[fe80::1%25eth0]:8080/guide", "http://[fe80::1%25eth0]:8080/guide"},
		{"IPv6 with user information", "http://user:pw@[::1]:8080/guide", "http://user:pw@[::1]:8080/guide"},
		{"upper case scheme", "HTTP://[::1]:8080/guide", "HTTP://[::1]:8080/guide"},
		{"brackets in the path are encoded", "http://example.org/a[1]/b", "http://example.org/a%5B1%5D/b"},
		{"IPv6 host keeps brackets, path brackets are encoded", "http://[::1]:8080/a[1]?x=[2]#[3]", "http://[::1]:8080/a%5B1%5D?x=%5B2%5D#%5B3%5D"},
		{"parentheses in the path are encoded", "https://example.org/a_(b)", "https://example.org/a_%28b%29"},
		{"parentheses in the authority are encoded", "http://u(1):p@[::1]:8080/x", "http://u%281%29:p@[::1]:8080/x"},
		{"angle brackets in the path are encoded", "https://example.org/<a>", "https://example.org/%3Ca%3E"},
		{"other scheme", "javascript:alert(1)", ""},
		{"ftp", "ftp://[::1]/guide", ""},
		{"no host", "http:///guide", ""},
		{"relative", "/guide", ""},
		{"space", "http://[::1]/has space", ""},
		{"character reference", "http://[::1]/?a=1&copy;=2", ""},
		{"unclosed bracket", "http://[::1/guide", ""},
		{"bracket in a hostname", "http://exa[mple.org/guide", ""},
		{"closing bracket in a hostname", "http://exa]mple.org/guide", ""},
		{"text before an IP literal", "http://x[::1]/guide", ""},
		{"bracket after an IP literal", "http://[::1][::2]/guide", ""},
		{"bracket in the port", "http://[::1]:80[0]/guide", ""},
		{"port that is not digits", "http://[::1]:80a/guide", ""},
		{"empty IP literal", "http://[]/guide", ""},
		{"brackets in the user information of an IP literal host", "http://u[1]@[::1]/guide", ""},
		{"text after the closing bracket", "http://[::1]x/guide", ""},
		{"bracket in the user information", "http://us[er@example.org/", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := webLinkTarget(tc.raw)
			if ok != (tc.want != "") || got != tc.want {
				t.Errorf("webLinkTarget(%q) = %q, %v; want %q", tc.raw, got, ok, tc.want)
			}
		})
	}
}

// A search source whose address is an IPv6 literal is linked with the address
// intact, and its ID is left out only because it says nothing more.
func TestWebSourceLinkKeepsIPv6Literal(t *testing.T) {
	got := webSourceLink("Guide", "http://[::1]:8080/guide")
	if want := `[Guide](http://[::1]:8080/guide)`; got != want {
		t.Errorf("webSourceLink = %q, want %q", got, want)
	}
}
