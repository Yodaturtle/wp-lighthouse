package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"lighthouse/internal/store"
)

func TestValidHSTS(t *testing.T) {
	for v, want := range map[string]bool{
		"max-age=31536000":                                      true,
		"max-age=31536000; includeSubDomains":                   true,
		`max-age="300"`:                                         true,
		"includeSubDomains; max-age=60; preload":                true,
		"max-age=31536000, max-age=31536000; includeSubDomains": true,
		"max-age=0":         false,
		"max-age=":          false,
		"includeSubDomains": false,
		"":                  false,
	} {
		if got := validHSTS(v); got != want {
			t.Errorf("validHSTS(%q) = %v, want %v", v, got, want)
		}
	}
	if !hasToken([]string{"nosniff, nosniff"}, "nosniff") || !hasToken([]string{"", "NoSniff"}, "nosniff") || hasToken([]string{"nosniffing"}, "nosniff") {
		t.Fatal("hasToken")
	}
}

// The headers count where the start page ends up: an http address that leads to https is judged
// by the answer over https, HSTS included; headers set twice still count.
func TestProbeHeadersFollowRedirect(t *testing.T) {
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Add("Strict-Transport-Security", "max-age=31536000")
		h.Add("X-Content-Type-Options", "nosniff, nosniff")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=()")
		w.Write([]byte("ok"))
	}))
	defer tls.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, tls.URL+r.URL.Path, http.StatusMovedPermanently)
	}))
	defer plain.Close()

	a := &App{Probe: tls.Client(), Version: "test"}
	res := a.ProbeSite(context.Background(), store.Site{URL: plain.URL}, nil, ProbeGentle)
	if !res.Reachable || !res.HTTPS || res.Checked != tls.URL+"/" {
		t.Fatalf("probe: %+v", res)
	}
	if len(res.MissingHeaders) != 0 {
		t.Fatalf("missing: %v", res.MissingHeaders)
	}
	if res.HeaderValues["Strict-Transport-Security"] != "max-age=31536000; includeSubDomains, max-age=31536000" {
		t.Fatalf("values: %v", res.HeaderValues)
	}
	states := headerStates(&res, nil)
	if len(states) != 5 || states[2].Value == "" {
		t.Fatalf("states: %+v", states)
	}

	// HSTS switched off with max-age=0 counts as missing.
	off := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=0")
	}))
	defer off.Close()
	a.Probe = off.Client()
	res = a.ProbeSite(context.Background(), store.Site{URL: off.URL}, nil, ProbeGentle)
	if !slices.Contains(res.MissingHeaders, "Strict-Transport-Security") {
		t.Fatalf("max-age=0 not reported: %v", res.MissingHeaders)
	}
}
