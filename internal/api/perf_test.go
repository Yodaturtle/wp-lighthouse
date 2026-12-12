package api_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/config"
)

// perfSeed fills an instance the way a few weeks of use do: sites with their inventory and
// security state, packages in the repository and finished jobs.
func perfSeed(t *testing.T, h *harness, sites, plugins, jobs int) []string {
	t.Helper()
	h.setupAndLogin()
	var ids []string
	for i := 0; i < sites; i++ {
		f := newFakeSite(t)
		f.via = fmt.Sprintf("203.0.113.%d", i+1)
		f.plugins = map[string]string{}
		f.active = map[string]bool{}
		for p := 0; p < plugins; p++ {
			slug := fmt.Sprintf("plugin-%02d", p)
			if p >= plugins-4 {
				slug = fmt.Sprintf("only-%02d-%02d", i, p)
			}
			f.plugins[slug] = fmt.Sprintf("1.%d.%d", p%7, i%3)
			f.active[slug] = p%4 != 0
		}
		id := h.addSite(f, fmt.Sprintf("Seite %02d", i), 1, "stable")
		if status := f.heartbeat(fmt.Sprintf("perf-%d", i), false); status != 200 {
			t.Fatalf("heartbeat of site %d: %d", i, status)
		}
		ids = append(ids, id)
	}
	files := map[string][]byte{}
	for p := 0; p < 12; p++ {
		slug := fmt.Sprintf("plugin-%02d", p)
		files[slug+".zip"] = pluginZip(slug, "2.0.0", "")
	}
	h.upload(files, false)
	for i := 0; i < jobs; i++ {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": ids}, &job)
		h.waitJob(job.ID)
	}
	return ids
}

type perfRow struct {
	path       string
	statements int64
	took       time.Duration
	bytes      int
}

func perfMeasure(h *harness, paths []string, runs int) []perfRow {
	var out []perfRow
	for _, path := range paths {
		var best time.Duration
		var statements int64
		var size int
		for r := 0; r < runs; r++ {
			before := h.app.Store.Statements()
			start := time.Now()
			req, _ := newRequest(h, "GET", path)
			resp, err := h.client.Do(req)
			if err != nil {
				continue
			}
			n := drain(resp)
			took := time.Since(start)
			if r == 0 || took < best {
				best = took
			}
			statements, size = h.app.Store.Statements()-before, n
		}
		out = append(out, perfRow{path, statements, best, size})
	}
	return out
}

// TestPerfReport prints what the read requests of the interface cost on a filled instance.
// It runs only when asked for: LIGHTHOUSE_PERF=1 go test ./internal/api -run TestPerfReport -v
func TestPerfReport(t *testing.T) {
	if os.Getenv("LIGHTHOUSE_PERF") == "" {
		t.Skip("set LIGHTHOUSE_PERF=1 to measure")
	}
	sites, _ := strconv.Atoi(os.Getenv("LIGHTHOUSE_PERF_SITES"))
	if sites == 0 {
		sites = 25
	}
	h := perfHarness(t)
	start := time.Now()
	ids := perfSeed(t, h, sites, 40, 12)
	t.Logf("seeded %d sites in %s", sites, time.Since(start).Round(time.Millisecond))
	rows := perfMeasure(h, perfPaths(ids[0]), 5)
	sort.Slice(rows, func(i, j int) bool { return rows[i].took > rows[j].took })
	for _, r := range rows {
		t.Logf("%8.1f ms  %4d stmts  %8d B  %s", float64(r.took.Microseconds())/1000, r.statements, r.bytes, r.path)
	}
	// LIGHTHOUSE_PERF_TRACE=/api/sites lists the statements of one request, most frequent first.
	if path := os.Getenv("LIGHTHOUSE_PERF_TRACE"); path != "" {
		seen := map[string]int{}
		h.app.Store.Trace(func(q string) {
			if len(q) > 110 {
				q = q[:110]
			}
			seen[strings.Join(strings.Fields(q), " ")]++
		})
		req, _ := newRequest(h, "GET", strings.ReplaceAll(path, "{id}", ids[0]))
		if resp, err := h.client.Do(req); err == nil {
			drain(resp)
		}
		h.app.Store.Trace(nil)
		var lines []string
		for q, n := range seen {
			lines = append(lines, fmt.Sprintf("%4d  %s", n, q))
		}
		sort.Sort(sort.Reverse(sort.StringSlice(lines)))
		for _, l := range lines {
			t.Log(l)
		}
	}
}

func newRequest(h *harness, method, path string) (*http.Request, error) {
	return http.NewRequest(method, h.srv.URL+path, nil)
}

func drain(resp *http.Response) int {
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return len(raw)
}

// perfPaths are the read requests the interface sends while somebody works with it.
func perfPaths(siteID string) []string {
	return []string{
		"/api/session", "/api/dashboard", "/api/sites", "/api/sites/" + siteID, "/api/groups",
		"/api/plugins", "/api/repo/plugins", "/api/repo/plugins/1", "/api/repo/categories",
		"/api/security", "/api/advisories", "/api/security/exceptions", "/api/sites/" + siteID + "/security/exceptions",
		"/api/jobs", "/api/jobs/running", "/api/jobs/live", "/api/jobs/1", "/api/audit", "/api/settings", "/api/system",
		"/api/users", "/api/privacy", "/api/privacy/report", "/api/plugins/plugin-01/history", "/api/sites/" + siteID + "/history",
		"/api/account/security", "/api/account/prefs", "/api/gateways",
	}
}

// perfHarness is an instance behind a proxy, so that every site of a measurement has an
// address of its own and the limits per address do not get in the way.
func perfHarness(t *testing.T) *harness {
	return newHarnessWith(t, func(cfg *config.Config) {
		_, local, _ := net.ParseCIDR("127.0.0.0/8")
		cfg.TrustedProxies = []*net.IPNet{local}
	})
}

// TestReadsDoNotGrowWithSites holds the read requests of the interface to a fixed number of
// statements: a list costs the same with three sites as with nine, and no request more than
// its budget. A statement per row would show here before anybody notices it in use.
func TestReadsDoNotGrowWithSites(t *testing.T) {
	budget := map[string]int64{"/api/privacy": 66}
	count := func(sites int) (map[string]int64, []string) {
		h := perfHarness(t)
		ids := perfSeed(t, h, sites, 6, 3)
		out := map[string]int64{}
		var order []string
		for _, r := range perfMeasure(h, perfPaths(ids[0]), 2) {
			path := strings.ReplaceAll(r.path, ids[0], "{id}")
			out[path] = r.statements
			order = append(order, path)
		}
		return out, order
	}
	few, order := count(3)
	many, _ := count(9)
	for _, path := range order {
		limit := budget[path]
		if limit == 0 {
			limit = 16
		}
		if many[path] != few[path] {
			t.Errorf("%s: %d statements with three sites, %d with nine", path, few[path], many[path])
		}
		if many[path] > limit {
			t.Errorf("%s: %d statements, budget %d", path, many[path], limit)
		}
	}
}

// TestAnswersAreCompressed checks that the script of the interface and JSON go out compressed
// to a browser that accepts it, and the event stream does not.
func TestAnswersAreCompressed(t *testing.T) {
	h := perfHarness(t)
	perfSeed(t, h, 3, 30, 0)
	plain := &http.Client{Jar: h.client.Jar, Transport: &http.Transport{DisableCompression: true}}
	fetch := func(path string) (*http.Response, int) {
		req, _ := http.NewRequest("GET", h.srv.URL+path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := plain.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, drain(resp)
	}
	var whole int
	{
		req, _ := newRequest(h, "GET", "/api/plugins")
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		whole = drain(resp)
	}
	resp, sent := fetch("/api/plugins")
	if resp.Header.Get("Content-Encoding") != "gzip" || sent*3 > whole {
		t.Fatalf("list of plugins: encoding %q, %d of %d bytes", resp.Header.Get("Content-Encoding"), sent, whole)
	}
	if resp, _ := fetch("/api/groups"); resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("a short answer must go out as it is, got %q", resp.Header.Get("Content-Encoding"))
	}
}

// TestPerfWrites prints what the report of a site and a scan cost. Runs only when asked for.
func TestPerfWrites(t *testing.T) {
	if os.Getenv("LIGHTHOUSE_PERF") == "" {
		t.Skip("set LIGHTHOUSE_PERF=1 to measure")
	}
	h := perfHarness(t)
	ids := perfSeed(t, h, 6, 40, 1)
	f := newFakeSite(t)
	f.via = "203.0.113.200"
	f.plugins, f.active = map[string]string{}, map[string]bool{}
	for p := 0; p < 40; p++ {
		f.plugins[fmt.Sprintf("plugin-%02d", p)] = "1.0.0"
	}
	id := h.addSite(f, "Messseite", 1, "stable")
	measure := func(name string, fn func()) {
		seen := map[string]int{}
		h.app.Store.Trace(func(q string) {
			if len(q) > 90 {
				q = q[:90]
			}
			seen[strings.Join(strings.Fields(q), " ")]++
		})
		before, start := h.app.Store.Statements(), time.Now()
		fn()
		t.Logf("== %s: %d statements, %s", name, h.app.Store.Statements()-before, time.Since(start).Round(100*time.Microsecond))
		h.app.Store.Trace(nil)
		var lines []string
		for q, n := range seen {
			if n > 1 {
				lines = append(lines, fmt.Sprintf("%4d  %s", n, q))
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(lines)))
		for _, l := range lines {
			t.Log(l)
		}
	}
	measure("first report (40 plugins)", func() { f.heartbeat("w1", false) })
	measure("unchanged report", func() { f.heartbeat("w2", false) })
	f.plugins["plugin-03"] = "1.0.1"
	measure("report with one change", func() { f.heartbeat("w3", false) })
	measure("scan of one site", func() {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, &job)
		h.waitJob(job.ID)
	})
	measure("scan of seven sites", func() {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": append(ids, id)}, &job)
		h.waitJob(job.ID)
	})
}
