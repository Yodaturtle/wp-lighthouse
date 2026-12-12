package privacyreport

import (
	"encoding/json"
	"strings"
	"testing"
)

const sample = `{"schema":"privacy-report/1","application":"Terminbuchung","kind":"wordpress_plugin","version":"1.4.0","installation":"https://www.example.org",
"created":"2026-11-27T19:30:00+01:00","scope":"Daten des Plugins.","surprise":true,"categories":[
{"id":"bookings","title":"Anmeldungen","type":"content","state":"active","persons":["Teilnehmende"],
 "fields":[{"name":"Bemerkung","flags":["free_text"]},{"name":"Geburtsjahr","flags":["minors","made_up"]}],"purpose":"Terminvergabe.",
 "origin":[{"term":"self","text":""},{"term":"fax","text":""}],"storage":[{"term":"database","text":"Tabelle"}],
 "retention":{"kind":"period","value":180,"unit":"days","from":"end","from_text":"","setting":"Einstellungen","text":"180 Tage nach dem Termin."},
 "deletion":{"term":"automatic","text":"Täglich."},"access":["Veranstalter","Betreiber des Servers"],
 "transfer":[{"recipient":"mail.example.org","kind":"mail_service","data":"Name","purpose":"Bestätigung","location":"operator","country":"","state":"active"},
             {"recipient":"pay.example.com","kind":"payment","data":"Betrag","purpose":"Zahlung","location":"third_country","country":"USA","state":"disabled"}],
 "flags":["forever","third_country"],"note":""},
{"id":"Log Einträge!","title":"Protokoll","type":"diary","state":"off","persons":[],"fields":[],"purpose":"","origin":[],"storage":[],
 "retention":{"kind":"sometimes","value":null,"unit":null,"from":"","from_text":"","setting":"","text":""},"deletion":{"term":"maybe","text":""},
 "access":[],"transfer":[],"flags":[],"note":""}],
"notices":{"forever":["bookings"],"unclassified":["wp_x.col"]}}`

// A report of another application is kept within the structure: its flags and notices are
// worked out from its values, not believed, and what does not fit draws attention.
func TestParseKeepsAForeignReportWithinTheStructure(t *testing.T) {
	r, problems, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	c := r.Categories[0]
	if c.ID != "bookings" || strings.Join(c.Flags, ",") != "minors,free_text" {
		t.Errorf("flags are taken from the report instead of worked out: %v", c.Flags)
	}
	if c.Origin[1].Term != "other" || c.Origin[1].Text != "fax" || len(c.Fields[1].Flags) != 1 {
		t.Errorf("unknown terms: %+v %+v", c.Origin, c.Fields)
	}
	// A transfer that is switched off sets no flag; the active one stays with the operator.
	if len(r.Notices["third_party"]) != 0 || len(r.Notices["third_country"]) != 0 || len(r.Notices["forever"]) != 1 || r.Notices["forever"][0] != "log_eintr_ge_" {
		t.Errorf("notices: %v", r.Notices)
	}
	log := r.Categories[1]
	if log.Type != "technical" || log.State != "active" || log.Retention.Kind != "forever" || log.Deletion.Term != "none" || log.ID != "log_eintr_ge_" {
		t.Errorf("a category outside the lists: %+v", log)
	}
	if len(problems) != 3 || strings.Join(r.Notices["unclassified"], ",") != "wp_x.col" || len(r.Notices) != 8 {
		t.Errorf("problems %v, notices %v", problems, r.Notices)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "surprise") || strings.Contains(string(raw), "made_up") {
		t.Errorf("unknown keys are kept: %s", raw)
	}
	for _, bad := range []string{`{"schema":"privacy-report/2","categories":[]}`, `{"application":"x"}`, `[]`, `{"schema":"privacy-report/1","categories":"x"}`} {
		if _, _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
	long := strings.Replace(sample, "Terminvergabe.", strings.Repeat("ä", 5000), 1)
	if r, _, err := Parse([]byte(long)); err != nil || len([]rune(r.Categories[0].Purpose)) != MaxText+1 {
		t.Errorf("long texts are not cut: %v", err)
	}
	if _, _, err := Parse([]byte(`{"schema":"privacy-report/1","scope":"` + strings.Repeat("x", MaxBytes) + `"}`)); err == nil {
		t.Error("a report over the size limit is accepted")
	}
}

// The flags follow from the values.
func TestFlagsFollowFromTheValues(t *testing.T) {
	c := Category{ID: "a", Type: "logs", State: "disabled", Retention: Retention{Kind: "environment"}, Deletion: Term{Term: "environment"},
		Storage: []Term{{Term: "stdout"}}, Fields: []Field{{Name: "IP", Flags: []string{"identifier"}}, {Name: "Diagnose", Flags: []string{"special"}}},
		Transfer: []Transfer{{Recipient: "api.example.com", Kind: "external_api", Location: "third_country", Country: "USA", State: "active"},
			{Recipient: "Lighthouse", Kind: "own_application", Location: "unknown", State: "active"}}}
	r := Finish(Report{Categories: []Category{{ID: "z", Type: "environment", Retention: Retention{Kind: "forever"}, Deletion: Term{Term: "manual"}}, c}}, "Betreiber", nil)
	if r.Categories[0].ID != "a" || strings.Join(r.Categories[0].Flags, ",") != "environment,third_party,third_country,disabled,special,identifier" {
		t.Errorf("flags or order: %+v", r.Categories)
	}
	if got := r.Categories[0].Access; len(got) != 1 || got[0] != "Betreiber" {
		t.Errorf("the operator is not named for data on the server: %v", got)
	}
	if len(r.Categories[1].Access) != 0 || strings.Join(r.Notices["forever"], ",") != "z" || r.Notices["unclassified"] == nil || r.Schema != Schema {
		t.Errorf("second category: %+v %v", r.Categories[1], r.Notices)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), ":null") && !strings.Contains(string(raw), `"value":null,"unit":null`) {
		t.Errorf("a list is left out: %s", raw)
	}
}
