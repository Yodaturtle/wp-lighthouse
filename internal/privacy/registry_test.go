package privacy_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/privacy"
	rp "lighthouse/internal/privacyreport"
	"lighthouse/internal/store"
)

// Every column of the database is classified in the register, and the register names no
// column the database does not have. A new column fails this test until it is decided which
// category of the privacy report it belongs to, or that it says nothing about a person.
func TestEveryDatabaseColumnIsClassified(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	schema, err := st.Schema()
	if err != nil {
		t.Fatal(err)
	}
	if len(schema) < 30 || len(schema["users"]) < 10 {
		t.Fatalf("the schema was not read: %d tables", len(schema))
	}
	missing, stale := privacy.Unclassified(schema)
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("columns without a classification in internal/privacy/columns.go:\n  %s", strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("classified columns the database does not have:\n  %s", strings.Join(stale, "\n  "))
	}
	// The other direction: a column the register does not know shows up.
	schema["users"] = append(schema["users"], "shoe_size")
	schema["new_table"] = []string{"id"}
	missing, _ = privacy.Unclassified(schema)
	sort.Strings(missing)
	if strings.Join(missing, ",") != "new_table.id,users.shoe_size" {
		t.Fatalf("unknown columns are not reported: %v", missing)
	}
}

var states = []privacy.Values{
	{AuditDays: 365, JobDays: 180, HistoryDays: 730, MailLogDays: 90, SessionHours: 12, IdleHours: 2, MailMode: "off"},
	{AuditDays: 30, JobDays: 14, MailLogDays: 7, SessionHours: 12, IdleHours: 2, MailMode: "simulation", MailTarget: "mail.example.com", LoginLog: true, Advisories: true},
	{AuditDays: 30, JobDays: 14, MailLogDays: 7, SessionHours: 12, IdleHours: 2, MailMode: "live", MailTarget: "mail.example.com",
		SignIn: true, Issuer: "id.example.com", Directory: true, Coupled: true, PluginVulns: true, OrphanDays: 45},
	{SessionHours: 12, IdleHours: 2, MailMode: "live", MailMicrosoft: true},
}

func build(v privacy.Values, schema map[string][]string) rp.Report {
	return privacy.Build("Lighthouse Test", "9.9.9", "https://lighthouse.example.com", time.Unix(1795000000, 0).UTC(), v, schema)
}

// The report keeps the structure "privacy-report/1" in every state of the settings: a complete
// header, all fifteen attributes with terms of the fixed lists, every text from the language
// pack, and every category a database column points to.
func TestReportKeepsTheStructureInEveryState(t *testing.T) {
	for i, v := range states {
		r := build(v, nil)
		if r.Schema != "privacy-report/1" || r.Application == "" || r.Kind != "application" || r.Version != "9.9.9" || r.Installation == "" || r.Scope == "" {
			t.Fatalf("state %d: header incomplete: %+v", i, r)
		}
		if _, err := time.Parse(time.RFC3339, r.Created); err != nil {
			t.Errorf("state %d: created is no ISO 8601 time: %q", i, r.Created)
		}
		raw, _ := json.Marshal(r)
		// Reading the own report like a foreign one changes nothing: it is within the structure.
		parsed, problems, err := rp.Parse(raw)
		again, _ := json.Marshal(parsed)
		if err != nil || len(problems) > 0 || string(again) != string(raw) {
			t.Errorf("state %d: the report does not keep its own structure: %v %v", i, err, problems)
		}
		if strings.Contains(string(raw), "privacy.") || strings.Contains(string(raw), "null,") && !strings.Contains(string(raw), `"value":null`) {
			t.Errorf("state %d: a text is missing in the language pack or a key is left out:\n%s", i, raw)
		}
		ids, lastType := map[string]bool{}, 0
		for _, c := range r.Categories {
			if ids[c.ID] {
				t.Errorf("state %d: category %s twice", i, c.ID)
			}
			ids[c.ID] = true
			at := indexOf(rp.Types, c.Type)
			if at < lastType {
				t.Errorf("state %d: %s is not sorted by type", i, c.ID)
			}
			lastType = at
			if c.Title == "" || c.Purpose == "" || len(c.Persons) == 0 || len(c.Fields) == 0 || len(c.Origin) == 0 || len(c.Storage) == 0 || c.Retention.Text == "" || len(c.Access) == 0 {
				t.Errorf("state %d: %s leaves an attribute empty: %+v", i, c.ID, c)
			}
			for _, text := range append([]string{c.Title, c.Purpose, c.Retention.Text, c.Deletion.Text, c.Note}, c.Persons...) {
				if strings.ContainsAny(text, "{}[]") {
					t.Errorf("state %d: %s has open placeholders: %q", i, c.ID, text)
				}
			}
			for _, f := range c.Fields {
				if f.Name == "" || strings.ContainsAny(f.Name, "[]{}") {
					t.Errorf("state %d: %s: field %q", i, c.ID, f.Name)
				}
				for _, flag := range f.Flags {
					if indexOf(rp.FieldFlags, flag) == len(rp.FieldFlags) || indexOf(c.Flags, flag) == len(c.Flags) {
						t.Errorf("state %d: %s: flag %q of field %q is unknown or missing at the category", i, c.ID, flag, f.Name)
					}
				}
			}
			// Data on a server name the operator last.
			for _, st := range c.Storage {
				if (st.Term == "database" || st.Term == "files" || st.Term == "log_file" || st.Term == "stdout") && c.Access[len(c.Access)-1] != "Betreiber des Servers" {
					t.Errorf("state %d: %s is kept on the server, but the operator is not named last: %v", i, c.ID, c.Access)
				}
			}
			if c.Retention.Kind == "period" && (c.Retention.Value == nil || *c.Retention.Value <= 0 || c.Retention.Unit == nil) {
				t.Errorf("state %d: %s: a period without value: %+v", i, c.ID, c.Retention)
			}
		}
		for _, id := range privacy.ColumnCategories() {
			if !ids[id] {
				t.Errorf("state %d: columns point to the category %q, which the report does not have", i, id)
			}
		}
		if len(r.Notices) != 8 {
			t.Errorf("state %d: notices: %v", i, r.Notices)
		}
	}
	// Every label of the structure exists in the language pack.
	keys := []string{"title", "notices", "none", "disabled", "country", "operator"}
	for group, terms := range map[string][]string{"kind": rp.Kinds, "type": rp.Types, "origin": rp.Origins, "storage": rp.Storages, "deletion": rp.Deletions,
		"transfer": rp.TransferKinds, "location": rp.Locations, "state": rp.States, "flag": rp.Flags,
		"head":   {"application", "kind", "version", "installation", "created", "scope", "schema"},
		"attr":   {"flags", "persons", "fields", "purpose", "origin", "storage", "retention", "deletion", "access", "transfer", "note"},
		"merged": {"recipient", "kind", "location", "state", "application", "category", "transfers", "notices"}} {
		for _, term := range terms {
			keys = append(keys, group+"."+term)
		}
	}
	for _, k := range keys {
		if text := privacy.Labels(k); text == "" || strings.Contains(text, "privacy.") {
			t.Errorf("label %q is missing in the language pack", k)
		}
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return len(list)
}

func category(r rp.Report, id string) rp.Category {
	for _, c := range r.Categories {
		if c.ID == id {
			return c
		}
	}
	return rp.Category{}
}

// The report shows the settings in force, not fixed texts: periods come from the settings and
// name where they are set, "kept for good" is "forever", a transfer appears once it is set up,
// and what is switched off says so.
func TestReportFollowsTheSettings(t *testing.T) {
	off := build(states[0], nil)
	audit := category(off, "audit")
	if audit.Retention.Kind != "period" || *audit.Retention.Value != 365 || *audit.Retention.Unit != "days" || audit.Retention.From != "created" ||
		audit.Retention.Setting != "Einstellungen → Daten → Aufbewahrung" || audit.Retention.Text != "365 Tage (Einstellung: Einstellungen → Daten → Aufbewahrung)." || audit.Deletion.Term != "automatic" {
		t.Errorf("audit log: %+v %+v", audit.Retention, audit.Deletion)
	}
	if c := category(off, "login_log"); c.State != "disabled" || indexOf(off.Notices["disabled"], "login_log") != 0 || c.Note == "" {
		t.Errorf("a login log that is off is not marked: %+v", c)
	}
	if c := category(off, "mail"); len(c.Transfer) != 0 || indexOf(c.Flags, "third_party") != len(c.Flags) {
		t.Errorf("mail that is not set up names a transfer: %+v", c.Transfer)
	}
	if c := category(off, "accounts"); len(c.Origin) != 1 || indexOf(off.Notices["forever"], "accounts") == len(off.Notices["forever"]) {
		t.Errorf("accounts: %+v", c)
	}
	sim := build(states[1], nil)
	if c := category(sim, "mail"); len(c.Transfer) != 1 || c.Transfer[0].State != "disabled" || c.Transfer[0].Recipient != "mail.example.com" || indexOf(c.Flags, "third_party") != len(c.Flags) {
		t.Errorf("a mail server that is set up but not live: %+v", c.Transfer)
	}
	if category(sim, "login_log").State != "active" {
		t.Error("the login log is on")
	}
	on := build(states[2], nil)
	if c := category(on, "mail"); c.Transfer[0].State != "active" || c.Transfer[0].Kind != "mail_service" || indexOf(c.Flags, "third_party") == len(c.Flags) ||
		*c.Retention.Value != 7 || !strings.Contains(c.Retention.Text, "Mail-Log 7 Tage") {
		t.Errorf("live mail: %+v", c)
	}
	if c := category(on, "sessions"); len(c.Transfer) != 1 || c.Transfer[0].Recipient != "id.example.com" || *c.Retention.Unit != "hours" || *c.Retention.Value != 12 {
		t.Errorf("sessions with the central sign-in: %+v", c)
	}
	if c := category(on, "accounts"); len(c.Origin) != 2 || !strings.Contains(c.Retention.Text, "45 Tage nach dem Vermerk") || !strings.Contains(c.Deletion.Text, "Verwaiste Konten prüfen") {
		t.Errorf("accounts with the central sign-in: %+v", c)
	}
	ext := category(on, "external")
	recipients := []string{}
	for _, tr := range ext.Transfer {
		recipients = append(recipients, tr.Recipient+"/"+tr.Location)
	}
	if strings.Join(recipients, " ") != "WordPress.org/third_country Verwaltete Seiten/unknown WPVulnerability/unknown id.example.com/unknown" || indexOf(on.Notices["third_country"], "external") == len(on.Notices["third_country"]) {
		t.Errorf("transfers to other services: %v %v", recipients, on.Notices)
	}
	if len(category(on, "sites").Transfer) != 1 || len(category(off, "sites").Transfer) != 0 {
		t.Error("coupled instances appear as recipients only when there are any")
	}
	forever := build(states[3], nil)
	for _, id := range []string{"audit", "jobs", "mail"} {
		c := category(forever, id)
		if c.Retention.Kind != "forever" || c.Retention.Value != nil || c.Deletion.Term != "none" || indexOf(forever.Notices["forever"], id) == len(forever.Notices["forever"]) {
			t.Errorf("%s kept for good is not \"forever\": %+v", id, c.Retention)
		}
	}
	if c := category(forever, "mail"); len(c.Transfer) != 1 || !strings.HasPrefix(c.Transfer[0].Recipient, "Microsoft") {
		t.Errorf("mail through Microsoft: %+v", c.Transfer)
	}
	gap := build(privacy.Values{SessionHours: 12}, map[string][]string{"users": {"shoe_size"}})
	if strings.Join(gap.Notices["unclassified"], ",") != "users.shoe_size" || !strings.Contains(privacy.Markdown(gap, time.UTC), "- **Nicht eingeordnet:** users.shoe_size") {
		t.Errorf("a column without classification is not shown: %v", gap.Notices)
	}
}

// Markdown follows the fixed layout: header, scope, the categories under their types with the
// attributes in their order, the notices last.
func TestMarkdownLayout(t *testing.T) {
	md := privacy.Markdown(build(states[2], nil), time.UTC)
	for _, want := range []string{
		"# Datenschutzbericht\n\n- **Anwendung:** Lighthouse Test\n- **Art:** Eigenständige Anwendung\n- **Version:** 9.9.9\n- **Installation:** https://lighthouse.example.com\n- **Erstellt:** 18.11.2026",
		"- **Struktur:** privacy-report/1\n\n## Geltungsbereich\n\n",
		"\n## Inhaltsdaten\n\n### Verwaltete Seiten\n", "\n## Konten und Rollen\n", "\n## Protokolle\n", "\n## Betriebsumgebung\n",
		"- **Datenfelder:** Zeitpunkt; Handelndes Konto (bei fehlgeschlagenen Anmeldungen der eingegebene Benutzername) (Kennung); IP-Adresse (Kennung);",
		"- **Herkunft:** Technisch erzeugt\n", "- **Speicherort:** Datenbank der Anwendung, Dateiablage der Anwendung – CSV-Export",
		"- **Löschung:** Automatisch nach Ablauf der Frist – Tägliche Bereinigung nach Ablauf der Frist.",
		"- **Weitergabe:** mail.example.com (E-Mail-Versand, Ort unbekannt): Absender, Empfänger, Betreff und Nachrichtentext – Versand der Nachrichten.",
		"WordPress.org (Externe Schnittstelle, Drittland: USA): ", "\n## Auffälligkeiten\n\n- **Dauerhaft aufbewahrt:** ", "- **Übermittlung in ein Drittland:** Abrufe bei anderen Diensten",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown misses %q", want)
		}
	}
	labels := []string{"Betroffene Personen", "Datenfelder", "Zweck", "Herkunft", "Speicherort", "Aufbewahrung", "Löschung", "Zugriff", "Weitergabe"}
	body := md[:strings.Index(md, "\n## Auffälligkeiten")]
	for _, section := range strings.Split(body, "\n### ")[1:] {
		at := 0
		for _, l := range labels {
			i := strings.Index(section[at:], "- **"+l+":** ")
			if i < 0 {
				t.Fatalf("%q is missing or out of order in:\n%s", l, section)
			}
			at += i
		}
	}
	if strings.Index(md, "## Auffälligkeiten") < strings.LastIndex(md, "\n### ") {
		t.Error("the notices do not come last")
	}
}
