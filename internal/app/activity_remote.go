package app

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

const (
	// remoteActivityPage is how many entries one request to a coupled instance asks for.
	remoteActivityPage = 200
	// remoteActivityPages bounds the requests for one site in one go.
	remoteActivityPages = 5
)

// ruleCovers reports whether a rule can pick out entries of a site at all.
func ruleCovers(r store.ActivityRule, site store.Site) bool {
	if !r.Enabled || (r.GroupID != 0 && site.GroupID != r.GroupID) {
		return false
	}
	switch r.Scope {
	case "groups":
		return slices.Contains(r.Groups, site.GroupID)
	case "sites":
		return slices.Contains(r.Sites, site.ID)
	}
	return true
}

// cleanRemoteActivity takes over an entry a coupled instance listed for a copied site, bounded
// like an entry of a site.
func (a *App) cleanRemoteActivity(site store.Site, e store.Activity) (store.Activity, bool) {
	gap := e.Kind == "gap" && e.Cat == "system"
	if e.ID <= 0 || !activityKind.MatchString(e.Kind) || (!gap && !slices.Contains(ActivityCats, e.Cat)) {
		return store.Activity{}, false
	}
	if !slices.Contains(activityVias, e.Via) {
		e.Via = ""
	}
	if !activityType.MatchString(e.ObjectType) {
		e.ObjectType = ""
	}
	if now := a.Clock().Unix(); e.TS <= 0 || e.TS > now+3600 {
		e.TS = now
	}
	e.SiteID, e.SiteName, e.GroupID = site.ID, site.Name, site.GroupID
	e.Actor, e.Object = reportText(e.Actor, 60), reportText(e.Object, 200)
	e.ObjectID = max(e.ObjectID, 0)
	e.Data = cleanActivityData(e.Data)
	e.Diff = false
	return e, true
}

// remoteActivityItems fetches entries of a copied site from its instance, oldest first: those
// after an entry, or with after 0 those since a time (since 0: all).
func (a *App) remoteActivityItems(ctx context.Context, ri store.RemoteInstance, site store.Site, after, since int64) ([]store.Activity, error) {
	out := []store.Activity{}
	for range remoteActivityPages {
		q := url.Values{"oldest": {"1"}, "limit": {strconv.Itoa(remoteActivityPage)}}
		if after > 0 {
			q.Set("after", strconv.FormatInt(after, 10))
		} else if since > 0 {
			q.Set("since", strconv.FormatInt(since, 10))
		}
		var res ActivityPage
		if err := a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/activity?"+q.Encode(), nil, &res, systemActor); err != nil {
			return out, err
		}
		items := []store.Activity{}
		for _, v := range res.Items {
			// An instance that does not know the query lists its newest entries; only what is new counts.
			if (after > 0 && v.ID <= after) || (after == 0 && since > 0 && v.TS < since) {
				continue
			}
			if e, ok := a.cleanRemoteActivity(site, v.Activity); ok {
				items = append(items, e)
			}
		}
		slices.SortFunc(items, func(x, y store.Activity) int { return int(x.ID - y.ID) })
		out = append(out, items...)
		if len(res.Items) < remoteActivityPage || len(items) == 0 {
			break
		}
		after = items[len(items)-1].ID
	}
	return out, nil
}

// remoteActivity notifies about what is new on the copied sites of a coupled instance that a
// rule covers. The entries stay in the owning instance; only how far they were read is kept.
func (a *App) remoteActivity(ctx context.Context, ri store.RemoteInstance) {
	rules, err := a.Store.ActivityRules()
	if err != nil {
		return
	}
	instant := []store.ActivityRule{}
	for _, r := range rules {
		if r.Enabled && r.Delivery != "daily" {
			instant = append(instant, r)
		}
	}
	sites, err := a.Store.RemoteSites(ri.ID)
	if err != nil {
		return
	}
	for _, site := range sites {
		st := a.Store.ActivityStateOf(site.ID)
		covered := site.RemoteLevel >= int(auth.LevelManage) && slices.ContainsFunc(instant, func(r store.ActivityRule) bool { return ruleCovers(r, site) })
		if !covered {
			if st.FetchedAt != 0 {
				a.Store.ResetActivityState(site.ID)
			}
			continue
		}
		if _, busy := a.activityBusy.LoadOrStore(site.ID, true); busy {
			continue
		}
		a.remoteActivitySite(ctx, ri, site, st)
		a.activityBusy.Delete(site.ID)
	}
}

// remoteActivitySite reads what is new on one copied site and applies the rules to it. The first
// look only notes where the log stands, so nothing from before turns into notifications.
func (a *App) remoteActivitySite(ctx context.Context, ri store.RemoteInstance, site store.Site, st store.ActivityState) {
	if st.FetchedAt == 0 {
		var res ActivityPage
		if err := a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/activity?limit=1", nil, &res, systemActor); err != nil {
			a.Store.SetActivityError(site.ID, err.Error())
			return
		}
		var seq int64
		for _, v := range res.Items {
			seq = max(seq, v.ID)
		}
		a.Store.SetActivityFetched(site.ID, seq, seq, "")
		return
	}
	items, err := a.remoteActivityItems(ctx, ri, site, st.Seq, 0)
	if len(items) > 0 {
		last := items[len(items)-1].ID
		a.Store.SetActivityFetched(site.ID, last, last, "")
		a.applyActivityRules(site, items)
	}
	if err != nil {
		a.Store.SetActivityError(site.ID, err.Error())
	} else if len(items) == 0 {
		a.Store.SetActivityFetched(site.ID, st.Seq, st.Seq, "")
	}
}

// remoteDigest fetches for the daily summary of a rule what is new on the copied sites it covers.
// The first summary of a site takes what came since the last summary of the rule.
func (a *App) remoteDigest(r store.ActivityRule) []store.Activity {
	sites, err := a.Store.Sites()
	if err != nil {
		return nil
	}
	out := []store.Activity{}
	for _, site := range sites {
		if site.RemoteID == 0 || site.RemoteLevel < int(auth.LevelManage) || !ruleCovers(r, site) {
			continue
		}
		ri, err := a.remoteOf(site)
		if err != nil {
			continue
		}
		after, known := a.Store.RuleRemoteSeq(r.ID, site.ID)
		since := int64(0)
		if !known {
			since = r.DigestAt
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		items, err := a.remoteActivityItems(ctx, ri, site, after, since)
		cancel()
		if len(items) > 0 {
			a.Store.SetRuleRemoteSeq(r.ID, site.ID, items[len(items)-1].ID)
		}
		if err != nil && len(items) == 0 {
			continue
		}
		for _, e := range items {
			if RuleMatches(r, e, site.GroupID) {
				out = append(out, e)
			}
		}
	}
	return out
}
