package api_test

import (
	"strings"
	"testing"
	"time"
)

// What a site reports as changed without Lighthouse goes to the activity log and, through the
// rule taken over from the former switch, becomes notifications: once each, from fixed texts,
// without staying in the stored report.
func TestSiteEventsBecomeNotifications(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "Neu", 1, "stable")
	now := time.Now().Unix()
	f.events = []map[string]any{
		{"id": "aaaaaaaaaaaa0001", "t": now, "kind": "plugin_activated", "object": "Demo Filter", "version": "5.3", "actor": "erika"},
		{"id": "aaaaaaaaaaaa0002", "t": now, "kind": "admin_added", "object": "max\x00<script>"},
		{"id": "aaaaaaaaaaaa0003", "t": now, "kind": "mail", "object": "updates", "subject": "Deine Website wurde aktualisiert", "text": "Zeile 1\r\nZeile 2\x07"},
		{"id": "aaaaaaaaaaaa0004", "t": now, "kind": "made_up", "object": "x"},
		{"id": "aaaaaaaaaaaa0005", "t": now, "kind": "mail", "object": "made_up", "subject": "x"},
		{"id": "../../etc", "t": now, "kind": "plugin_deleted", "object": "x"},
		{"id": "aaaaaaaaaaaa0007", "t": now - 400*86400, "kind": "plugin_deleted", "object": "Alt"},
		{"id": "aaaaaaaaaaaa0008", "t": now + 7*86400, "kind": "plugin_deleted", "object": "Zukunft"},
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	var list struct {
		Items []struct {
			ID       int64  `json:"id"`
			Event    string `json:"event"`
			Level    string `json:"level"`
			SiteID   string `json:"site_id"`
			SiteName string `json:"site_name"`
			Subject  string `json:"subject"`
			Body     string `json:"body"`
			Actor    string `json:"actor"`
		} `json:"items"`
		Unread int   `json:"unread"`
		Seen   int64 `json:"seen"`
	}
	h.must("GET", "/api/notifications?site="+id, nil, &list)
	if len(list.Items) != 3 || list.Unread != 3 {
		t.Fatalf("notifications: %+v", list)
	}
	bySubject := map[string]int{}
	for i, n := range list.Items {
		bySubject[n.Subject] = i
		if n.SiteID != id || n.SiteName != "Neu" {
			t.Fatalf("site of the notification: %+v", n)
		}
	}
	plugin, okP := bySubject["Neu: Plugin aktiviert (5.3): Demo Filter"]
	admin, okA := bySubject["Neu: Administrator hinzugefügt: max<script>"]
	mail, okM := bySubject["E-Mail der Seite (Updates): Deine Website wurde aktualisiert"]
	if !okP || !okA || !okM {
		t.Fatalf("subjects: %+v", bySubject)
	}
	if n := list.Items[plugin]; n.Event != "site_activity" || n.Actor != "erika" || !strings.Contains(n.Body, "erika") {
		t.Fatalf("change: %+v", n)
	}
	if n := list.Items[admin]; n.Actor != "" || strings.Contains(n.Body, "von") {
		t.Fatalf("change without an actor: %+v", n)
	}
	if n := list.Items[mail]; n.Event != "site_mail" || n.Body != "Zeile 1\nZeile 2" {
		t.Fatalf("mail: %q", n.Body)
	}
	// The events do not stay in the report of the site.
	_, view := h.get("/api/sites/" + id)
	if strings.Contains(view, "aaaaaaaaaaaa0001") || strings.Contains(view, "Deine Website wurde aktualisiert") {
		t.Fatal("events kept with the report")
	}
	// Seen up to the newest: nothing is unread, and it never goes back.
	h.must("POST", "/api/notifications/seen", map[string]any{"id": 999999}, nil)
	h.must("POST", "/api/notifications/seen", map[string]any{"id": 1}, nil)
	h.must("GET", "/api/notifications", nil, &list)
	if list.Unread != 0 || list.Seen != list.Items[0].ID {
		t.Fatalf("after seeing: unread=%d seen=%d newest=%d", list.Unread, list.Seen, list.Items[0].ID)
	}
	f.events = append(f.events, map[string]any{"id": "aaaaaaaaaaaa0009", "t": now, "kind": "theme_switched", "object": "Example Theme"})
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("GET", "/api/notifications", nil, &list)
	if list.Unread != 1 || list.Items[0].Subject != "Neu: Theme gewechselt: Example Theme" {
		t.Fatalf("a further event: %+v", list.Items[0])
	}
	// Each change stands once in the activity log of the site, the e-mail does not.
	var act struct {
		Items []struct {
			Kind  string `json:"kind"`
			Cat   string `json:"cat"`
			Actor string `json:"actor"`
			Text  string `json:"text"`
		} `json:"items"`
		Total int `json:"total"`
	}
	h.must("GET", "/api/sites/"+id+"/activity", nil, &act)
	// The site lists its notes newest first: the first in its list happened last.
	if act.Total != 3 || act.Items[0].Kind != "theme_switched" || act.Items[1].Kind != "plugin_activated" || act.Items[1].Actor != "erika" || act.Items[1].Cat != "extensions" || act.Items[2].Kind != "admin_added" {
		t.Fatalf("activity: %+v", act)
	}
}
