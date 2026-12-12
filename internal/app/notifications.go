package app

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"lighthouse/internal/lang"
	"lighthouse/internal/mail"
	"lighthouse/internal/store"
)

// Events a site reports about itself.
const (
	EventSiteChange = "site_change" // a change made on the site without Lighthouse
	EventSiteMail   = "site_mail"   // an e-mail of WordPress the site reports instead of sending it
)

// Levels of a notification.
const (
	LevelInfo  = "info"
	LevelOK    = "ok"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Note is something Lighthouse tells its users: it appears under the bell and, where its event
// is switched on, goes to the recipients of the notifications by mail.
type Note struct {
	Event   string
	Level   string
	Site    *store.Site
	Subject string
	Body    string
	Actor   string
	// Ref tells the events of one site apart; a note with a ref the site already has is dropped.
	Ref string
	At  int64
	// Group is the group a note without a site is about, when it is about exactly one.
	Group int64
	// Text builds the body for a recipient who sees only some sites: keep tells which, scoped
	// says that the recipient gets nothing that is not about one of them. Without it the body
	// goes as it is, to recipients who see the site of the note.
	Text func(keep Keep, scoped bool) (string, bool)
}

// Keep tells whether a recipient may hear about a site, given with its group.
type Keep func(siteID string, groupID int64) bool

// announce stores a note and sends it by mail where its event is switched on. It reports
// whether the note was new.
func (a *App) announce(n Note) bool {
	if n.Level == "" {
		n.Level = LevelInfo
	}
	row := store.Notification{TS: n.At, Event: n.Event, Level: n.Level, Subject: clipText(strings.Join(strings.Fields(n.Subject), " "), 300), Body: clipText(n.Body, 6000), Actor: n.Actor, Ref: n.Ref, GroupID: n.Group}
	if n.Site != nil {
		row.SiteID, row.SiteName, row.GroupID = n.Site.ID, n.Site.Name, 0
	}
	if _, fresh, err := a.Store.AddNotification(row); err != nil || !fresh {
		return false
	}
	s := a.NotifySettings()
	on := map[string]bool{EventJobFailed: s.JobFailed, EventAuto: s.Auto, EventReach: s.Reach, EventFindings: s.Findings, EventAdvisory: true,
		EventSiteChange: s.Changes, EventSiteMail: s.SiteMail}
	if !on[n.Event] {
		return true
	}
	a.spread(n, s.To)
	return true
}

// text is the body of a note for a recipient, and whether the recipient gets the note at all.
func (n Note) text(keep Keep, scoped bool) (string, bool) {
	if n.Text != nil {
		return n.Text(keep, scoped)
	}
	if n.Site != nil {
		return n.Body, keep(n.Site.ID, n.Site.GroupID)
	}
	return n.Body, !scoped
}

// spread sends a note to the recipients of the notifications and to the further recipients of
// the groups. Whoever has hidden a group or site for their account hears nothing about it; the
// recipients of a group hear only about its sites.
func (a *App) spread(n Note, general string) {
	mc := MailContext{Trigger: "notify." + n.Event, Actor: systemActor}
	hiddenGroups, hiddenSites := a.Store.HiddenByUser()
	owners := map[string][]int64{}
	if len(hiddenGroups) > 0 || len(hiddenSites) > 0 {
		users, _ := a.Store.Users()
		for _, u := range users {
			if u.Email != "" {
				owners[strings.ToLower(u.Email)] = append(owners[strings.ToLower(u.Email)], u.ID)
			}
		}
	}
	// hides tells whether one of the accounts with this address has hidden the site.
	hides := func(addr, siteID string, groupID int64) bool {
		for _, uid := range owners[strings.ToLower(addr)] {
			if hiddenGroups[uid][groupID] || hiddenSites[uid][siteID] {
				return true
			}
		}
		return false
	}
	sent := map[string]bool{}
	to, _ := mail.ParseRecipients(general)
	var plain []string
	for _, addr := range to {
		sent[strings.ToLower(addr)] = true
		if len(owners[strings.ToLower(addr)]) == 0 {
			plain = append(plain, addr)
			continue
		}
		if body, ok := n.text(func(siteID string, groupID int64) bool { return !hides(addr, siteID, groupID) }, false); ok {
			a.Mail(mc, []string{addr}, n.Subject, body)
		}
	}
	if len(plain) > 0 {
		if body, ok := n.text(func(string, int64) bool { return true }, false); ok {
			a.Mail(mc, plain, n.Subject, body)
		}
	}
	groups, _ := a.Store.Groups()
	scope := map[string]map[int64]bool{}
	var order []string
	for _, g := range groups {
		list, _ := mail.ParseRecipients(g.NotifyTo)
		for _, addr := range list {
			key := strings.ToLower(addr)
			if sent[key] {
				continue // the general recipients already hear about every site they have not hidden
			}
			if scope[key] == nil {
				scope[key] = map[int64]bool{}
				order = append(order, addr)
			}
			scope[key][g.ID] = true
		}
	}
	for _, addr := range order {
		mine := scope[strings.ToLower(addr)]
		if body, ok := n.text(func(siteID string, groupID int64) bool { return mine[groupID] && !hides(addr, siteID, groupID) }, true); ok {
			a.Mail(mc, []string{addr}, n.Subject, body)
		}
	}
}

// notifySite announces something about a site.
func (a *App) notifySite(event, level string, site store.Site, subject, body string) {
	a.announce(Note{Event: event, Level: level, Site: &site, Subject: subject, Body: body})
}

// NotificationLimit is how many notifications a list holds at most.
const NotificationLimit = 500

// maxReportEvents bounds the events of one report.
const maxReportEvents = 100

// ReportEvent is an event a site reports: a change made there without Lighthouse, or an e-mail
// of WordPress it reports instead of sending it.
type ReportEvent struct {
	ID      string `json:"id"`
	Time    int64  `json:"t"`
	Kind    string `json:"kind"`
	Object  string `json:"object"`
	Version string `json:"version"`
	Actor   string `json:"actor"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

var eventID = regexp.MustCompile(`^[a-z0-9]{8,32}$`)

// changeSubject builds the subject of a change from fixed texts; what the site names is only
// ever a parameter of them.
func changeSubject(kind string, p lang.Params) string {
	switch kind {
	case "plugin_installed":
		return lang.T("notifications.plugin_installed", p)
	case "plugin_activated":
		return lang.T("notifications.plugin_activated", p)
	case "plugin_deactivated":
		return lang.T("notifications.plugin_deactivated", p)
	case "plugin_deleted":
		return lang.T("notifications.plugin_deleted", p)
	case "plugin_updated":
		return lang.T("notifications.plugin_updated", p)
	case "theme_installed":
		return lang.T("notifications.theme_installed", p)
	case "theme_switched":
		return lang.T("notifications.theme_switched", p)
	case "theme_deleted":
		return lang.T("notifications.theme_deleted", p)
	case "theme_updated":
		return lang.T("notifications.theme_updated", p)
	case "core_updated":
		return lang.T("notifications.core_updated", p)
	case "admin_added":
		return lang.T("notifications.admin_added", p)
	case "admin_removed":
		return lang.T("notifications.admin_removed", p)
	}
	return ""
}

// mailKind names the kind of a reported e-mail.
func mailKind(kind string) string {
	switch kind {
	case "updates":
		return lang.T("notifications.mail_updates", nil)
	case "new_user":
		return lang.T("notifications.mail_new_user", nil)
	case "password_reset":
		return lang.T("notifications.mail_password_reset", nil)
	case "comments":
		return lang.T("notifications.mail_comments", nil)
	}
	return ""
}

// multilineText is reportText for a text of several lines: line breaks stay.
func multilineText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\n') || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")))
	return clipText(s, limit)
}

// clipText shortens a text to a number of characters; line breaks stay.
func clipText(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

// siteEvents turns the events of a report into notifications. Everything a site says is taken
// as untrusted text: bounded, without control characters, and only as a parameter of fixed
// texts. Events from before the site came to Lighthouse are left out.
func (a *App) siteEvents(site store.Site, events []ReportEvent) {
	if len(events) > maxReportEvents {
		events = events[:maxReportEvents]
	}
	now := a.Clock().Unix()
	// The site lists its notes newest first; they are taken in the order they happened.
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if !eventID.MatchString(e.ID) || e.Time < site.CreatedAt || e.Time > now+int64(time.Hour/time.Second) {
			continue
		}
		object, version, actor := reportText(e.Object, 150), reportText(e.Version, 40), reportText(e.Actor, 60)
		note := Note{Site: &site, Ref: e.ID, At: e.Time, Actor: actor}
		if e.Kind == "mail" {
			kind := mailKind(object)
			if kind == "" {
				continue
			}
			note.Event = EventSiteMail
			note.Subject = lang.T("notifications.mail_subject", lang.Params{"kind": kind, "subject": reportText(e.Subject, 200)})
			note.Body = multilineText(e.Text, 3000)
		} else {
			if version != "" {
				object += " " + version
			}
			note.Event = EventSiteChange
			note.Subject = changeSubject(e.Kind, lang.Params{"object": object})
			if note.Subject == "" || object == "" {
				continue
			}
			if actor != "" {
				note.Body = lang.T("notifications.changed_by", lang.Params{"actor": actor, "site": site.Name})
			} else {
				note.Body = lang.T("notifications.changed_on", lang.Params{"site": site.Name})
			}
		}
		a.announce(note)
	}
}
