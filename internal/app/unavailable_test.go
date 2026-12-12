package app

import (
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/lang"
)

// An answer that did not come from the connector is named by its status and the kind of
// server; maintenance mode of WordPress is recognised by Retry-After. The text of the answer
// is never used.
func TestUnsignedAnswer(t *testing.T) {
	answer := func(status int, header map[string]string) *CommandError {
		resp := &http.Response{StatusCode: status, Header: http.Header{}}
		for k, v := range header {
			resp.Header.Set(k, v)
		}
		return unsignedAnswer(resp)
	}
	cases := []struct {
		status int
		header map[string]string
		code   string
		want   string
	}{
		{503, map[string]string{"Retry-After": "600"}, "UNAVAILABLE", "Wartungsmodus"},
		{503, map[string]string{"Server": "nginx/1.27"}, "UNAVAILABLE", "HTTP 503, nginx"},
		{504, map[string]string{"Server": "<script>evil</script>"}, "UNAVAILABLE", "(HTTP 504)"},
		{502, nil, "UNAVAILABLE", "nicht der Connector"},
		{404, map[string]string{"Server": "Apache"}, "NO_SIGNATURE", "HTTP 404"},
	}
	for _, c := range cases {
		err := answer(c.status, c.header)
		text := lang.Render(err.Message)
		if err.Code != c.code || !strings.Contains(text, c.want) || strings.Contains(text, "evil") {
			t.Errorf("%d %v: %s %s", c.status, c.header, err.Code, text)
		}
	}
}
