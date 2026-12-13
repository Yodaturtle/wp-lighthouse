package app

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/config"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

func TestRuleMatches(t *testing.T) {
	e := store.Activity{SiteID: "s1", Cat: "login", Kind: "login", Actor: "Erika", Via: "web"}
	failed := store.Activity{SiteID: "s1", Cat: "login", Kind: "login_failed", Object: "erika"}
	cases := []struct {
		name string
		r    store.ActivityRule
		e    store.Activity
		want bool
	}{
		{"all", store.ActivityRule{Enabled: true, Scope: "all"}, e, true},
		{"off", store.ActivityRule{Enabled: false, Scope: "all"}, e, false},
		{"group", store.ActivityRule{Enabled: true, Scope: "groups", Groups: []int64{2}}, e, false},
		{"site", store.ActivityRule{Enabled: true, Scope: "sites", Sites: []string{"s1"}}, e, true},
		{"cat", store.ActivityRule{Enabled: true, Scope: "all", Cats: []string{"content"}}, e, false},
		{"only", store.ActivityRule{Enabled: true, Scope: "all", UsersMode: "only", Users: []string{"erika"}}, e, true},
		{"except", store.ActivityRule{Enabled: true, Scope: "all", UsersMode: "except", Users: []string{"ERIKA"}}, e, false},
		{"failed for the account", store.ActivityRule{Enabled: true, Scope: "all", UsersMode: "only", Users: []string{"erika"}}, failed, true},
		{"lighthouse", store.ActivityRule{Enabled: true, Scope: "all", SkipLighthouse: true}, store.Activity{Cat: "content", Via: "lighthouse"}, false},
		{"gap", store.ActivityRule{Enabled: true, Scope: "all"}, store.Activity{Kind: "gap", Cat: "system"}, false},
	}
	for _, c := range cases {
		if got := RuleMatches(c.r, c.e, 1); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestActivityTexts(t *testing.T) {
	l := lang.In("de")
	data := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	cases := []struct {
		e    store.Activity
		want string
	}{
		{store.Activity{Kind: "settings_changed", Cat: "settings", Data: data(map[string]any{"names": []string{"a", "b", "c", "d", "e"}, "more": 3})}, "Einstellungen geändert: a, b, c, d und 4 weitere"},
		{store.Activity{Kind: "post_updated", Cat: "content", Data: data(map[string]any{"type": "@auditlog.export_log", "fields": []string{"content"}, "meta": []string{"_x", "_y"}})}, "\u200b@auditlog.export_log geändert: Inhalt, 2 Felder"},
		{store.Activity{Kind: "role_changed", Cat: "users", Data: data(map[string]any{"from": []string{}, "to": []string{"editor"}})}, "Rolle geändert: – → editor"},
		{store.Activity{Kind: "login", Cat: "login", Via: "lighthouse", Data: data(map[string]any{"by": "Jonas"})}, "Angemeldet über Lighthouse durch Jonas"},
		{store.Activity{Kind: "comment_status", Cat: "comments", Data: data(map[string]any{"from": "unapproved", "to": "approved"})}, "Kommentar: Ausstehend → Freigegeben"},
		{store.Activity{Kind: "unknown_kind", Cat: "tools"}, "unknown_kind"},
		{store.Activity{Kind: "gap", Cat: "system", Data: data(map[string]any{"count": 1})}, "1 Eintrag fehlt: Er lag nicht mehr auf der Seite"},
	}
	for _, c := range cases {
		if got := ActivityText(l, c.e); got != c.want {
			t.Errorf("%s: %q, want %q", c.e.Kind, got, c.want)
		}
	}
	if got := ObjectText(l, store.Activity{Cat: "settings", Object: "page-demo_options"}); got != "Backend-Seite demo_options" {
		t.Errorf("object: %q", got)
	}
}

func TestCleanActivityData(t *testing.T) {
	big := map[string]any{}
	for i := 0; i < 100; i++ {
		big[string(rune('a'+i%26))+string(rune('a'+i/26))] = "x"
	}
	if out := string(cleanActivityData(data(big))); len(out) > activityDataMax {
		t.Fatalf("too long: %d", len(out))
	}
	if out := string(cleanActivityData(json.RawMessage(`[1,2]`))); out != "{}" {
		t.Fatalf("not an object: %s", out)
	}
	if out := string(cleanActivityData(json.RawMessage(`{"a":"x\u0007y","b":{"c":{"d":{"e":{"f":1}}}}}`))); out != `{"a":"xy","b":{"c":{"d":{"e":{}}}}}` {
		t.Fatalf("cleaned: %s", out)
	}
}

func data(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// A daily summary goes out once its hour has come, with what happened since the last one and
// only what the rule picks out; the next day starts after it.
func TestActivityDigest(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{DataDir: dir, KeyDir: dir + "/keys", AllowInsecure: true}
	ring, err := keys.LoadOrCreate(cfg.KeyDir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(cfg, st, ring, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	lang.SetDefault("de")
	day := time.Date(2026, 12, 14, 6, 0, 0, 0, time.Local)
	now := day
	a.SetClock(func() time.Time { return now })
	r, err := a.SaveActivityRule(0, ActivityRuleInput{Name: "Tag", Enabled: true, Scope: "all", Cats: []string{"login"}, Delivery: "daily", Hour: 7, Recipients: "audit@example.org"}, "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddActivity([]store.Activity{
		{SiteID: "s1", SiteName: "Beispiel", Seq: 1, TS: day.Unix(), Kind: "login", Cat: "login", Actor: "erika", Data: data(map[string]any{})},
		{SiteID: "s1", SiteName: "Beispiel", Seq: 2, TS: day.Unix(), Kind: "menu_saved", Cat: "content", Actor: "erika", Object: "Menü", Data: data(map[string]any{})},
	}); err != nil {
		t.Fatal(err)
	}
	mails := func() []store.MailEntry {
		list, _ := st.MailLog(0, "", 100)
		return list
	}
	a.activityDigestTick()
	if len(mails()) != 0 {
		t.Fatal("summary before its hour")
	}
	now = day.Add(90 * time.Minute)
	a.activityDigestTick()
	a.activityDigestTick()
	list := mails()
	if len(list) != 1 || list[0].To != "audit@example.org" || !strings.Contains(list[0].Subject, "1 Eintrag (Tag)") {
		t.Fatalf("summary: %+v", list)
	}
	if after, _ := st.ActivityRuleByID(r.ID); after.DigestAt != now.Unix() {
		t.Fatalf("summary not noted: %+v", after)
	}
	// Nothing new on the next day: no mail.
	now = now.Add(24 * time.Hour)
	a.activityDigestTick()
	if len(mails()) != 1 {
		t.Fatalf("empty summary sent: %d", len(mails()))
	}
}
