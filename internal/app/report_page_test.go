package app

import "testing"

// The page a plugin names for itself comes from the site: only a plain web address is kept.
func TestPluginPage(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.org/plugin":      "https://example.org/plugin",
		" http://example.org ":            "http://example.org",
		"javascript:alert(1)":             "",
		"data:text/html,<script>":         "",
		"//example.org/x":                 "",
		"https://user:pw@example.org/":    "",
		"ftp://example.org/x":             "",
		"":                                "",
		"https://":                        "",
		"https://example.org/" + longPath: "",
	} {
		if got := pluginPage(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

var longPath = func() string {
	b := make([]byte, 400)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}()
