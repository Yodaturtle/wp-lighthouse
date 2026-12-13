package api_test

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
)

type activityPage struct {
	Items []struct {
		ID         int64          `json:"id"`
		Kind       string         `json:"kind"`
		Cat        string         `json:"cat"`
		Actor      string         `json:"actor"`
		Via        string         `json:"via"`
		Object     string         `json:"object"`
		ObjectText string         `json:"object_text"`
		Text       string         `json:"text"`
		Diff       bool           `json:"diff"`
		Data       map[string]any `json:"data"`
	} `json:"items"`
	Total  int      `json:"total"`
	Actors []string `json:"actors"`
	State  *struct {
		Connector bool  `json:"connector"`
		Granted   bool  `json:"granted"`
		Seq       int64 `json:"seq"`
	} `json:"state"`
}

// The activity log of a site: fetched after each report, cleaned, filtered, turned into
// notifications by rules, with the comparison of a text fetched on request.
func TestActivityLog(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	// Rules are checked before they are stored.
	for _, bad := range []map[string]any{
		{"name": "", "scope": "all", "delivery": "now"},
		{"name": "x", "scope": "all", "delivery": "sometimes"},
		{"name": "x", "scope": "all", "delivery": "now", "users_mode": "only"},
		{"name": "x", "scope": "groups", "delivery": "now"},
		{"name": "x", "scope": "sites", "sites": []string{"nope"}, "delivery": "now"},
		{"name": "x", "scope": "all", "delivery": "now", "recipients": "kein-gueltiger-empfaenger"},
	} {
		if status, _ := h.call("POST", "/api/activity/rules", bad, nil); status != 400 {
			t.Fatalf("rule accepted: %v (%d)", bad, status)
		}
	}
	var rule struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/activity/rules", map[string]any{"name": "Anmeldungen Erika", "enabled": true, "scope": "all", "cats": []string{"login", "made_up"},
		"users_mode": "only", "users": []string{"Erika"}, "skip_lighthouse": true, "delivery": "bell", "hour": 7}, &rule)
	var rules struct {
		Rules []struct {
			Name  string   `json:"name"`
			Cats  []string `json:"cats"`
			Users []string `json:"users"`
		} `json:"rules"`
	}
	h.must("GET", "/api/activity/rules", nil, &rules)
	if len(rules.Rules) != 2 || rules.Rules[1].Name != "Anmeldungen Erika" || len(rules.Rules[1].Cats) != 1 {
		t.Fatalf("rules: %+v", rules.Rules)
	}

	f := newFakeSite(t)
	f.connector = "1.5.0"
	f.caps = append(f.caps, "activity", "content")
	now := time.Now().Unix()
	entry := func(id int64, kind, cat, actor, object string, data map[string]any, diff bool) map[string]any {
		if data == nil {
			data = map[string]any{}
		}
		return map[string]any{"id": id, "t": now - 60 + id, "kind": kind, "cat": cat, "actor": actor, "via": "web", "object_type": "page", "object_id": id, "object": object, "data": data, "diff": diff}
	}
	f.activity = []map[string]any{
		entry(1, "login", "login", "erika", "erika", nil, false),
		entry(2, "post_updated", "content", "erika", "Startseite", map[string]any{"type": "Seite", "fields": []string{"title", "content"}, "title": map[string]any{"from": "Start", "to": "Startseite"}}, true),
		entry(3, "settings_changed", "settings", "admin", "options-general", map[string]any{"values": map[string]any{"blogname": map[string]any{"from": "A", "to": "B"}}, "names": []string{"wpseo_titles"}}, false),
		entry(4, "login_failed", "login", "", "max\x07", map[string]any{"count": 3}, false),
		entry(5, "made_up", "nowhere", "x", "x", nil, false),
		entry(6, "plugin_activated", "extensions", "admin", "Demo", map[string]any{"version": "1.0"}, false),
	}
	f.activity[3]["via"] = "telepathy"
	f.activityDiff = map[int64]any{2: map[string]any{"parts": []any{[]any{"-", []string{"Alter Text"}}, []any{"+", []string{"Neuer Text"}}}, "cut": false}}
	id := h.addSite(f, "Beispiel", 1, "stable")

	// The report names the newest entry; the entries follow in the background.
	var page activityPage
	deadline := time.Now().Add(5 * time.Second)
	for {
		page = activityPage{}
		h.must("GET", "/api/sites/"+id+"/activity", nil, &page)
		if (page.Total == 5 && len(page.Items) == 5) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if page.Total != 5 || page.State == nil || !page.State.Connector || !page.State.Granted || page.State.Seq != 6 {
		t.Fatalf("activity: %+v", page)
	}
	byKind := map[string]int{}
	for i, e := range page.Items {
		byKind[e.Kind] = i
	}
	if e := page.Items[byKind["post_updated"]]; e.Text != "Seite geändert: Titel, Inhalt" || !e.Diff || e.Actor != "erika" {
		t.Fatalf("post: %+v", e)
	}
	if e := page.Items[byKind["settings_changed"]]; e.Text != "Einstellungen geändert: Titel der Website, wpseo_titles" || e.ObjectText != "Einstellungen › Allgemein" {
		t.Fatalf("settings: %+v", e)
	}
	if e := page.Items[byKind["login_failed"]]; e.Text != "3 fehlgeschlagene Anmeldungen" || e.Object != "max" || e.Via != "" {
		t.Fatalf("failed sign-in: %+v", e)
	}
	if e := page.Items[byKind["plugin_activated"]]; e.Text != "Plugin aktiviert (1.0)" {
		t.Fatalf("plugin: %+v", e)
	}

	// Filters work on the server.
	for query, want := range map[string]int{"cat=login": 2, "actor=erika": 2, "q=startseite": 1, "cat=login&cat=settings": 3, "days=1": 5, "limit=2&offset=4": 5} {
		page = activityPage{}
		h.must("GET", "/api/sites/"+id+"/activity?"+query, nil, &page)
		if page.Total != want {
			t.Fatalf("filter %s: %d, want %d", query, page.Total, want)
		}
	}
	h.must("GET", "/api/sites/"+id+"/activity?limit=2&offset=4", nil, &page)
	if len(page.Items) != 1 {
		t.Fatalf("page: %d items", len(page.Items))
	}

	// The rule picks out the sign-in of erika, the rule taken over from the former switch the plugin.
	var notes struct {
		Items []struct {
			Event   string `json:"event"`
			Subject string `json:"subject"`
		} `json:"items"`
	}
	subjects := []string{}
	// The notifications follow the entries in the same background fetch.
	for wait := time.Now().Add(5 * time.Second); ; {
		h.must("GET", "/api/notifications?site="+id, nil, &notes)
		subjects = subjects[:0]
		for _, n := range notes.Items {
			if n.Event == "site_activity" {
				subjects = append(subjects, n.Subject)
			}
		}
		if len(subjects) >= 2 || time.Now().After(wait) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(subjects) != 2 || !strings.Contains(strings.Join(subjects, "|"), "Beispiel: Angemeldet: erika") || !strings.Contains(strings.Join(subjects, "|"), "Beispiel: Plugin aktiviert (1.0): Demo") {
		t.Fatalf("notifications: %v", subjects)
	}

	// The comparison comes from the site on request; an entry without one has none.
	var diff struct {
		Diff struct {
			Parts [][]any `json:"parts"`
		} `json:"diff"`
	}
	h.must("GET", "/api/sites/"+id+"/activity/"+itoa(page0(h, id, "post_updated"))+"/diff", nil, &diff)
	if len(diff.Diff.Parts) != 2 || diff.Diff.Parts[1][0] != "+" {
		t.Fatalf("diff: %+v", diff)
	}
	if status, _ := h.call("GET", "/api/sites/"+id+"/activity/"+itoa(page0(h, id, "login"))+"/diff", nil, nil); status != http.StatusNotFound {
		t.Fatalf("diff of an entry without one: %d", status)
	}

	// The short message of the site after new activity: the entries follow in the background.
	f.mu.Lock()
	f.activity = append(f.activity, entry(7, "logout", "login", "erika", "erika", nil, false))
	f.mu.Unlock()
	if status, answer := (&pullSite{fakeSite: f}).message("heartbeat", "activity", map[string]any{"head": 7}); status != 200 || answer["ok"] != true {
		t.Fatalf("activity message: %d %v", status, answer)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		page = activityPage{}
		h.must("GET", "/api/sites/"+id+"/activity", nil, &page)
		if (page.Total == 6 && len(page.Items) == 6) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if page.Total != 6 || page.Items[0].Kind != "logout" {
		t.Fatalf("after the message: %+v", page.Items[:1])
	}

	// Entries the site no longer had leave a gap; fetching at once picks up the rest.
	f.mu.Lock()
	f.activity = []map[string]any{entry(20, "logout", "login", "erika", "erika", nil, false), entry(21, "menu_saved", "content", "admin", "Hauptmenü", nil, false)}
	f.mu.Unlock()
	var fetched struct {
		New int `json:"new"`
	}
	h.must("POST", "/api/sites/"+id+"/activity/fetch", map[string]any{}, &fetched)
	h.must("GET", "/api/sites/"+id+"/activity", nil, &page)
	if fetched.New != 3 || page.Total != 9 || page.Items[0].Kind != "menu_saved" || page.Items[2].Kind != "gap" || page.Items[2].Text != "12 Einträge fehlen: Sie lagen nicht mehr auf der Seite" {
		t.Fatalf("after the gap: new=%d %+v", fetched.New, page.Items[:3])
	}

	// All sites at once, and as a table.
	var all struct {
		Items []any `json:"items"`
		Total int   `json:"total"`
		Sites []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"sites"`
	}
	h.must("GET", "/api/activity?site="+id, nil, &all)
	if all.Total != 9 || len(all.Sites) != 1 || all.Sites[0].Name != "Beispiel" {
		t.Fatalf("all sites: %+v", all)
	}
	resp, err := h.client.Get(h.srv.URL + "/api/activity.csv?site=" + id + "&q=startseite")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Startseite") || strings.Contains(string(raw), "Hauptmenü") || !strings.Contains(string(raw), "Aktion") {
		t.Fatalf("export: %d %s", resp.StatusCode, raw)
	}

	// Reading the activity needs the level to manage the site; the rules are for administrators.
	reader := h.asOIDCUser("reader", auth.Grants{All: auth.LevelRead})
	if status, _ := reader.call("GET", "/api/sites/"+id+"/activity", nil, nil); status != http.StatusForbidden {
		t.Fatalf("reader got the activity: %d", status)
	}
	reader.must("GET", "/api/activity", nil, &all)
	if all.Total != 0 || len(all.Sites) != 0 {
		t.Fatalf("reader sees activity: %+v", all)
	}
	if status, _ := reader.call("GET", "/api/activity/rules", nil, nil); status != http.StatusForbidden {
		t.Fatalf("rules for a reader: %d", status)
	}
	// Whoever manages a group maintains the rules of the group, and only those.
	manager := h.asOIDCUser("manager", auth.Grants{Groups: map[int64]int{1: auth.LevelManage}})
	var mine struct {
		Rules []struct {
			ID      int64 `json:"id"`
			GroupID int64 `json:"group_id"`
		} `json:"rules"`
		Central bool `json:"central"`
		Groups  []struct {
			ID int64 `json:"id"`
		} `json:"groups"`
		Sites []struct {
			ID string `json:"id"`
		} `json:"sites"`
	}
	manager.must("GET", "/api/activity/rules", nil, &mine)
	if len(mine.Rules) != 0 || mine.Central || len(mine.Groups) != 1 || mine.Groups[0].ID != 1 || len(mine.Sites) != 1 || mine.Sites[0].ID != id {
		t.Fatalf("rules for a group manager: %+v", mine)
	}
	if status, _ := manager.call("POST", "/api/activity/rules", map[string]any{"name": "x", "enabled": true, "scope": "all", "delivery": "bell", "group_id": 1}, nil); status != http.StatusBadRequest {
		t.Fatalf("a group rule for all sites: %d", status)
	}
	if status, _ := manager.call("POST", "/api/activity/rules", map[string]any{"name": "x", "enabled": true, "scope": "groups", "groups": []int64{1}, "delivery": "bell"}, nil); status != http.StatusForbidden {
		t.Fatalf("a central rule by a group manager: %d", status)
	}
	if status, _ := manager.call("PUT", "/api/activity/rules/"+itoa(rule.ID), map[string]any{"name": "x", "enabled": true, "scope": "groups", "groups": []int64{1}, "delivery": "bell", "group_id": 1}, nil); status != http.StatusNotFound {
		t.Fatalf("a group manager changed a central rule: %d", status)
	}
	if status, _ := manager.call("DELETE", "/api/activity/rules/"+itoa(rule.ID), nil, nil); status != http.StatusNotFound {
		t.Fatalf("a group manager removed a central rule: %d", status)
	}
	var own struct {
		ID      int64 `json:"id"`
		GroupID int64 `json:"group_id"`
	}
	manager.must("POST", "/api/activity/rules", map[string]any{"name": "Verein", "enabled": true, "scope": "sites", "sites": []string{id}, "delivery": "bell", "group_id": 1}, &own)
	manager.must("GET", "/api/activity/rules", nil, &mine)
	if own.GroupID != 1 || len(mine.Rules) != 1 || mine.Rules[0].ID != own.ID {
		t.Fatalf("own group rule: %+v %+v", own, mine)
	}
	h.must("GET", "/api/activity/rules", nil, &rules)
	if len(rules.Rules) != 3 {
		t.Fatalf("the administrator sees all rules: %d", len(rules.Rules))
	}
	manager.must("DELETE", "/api/activity/rules/"+itoa(own.ID), nil, nil)
	manager.must("GET", "/api/sites/"+id+"/activity", nil, &page)
	if page.Total != 9 {
		t.Fatalf("manager: %d", page.Total)
	}

	// Without the capability nothing is fetched.
	f.mu.Lock()
	f.caps = []string{"inventory"}
	reads := f.activityReads
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.call("POST", "/api/sites/"+id+"/activity/fetch", map[string]any{}, nil); status != http.StatusConflict {
		t.Fatalf("fetch without the capability: %d", status)
	}
	if f.activityReads != reads {
		t.Fatal("activity read without the capability")
	}
	h.must("DELETE", "/api/activity/rules/"+itoa(rule.ID), nil, nil)
}

func page0(h *harness, id, kind string) int64 {
	var page activityPage
	h.must("GET", "/api/sites/"+id+"/activity?limit=500", nil, &page)
	for _, e := range page.Items {
		if e.Kind == kind {
			return e.ID
		}
	}
	h.t.Fatalf("no entry %s", kind)
	return 0
}

// The activity of a site of a coupled instance comes from the instance that owns the site, as
// far as its access manages the site.
func TestActivityThroughACoupledInstance(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "1.5.0"
	f.caps = append(f.caps, "activity", "content")
	now := time.Now().Unix()
	f.activity = []map[string]any{
		{"id": int64(1), "t": now, "kind": "login", "cat": "login", "actor": "erika", "via": "web", "object": "erika", "data": map[string]any{}},
		{"id": int64(2), "t": now, "kind": "post_updated", "cat": "content", "actor": "erika", "via": "web", "object": "Start", "data": map[string]any{"type": "Seite", "fields": []string{"content"}}, "diff": true},
	}
	f.activityDiff = map[int64]any{2: map[string]any{"parts": []any{[]any{"+", []string{"Neu"}}}}}
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	var fetched struct {
		New int `json:"new"`
	}
	owner.must("POST", "/api/sites/"+ownID+"/activity/fetch", map[string]any{}, &fetched)

	couple := func(level int) (*harness, string) {
		var created struct {
			Token string `json:"token"`
		}
		owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Zugang " + itoa(int64(level)), "level": level, "sites": true}, &created)
		priv := newHarness(t)
		priv.setupAndLogin()
		priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": created.Token, "group_id": 1}, nil)
		var list []struct {
			ID string `json:"id"`
		}
		priv.must("GET", "/api/sites", nil, &list)
		return priv, "/api/sites/" + list[0].ID + "/activity"
	}
	low, lowBase := couple(2)
	if status, _ := low.call("GET", lowBase, nil, nil); status != http.StatusForbidden {
		t.Fatalf("an access below managing read the activity: %d", status)
	}
	priv, base := couple(3)
	var page activityPage
	priv.must("GET", base+"?cat=content", nil, &page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Text != "Seite geändert: Inhalt" || !page.Items[0].Diff {
		t.Fatalf("activity through the owner: %+v", page)
	}
	var diff struct {
		Diff struct {
			Parts [][]any `json:"parts"`
		} `json:"diff"`
	}
	priv.must("GET", base+"/"+itoa(page.Items[0].ID)+"/diff", nil, &diff)
	if len(diff.Diff.Parts) != 1 {
		t.Fatalf("diff through the owner: %+v", diff)
	}
	priv.must("POST", base+"/fetch", map[string]any{}, &fetched)

	// A rule of the embedding instance notifies about the copied site: the first look notes where
	// the log stands, what comes after it turns into notifications.
	var coupling struct {
		Remotes []struct {
			ID int64 `json:"id"`
		} `json:"remotes"`
	}
	priv.must("GET", "/api/coupling", nil, &coupling)
	remotes := coupling.Remotes
	priv.must("POST", "/api/activity/rules", map[string]any{"name": "Partner", "enabled": true, "scope": "all", "cats": []string{"content"}, "delivery": "bell"}, nil)
	sync := func() {
		priv.must("POST", "/api/coupling/remotes/"+itoa(remotes[len(remotes)-1].ID)+"/sync", map[string]any{}, nil)
	}
	notes := func() []string {
		var list struct {
			Items []struct {
				Subject string `json:"subject"`
			} `json:"items"`
		}
		priv.must("GET", "/api/notifications", nil, &list)
		out := []string{}
		for _, n := range list.Items {
			out = append(out, n.Subject)
		}
		return out
	}
	sync()
	if got := notes(); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "Start") }) {
		t.Fatalf("the first look notified about the past: %v", got)
	}
	f.mu.Lock()
	f.activity = append(f.activity, map[string]any{"id": int64(3), "t": now, "kind": "post_updated", "cat": "content", "actor": "max", "via": "web", "object": "Kontakt", "data": map[string]any{"type": "Seite", "fields": []string{"title"}}},
		map[string]any{"id": int64(4), "t": now, "kind": "login", "cat": "login", "actor": "max", "via": "web", "object": "max", "data": map[string]any{}})
	f.mu.Unlock()
	owner.must("POST", "/api/sites/"+ownID+"/activity/fetch", map[string]any{}, &fetched)
	sync()
	sync()
	got := notes()
	count := 0
	for _, s := range got {
		if strings.Contains(s, "Kontakt") {
			count++
		}
	}
	if count != 1 || slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "angemeldet") }) {
		t.Fatalf("notifications about the copied site: %v", got)
	}
	// The own list of all sites holds only the own sites.
	var all struct {
		Total int `json:"total"`
	}
	priv.must("GET", "/api/activity", nil, &all)
	if all.Total != 0 {
		t.Fatalf("copies in the own list: %d", all.Total)
	}
}
