package wporg

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const searchJSON = `{"info":{"page":1,"pages":3,"results":61},"plugins":[
 {"name":"Example &#8211; Tool","slug":"example-tool","version":"2.1","author":"<a href=\"https://example.com\">Example Author</a>","rating":92,"num_ratings":120,"active_installs":50000,
  "short_description":"Does <b>things</b>.","last_updated":"2026-10-01 10:00am GMT","requires":"6.0","tested":"7.1","requires_php":false,
  "icons":{"1x":"https://ps.w.org/example-tool/assets/icon-128x128.png","svg":"https://evil.example/icon.svg"}},
 {"name":"No slug","slug":""}]}`

const infoJSON = `{"name":"Example Tool","slug":"example-tool","version":"2.1","author":"Example","requires_php":"7.4",
 "sections":{"description":"<p>First paragraph.</p><script>alert(1)</script><ul><li>One</li><li>Two</li></ul>"}}`

func TestSearchAndInfo(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Query().Get("action") {
		case "query_plugins":
			if r.URL.Query().Get("request[search]") != "example" {
				t.Errorf("search term not passed: %s", r.URL.RawQuery)
			}
			w.Write([]byte(searchJSON))
		case "plugin_information":
			if r.URL.Query().Get("request[slug]") == "missing" {
				w.Write([]byte(`{"error":"Plugin not found."}`))
				return
			}
			w.Write([]byte(infoJSON))
		}
	}))
	defer srv.Close()
	c := New(srv.URL + "/")

	res, err := c.Search(t.Context(), " example ", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 61 || res.Pages != 3 || len(res.Plugins) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	p := res.Plugins[0]
	if p.Name != "Example – Tool" || p.Author != "Example Author" || p.Summary != "Does things." || p.ActiveInstalls != 50000 || p.RequiresPHP != "" {
		t.Fatalf("fields not cleaned: %+v", p)
	}
	if p.Icon != "https://ps.w.org/example-tool/assets/icon-128x128.png" {
		t.Fatalf("icon from a foreign host must be ignored, got %q", p.Icon)
	}
	if _, err := c.Search(t.Context(), "example", 1); err != nil || hits != 1 {
		t.Fatalf("second identical search must come from the cache (hits=%d)", hits)
	}

	info, err := c.Info(t.Context(), "example-tool")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(info.Description, "<") || !strings.Contains(info.Description, "First paragraph.") || !strings.Contains(info.Description, "One\nTwo") {
		t.Fatalf("description must be plain text: %q", info.Description)
	}
	if _, err := c.Info(t.Context(), "missing"); err != ErrNotFound {
		t.Fatalf("unknown plugin: %v", err)
	}
	if _, err := c.Info(t.Context(), "../etc/passwd"); err != ErrNotFound {
		t.Fatalf("invalid slug must be rejected without a request: %v", err)
	}
}

// The theme directory lies next to the plugin directory and names the author as an object.
func TestSearchThemes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/themes/info/") || r.URL.Query().Get("action") != "query_themes" || r.URL.Query().Get("request[search]") != "light" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		w.Write([]byte(`{"info":{"page":1,"pages":1,"results":3},"themes":[
 {"name":"Light <b>Theme</b>","slug":"light-theme","version":"1.4","author":{"user_nicename":"example","display_name":"Example Author"},"active_installs":2000},
 {"name":"By name","slug":"by-name","version":"2.0","author":"Somebody"},
 {"name":"Bad slug","slug":"../up","version":"1.0"}]}`))
	}))
	defer srv.Close()
	c := New(srv.URL + "/plugins/info/1.2/")
	themes, err := c.SearchThemes(t.Context(), " light ")
	if err != nil || len(themes) != 2 {
		t.Fatalf("themes: %+v %v", themes, err)
	}
	if th := themes[0]; th.Slug != "light-theme" || th.Name != "Light Theme" || th.Version != "1.4" || th.Author != "Example Author" || th.ActiveInstalls != 2000 || themes[1].Author != "Somebody" {
		t.Fatalf("theme: %+v", themes)
	}
}
