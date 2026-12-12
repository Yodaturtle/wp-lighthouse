package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/mail/smtptest"
	"lighthouse/internal/store"
)

// mailsTo returns the subjects of the messages to an address.
func mailsTo(srv *smtptest.Server, addr string) []string {
	var out []string
	for _, m := range srv.Messages() {
		for _, to := range m.To {
			if strings.EqualFold(to, addr) {
				out = append(out, m.Subject)
			}
		}
	}
	return out
}

func TestHiddenGroupsAndSites(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv := h.withMail()
	admin, _ := h.app.Store.LocalUserByName("admin")
	h.app.Store.SetUserEmail(admin.ID, "admin@example.org")

	var g struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]string{"name": "Zweitkunden"}, &g)
	gid := strconv.FormatInt(g.ID, 10)
	clientSite, ownSite := newFakeSite(t), newFakeSite(t)
	clientID := h.addSite(clientSite, "Seite der Kundin", g.ID, "stable")
	ownID := h.addSite(ownSite, "Eigene Seite", 1, "stable")

	// Alex manages the group and gets its notifications.
	alexGrants := auth.Grants{Groups: map[int64]int{g.ID: auth.LevelManage}, Login: map[int64]bool{g.ID: true}}
	alex := h.asOIDCUser("alex", alexGrants)
	alexUser, _ := h.app.Store.UpsertOIDCUser("https://idp.example|alex", "alex", "alex", "alex@example.com")
	h.app.RememberGrants(alexUser.ID, alexGrants)
	h.must("PATCH", "/api/groups/"+gid, map[string]any{"name": "Zweitkunden", "notify_to": "alex@example.com"}, nil)
	var groups []store.SiteGroup
	h.must("GET", "/api/groups", nil, &groups)
	if len(groups) != 2 || groups[1].NotifyTo != "alex@example.com" {
		t.Fatalf("group recipients not stored: %+v", groups)
	}
	if status, _ := h.call("PATCH", "/api/groups/"+gid, map[string]any{"name": "Zweitkunden", "notify_to": "kein Mailziel"}, nil); status != 400 {
		t.Fatalf("invalid recipients accepted: %d", status)
	}
	// A local account with rights on the group, to check that hidden groups keep their rights.
	lenaID, _ := h.app.Store.CreateLocalUser("lena", "Lena", "x")
	h.app.Store.SetUserRights(lenaID, fmt.Sprintf(`{"groups":{"%d":2}}`, g.ID), "")

	// The administrator hides the group; Alex hears of it.
	h.must("POST", "/api/account/hidden", map[string]string{"kind": "group", "ref": gid}, nil)
	waitFor(t, "mail about hiding", func() bool { return len(mailsTo(srv, "alex@example.com")) == 1 })
	if got := mailsTo(srv, "alex@example.com")[0]; !strings.Contains(got, "admin hat die Gruppe „Zweitkunden“ ausgeblendet") {
		t.Fatalf("hide mail: %q", got)
	}
	if len(mailsTo(srv, "admin@example.org")) != 0 {
		t.Fatal("the acting account got its own mail")
	}

	var sites []store.Site
	h.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != ownID {
		t.Fatalf("hidden group still listed: %+v", sites)
	}
	for _, probe := range []struct{ method, path string }{
		{"GET", "/api/sites/" + clientID},
		{"GET", "/api/sites/" + clientID + "/backups"},
		{"PATCH", "/api/sites/" + clientID},
		{"DELETE", "/api/sites/" + clientID},
		{"POST", "/api/sites/" + clientID + "/recovery-key/show"},
		{"PATCH", "/api/groups/" + gid},
		{"DELETE", "/api/groups/" + gid},
	} {
		if status, _ := h.call(probe.method, probe.path, map[string]any{"name": "x"}, nil); status != 404 {
			t.Errorf("%s %s on a hidden group: %d", probe.method, probe.path, status)
		}
	}
	h.must("GET", "/api/groups", nil, &groups)
	if len(groups) != 1 {
		t.Fatalf("hidden group still in the group list: %+v", groups)
	}
	if status, _ := h.call("POST", "/api/sites", map[string]any{"name": "x", "url": "https://x.example", "group_id": g.ID}, nil); status != 400 {
		t.Fatalf("site created in a hidden group: %d", status)
	}
	for _, path := range []string{"/api/dashboard", "/api/plugins", "/api/security", "/api/export/sites.csv"} {
		if _, body := h.get(path); strings.Contains(body, clientID) || strings.Contains(body, "Seite der Kundin") {
			t.Errorf("%s shows the hidden site", path)
		}
	}
	var hidden []store.HiddenItem
	h.must("GET", "/api/account/hidden", nil, &hidden)
	if len(hidden) != 1 || hidden[0].Name != "Zweitkunden" || hidden[0].Kind != "group" {
		t.Fatalf("hidden list: %+v", hidden)
	}
	// Alex still sees and manages everything.
	alex.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != clientID {
		t.Fatalf("Alex lost the site: %+v", sites)
	}
	var job struct {
		ID int64 `json:"id"`
	}
	alex.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{clientID}}, &job)
	alex.waitJob(job.ID)
	if status, _ := h.call("GET", fmt.Sprintf("/api/jobs/%d", job.ID), nil, nil); status != 404 {
		t.Fatalf("job on the hidden site is visible: %d", status)
	}
	if _, body := h.get("/api/jobs"); strings.Contains(body, fmt.Sprintf(`"id":%d,`, job.ID)) {
		t.Fatal("job list shows the job on the hidden site")
	}

	// Rights edited in a form without the hidden group stay on it.
	h.must("PUT", fmt.Sprintf("/api/users/%d/rights", lenaID), map[string]any{"all": 0, "groups": map[string]int{}}, nil)
	lena, _ := h.app.Store.User(lenaID)
	if auth.LocalGrants(lena.Rights).Groups[g.ID] != auth.LevelUpdate {
		t.Fatalf("rights on the hidden group were lost: %s", lena.Rights)
	}

	// An outage of the hidden site goes to Alex, not to the administrator; one of the own site the other way round.
	ctx := context.Background()
	down := func(f *fakeSite, id string) {
		f.mu.Lock()
		f.frontStatus = 503
		f.mu.Unlock()
		for range 3 {
			h.app.CheckReachability(ctx, h.site(id))
		}
	}
	down(clientSite, clientID)
	waitFor(t, "outage mail to Alex", func() bool { return len(mailsTo(srv, "alex@example.com")) == 2 })
	down(ownSite, ownID)
	waitFor(t, "outage mail to the administrator", func() bool { return len(mailsTo(srv, "admin@example.org")) == 1 })
	time.Sleep(300 * time.Millisecond)
	if got := mailsTo(srv, "admin@example.org"); len(got) != 1 || !strings.Contains(got[0], "Eigene Seite") {
		t.Fatalf("administrator mails: %v", got)
	}
	if got := mailsTo(srv, "alex@example.com"); len(got) != 2 || !strings.Contains(got[1], "Seite der Kundin") {
		t.Fatalf("their mails: %v", got)
	}
	var notes struct {
		Items []store.Notification `json:"items"`
	}
	h.must("GET", "/api/notifications", nil, &notes)
	for _, n := range notes.Items {
		if n.SiteID == clientID {
			t.Fatalf("notification of the hidden site under the bell: %+v", n)
		}
	}
	alex.must("GET", "/api/notifications", nil, &notes)
	if len(notes.Items) == 0 || notes.Items[0].SiteID != clientID {
		t.Fatalf("Alex misses the notification: %+v", notes.Items)
	}

	// Shown again: visible, and Alex hears of it.
	h.must("DELETE", "/api/account/hidden/group/"+gid, nil, nil)
	waitFor(t, "mail about showing", func() bool { return len(mailsTo(srv, "alex@example.com")) == 3 })
	if got := mailsTo(srv, "alex@example.com")[2]; !strings.Contains(got, "wieder eingeblendet") {
		t.Fatalf("show mail: %q", got)
	}
	h.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 2 {
		t.Fatalf("group not shown again: %+v", sites)
	}
	if status, _ := h.call("DELETE", "/api/account/hidden/group/"+gid, nil, nil); status != 404 {
		t.Fatalf("showing twice: %d", status)
	}

	// A single site.
	h.must("POST", "/api/account/hidden", map[string]string{"kind": "site", "ref": ownID}, nil)
	h.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != clientID {
		t.Fatalf("hidden site still listed: %+v", sites)
	}
	h.must("GET", "/api/groups", nil, &groups)
	for _, gr := range groups {
		if gr.ID == 1 && gr.SiteCount != 0 {
			t.Fatalf("hidden site still counted: %+v", gr)
		}
	}
	if status, _ := h.call("GET", "/api/sites/"+ownID, nil, nil); status != 404 {
		t.Fatalf("hidden site reachable: %d", status)
	}
	// Alex cannot hide what he does not see.
	if status, _ := alex.call("POST", "/api/account/hidden", map[string]string{"kind": "site", "ref": ownID}, nil); status != 404 {
		t.Fatalf("hiding a foreign site: %d", status)
	}
	h.must("DELETE", "/api/account/hidden/site/"+ownID, nil, nil)
	h.must("GET", "/api/account/hidden", nil, &hidden)
	if len(hidden) != 0 {
		t.Fatalf("hidden list after showing: %+v", hidden)
	}
	raw, _ := json.Marshal(mailsTo(srv, "admin@example.org"))
	if strings.Contains(string(raw), "ausgeblendet") {
		t.Fatalf("the acting account got mails about its own hiding: %s", raw)
	}
}
