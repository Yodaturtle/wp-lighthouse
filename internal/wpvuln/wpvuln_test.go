package wpvuln

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The shape of a real answer: strings for numbers, null for open bounds, the impact as an
// object or as an empty list, names with HTML entities.
const sample = `{"error":0,"message":null,"data":{"name":"Demo Forms &amp; More","plugin":"demo-forms","link":"https:\/\/wordpress.org\/plugins\/demo-forms\/","latest":"1795016700","closed":0,"closed_reason":null,"closed_date":null,"vulnerability":[
 {"uuid":"aaaa1111","name":"Demo Forms &amp; More [demo-forms] < 2.4.0","description":null,
  "operator":{"min_version":null,"min_operator":null,"max_version":"2.4.0","max_operator":"lt","unfixed":"0","closed":"0"},
  "source":[
   {"id":"CVE-2026-11111","name":"CVE-2026-11111","link":"https:\/\/www.cve.org\/CVERecord?id=CVE-2026-11111","description":"[en] The plugin does not check   who may export entries.","date":"2026-03-02"},
   {"id":"0123abcd","name":"Demo Forms &lt; 2.4.0 - Missing Authorization","link":"https:\/\/advisories.example\/demo-forms-missing-authorization","description":"Longer text of a specialised database.","date":"2026-03-01"}],
  "impact":{"cvss":{"version":"3.1","score":"6.5","severity":"m"},"cvss3":{"version":"3.1","score":"6.5","severity":"medium"},"cvss4":null,"cwe":[{"cwe":"CWE-862"}]}},
 {"uuid":"bbbb2222","name":"Demo Forms &amp; More [demo-forms] 2.0.0 - 2.2.9","description":null,
  "operator":{"min_version":"2.0.0","min_operator":"ge","max_version":"2.2.9","max_operator":"le","unfixed":"0","closed":"0"},
  "source":[{"id":"feed-77","name":"Demo Forms 2.0.0 - 2.2.9 - Stored XSS","link":"https:\/\/advisories.example\/demo-forms-xss","description":null,"date":null}],
  "impact":[]},
 {"uuid":"cccc3333","name":"Demo Forms &amp; More [demo-forms] <= 2.6.1 (unfixed)","description":null,
  "operator":{"min_version":null,"min_operator":null,"max_version":"2.6.1","max_operator":"le","unfixed":"1","closed":"0"},
  "source":[{"id":"CVE-2026-33333","name":"CVE-2026-33333","link":"https:\/\/www.cve.org\/CVERecord?id=CVE-2026-33333","description":"Open issue.","date":"2026-09-10"},{"id":"CVE-2026-33334","name":"CVE-2026-33334","link":"javascript:alert(1)","description":null,"date":"2026-09-11"}],
  "impact":{"cvss":{"score":"9.8","severity":"c"},"cvss3":{"score":9.8,"severity":"critical"}}},
 {"uuid":"","name":"without an id","operator":{"max_version":"9","max_operator":"lt"},"source":[],"impact":[]},
 {"uuid":"dddd4444","name":"without a range","operator":{"min_version":null,"max_version":null,"unfixed":"0"},"source":[],"impact":[]}
]},"updated":1795323494}`

const unknown = `{"error":0,"message":null,"data":{"name":null,"plugin":"nothing-here","link":null,"latest":null,"closed":null,"closed_reason":null,"closed_date":null,"vulnerability":null},"updated":1795323494}`

func TestParse(t *testing.T) {
	p, err := Parse("demo-forms", []byte(sample))
	if err != nil || !p.Known || p.Closed || len(p.Vulns) != 3 {
		t.Fatalf("plugin: %+v, %v", p, err)
	}
	a, b, c := p.Vulns[0], p.Vulns[1], p.Vulns[2]
	if a.ID != "aaaa1111" || a.Title != "Demo Forms < 2.4.0 - Missing Authorization" || a.Max != "2.4.0" || a.MaxInclusive || a.Min != "" || a.Unfixed {
		t.Fatalf("first entry: %+v", a)
	}
	if len(a.CVEs) != 1 || a.CVEs[0] != "CVE-2026-11111" || a.URL != "https://advisories.example/demo-forms-missing-authorization" || a.Summary != "The plugin does not check who may export entries." || a.Severity != "medium" || a.Score != "6.5" {
		t.Fatalf("first entry, references: %+v", a)
	}
	if a.Published == 0 || a.FixedIn() != "2.4.0" {
		t.Fatalf("first entry, date and fix: %+v", a)
	}
	if b.Title != "Demo Forms 2.0.0 - 2.2.9 - Stored XSS" || c.Title != "Demo Forms & More <= 2.6.1 (unfixed)" {
		t.Fatalf("titles: %q, %q", b.Title, c.Title)
	}
	if b.Min != "2.0.0" || !b.MinInclusive || b.Max != "2.2.9" || !b.MaxInclusive || b.Severity != "" || b.FixedIn() != "" || len(b.CVEs) != 0 {
		t.Fatalf("second entry: %+v", b)
	}
	if !c.Unfixed || c.Severity != "critical" || c.Score != "9.8" || len(c.CVEs) != 2 || c.URL != "https://www.cve.org/CVERecord?id=CVE-2026-33333" || c.FixedIn() != "" {
		t.Fatalf("third entry: %+v", c)
	}

	for version, want := range map[string][3]bool{
		"1.9.0": {true, false, true},
		"2.0.0": {true, true, true},
		"2.2.9": {true, true, true},
		"2.3.0": {true, false, true},
		"2.4.0": {false, false, true},
		"2.6.1": {false, false, true},
		"2.6.2": {false, false, false},
		"":      {false, false, false},
	} {
		if got := [3]bool{a.Affects(version), b.Affects(version), c.Affects(version)}; got != want {
			t.Errorf("version %q: %v, want %v", version, got, want)
		}
	}

	if p, err := Parse("nothing-here", []byte(unknown)); err != nil || p.Known || len(p.Vulns) != 0 {
		t.Fatalf("unknown plugin: %+v, %v", p, err)
	}
	if _, err := Parse("x", []byte(`<html>maintenance</html>`)); err == nil {
		t.Fatal("no error for an answer that is not JSON")
	}
	if _, err := Parse("x", []byte(`{"error":1,"message":"Too many requests","data":null}`)); err == nil {
		t.Fatal("no error for a reported error")
	}
}

func TestClientAsksByValidSlugOnly(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.URL.Path == "/plugin/broken/" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(sample))
	}))
	defer srv.Close()
	c := New(srv.URL)
	if p, err := c.Plugin(context.Background(), "demo-forms"); err != nil || len(p.Vulns) != 3 {
		t.Fatalf("plugin: %+v, %v", p, err)
	}
	for _, slug := range []string{"", "../admin", "Demo Forms", "a/b", "demo?x=1", "UPPER"} {
		if p, err := c.Plugin(context.Background(), slug); err != nil || p.Known {
			t.Fatalf("slug %q: %+v, %v", slug, p, err)
		}
	}
	if _, err := c.Plugin(context.Background(), "broken"); err == nil {
		t.Fatal("no error for a failing database")
	}
	if len(asked) != 2 || asked[0] != "/plugin/demo-forms/" {
		t.Fatalf("requests: %v", asked)
	}
}
