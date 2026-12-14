package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/pdfdoc"
	"lighthouse/internal/privacyreport"
	"lighthouse/internal/store"
)

func TestPrivacyReportAndExport(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var out struct {
		Report privacyreport.Report `json:"report"`
		View   app.PrivacyView      `json:"view"`
	}
	h.must("GET", "/api/privacy", nil, &out)
	report := out.Report
	if report.Schema != "privacy-report/1" || report.Application != "WP Lighthouse (Test)" || report.Kind != "application" || report.Version != "test" || report.Created == "" ||
		len(report.Categories) != 20 || len(report.Notices["unclassified"]) != 0 || len(out.View.Groups) < 6 || out.View.Categories != 20 {
		t.Fatalf("report: %+v", report)
	}
	text := map[string]string{}
	for _, c := range report.Categories {
		text[c.ID] = c.Title + "|" + c.Retention.Text + "|" + strconv.Itoa(len(c.Transfer))
	}
	if !strings.Contains(text["audit"], "Protokoll|365 Tage") || !strings.Contains(text["jobs"], "180 Tage nach Abschluss") || !strings.HasSuffix(text["mail"], "|0") {
		t.Fatalf("defaults of a new installation: %v", text)
	}

	// The periods come from the settings; a change shows at once.
	for _, bad := range []map[string]any{{"audit_days": 99999}, {"job_days": 4000}, {"audit_days": -5}} {
		if status, _ := h.call("PUT", "/api/settings/retention", bad, nil); status != 400 {
			t.Fatalf("accepted %v: %d", bad, status)
		}
	}
	h.must("PUT", "/api/settings/retention", map[string]any{"audit_days": 30, "job_days": 14}, nil)
	h.must("GET", "/api/privacy", nil, &out)
	for _, c := range out.Report.Categories {
		if c.ID == "audit" && (!strings.Contains(c.Retention.Text, "30 Tage") || *c.Retention.Value != 30) {
			t.Fatalf("the report does not follow the setting: %+v", c.Retention)
		}
	}
	var settings struct {
		Retention struct {
			AuditDays int `json:"audit_days"`
			JobDays   int `json:"job_days"`
		} `json:"retention"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Retention.AuditDays != 30 || settings.Retention.JobDays != 14 {
		t.Fatalf("settings: %+v", settings)
	}

	// The export is a Markdown document with the same content.
	resp, err := h.client.Get(h.srv.URL + "/api/privacy/report.md")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	doc := string(body)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/markdown") ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), `filename="datenschutzbericht-wp-lighthouse-`) ||
		!strings.HasPrefix(doc, "# Datenschutzbericht\n") || !strings.Contains(doc, "- **Anwendung:** WP Lighthouse (Test)") || !strings.Contains(doc, "### Sitzungen") || !strings.Contains(doc, "## Auffälligkeiten") ||
		!strings.Contains(doc, "30 Tage (Einstellung: Einstellungen → Daten → Aufbewahrung).") || strings.Contains(doc, "@privacy.") {
		t.Fatalf("export: %d %v\n%s", resp.StatusCode, resp.Header, doc)
	}

	// The machine-readable form is the same structure.
	resp, err = h.client.Get(h.srv.URL + "/api/privacy/report.json")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if parsed, problems, err := privacyreport.Parse(body); err != nil || len(problems) != 0 || len(parsed.Categories) != 20 || !strings.Contains(resp.Header.Get("Content-Disposition"), ".json") {
		t.Fatalf("json export: %v %v", err, problems)
	}

	// Only administrators see the report and change the periods.
	guest := h.asOIDCUser("guest", auth.Grants{All: auth.LevelManage})
	for _, call := range [][2]string{{"GET", "/api/privacy"}, {"GET", "/api/privacy/report.md"}, {"PUT", "/api/settings/retention"}} {
		if status, _ := guest.call(call[0], call[1], map[string]any{}, nil); status != http.StatusForbidden {
			t.Fatalf("%s %s without administration: %d", call[0], call[1], status)
		}
	}
}

func TestRetentionDeletesWhatIsOlderThanThePeriods(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	siteID := h.addSite(f, "Alpha", 1, "stable")
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{siteID}}, &job)
	h.waitJob(job.ID)
	count := func() (audit, jobs int) {
		_, audit, _ = h.app.Store.AuditEntries("", 1, 0)
		list, _ := h.app.Store.Jobs(100)
		return audit, len(list)
	}
	audit, jobs := count()
	if audit < 3 || jobs != 1 {
		t.Fatalf("before: %d log entries, %d jobs", audit, jobs)
	}

	// Nothing is old enough yet.
	h.app.EnforceRetention()
	if a, j := count(); a != audit || j != jobs {
		t.Fatalf("entries within the periods were deleted: %d/%d", a, j)
	}
	// 200 days later the job is past its 180 days, the log is not past its 365.
	now := time.Now()
	h.app.SetClock(func() time.Time { return now.AddDate(0, 0, 200) })
	h.app.EnforceRetention()
	a, j := count()
	if j != 0 || a != audit+1 {
		t.Fatalf("after 200 days: %d log entries (want %d), %d jobs (want 0)", a, audit+1, j)
	}
	entries, _, _ := h.app.Store.AuditEntries("retention.cleaned", 5, 0)
	if len(entries) != 1 || !strings.Contains(entries[0].Detail, `"jobs":1`) || !strings.Contains(entries[0].Detail, `"entries":0`) {
		t.Fatalf("the clean-up is not in the log: %+v", entries)
	}
	if status, _ := h.call("GET", "/api/sites/"+siteID, nil, nil); status != 200 {
		t.Fatalf("the site of the deleted job: %d", status)
	}
	// After 400 days the log entries of today go as well.
	h.app.SetClock(func() time.Time { return now.AddDate(0, 0, 400) })
	h.app.EnforceRetention()
	if a, _ := count(); a != 1 {
		t.Fatalf("after 400 days %d log entries are left, want only the note of the clean-up", a)
	}
}

func TestPrivacyPDFExports(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	get := func(path string) (int, string, []byte) {
		resp, err := h.client.Get(h.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type") + "|" + resp.Header.Get("Content-Disposition"), body
	}

	// The report of Lighthouse as PDF.
	status, head, body := get("/api/privacy/report.pdf")
	if status != 200 || !strings.HasPrefix(head, "application/pdf|") || !strings.Contains(head, `filename="datenschutzbericht-wp-lighthouse-`) || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("lighthouse pdf: %d %s %.40q", status, head, body)
	}

	// The reports the plugins of a site show in their privacy tab.
	f := newFakeSite(t)
	f.caps = append(f.caps, "settings")
	f.settingsForms = []map[string]any{
		{"slug": "demo-booking", "title": "Demo Booking", "plugin": map[string]any{"name": "Demo Booking", "version": "1.2.0"}, "hash": "h2",
			"tabs":     []any{map[string]any{"key": "general", "label": "Allgemein"}, map[string]any{"key": "privacy", "label": "DSGVO"}},
			"sections": []any{map[string]any{"key": "privacy_bookings", "label": "Buchungen", "tab": "privacy", "description": "Was beim Buchen gespeichert wird."}},
			"fields": []any{
				map[string]any{"key": "title", "label": "Titel", "type": "text", "tab": "general", "section": "", "value": "Buchung"},
				map[string]any{"key": "privacy_bookings_persons", "label": "Betroffene", "type": "info", "tab": "privacy", "section": "privacy_bookings", "value": "Kunden"},
				map[string]any{"key": "privacy_bookings_retention", "label": "Aufbewahrung", "type": "info", "tab": "privacy", "section": "privacy_bookings", "value": "90 Tage"},
				map[string]any{"key": "privacy_markdown", "label": "Bericht (Markdown)", "type": "info", "tab": "privacy", "section": "privacy_bookings", "value": "# Kopie"},
				map[string]any{"key": "privacy_list", "label": "Weitergabe", "type": "rows", "tab": "privacy", "section": "privacy_bookings", "readonly": true,
					"columns": []any{map[string]any{"key": "to", "label": "Empfänger", "type": "text"}}, "value": []any{map[string]any{"to": "Zahlungsdienst"}}},
			}},
		{"slug": "demo-plain", "title": "Demo Plain", "hash": "h3", "tabs": []any{map[string]any{"key": "general", "label": "Allgemein"}}, "fields": []any{}},
		// A tab named like a report that holds settings, as the privacy page of WordPress does, is no report.
		{"slug": "demo-cookies", "title": "Demo Cookies", "hash": "h4", "tabs": []any{map[string]any{"key": "privacy", "label": "Datenschutz"}},
			"fields": []any{
				map[string]any{"key": "banner", "label": "Banner", "type": "bool", "tab": "privacy", "section": "", "value": true},
				map[string]any{"key": "note", "label": "Hinweis", "type": "info", "tab": "privacy", "section": "", "value": "x"},
			}},
	}
	siteID := h.addSite(f, "Alpha Süd", 1, "stable")
	status, head, body = get("/api/sites/" + siteID + "/privacy.pdf")
	if status != 200 || !strings.HasPrefix(head, "application/pdf|") || !strings.Contains(head, `filename="datenschutzbericht-alpha-sued-`) || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("site pdf: %d %s %.80q", status, head, body)
	}
	status, head, _ = get("/api/sites/" + siteID + "/privacy.pdf?slug=demo-booking")
	if status != 200 || !strings.Contains(head, `filename="datenschutzbericht-alpha-sued-demo-booking-`) {
		t.Fatalf("plugin pdf: %d %s", status, head)
	}
	for _, slug := range []string{"demo-plain", "demo-cookies"} {
		if status, _, _ = get("/api/sites/" + siteID + "/privacy.pdf?slug=" + slug); status != http.StatusNotFound {
			t.Fatalf("plugin without report %s: %d", slug, status)
		}
	}

	// The layout reads the privacy tab only and leaves out the Markdown copy.
	doc, err := h.app.SitePrivacyDocument(context.Background(), mustSite(t, h, siteID), "", "test")
	if err != nil {
		t.Fatal(err)
	}
	flat := func(d pdfdoc.Document) string {
		var text []string
		for _, s := range d.Sections {
			text = append(text, s.Title)
			for _, b := range s.Blocks {
				if b.Text != "" {
					text = append(text, b.Text)
				}
				for _, p := range b.Pairs {
					text = append(text, p.Label+"="+p.Value)
				}
				if b.Table != nil && len(b.Table.Rows) > 0 {
					text = append(text, strings.Join(b.Table.Columns, ",")+":"+b.Table.Rows[0][0])
				}
			}
		}
		return strings.Join(text, "|")
	}
	got := flat(doc)
	if !strings.HasPrefix(got, "Übersicht Weitergaben|Keine|Übersicht Auffälligkeiten|Keine|Demo Booking – Alpha Süd|Version=1.2.0|Seite=Alpha Süd|") ||
		!strings.Contains(got, "|Struktur=nicht strukturiert|") || !strings.HasSuffix(got, "|Buchungen|Was beim Buchen gespeichert wird.|Betroffene=Kunden|Aufbewahrung=90 Tage|Weitergabe|Empfänger:Zahlungsdienst") {
		t.Fatalf("layout: %s", got)
	}

	// The privacy area reads the reports as a job and keeps them.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{siteID}}, &job)
	h.waitJob(job.ID)
	var overview struct {
		Application string `json:"application"`
		Sites       []struct {
			ID      string `json:"id"`
			Blocked string `json:"blocked"`
			Fetch   struct {
				OKAt  int64  `json:"ok_at"`
				Error string `json:"error"`
			} `json:"fetch"`
			Reports []struct {
				Slug      string `json:"slug"`
				Title     string `json:"title"`
				Version   string `json:"version"`
				Structure string `json:"structure"`
				Problems  string `json:"problems"`
				ChangedAt int64  `json:"changed_at"`
			} `json:"reports"`
		} `json:"sites"`
	}
	h.must("GET", "/api/privacy/center", nil, &overview)
	if len(overview.Sites) != 1 || overview.Sites[0].Fetch.OKAt == 0 || len(overview.Sites[0].Reports) != 1 || overview.Sites[0].Reports[0].Slug != "demo-booking" || overview.Sites[0].Reports[0].Version != "1.2.0" {
		t.Fatalf("overview: %+v", overview)
	}
	var one app.PrivacyView
	h.must("GET", "/api/privacy/center/report?site="+siteID+"&slug=demo-booking", nil, &one)
	if one.Title != "Demo Booking" || one.Structure != "" || len(one.Sections) != 1 || one.Sections[0].Title != "Buchungen" || len(one.Groups) != 0 {
		t.Fatalf("stored report: %+v", one)
	}
	one = app.PrivacyView{}
	h.must("GET", "/api/privacy/center/report", nil, &one)
	if !strings.HasPrefix(one.Title, "WP Lighthouse") || one.Structure != "privacy-report/1" || len(one.Groups) < 6 || len(one.Head) != 6 || len(one.Notices) == 0 {
		t.Fatalf("own report: %+v", one)
	}
	resp, err := h.client.Post(h.srv.URL+"/api/privacy/center/export.pdf", "application/json",
		strings.NewReader(`{"own":true,"picks":[{"site_id":"`+siteID+`","slug":"demo-booking"},{"site_id":"`+siteID+`","slug":"gone"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pdf, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.HasPrefix(pdf, []byte("%PDF-")) || !strings.Contains(resp.Header.Get("Content-Disposition"), `filename="datenschutzberichte-`) {
		t.Fatalf("center export: %d %.60q", resp.StatusCode, pdf)
	}
	doc, err = h.app.PrivacyExport(false, []app.PrivacyPick{{SiteID: siteID, Slug: "demo-booking"}})
	if err != nil || len(doc.Sections) != 4 || doc.Sections[2].Title != "Demo Booking – Alpha Süd" || doc.Facts[2].Value != "1 Bericht" {
		t.Fatalf("center document: %v %+v", err, doc)
	}

	// A connector that hands out structured reports (0.37) is asked with the command of its own.
	// Structured reports are checked, kept in the structure and merged with the overviews.
	n := newFakeSite(t)
	n.connector, n.themeUpdate = "0.37.0", ""
	n.caps = append(n.caps, "settings")
	n.settingsForms = f.settingsForms[:1]
	n.privacyReports = []map[string]any{
		{"slug": "terminbuchung", "title": "Terminbuchung", "version": "1.4.0", "report": json.RawMessage(samplePrivacy)},
		{"slug": "future", "title": "Future", "version": "2.0", "report": json.RawMessage(`{"schema":"privacy-report/9","categories":[]}`)},
	}
	nID := h.addSite(n, "Neu", 1, "stable")
	h.must("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{nID}}, &job)
	h.waitJob(job.ID)
	if last := n.lastCommand(); last != "settings.privacy" {
		t.Fatalf("a new connector is asked with %q", last)
	}
	h.must("GET", "/api/privacy/center", nil, &overview)
	kinds := map[string]string{}
	var changed int64
	for _, s := range overview.Sites {
		if s.ID != nID {
			continue
		}
		for _, r := range s.Reports {
			kinds[r.Slug] = r.Structure + "|" + r.Version
			if r.Slug == "terminbuchung" {
				changed = r.ChangedAt
			}
			if r.Slug == "future" && r.Problems == "" {
				t.Fatalf("a report of an unknown structure carries no problem: %+v", r)
			}
		}
	}
	if len(kinds) != 3 || kinds["terminbuchung"] != "privacy-report/1|1.4.0" || kinds["future"] != "unknown|2.0" || kinds["demo-booking"] != "|1.2.0" {
		t.Fatalf("reports of a new connector: %v", kinds)
	}
	one = app.PrivacyView{}
	h.must("GET", "/api/privacy/center/report?site="+nID+"&slug=terminbuchung", nil, &one)
	if one.Structure != "privacy-report/1" || len(one.Groups) != 1 || one.Groups[0].Label != "Inhaltsdaten" || one.Groups[0].Categories[0].Title != "Anmeldungen" ||
		len(one.Notices) != 2 || one.Notices[0].Label != "Weitergabe an Dritte" || one.Notices[1].Value != "Anmeldungen" || one.Head[3].Value != "https://www.example.org" {
		t.Fatalf("structured report: %+v", one)
	}
	one = app.PrivacyView{}
	h.must("GET", "/api/privacy/center/report?site="+nID+"&slug=future", nil, &one)
	if one.Structure != "unknown" || !strings.Contains(one.Problems, "unbekannte Struktur") || len(one.Groups) != 0 {
		t.Fatalf("unknown structure: %+v", one)
	}
	doc, err = h.app.PrivacyExport(true, []app.PrivacyPick{{SiteID: nID, Slug: "terminbuchung"}, {SiteID: nID, Slug: "future"}, {SiteID: nID, Slug: "demo-booking"}})
	got = flat(doc)
	if err != nil || doc.Facts[2].Value != "3 Berichte" || !strings.HasPrefix(got, "Übersicht Weitergaben|Empfänger,Art,Ort,Zustand,Anwendung,Kategorie:") ||
		!strings.Contains(got, "|Übersicht Auffälligkeiten|") || !strings.Contains(got, "Daten von Kindern möglich=Anmeldungen (Terminbuchung – Neu)") ||
		!strings.Contains(got, "|Terminbuchung – Neu|Anwendung=Terminbuchung|Art=WordPress-Plugin|") || !strings.Contains(got, "|Inhaltsdaten|Anmeldungen|Kennzeichnungen=Weitergabe an Dritte, Daten von Kindern möglich, Freitext|") ||
		!strings.Contains(got, "Weitergabe=mail.example.org (E-Mail-Versand, EU/EWR): Name, E-Mail-Adresse – Bestätigungsmail") || strings.Contains(got, "Future") {
		t.Fatalf("merged document: %v\n%s", err, got)
	}
	// Reading again without a change keeps the moment of the last change.
	h.must("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{nID}}, &job)
	h.waitJob(job.ID)
	h.must("GET", "/api/privacy/center", nil, &overview)
	for _, s := range overview.Sites {
		for _, r := range s.Reports {
			if s.ID == nID && r.Slug == "terminbuchung" && r.ChangedAt != changed {
				t.Fatalf("an unchanged report counts as changed: %d != %d", r.ChangedAt, changed)
			}
		}
	}

	// A site without the right to its settings is listed with the reason and left out of the job.
	g := newFakeSite(t)
	gID := h.addSite(g, "Beta", 1, "stable")
	h.must("GET", "/api/privacy/center", nil, &overview)
	for _, s := range overview.Sites {
		if s.ID == gID && s.Blocked != "Die Seite gibt Lighthouse das Recht „Einstellungen“ nicht." {
			t.Fatalf("site without settings: %+v", s)
		}
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{gID}}, nil); status != http.StatusBadRequest {
		t.Fatalf("job for a site without settings: %d", status)
	}

	// Without the right to manage the site there is no export.
	guest := h.asOIDCUser("guest", auth.Grants{All: auth.LevelUpdate})
	if status, _ := guest.call("GET", "/api/sites/"+siteID+"/privacy.pdf", nil, nil); status != http.StatusForbidden {
		t.Fatalf("export without rights: %d", status)
	}
	for _, call := range [][2]string{{"GET", "/api/privacy/report.pdf"}, {"GET", "/api/privacy/center"}, {"GET", "/api/privacy/center/report"}, {"POST", "/api/privacy/center/export.pdf"}} {
		if status, _ := guest.call(call[0], call[1], map[string]any{}, nil); status != http.StatusForbidden {
			t.Fatalf("%s %s without administration: %d", call[0], call[1], status)
		}
	}
	if status, _ := guest.call("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{siteID}}, nil); status != http.StatusForbidden {
		t.Fatalf("privacy job without administration: %d", status)
	}
}

func mustSite(t *testing.T, h *harness, id string) store.Site {
	t.Helper()
	site, err := h.app.Store.Site(id)
	if err != nil {
		t.Fatal(err)
	}
	return site
}

// samplePrivacy is a structured report as a plugin hands it out; the connector sets the moment.
const samplePrivacy = `{"schema":"privacy-report/1","application":"Terminbuchung","kind":"wordpress_plugin","version":"1.4.0","installation":"https://www.example.org",
"created":"2026-11-27T19:30:00+01:00","scope":"Daten, die das Plugin selbst speichert.","categories":[
{"id":"bookings","title":"Anmeldungen","type":"content","state":"active","persons":["Teilnehmende"],
 "fields":[{"name":"E-Mail-Adresse","flags":[]},{"name":"Bemerkung","flags":["free_text"]},{"name":"Geburtsjahr","flags":["minors"]}],"purpose":"Terminvergabe.",
 "origin":[{"term":"self","text":""}],"storage":[{"term":"database","text":"Tabelle der Anmeldungen"}],
 "retention":{"kind":"period","value":180,"unit":"days","from":"end","from_text":"","setting":"Einstellungen → Aufbewahrung","text":"180 Tage nach dem Termin."},
 "deletion":{"term":"automatic","text":"Tägliche Bereinigung."},"access":["Veranstalter","Betreiber des Servers"],
 "transfer":[{"recipient":"mail.example.org","kind":"mail_service","data":"Name, E-Mail-Adresse","purpose":"Bestätigungsmail","location":"eu","country":"","state":"active"}],
 "flags":[],"note":""}],"notices":{}}`
