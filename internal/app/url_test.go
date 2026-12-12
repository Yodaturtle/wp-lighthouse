package app

import "testing"

func TestParseHTTPURLHosts(t *testing.T) {
	good := []string{"https://www.example.org", "https://example.org:8443/wp", "http://127.0.0.1:8101", "https://[::1]:8443", "https://xn--bcher-kva.example"}
	bad := []string{"https://www.example,org", "https://exa mple.org", "https://example..org", "https://-example.org", "https://example.org:99999", "ftp://example.org", "https://user@example.org"}
	for _, u := range good {
		if _, err := parseHTTPURL(u); err != nil {
			t.Errorf("%s should be valid", u)
		}
	}
	for _, u := range bad {
		if _, err := parseHTTPURL(u); err == nil {
			t.Errorf("%s should be rejected", u)
		}
	}
}
