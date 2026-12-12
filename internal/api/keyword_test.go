package api_test

import (
	"context"
	"strings"
	"testing"

	"lighthouse/internal/lang"
)

// A site with a keyword counts as disturbed when its front page answers without the word.
func TestReachabilityKeyword(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.frontBody = "<html><body><h1>WILLKOMMEN auf der Seite</h1></body></html>"
	id := h.addSite(f, "Alpha", 1, "stable")
	ctx := context.Background()

	var saved map[string]any
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_keyword": "  Willkommen  "}, &saved)
	if got := h.site(id).ProbeKeyword; got != "Willkommen" {
		t.Fatalf("keyword not stored trimmed: %q", got)
	}
	if s := h.app.CheckReachability(ctx, h.site(id)); s.HTTPState != "up" || s.HTTPError != "" {
		t.Fatalf("the word is on the page, in other case: %+v", s.HTTPError)
	}
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_keyword": "Programm"}, &saved)
	s := h.app.CheckReachability(ctx, h.site(id))
	if s.HTTPStatus != 200 || lang.Render(s.HTTPError) != "Stichwort „Programm“ fehlt auf der Seite" || s.HTTPState != "up" {
		t.Fatalf("first check without the word: %+v", s)
	}
	if s = h.app.CheckReachability(ctx, h.site(id)); s.HTTPState != "down" {
		t.Fatalf("second check without the word is an outage: %+v", s)
	}
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_keyword": ""}, &saved)
	if s = h.app.CheckReachability(ctx, h.site(id)); s.HTTPState != "up" || s.HTTPError != "" {
		t.Fatalf("without a keyword the page is fine again: %+v", s)
	}
	if status, code := h.call("PATCH", "/api/sites/"+id, map[string]any{"probe_keyword": strings.Repeat("x", 101)}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("too long a keyword: %d %s", status, code)
	}
	if status, _ := h.call("PATCH", "/api/sites/"+id, map[string]any{"probe_keyword": "a\nb"}, nil); status != 400 {
		t.Fatalf("a keyword of two lines: %d", status)
	}
}
