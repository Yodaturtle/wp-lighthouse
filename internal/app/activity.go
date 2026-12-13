package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/mail"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// ActivityMinConnector is the first connector that keeps an activity log.
const ActivityMinConnector = "1.5.0"

// EventSiteActivity is a notification about activity on a site that a rule picked out.
const EventSiteActivity = "site_activity"

// ActivityCats are the areas of the activity log.
var ActivityCats = []string{"login", "content", "media", "comments", "users", "settings", "extensions", "core", "files", "tools"}

// activityVias are the ways an activity can come.
var activityVias = []string{"web", "rest", "xmlrpc", "cli", "cron", "app", "lighthouse"}

const (
	// activityPage is how many entries one command fetches.
	activityPage = 500
	// activityPages bounds the pages of one fetch; the rest follows with the next one.
	activityPages = 40
	// activityDataMax bounds the details of an entry as stored.
	activityDataMax = 4000
	// activityBurst: more matches of one rule in one fetch become one notification.
	activityBurst = 10
	// activityDigestMax bounds the entries of a daily summary.
	activityDigestMax = 5000
)

// ActivityReport is where the activity log of a site stands, as its report says.
type ActivityReport struct {
	Head   int64 `json:"head"`
	Oldest int64 `json:"oldest"`
	Days   int   `json:"days"`
}

// activityAnswer is the answer of a site to activity.read.
type activityAnswer struct {
	Head   int64          `json:"head"`
	Oldest int64          `json:"oldest"`
	Items  []activityItem `json:"items"`
}

type activityItem struct {
	ID         int64           `json:"id"`
	T          int64           `json:"t"`
	Kind       string          `json:"kind"`
	Cat        string          `json:"cat"`
	Actor      string          `json:"actor"`
	Via        string          `json:"via"`
	ObjectType string          `json:"object_type"`
	ObjectID   int64           `json:"object_id"`
	Object     string          `json:"object"`
	Data       json.RawMessage `json:"data"`
	Diff       bool            `json:"diff"`
}

var (
	activityKind = regexp.MustCompile(`^[a-z][a-z_]{1,39}$`)
	activityType = regexp.MustCompile(`^[a-z0-9_-]{0,40}$`)
)

// ActivityCapable reports whether the connector of a site keeps an activity log.
func ActivityCapable(site store.Site) bool {
	return repo.CompareVersions(site.ConnectorVersion, ActivityMinConnector) >= 0
}

// activityHead notes where the log of an own site stands and fetches what is new.
func (a *App) activityHead(site store.Site, head int64) {
	if site.RemoteID != 0 || head < 0 {
		return
	}
	a.Store.SetActivityHead(site.ID, head)
	if head > a.Store.ActivityStateOf(site.ID).Seq {
		a.fetchActivitySoon(site.ID)
	}
}

// ActivityPing is the short message a site sends after new activity.
func (a *App) ActivityPing(site store.Site, head int64) {
	if SiteHasCap(site, protocol.CapActivity) {
		a.activityHead(site, head)
	}
}

// fetchActivitySoon fetches the new activity of a site in the background, once at a time.
func (a *App) fetchActivitySoon(siteID string) {
	if _, busy := a.activityBusy.LoadOrStore(siteID, true); busy {
		a.activityAgain.Store(siteID, true)
		return
	}
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer a.activityBusy.Delete(siteID)
		for {
			a.activityAgain.Delete(siteID)
			site, err := a.Store.Site(siteID)
			if err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			_, err = a.FetchActivity(ctx, site)
			cancel()
			if err != nil {
				a.Log.Info("activity not fetched", "site", site.Name, "err", err)
			}
			if _, again := a.activityAgain.Load(siteID); !again {
				return
			}
		}
	}()
}

// FetchActivity fetches the entries of a site after the last one it has and returns how many
// were new. Notifications follow the rules.
func (a *App) FetchActivity(ctx context.Context, site store.Site) (int, error) {
	if site.RemoteID != 0 {
		return 0, nil
	}
	if !SiteHasCap(site, protocol.CapActivity) || !ActivityCapable(site) {
		return 0, nil
	}
	total := 0
	for page := 0; page < activityPages; page++ {
		select {
		case <-a.stop:
			return total, nil
		default:
		}
		state := a.Store.ActivityStateOf(site.ID)
		data, err := a.SendCommand(ctx, site, "activity.read", map[string]any{"after": state.Seq, "limit": activityPage}, systemActor, 2*time.Minute)
		if err != nil {
			a.Store.SetActivityError(site.ID, err.Error())
			return total, err
		}
		var ans activityAnswer
		if err := json.Unmarshal(data, &ans); err != nil {
			a.Store.SetActivityError(site.ID, "@command.wrong_answer")
			return total, &CommandError{"BAD_RESPONSE", "@command.wrong_answer"}
		}
		if len(ans.Items) > activityPage {
			ans.Items = ans.Items[:activityPage]
		}
		entries := []store.Activity{}
		// Entries the site no longer had when they were fetched leave a gap that is noted.
		if state.Seq > 0 && ans.Oldest > state.Seq+1 {
			missing := ans.Oldest - state.Seq - 1
			gapData, _ := json.Marshal(map[string]any{"count": missing})
			entries = append(entries, store.Activity{SiteID: site.ID, SiteName: site.Name, Seq: -ans.Oldest, TS: a.Clock().Unix(), Kind: "gap", Cat: "system", Data: gapData})
		}
		seq := state.Seq
		for _, item := range ans.Items {
			if item.ID <= seq {
				continue
			}
			seq = item.ID
			if e, ok := a.cleanActivity(site, item); ok {
				entries = append(entries, e)
			}
		}
		fresh, err := a.Store.AddActivity(entries)
		if err != nil {
			return total, err
		}
		a.Store.SetActivityFetched(site.ID, seq, ans.Head, "")
		total += len(fresh)
		a.applyActivityRules(site, fresh)
		if len(ans.Items) < activityPage || seq >= ans.Head {
			break
		}
	}
	return total, nil
}

// cleanActivity turns an entry as a site sent it into one that may be stored. What a site says
// is untrusted: bounded, without control characters, known kinds of values only.
func (a *App) cleanActivity(site store.Site, it activityItem) (store.Activity, bool) {
	if it.ID <= 0 || !activityKind.MatchString(it.Kind) || !slices.Contains(ActivityCats, it.Cat) {
		return store.Activity{}, false
	}
	via := it.Via
	if !slices.Contains(activityVias, via) {
		via = ""
	}
	objectType := it.ObjectType
	if !activityType.MatchString(objectType) {
		objectType = ""
	}
	ts, now := it.T, a.Clock().Unix()
	if ts <= 0 || ts > now+3600 {
		ts = now
	}
	return store.Activity{
		SiteID: site.ID, SiteName: site.Name, Seq: it.ID, TS: ts, Kind: it.Kind, Cat: it.Cat,
		Actor: reportText(it.Actor, 60), Via: via, ObjectType: objectType, ObjectID: max(it.ObjectID, 0),
		Object: reportText(it.Object, 200), Data: cleanActivityData(it.Data), Diff: it.Diff,
	}, true
}

// cleanActivityData bounds the details of an entry: an object of at most a few levels, short
// texts, no control characters.
func cleanActivityData(raw json.RawMessage) json.RawMessage {
	var v map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return json.RawMessage("{}")
	}
	out, err := json.Marshal(cleanValue(v, 0))
	if err != nil || len(out) > activityDataMax {
		return json.RawMessage(`{"clipped":true}`)
	}
	return out
}

func cleanValue(v any, depth int) any {
	switch val := v.(type) {
	case map[string]any:
		if depth > 3 {
			return map[string]any{}
		}
		out := map[string]any{}
		n := 0
		for k, x := range val {
			if n >= 40 {
				break
			}
			out[reportText(k, 60)] = cleanValue(x, depth+1)
			n++
		}
		return out
	case []any:
		if depth > 3 {
			return []any{}
		}
		out := []any{}
		for i, x := range val {
			if i >= 40 {
				break
			}
			out = append(out, cleanValue(x, depth+1))
		}
		return out
	case string:
		return reportText(val, 220)
	case float64, bool, nil:
		return val
	}
	return nil
}

// legacyActivity takes over the changes an older connector reports with its inventory.
func (a *App) legacyActivity(site store.Site, events []ReportEvent) {
	entries := []store.Activity{}
	now := a.Clock().Unix()
	// The site lists its notes newest first; they are taken in the order they happened.
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		cat := ""
		switch {
		case strings.HasPrefix(e.Kind, "plugin_"), strings.HasPrefix(e.Kind, "theme_"):
			cat = "extensions"
		case e.Kind == "core_updated":
			cat = "core"
		case e.Kind == "admin_added", e.Kind == "admin_removed":
			cat = "users"
		default:
			continue
		}
		if !eventID.MatchString(e.ID) || e.Time < site.CreatedAt || e.Time > now+3600 || changeSubject(e.Kind, lang.Params{"object": "x"}) == "" {
			continue
		}
		data := map[string]any{}
		if v := reportText(e.Version, 40); v != "" {
			data["version"] = v
		}
		raw, _ := json.Marshal(data)
		entries = append(entries, store.Activity{SiteID: site.ID, SiteName: site.Name, Ref: e.ID, TS: e.Time, Kind: e.Kind, Cat: cat,
			Actor: reportText(e.Actor, 60), Object: reportText(e.Object, 150), Data: raw})
	}
	fresh, err := a.Store.AddActivity(entries)
	if err != nil {
		a.Log.Error("activity not stored", "site", site.Name, "err", err)
		return
	}
	a.applyActivityRules(site, fresh)
}

/* ------------------------------------------------------------------ texts */

// plainText keeps a text of a site from being read as a reference to the language pack.
func plainText(s string) string {
	if strings.HasPrefix(s, "@") {
		return "\u200b" + s
	}
	return s
}

// activityData decodes the details of an entry.
func activityData(e store.Activity) map[string]any {
	var d map[string]any
	if json.Unmarshal(e.Data, &d) != nil || d == nil {
		d = map[string]any{}
	}
	return d
}

func dataString(d map[string]any, key string) string {
	if s, ok := d[key].(string); ok {
		return s
	}
	return ""
}

func dataStrings(v any) []string {
	out := []string{}
	if list, ok := v.([]any); ok {
		for _, x := range list {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// label is the text of a key of the pack, or the value itself when the pack has none.
func label(l *lang.Language, prefix, value string) string {
	if value == "" {
		return ""
	}
	if l.Has(prefix + value) {
		return l.T(prefix+value, nil)
	}
	return plainText(value)
}

// optionLabel names a setting of WordPress, or gives its name when the pack has none.
func optionLabel(l *lang.Language, name string) string {
	key := "activity.o_" + strings.ToLower(name)
	if l.Has(key) {
		return l.T(key, nil)
	}
	return plainText(name)
}

// ObjectText is the object of an entry as it is shown: for settings where they were changed.
func ObjectText(l *lang.Language, e store.Activity) string {
	if e.Cat != "settings" || e.Object == "" {
		return e.Object
	}
	src := e.Object
	switch {
	case strings.HasPrefix(src, "options-"):
		if key := "activity.src_" + strings.TrimPrefix(src, "options-"); l.Has(key) {
			return l.T(key, nil)
		}
		return l.T("activity.src_options", lang.Params{"page": plainText(strings.TrimPrefix(src, "options-"))})
	case strings.HasPrefix(src, "page-"):
		return l.T("activity.src_page", lang.Params{"page": plainText(strings.TrimPrefix(src, "page-"))})
	case strings.HasPrefix(src, "ajax-"):
		return l.T("activity.src_ajax", lang.Params{"action": plainText(strings.TrimPrefix(src, "ajax-"))})
	case src == "customizer", src == "rest", src == "cli":
		return l.T("activity.src_"+src, nil)
	}
	return plainText(src)
}

// shortList joins the first few entries of a list and says how many more there are.
func shortList(l *lang.Language, items []string, limit int) string {
	return shortListMore(l, items, 0, limit)
}

// shortListMore is shortList for a list of which more entries exist than it holds.
func shortListMore(l *lang.Language, items []string, more, limit int) string {
	if len(items) > limit {
		more += len(items) - limit
		items = items[:limit]
	}
	if more <= 0 {
		return strings.Join(items, ", ")
	}
	return l.T("activity.list_more", lang.Params{"list": strings.Join(items, ", "), "count": more})
}

// ActivityText describes what an entry says in a language: the action, without the object.
func ActivityText(l *lang.Language, e store.Activity) string {
	d := activityData(e)
	typ := plainText(dataString(d, "type"))
	if typ == "" {
		typ = l.T("activity.type_default", nil)
	}
	p := lang.Params{"type": typ}
	key := "activity.k_" + e.Kind
	switch e.Kind {
	case "login":
		if e.Via == "lighthouse" {
			if by := dataString(d, "by"); by != "" {
				return l.T("activity.k_login_lighthouse", lang.Params{"by": plainText(by)})
			}
		}
	case "login_failed", "gap":
		n, _ := d["count"].(float64)
		p["count"] = int64(max(n, 1))
	case "user_created":
		if roles := dataStrings(d["roles"]); len(roles) > 0 {
			key = "activity.k_user_created_roles"
			p["roles"] = plainText(strings.Join(roles, ", "))
		}
	case "user_changed":
		changes, _ := d["changes"].(map[string]any)
		names := []string{}
		for _, f := range []string{"email", "display_name", "url", "nicename", "password"} {
			if _, ok := changes[f]; ok {
				names = append(names, l.T("activity.f_"+f, nil))
			}
		}
		p["fields"] = strings.Join(names, ", ")
	case "role_changed":
		from, to := dataStrings(d["from"]), dataStrings(d["to"])
		p["from"], p["to"] = plainText(strings.Join(from, ", ")), plainText(strings.Join(to, ", "))
		if len(from) == 0 {
			p["from"] = "–"
		}
		if len(to) == 0 {
			p["to"] = "–"
		}
	case "app_password_created", "app_password_deleted":
		p["name"] = plainText(dataString(d, "name"))
	case "post_published":
		if s, _ := d["scheduled"].(bool); s {
			key = "activity.k_post_published_scheduled"
		}
	case "post_updated", "media_changed":
		names := []string{}
		for _, f := range dataStrings(d["fields"]) {
			names = append(names, label(l, "activity.f_", f))
		}
		if meta := dataStrings(d["meta"]); len(meta) > 0 {
			names = append(names, l.T("activity.f_meta_n", lang.Params{"count": len(meta)}))
		}
		p["fields"] = shortList(l, names, 4)
	case "term_created", "term_changed", "term_deleted":
		key = "activity.k_post_" + strings.TrimPrefix(e.Kind, "term_")
		if e.Kind == "term_changed" {
			key = "activity.k_term_changed"
		}
	case "comment_status":
		p["from"], p["to"] = label(l, "activity.cs_", dataString(d, "from")), label(l, "activity.cs_", dataString(d, "to"))
	case "settings_changed":
		names := []string{}
		if values, ok := d["values"].(map[string]any); ok {
			keys := make([]string, 0, len(values))
			for k := range values {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				names = append(names, optionLabel(l, k))
			}
		}
		for _, n := range dataStrings(d["names"]) {
			names = append(names, optionLabel(l, n))
		}
		more, _ := d["more"].(float64)
		p["names"] = shortListMore(l, names, int(more), 4)
	}
	if !l.Has(key) {
		return plainText(e.Kind)
	}
	text := l.T(key, p)
	if v := dataString(d, "version"); v != "" && (e.Cat == "extensions" || e.Cat == "core") {
		text += " (" + plainText(v) + ")"
	}
	return text
}

/* ------------------------------------------------------------------ rules */

// ruleAccount is the account an entry is about for the filter of a rule: who acted, or for a
// failed sign-in the account it was tried with.
func ruleAccount(e store.Activity) string {
	if e.Actor == "" && e.Cat == "login" {
		return e.Object
	}
	return e.Actor
}

// RuleMatches reports whether a rule picks out an entry of a site in a group.
func RuleMatches(r store.ActivityRule, e store.Activity, groupID int64) bool {
	if !r.Enabled || e.Kind == "gap" {
		return false
	}
	// A rule of a group covers only the sites in that group, also after a site moved away.
	if r.GroupID != 0 && groupID != r.GroupID {
		return false
	}
	switch r.Scope {
	case "groups":
		if !slices.Contains(r.Groups, groupID) {
			return false
		}
	case "sites":
		if !slices.Contains(r.Sites, e.SiteID) {
			return false
		}
	}
	if len(r.Cats) > 0 && !slices.Contains(r.Cats, e.Cat) {
		return false
	}
	if r.SkipLighthouse && e.Via == "lighthouse" {
		return false
	}
	if r.UsersMode != "" {
		account := strings.ToLower(ruleAccount(e))
		listed := slices.ContainsFunc(r.Users, func(u string) bool { return strings.ToLower(u) == account })
		if (r.UsersMode == "only" && !listed) || (r.UsersMode == "except" && listed) {
			return false
		}
	}
	return true
}

// activityLine is one entry as a line of a notification or summary.
func activityLine(l *lang.Language, e store.Activity, withSite bool) string {
	parts := []string{lang.DateTime(time.Unix(e.TS, 0).In(time.Local))}
	if withSite {
		parts = append(parts, plainText(e.SiteName))
	}
	text := ActivityText(l, e)
	if obj := ObjectText(l, e); obj != "" {
		text += ": " + plainText(obj)
	}
	parts = append(parts, text)
	if e.Actor != "" {
		parts = append(parts, l.T("activity.line_by", lang.Params{"actor": plainText(e.Actor)}))
	}
	return strings.Join(parts, " · ")
}

// applyActivityRules turns new entries into notifications where a rule picks them out.
func (a *App) applyActivityRules(site store.Site, fresh []store.Activity) {
	if len(fresh) == 0 {
		return
	}
	rules, err := a.Store.ActivityRules()
	if err != nil || len(rules) == 0 {
		return
	}
	l := lang.Default()
	for _, r := range rules {
		if r.Delivery == "daily" {
			continue
		}
		matched := []store.Activity{}
		for _, e := range fresh {
			if RuleMatches(r, e, site.GroupID) {
				matched = append(matched, e)
			}
		}
		if len(matched) == 0 {
			continue
		}
		var n Note
		if len(matched) > activityBurst {
			lines := []string{}
			for i, e := range matched {
				if i >= 30 {
					lines = append(lines, l.T("activity.more_entries", lang.Params{"count": len(matched) - i}))
					break
				}
				lines = append(lines, activityLine(l, e, false))
			}
			n = Note{Event: EventSiteActivity, Level: LevelInfo, Site: &site, At: matched[len(matched)-1].TS,
				Subject: l.T("activity.note_burst", lang.Params{"count": len(matched), "site": site.Name}),
				Body:    strings.Join(lines, "\n"), Ref: fmt.Sprintf("actb:%d:%s", r.ID, activityRef(site, matched[0]))}
			a.deliverActivity(r, n)
			continue
		}
		for _, e := range matched {
			level := LevelInfo
			if e.Kind == "login_failed" || e.Kind == "file_edited" {
				level = LevelWarn
			}
			text := ActivityText(l, e)
			if obj := ObjectText(l, e); obj != "" {
				text += ": " + plainText(obj)
			}
			n = Note{Event: EventSiteActivity, Level: level, Site: &site, At: e.TS, Actor: e.Actor,
				Subject: l.T("activity.note_subject", lang.Params{"site": site.Name, "text": text}),
				Body:    activityLine(l, e, true), Ref: "act:" + activityRef(site, e)}
			a.deliverActivity(r, n)
		}
	}
}

// activityRef names an entry in the reference of a notification: by its number, and for a site
// of a coupled instance with the site, as the number is the one of the owning instance.
func activityRef(site store.Site, e store.Activity) string {
	if site.RemoteID != 0 {
		return fmt.Sprintf("%s:%d", site.ID, e.ID)
	}
	return strconv.FormatInt(e.ID, 10)
}

// deliverActivity stores a notification of a rule and sends it by mail as the rule says.
func (a *App) deliverActivity(r store.ActivityRule, n Note) {
	row := store.Notification{TS: n.At, Event: n.Event, Level: n.Level, Subject: clipText(strings.Join(strings.Fields(n.Subject), " "), 300), Body: clipText(n.Body, 6000), Actor: n.Actor, Ref: n.Ref}
	if n.Site != nil {
		row.SiteID, row.SiteName = n.Site.ID, n.Site.Name
	}
	a.Store.AddNotification(row)
	if r.Delivery != "now" {
		return
	}
	a.mailRule(r, n)
}

// mailRule sends a notification to the recipients of a rule: its own addresses, or the
// recipients of the notifications with the recipients of the groups; for a rule of a group only
// the recipients of the groups.
func (a *App) mailRule(r store.ActivityRule, n Note) {
	if strings.TrimSpace(r.Recipients) == "" {
		general := a.NotifySettings().To
		if r.GroupID != 0 {
			general = ""
		}
		a.spread(n, general)
		return
	}
	to, err := mail.ParseRecipients(r.Recipients)
	if err != nil || len(to) == 0 {
		return
	}
	body, ok := n.text(func(string, int64) bool { return true }, false)
	if ok {
		a.Mail(MailContext{Trigger: "notify." + n.Event, Actor: systemActor}, to, n.Subject, body)
	}
}

// activityDigestTick sends the daily summaries that are due.
func (a *App) activityDigestTick() {
	rules, err := a.Store.ActivityRules()
	if err != nil {
		return
	}
	now := a.Clock().In(time.Local)
	for _, r := range rules {
		if !r.Enabled || r.Delivery != "daily" {
			continue
		}
		due := time.Date(now.Year(), now.Month(), now.Day(), r.Hour, 0, 0, 0, time.Local)
		if now.Before(due) || r.DigestAt >= due.Unix() {
			continue
		}
		a.sendDigest(r, now)
	}
}

// sendDigest sends the summary of a rule with what happened since the last one.
func (a *App) sendDigest(r store.ActivityRule, now time.Time) {
	last := a.Store.LastActivityID()
	entries, err := a.Store.ActivityList(store.ActivityFilter{After: r.DigestFrom, Before: last + 1, Oldest: true, Limit: activityDigestMax})
	if err != nil {
		return
	}
	matched := []store.Activity{}
	for _, e := range entries {
		if RuleMatches(r, e, e.GroupID) {
			matched = append(matched, e)
		}
	}
	upto := last
	if len(entries) == activityDigestMax {
		upto = entries[len(entries)-1].ID
	}
	matched = append(matched, a.remoteDigest(r)...)
	a.Store.SetRuleDigest(r.ID, upto, now.Unix())
	if len(matched) == 0 {
		return
	}
	l := lang.Default()
	body := func(keep Keep) (string, int) {
		bySite := map[string][]string{}
		order := []string{}
		count := 0
		for _, e := range matched {
			if !keep(e.SiteID, e.GroupID) {
				continue
			}
			if _, seen := bySite[e.SiteID]; !seen {
				order = append(order, e.SiteID)
			}
			bySite[e.SiteID] = append(bySite[e.SiteID], "  "+activityLine(l, e, false))
			count++
		}
		parts := []string{}
		for _, id := range order {
			name := id
			for _, e := range matched {
				if e.SiteID == id {
					name = e.SiteName
					break
				}
			}
			parts = append(parts, plainText(name)+"\n"+strings.Join(bySite[id], "\n"))
		}
		return strings.Join(parts, "\n\n"), count
	}
	all, count := body(func(string, int64) bool { return true })
	n := Note{Event: EventSiteActivity, Level: LevelInfo, At: now.Unix(),
		Subject: l.T("activity.digest_subject", lang.Params{"count": count, "rule": ruleName(l, r), "date": lang.Date(now)}),
		Body:    all, Ref: fmt.Sprintf("actd:%d:%d", r.ID, upto),
		Text: func(keep Keep, scoped bool) (string, bool) {
			text, n := body(keep)
			return text, n > 0
		}}
	a.mailRule(r, n)
}

// ruleName is the name of a rule; the rule taken over from the former switch has the default name.
func ruleName(l *lang.Language, r store.ActivityRule) string {
	if r.Name == "" {
		return l.T("activity.rule_default", nil)
	}
	return r.Name
}

// ActivityRuleInput is a rule as it is entered.
type ActivityRuleInput struct {
	Name           string   `json:"name"`
	Enabled        bool     `json:"enabled"`
	Scope          string   `json:"scope"`
	Groups         []int64  `json:"groups"`
	Sites          []string `json:"sites"`
	Cats           []string `json:"cats"`
	UsersMode      string   `json:"users_mode"`
	Users          []string `json:"users"`
	SkipLighthouse bool     `json:"skip_lighthouse"`
	Delivery       string   `json:"delivery"`
	Hour           int      `json:"hour"`
	Recipients     string   `json:"recipients"`
	GroupID        int64    `json:"group_id"`
}

// SaveActivityRule creates (id 0) or changes a rule.
func (a *App) SaveActivityRule(id int64, in ActivityRuleInput, actor, ip string) (store.ActivityRule, error) {
	r := store.ActivityRule{ID: id}
	if id != 0 {
		old, err := a.Store.ActivityRuleByID(id)
		if err != nil {
			return r, Fail(http.StatusNotFound, "NOT_FOUND", "errors.not_found")
		}
		r = old
	}
	r.Name = strings.TrimSpace(in.Name)
	if r.Name == "" || len([]rune(r.Name)) > 120 {
		return r, Invalid("activity.rule_name_invalid")
	}
	r.Enabled, r.SkipLighthouse = in.Enabled, in.SkipLighthouse
	switch in.Scope {
	case "all":
		r.Groups, r.Sites = []int64{}, []string{}
	case "groups":
		if len(in.Groups) == 0 {
			return r, Invalid("activity.rule_groups_missing")
		}
		r.Groups, r.Sites = slices.Compact(slices.Sorted(slices.Values(in.Groups))), []string{}
	case "sites":
		if len(in.Sites) == 0 {
			return r, Invalid("activity.rule_sites_missing")
		}
		r.Sites, r.Groups = slices.Compact(slices.Sorted(slices.Values(in.Sites))), []int64{}
	default:
		return r, Invalid("activity.rule_scope_invalid")
	}
	r.Scope = in.Scope
	// A rule of a group covers the whole group or some of its sites.
	if in.GroupID != 0 {
		switch r.Scope {
		case "groups":
			if len(r.Groups) != 1 || r.Groups[0] != in.GroupID {
				return r, Invalid("activity.rule_scope_invalid")
			}
		case "sites":
			for _, id := range r.Sites {
				if site, err := a.Store.Site(id); err != nil || site.GroupID != in.GroupID {
					return r, Invalid("activity.rule_sites_missing")
				}
			}
		default:
			return r, Invalid("activity.rule_scope_invalid")
		}
	}
	r.GroupID = in.GroupID
	r.Cats = []string{}
	for _, c := range in.Cats {
		if slices.Contains(ActivityCats, c) && !slices.Contains(r.Cats, c) {
			r.Cats = append(r.Cats, c)
		}
	}
	switch in.UsersMode {
	case "":
		r.Users = []string{}
	case "only", "except":
		r.Users = []string{}
		for _, u := range in.Users {
			if u = reportText(u, 60); u != "" && !slices.Contains(r.Users, u) {
				r.Users = append(r.Users, u)
			}
		}
		if len(r.Users) == 0 {
			return r, Invalid("activity.rule_users_missing")
		}
	default:
		return r, Invalid("activity.rule_users_invalid")
	}
	r.UsersMode = in.UsersMode
	if !slices.Contains([]string{"now", "bell", "daily"}, in.Delivery) || in.Hour < 0 || in.Hour > 23 {
		return r, Invalid("activity.rule_delivery_invalid")
	}
	r.Delivery, r.Hour = in.Delivery, in.Hour
	r.Recipients = strings.TrimSpace(in.Recipients)
	if r.Recipients != "" {
		if _, err := mail.ParseRecipients(r.Recipients); err != nil {
			return r, Invalid("mail_settings.invalid_recipients")
		}
	}
	if id == 0 {
		r.CreatedBy = actor
		// A summary starts with what comes after the rule was made.
		r.DigestFrom, r.DigestAt = a.Store.LastActivityID(), a.Clock().Unix()
	}
	newID, err := a.Store.SaveActivityRule(r)
	if err != nil {
		return r, err
	}
	r.ID = newID
	key := "auditlog.activity_rule_changed"
	if id == 0 {
		key = "auditlog.activity_rule_created"
	}
	a.Store.Audit(actor, ip, "activity.rule", r.Name, lang.Ref(key, lang.Params{"name": r.Name}))
	return a.Store.ActivityRuleByID(newID)
}

// DeleteActivityRule removes a rule.
func (a *App) DeleteActivityRule(id int64, actor, ip string) error {
	r, err := a.Store.ActivityRuleByID(id)
	if err != nil {
		return Fail(http.StatusNotFound, "NOT_FOUND", "errors.not_found")
	}
	if err := a.Store.DeleteActivityRule(id); err != nil {
		return err
	}
	name := ruleName(lang.Default(), r)
	a.Store.Audit(actor, ip, "activity.rule", name, lang.Ref("auditlog.activity_rule_deleted", lang.Params{"name": name}))
	return nil
}

// migrateActivityRules turns the former switch for changes made on sites into a rule, once.
func (a *App) migrateActivityRules() {
	if a.Store.Setting("activity_rules_migrated", "") == "1" {
		return
	}
	delivery := "bell"
	if a.Store.Setting("notify_changes", "0") == "1" {
		delivery = "now"
	}
	// The name stays empty: the default name is shown in the language of the reader.
	r := store.ActivityRule{Name: "", Enabled: true, Scope: "all", Groups: []int64{}, Sites: []string{},
		Cats: []string{"extensions", "core", "users"}, Users: []string{}, SkipLighthouse: true, Delivery: delivery, Hour: 7,
		DigestFrom: a.Store.LastActivityID(), DigestAt: a.Clock().Unix(), CreatedBy: systemActor}
	if _, err := a.Store.SaveActivityRule(r); err != nil {
		a.Log.Error("activity rule not created", "err", err)
		return
	}
	a.Store.SetSetting("activity_rules_migrated", "1")
}

/* ------------------------------------------------------------------ views */

// ActivityView is an entry with its texts in the language of the reader.
type ActivityView struct {
	store.Activity
	Text       string `json:"text"`
	ObjectText string `json:"object_text"`
}

// ActivitySiteState says whether and how far a site delivers its activity.
type ActivitySiteState struct {
	Connector bool  `json:"connector"`
	Granted   bool  `json:"granted"`
	Diff      bool  `json:"diff"`
	Seq       int64 `json:"seq"`
	Head      int64 `json:"head"`
	FetchedAt int64 `json:"fetched_at"`
	// Error is the reason the last fetch failed.
	Error string `json:"error"`
	Min   string `json:"min"`
}

// ActivityPage is a page of the activity log.
type ActivityPage struct {
	Items  []ActivityView     `json:"items"`
	Total  int                `json:"total"`
	Actors []string           `json:"actors"`
	State  *ActivitySiteState `json:"state,omitempty"`
}

// queryValues takes the non-empty values of a repeated parameter, each cut to n characters, at
// most 50 of them.
func queryValues(values []string, n int) []string {
	out := []string{}
	for _, v := range values {
		if v = reportText(v, n); v != "" && len(out) < 50 {
			out = append(out, v)
		}
	}
	return out
}

// ActivityQuery reads a filter of the activity log from the query of a request: q, cat and actor
// (each may repeat), days, limit and offset.
func ActivityQuery(q url.Values) store.ActivityFilter {
	num := func(key string) int {
		n, _ := strconv.Atoi(q.Get(key))
		return max(n, 0)
	}
	limit := num("limit")
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	f := store.ActivityFilter{Cats: queryValues(q["cat"], 20), Actors: queryValues(q["actor"], 60), Query: reportText(q.Get("q"), 100), Limit: limit, Offset: num("offset")}
	if days := num("days"); days > 0 && days <= 3650 {
		f.Since = time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	}
	// A coupled instance asks for what is new after an entry or a time, oldest first.
	if after, _ := strconv.ParseInt(q.Get("after"), 10, 64); after > 0 {
		f.After = after
	}
	if since, _ := strconv.ParseInt(q.Get("since"), 10, 64); since > 0 {
		f.Since = since
	}
	f.Oldest = q.Get("oldest") == "1"
	return f
}

// activityQueryString writes a filter back as the query of a request.
func activityQueryString(q url.Values) string {
	out := url.Values{}
	for _, k := range []string{"q", "cat", "actor", "days", "limit", "offset", "after", "since", "oldest"} {
		for _, v := range q[k] {
			out.Add(k, v)
		}
	}
	return out.Encode()
}

// ActivityViews renders entries in a language.
func ActivityViews(l *lang.Language, list []store.Activity) []ActivityView {
	out := make([]ActivityView, 0, len(list))
	for _, e := range list {
		out = append(out, ActivityView{Activity: e, Text: ActivityText(l, e), ObjectText: ObjectText(l, e)})
	}
	return out
}

// ListActivity returns a page of the log of some sites (nil: all), newest first.
func (a *App) ListActivity(l *lang.Language, sites []string, f store.ActivityFilter) (ActivityPage, error) {
	f.Sites = sites
	list, err := a.Store.ActivityList(f)
	if err != nil {
		return ActivityPage{}, err
	}
	page := ActivityPage{Items: ActivityViews(l, list)}
	if page.Total, err = a.Store.ActivityCount(f); err != nil {
		return page, err
	}
	page.Actors, _ = a.Store.ActivityActors(sites)
	return page, nil
}

// SiteActivity returns a page of the log of one site; for a site of a coupled instance from there.
func (a *App) SiteActivity(ctx context.Context, l *lang.Language, site store.Site, q url.Values, actor string) (ActivityPage, error) {
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return ActivityPage{}, err
		}
		var out ActivityPage
		err = a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/activity?"+activityQueryString(q), nil, &out, actor)
		if unknownEndpoint(err) {
			return ActivityPage{}, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "1.8.0"})
		}
		if out.Items == nil {
			out.Items = []ActivityView{}
		}
		if out.Actors == nil {
			out.Actors = []string{}
		}
		return out, err
	}
	page, err := a.ListActivity(l, []string{site.ID}, ActivityQuery(q))
	if err != nil {
		return page, err
	}
	st := a.Store.ActivityStateOf(site.ID)
	page.State = &ActivitySiteState{Connector: ActivityCapable(site), Granted: SiteHasCap(site, protocol.CapActivity), Diff: SiteHasCap(site, protocol.CapContent),
		Seq: st.Seq, Head: st.Head, FetchedAt: st.FetchedAt, Error: st.Error, Min: ActivityMinConnector}
	return page, nil
}

// RefreshActivity fetches the new activity of a site at once.
func (a *App) RefreshActivity(ctx context.Context, site store.Site, actor string) (int, error) {
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return 0, err
		}
		var out struct {
			New int `json:"new"`
		}
		err = a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/activity/fetch", map[string]any{}, &out, actor)
		if unknownEndpoint(err) {
			return 0, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "1.8.0"})
		}
		return out.New, err
	}
	if !ActivityCapable(site) {
		return 0, FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.manage_connector_too_old", lang.Params{"min": ActivityMinConnector})
	}
	if !SiteHasCap(site, protocol.CapActivity) {
		return 0, Fail(http.StatusConflict, "NOT_ALLOWED", "activity.not_granted")
	}
	if _, busy := a.activityBusy.LoadOrStore(site.ID, true); busy {
		// A fetch runs already; it is asked to look once more when it ends.
		a.activityAgain.Store(site.ID, true)
		return 0, nil
	}
	defer a.activityBusy.Delete(site.ID)
	return a.FetchActivity(ctx, site)
}

// ActivityDiff fetches the comparison of the text of an entry from its site.
func (a *App) ActivityDiff(ctx context.Context, site store.Site, id int64, actor string) (json.RawMessage, error) {
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out struct {
			Diff json.RawMessage `json:"diff"`
		}
		err = a.remoteCall(ctx, ri, http.MethodGet, fmt.Sprintf("/sites/%s/activity/%d/diff", site.RemoteSiteID, id), nil, &out, actor)
		if unknownEndpoint(err) {
			return nil, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "1.8.0"})
		}
		return out.Diff, err
	}
	e, err := a.Store.ActivityEntry(id)
	if err != nil || e.SiteID != site.ID || !e.Diff || e.Seq <= 0 {
		return nil, Fail(http.StatusNotFound, "NOT_FOUND", "errors.not_found")
	}
	if !SiteHasCap(site, protocol.CapContent) {
		return nil, Fail(http.StatusConflict, "NOT_ALLOWED", "activity.diff_not_granted")
	}
	data, err := a.SendCommand(ctx, site, "activity.diff", map[string]any{"id": e.Seq}, actor, time.Minute)
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && ce.Code == "NOT_FOUND" {
			return nil, Fail(http.StatusNotFound, "NOT_FOUND", "activity.diff_gone")
		}
		return nil, err
	}
	var ans struct {
		Diff json.RawMessage `json:"diff"`
	}
	if json.Unmarshal(data, &ans) != nil || len(ans.Diff) == 0 {
		return nil, &CommandError{"BAD_RESPONSE", "@command.wrong_answer"}
	}
	return ans.Diff, nil
}
