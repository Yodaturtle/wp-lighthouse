package wid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestClientReadsListFeedAndAdvisory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/content/public/securityAdvisory":
			w.Write(fixture(t, "list.json"))
		case r.URL.Path == "/content/public/securityAdvisory/rss":
			w.Write(fixture(t, "feed.xml"))
		case strings.HasSuffix(r.URL.Path, "/2026/wid-sec-w-2026-4684.json"):
			w.Write(fixture(t, "csaf-2026-4684.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL)

	items, more, err := c.List(context.Background(), 0, 100)
	if err != nil || more || len(items) != 6 {
		t.Fatalf("list: %v more=%v items=%d", err, more, len(items))
	}
	var php ListItem
	for _, it := range items {
		if it.Name == "WID-SEC-2026-4684" {
			php = it
		}
	}
	if php.Severity != "hoch" || php.Published.Year() != 2026 || !strings.Contains(strings.Join(php.Products, ","), "Open Source PHP") {
		t.Fatalf("list item: %+v", php)
	}

	feed, err := c.Feed(context.Background())
	if err != nil || len(feed) != 3 || feed[0].Severity != "hoch" || feed[0].Status != "UPDATE" || !strings.HasPrefix(feed[0].Title, "PHP:") || feed[0].Published.IsZero() || !namePattern.MatchString(feed[0].Name) {
		t.Fatalf("feed: %v %+v", err, feed)
	}

	adv, err := c.Advisory(context.Background(), "WID-SEC-2026-4684")
	if err != nil || adv.Name != "WID-SEC-2026-4684" || adv.Severity != "hoch" || adv.Summary == "" || len(adv.CVEs) == 0 || adv.Released.IsZero() || !strings.Contains(adv.URL, "WID-SEC-2026-4684") {
		t.Fatalf("advisory: %v %+v", err, adv)
	}
	var fixed []string
	for _, p := range adv.Products {
		if p.Vendor == "Open Source" && p.Name == "PHP" {
			fixed = p.Fixed
		}
	}
	if strings.Join(fixed, " ") != "8.2.36 8.3.37 8.4.28 8.5.13 8.6.0" {
		t.Fatalf("fixed versions: %v (%+v)", fixed, adv.Products)
	}
	if _, err := c.Advisory(context.Background(), "../../etc/passwd"); err == nil {
		t.Fatal("invalid name accepted")
	}
	if _, err := c.Advisory(context.Background(), "WID-SEC-2026-1"); err == nil {
		t.Fatal("missing advisory not reported")
	}
}

func TestParsePluginAdvisory(t *testing.T) {
	adv, err := ParseAdvisory(fixture(t, "csaf-2026-4593.json"))
	if err != nil || len(adv.Products) != 1 || adv.Products[0].Vendor != "WP Royal" || adv.Products[0].Name != "Royal Elementor Addons" || strings.Join(adv.Products[0].Fixed, ",") != "1.7.1071" || strings.Join(adv.Products[0].IDs, ",") != "royal-elementor-addons" {
		t.Fatalf("plugin advisory: %v %+v", err, adv)
	}
	wp, err := ParseAdvisory(fixture(t, "csaf-2026-4667.json"))
	if err != nil || len(wp.Products) != 1 || len(wp.Products[0].Fixed) != 25 || wp.Products[0].Fixed[0] != "4.7.40" || wp.Products[0].Fixed[24] != "7.1.5" {
		t.Fatalf("wordpress advisory: %v %+v", err, wp.Products)
	}
}

func TestJudge(t *testing.T) {
	wp := []string{"6.8.13", "6.9.12", "7.0.9", "7.1.5"}
	for _, c := range []struct {
		version string
		fixed   []string
		verdict string
		fixedIn string
	}{
		{"7.1.4", wp, Affected, "7.1.5"},
		{"7.1.5", wp, Covered, "7.1.5"},
		{"7.1.6", wp, Covered, "7.1.5"},
		{"7.0.9", wp, Covered, "7.0.9"},   // older branch with its own fix
		{"7.0.8", wp, Affected, "7.0.9"},  // not "fixed" only because 7.0.8 < 7.1.5
		{"6.7.3", wp, Affected, "6.8.13"}, // branch without a fix
		{"7.2", wp, Covered, "7.1.5"},     // newer than every fix
		{"7.2.1", wp, Covered, "7.1.5"},
		{"8.3.6", []string{"8.2.36", "8.3.37", "8.4.28"}, Affected, "8.3.37"},
		{"8.3.37-1+deb13u1", []string{"8.2.36", "8.3.37"}, Covered, "8.3.37"},
		{"1.6.5", []string{"1.7.1071"}, Affected, "1.7.1071"},
		{"1.8.0", []string{"1.7.1071"}, Covered, "1.7.1071"},
		{"", wp, "", ""},
		{"7.1.4", nil, "", ""},
		{"unbekannt", wp, "", ""},
	} {
		verdict, fixedIn := Judge(c.version, c.fixed)
		if verdict != c.verdict || fixedIn != c.fixedIn {
			t.Errorf("Judge(%q): got %q %q, want %q %q", c.version, verdict, fixedIn, c.verdict, c.fixedIn)
		}
	}
}

func TestKeywordAndProductMatching(t *testing.T) {
	for text, want := range map[string]bool{"Open Source PHP": true, "PHP: Mehrere Schwachstellen": true, "JetBrains PhpStorm": false, "Open Source phpMyAdmin": false, "Zend ZendPHP": false, "php": true} {
		if MatchKeyword(text, "PHP") != want {
			t.Errorf("keyword PHP in %q: want %v", text, want)
		}
	}
	if MatchKeyword("Open Source WordPress", "") || !MatchKeyword("Open Source WordPress", " wordpress ") {
		t.Error("keyword trimming")
	}
	royal := Product{Name: "Royal Elementor Addons", IDs: []string{"royal-elementor-addons"}}
	for _, c := range []struct {
		product      Product
		slug, plugin string
		want         bool
	}{
		{royal, "royal-elementor-addons", "Irgendein Name", true}, // by slug
		{royal, "x", "Royal Elementor Addons and Templates", true},
		{royal, "x", "Royal Elementor Addons – Templates, Widgets", true},
		{royal, "addons", "Addons", false},
		{Product{Name: "Shop Tool"}, "shop-tool", "Shop Tool", true},
		{Product{Name: "Shop Tool"}, "shop-tool-payments", "Shop Tool Payments", false},
		{Product{Name: "Forms"}, "simple-forms", "Simple Forms", false},
		{Product{Name: "Demo Forms 7"}, "demo-forms-7", "Demo Forms 7", true},
		{Product{Name: "Demo Suite"}, "demo-suite", "Demo Suite", true},
		{Product{Name: "Demo Suite"}, "demo-suite-boost", "Demo Suite Boost", false},
		{Product{Name: "PHP", IDs: []string{"php"}}, "hello", "Hello Demo", false},
		{Product{Name: ""}, "demo-filter", "Demo Filter", false},
	} {
		if SameProduct(c.product, c.slug, c.plugin) != c.want {
			t.Errorf("SameProduct(%q, %q, %q): want %v", c.product.Name, c.slug, c.plugin, c.want)
		}
	}
}
