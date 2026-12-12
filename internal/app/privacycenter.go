package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
	"lighthouse/internal/privacy"
	"lighthouse/internal/privacyreport"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// PrivacyFetch is the job item that reads the privacy reports the plugins of a site show in
// their settings; the site receives it as settings.list.
const PrivacyFetch = "privacyreports.fetch"

// privacyInterval is how often the stored privacy reports are read again by themselves.
const privacyInterval = 24 * time.Hour

// privacyAllowed says why the privacy reports of a site cannot be read, or "" when they can.
func privacyAllowed(site store.Site) string {
	switch {
	case site.Status != "paired":
		return "@privacy.reason_not_paired"
	case !SiteHasCap(site, protocol.CapSettings):
		return "@privacy.reason_no_settings"
	}
	return ""
}

// PrivacyMinConnector is the first connector that hands out structured privacy reports.
const PrivacyMinConnector = "0.37.0"

// PrivacyCommand is the command that asks a site for the privacy reports of its plugins.
const PrivacyCommand = "settings.privacy"

// privacyCommand is what a site is asked for its privacy reports with: the command of its
// own, or the settings forms for a connector that does not know it yet.
func privacyCommand(site store.Site) string {
	if repo.CompareVersions(site.ConnectorVersion, PrivacyMinConnector) >= 0 {
		return PrivacyCommand
	}
	return "settings.list"
}

// privacyAnswer is what a site says about its privacy reports: structured reports of plugins
// that hand one out, and the settings forms of the others, in which a privacy tab is looked for.
type privacyAnswer struct {
	Reports []struct {
		Slug    string          `json:"slug"`
		Title   string          `json:"title"`
		Version string          `json:"version"`
		Report  json.RawMessage `json:"report"`
	} `json:"reports"`
	Providers []settingsProvider `json:"providers"`
}

// SitePrivacyRaw asks a site for its privacy reports and returns the answer as it came.
func (a *App) SitePrivacyRaw(ctx context.Context, site store.Site, actor string) (json.RawMessage, error) {
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/privacy", nil, &out, actor)
		if unknownEndpoint(err) {
			// An instance that does not pass reports on yet still shows the settings forms.
			return a.SiteSettings(ctx, site, actor, SettingsAPI)
		}
		return out, err
	}
	if privacyCommand(site) == "settings.list" {
		return a.SiteSettings(ctx, site, actor, SettingsAPI)
	}
	data, err := a.SendCommand(ctx, site, PrivacyCommand, map[string]any{"api": SettingsAPI}, actor, 60*time.Second)
	if err == nil && len(data) > 2*maxSettingsSize {
		return nil, &CommandError{"BAD_RESPONSE", "@command.settings_too_big"}
	}
	return data, err
}

// FetchPrivacy reads the privacy reports of a site and stores them; it returns how many
// plugins have one.
func (a *App) FetchPrivacy(ctx context.Context, site store.Site, actor string) (int, error) {
	raw, err := a.SitePrivacyRaw(ctx, site, actor)
	if err != nil {
		a.Store.SetPrivacyFetchError(site.ID, err.Error())
		return 0, err
	}
	return a.storePrivacy(site, raw)
}

// storePrivacy keeps the privacy reports a site sent. A structured report is checked and kept
// within the structure; a report of an unknown structure is kept as a fault, not guessed at.
func (a *App) storePrivacy(site store.Site, raw json.RawMessage) (int, error) {
	var answer privacyAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		err := &CommandError{"BAD_RESPONSE", "@command.answer_incomplete"}
		a.Store.SetPrivacyFetchError(site.ID, err.Error())
		return 0, err
	}
	var reports []store.PrivacyReport
	seen := map[string]bool{}
	for _, in := range answer.Reports {
		slug := reportText(in.Slug, 80)
		if slug == "" || seen[slug] || len(reports) >= settingsMaxProviders {
			continue
		}
		seen[slug] = true
		out := store.PrivacyReport{SiteID: site.ID, Slug: slug, Title: reportText(in.Title, 200), Version: reportText(in.Version, 40)}
		r, problems, err := privacyreport.Parse(in.Report)
		switch {
		case errors.Is(err, privacyreport.ErrSchema):
			out.Structure, out.Problems = "unknown", lang.Ref("privacy.problem_schema", nil)
		case err != nil:
			out.Structure, out.Problems = "unknown", lang.Ref("privacy.problem_unreadable", nil)
		default:
			if r.Installation == "" {
				r.Installation = site.URL
			}
			if out.Title == "" {
				out.Title = r.Application
			}
			if out.Version == "" {
				out.Version = r.Version
			}
			content, merr := json.Marshal(r)
			if merr != nil {
				return 0, merr
			}
			// The moment the report was built is no change of the report.
			same := r
			same.Created = ""
			basis, _ := json.Marshal(same)
			out.Structure, out.Content, out.HashOf, out.Problems = privacyreport.Schema, string(content), string(basis), strings.Join(problems, "; ")
		}
		if out.Title == "" {
			out.Title = slug
		}
		reports = append(reports, out)
	}
	for _, p := range answer.Providers {
		tab := p.privacyTab()
		if tab == "" || p.Slug == "" || seen[p.Slug] {
			continue
		}
		seen[p.Slug] = true
		title, version, sections := pluginReport(p, tab)
		content, err := json.Marshal(sections)
		if err != nil {
			return 0, err
		}
		reports = append(reports, store.PrivacyReport{SiteID: site.ID, Slug: p.Slug, Title: title, Version: version, Content: string(content)})
	}
	if err := a.Store.SavePrivacyReports(site.ID, reports); err != nil {
		return 0, err
	}
	return len(reports), nil
}

// settingsMaxProviders bounds the reports kept per site, like the providers of the interface.
const settingsMaxProviders = 60

// PrivacySite is a site in the privacy overview: whether its reports can be read, the last
// attempt and the reports read.
type PrivacySite struct {
	ID         string                `json:"id"`
	Name       string                `json:"name"`
	URL        string                `json:"url"`
	GroupName  string                `json:"group_name"`
	RemoteName string                `json:"remote_name"`
	Mode       string                `json:"mode"`
	Blocked    string                `json:"blocked"`
	Fetch      store.PrivacyFetch    `json:"fetch"`
	Reports    []store.PrivacyReport `json:"reports"`
}

// PrivacyOverview is the content of the privacy area: the report of this application and the
// stored reports of the plugins of all sites.
type PrivacyOverview struct {
	Application string        `json:"application"`
	Version     string        `json:"version"`
	Sites       []PrivacySite `json:"sites"`
}

// PrivacyOverview lists what is known about the privacy reports of all sites.
func (a *App) PrivacyOverview() (PrivacyOverview, error) {
	out := PrivacyOverview{Application: "WP Lighthouse (" + a.AppName() + ")", Version: a.Version, Sites: []PrivacySite{}}
	sites, err := a.Store.Sites()
	if err != nil {
		return out, err
	}
	reports, err := a.Store.PrivacyReports()
	if err != nil {
		return out, err
	}
	fetches, err := a.Store.PrivacyFetches()
	if err != nil {
		return out, err
	}
	bySite := map[string][]store.PrivacyReport{}
	for _, r := range reports {
		bySite[r.SiteID] = append(bySite[r.SiteID], r)
	}
	for _, s := range sites {
		list := bySite[s.ID]
		if list == nil {
			list = []store.PrivacyReport{}
		}
		out.Sites = append(out.Sites, PrivacySite{ID: s.ID, Name: s.Name, URL: s.URL, GroupName: s.GroupName, RemoteName: s.RemoteName, Mode: s.Mode,
			Blocked: privacyAllowed(s), Fetch: fetches[s.ID], Reports: list})
	}
	sort.SliceStable(out.Sites, func(i, j int) bool { return out.Sites[i].Name < out.Sites[j].Name })
	return out, nil
}

// PrivacyView is a report laid out for the interface: the header, the scope, the notices and
// the categories under their types, every term with its label. A report without the structure
// carries the sections of the privacy tab instead.
type PrivacyView struct {
	Title      string           `json:"title"`
	Version    string           `json:"version"`
	Structure  string           `json:"structure"`
	Problems   string           `json:"problems"`
	FetchedAt  int64            `json:"fetched_at,omitempty"`
	ChangedAt  int64            `json:"changed_at,omitempty"`
	Head       []pdfdoc.Pair    `json:"head"`
	Scope      string           `json:"scope"`
	Notices    []pdfdoc.Pair    `json:"notices"`
	Groups     []PrivacyGroup   `json:"groups"`
	Sections   []pdfdoc.Section `json:"sections"`
	Categories int              `json:"categories"`
}

// PrivacyGroup are the categories of one type.
type PrivacyGroup struct {
	Type       string            `json:"type"`
	Label      string            `json:"label"`
	Categories []PrivacyCategory `json:"categories"`
}

// PrivacyCategory is one category with its flags as labels and its attributes as pairs.
type PrivacyCategory struct {
	ID    string        `json:"id"`
	Title string        `json:"title"`
	State string        `json:"state"`
	Flags []pdfdoc.Pair `json:"flags"`
	Pairs []pdfdoc.Pair `json:"pairs"`
}

// privacyView lays a structured report out for the interface.
func privacyView(r privacyreport.Report) PrivacyView {
	l := privacy.Labels
	v := PrivacyView{Title: r.Application, Version: r.Version, Structure: r.Schema, Head: privacyreport.Head(r, l, time.Local), Scope: r.Scope,
		Notices: privacyreport.NoticeLines(r, l), Groups: []PrivacyGroup{}, Sections: []pdfdoc.Section{}, Categories: len(r.Categories)}
	if v.Notices == nil {
		v.Notices = []pdfdoc.Pair{}
	}
	for _, t := range privacyreport.Types {
		g := PrivacyGroup{Type: t, Label: l("type." + t)}
		for _, c := range r.Categories {
			if c.Type != t {
				continue
			}
			pairs := privacyreport.Attributes(c, l)
			flags := []pdfdoc.Pair{}
			if len(c.Flags) > 0 {
				pairs = pairs[1:]
				for _, f := range c.Flags {
					flags = append(flags, pdfdoc.Pair{Label: f, Value: l("flag." + f)})
				}
			}
			g.Categories = append(g.Categories, PrivacyCategory{ID: c.ID, Title: c.Title, State: c.State, Flags: flags, Pairs: pairs})
		}
		if len(g.Categories) > 0 {
			v.Groups = append(v.Groups, g)
		}
	}
	return v
}

// OwnPrivacyView is the report of this application laid out for the interface.
func (a *App) OwnPrivacyView() (privacyreport.Report, PrivacyView, error) {
	r, err := a.PrivacyReport()
	if err != nil {
		return r, PrivacyView{}, err
	}
	return r, privacyView(r), nil
}

// storedPrivacy reads a stored report: structured, or the sections of a privacy tab.
func storedPrivacy(r store.PrivacyReport) (*privacyreport.Report, []pdfdoc.Section) {
	if r.Structure == privacyreport.Schema {
		var rep privacyreport.Report
		if json.Unmarshal([]byte(r.Content), &rep) == nil {
			return &rep, nil
		}
		return nil, nil
	}
	var sections []pdfdoc.Section
	if r.Content != "" {
		json.Unmarshal([]byte(r.Content), &sections)
	}
	return nil, sections
}

// PrivacyContent returns a stored report laid out for the interface.
func (a *App) PrivacyContent(siteID, slug string) (PrivacyView, error) {
	r, ok := a.Store.PrivacyReport(siteID, slug)
	if !ok {
		return PrivacyView{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.no_privacy_report")
	}
	rep, sections := storedPrivacy(r)
	v := PrivacyView{Title: r.Title, Version: r.Version, Head: []pdfdoc.Pair{}, Notices: []pdfdoc.Pair{}, Groups: []PrivacyGroup{}, Sections: []pdfdoc.Section{}}
	if rep != nil {
		v = privacyView(*rep)
		v.Title, v.Version = r.Title, r.Version
	} else if sections != nil {
		v.Sections = sections
	}
	v.Structure, v.Problems, v.FetchedAt, v.ChangedAt = r.Structure, lang.Render(r.Problems), r.FetchedAt, r.ChangedAt
	return v, nil
}

// SitePrivacyReports lists the stored privacy reports of a site. When they were never read or
// the last attempt is older than a day, the site is asked first; a site that fetches its work
// itself gets the request with its next poll.
func (a *App) SitePrivacyReports(ctx context.Context, site store.Site, actor string) ([]store.PrivacyReport, error) {
	fetches, _ := a.Store.PrivacyFetches()
	if privacyAllowed(site) == "" && fetches[site.ID].TriedAt < a.Clock().Add(-privacyInterval).Unix() {
		if site.Mode == "pull" && site.RemoteID == 0 {
			a.queuePrivacy(site)
		} else {
			fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			a.FetchPrivacy(fctx, site, actor)
			cancel()
		}
	}
	all, err := a.Store.PrivacyReports()
	if err != nil {
		return nil, err
	}
	out := []store.PrivacyReport{}
	for _, r := range all {
		if r.SiteID == site.ID {
			out = append(out, r)
		}
	}
	return out, nil
}

// PrivacyPick names a stored report for an export.
type PrivacyPick struct {
	SiteID string `json:"site_id"`
	Slug   string `json:"slug"`
}

// PrivacyExport puts the report of this application (when own is set) and the chosen stored
// reports into one document: a header, the overviews of all transfers and notices, then the
// reports unchanged, sorted by installation and application.
func (a *App) PrivacyExport(own bool, picks []PrivacyPick) (pdfdoc.Document, error) {
	return a.privacyDocument(lang.T("privacy.center_report_title", nil), lang.T("privacy.center_scope", nil), own, picks)
}

func (a *App) privacyDocument(title, scope string, own bool, picks []PrivacyPick) (pdfdoc.Document, error) {
	l := privacy.Labels
	created := a.Clock().In(time.Local)
	d := pdfdoc.Document{Title: title, Author: "WP Lighthouse (" + a.AppName() + ")", Created: created, PageLabel: lang.T("privacy.pdf_page", nil),
		Header: title + " · " + lang.Date(created)}
	type entry struct {
		site     store.Site
		report   store.PrivacyReport
		part     *privacyreport.Part
		sections []pdfdoc.Section
	}
	var entries []entry
	var parts []privacyreport.Part
	if own {
		r, err := a.PrivacyReport()
		if err != nil {
			return d, err
		}
		parts = append(parts, privacyreport.Part{Report: r, Title: r.Application, Of: r.Application})
	}
	seen := map[PrivacyPick]bool{}
	for _, p := range picks {
		if seen[p] {
			continue
		}
		seen[p] = true
		site, err := a.Store.Site(p.SiteID)
		if err != nil {
			continue
		}
		r, ok := a.Store.PrivacyReport(p.SiteID, p.Slug)
		if !ok {
			continue
		}
		rep, sections := storedPrivacy(r)
		e := entry{site: site, report: r, sections: sections}
		if rep != nil {
			e.part = &privacyreport.Part{Report: *rep, Title: r.Title + " – " + site.Name, Of: r.Title + " – " + site.Name, Extra: []pdfdoc.Pair{
				{Label: lang.T("privacy.meta_site", nil), Value: site.Name},
				{Label: lang.T("privacy.meta_fetched", nil), Value: lang.DateTimeZone(time.Unix(r.FetchedAt, 0).In(time.Local))}}}
		} else if len(sections) == 0 {
			continue
		}
		entries = append(entries, e)
	}
	if !own && len(entries) == 0 {
		return d, Fail(http.StatusNotFound, "NOT_FOUND", "errors.no_privacy_report")
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].site.URL != entries[j].site.URL {
			return entries[i].site.URL < entries[j].site.URL
		}
		return entries[i].report.Title < entries[j].report.Title
	})
	for _, e := range entries {
		if e.part != nil {
			parts = append(parts, *e.part)
		}
	}
	count := len(entries)
	if own {
		count++
	}
	d.Facts = []pdfdoc.Pair{
		{Label: lang.T("privacy.meta_created", nil), Value: lang.DateTimeZone(created)},
		{Label: lang.T("privacy.meta_created_by", nil), Value: "WP Lighthouse " + a.Version + " (" + a.AppName() + ")"},
		{Label: lang.T("privacy.meta_contents", nil), Value: lang.T("privacy.contents_count", map[string]any{"count": count})},
		{Label: lang.T("privacy.meta_scope", nil), Value: scope},
	}
	d.Sections = append(d.Sections, privacyreport.Overview(parts, l)...)
	if own {
		d.Sections = append(d.Sections, privacyreport.PartSections(parts[0], l, time.Local)...)
	}
	for _, e := range entries {
		if e.part != nil {
			d.Sections = append(d.Sections, privacyreport.PartSections(*e.part, l, time.Local)...)
			continue
		}
		// A report without the structure: the privacy tab as the plugin shows it.
		d.Sections = append(d.Sections, pluginHead(e.report.Title+" – "+e.site.Name, e.report.Version,
			pdfdoc.Pair{Label: lang.T("privacy.meta_site", nil), Value: e.site.Name},
			pdfdoc.Pair{Label: lang.T("privacy.meta_address", nil), Value: e.site.URL},
			pdfdoc.Pair{Label: l("head.schema"), Value: lang.T("privacy.unstructured", nil)},
			pdfdoc.Pair{Label: lang.T("privacy.meta_fetched", nil), Value: lang.DateTimeZone(time.Unix(e.report.FetchedAt, 0).In(time.Local))}))
		d.Sections = append(d.Sections, e.sections...)
	}
	return d, nil
}

// SitePrivacyDocument reads the privacy reports of a site anew and builds the PDF of them: of
// one plugin, or of all when slug is empty.
func (a *App) SitePrivacyDocument(ctx context.Context, site store.Site, slug, actor string) (pdfdoc.Document, error) {
	if _, err := a.FetchPrivacy(ctx, site, actor); err != nil {
		return pdfdoc.Document{}, err
	}
	all, err := a.Store.PrivacyReports()
	if err != nil {
		return pdfdoc.Document{}, err
	}
	var picks []PrivacyPick
	title := lang.T("privacy.site_report_title", nil)
	for _, r := range all {
		if r.SiteID != site.ID || (slug != "" && r.Slug != slug) {
			continue
		}
		picks = append(picks, PrivacyPick{SiteID: site.ID, Slug: r.Slug})
		if slug != "" {
			title = lang.T("privacy.plugin_report_title", map[string]any{"plugin": r.Title})
		}
	}
	if len(picks) == 0 {
		return pdfdoc.Document{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.no_privacy_report")
	}
	return a.privacyDocument(title, lang.T("privacy.site_scope", nil), false, picks)
}

// RefreshPrivacyDue reads the privacy reports of sites whose last attempt is older than a day,
// a few per round. A site that fetches its work itself gets the request with its next poll.
func (a *App) RefreshPrivacyDue(now time.Time) {
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	fetches, _ := a.Store.PrivacyFetches()
	due := now.Add(-privacyInterval).Unix()
	done := 0
	for _, site := range sites {
		if privacyAllowed(site) != "" || fetches[site.ID].TriedAt > due {
			continue
		}
		if site.Mode == "pull" && site.RemoteID == 0 {
			a.queuePrivacy(site)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		a.FetchPrivacy(ctx, site, "lighthouse")
		cancel()
		if done++; done >= 3 {
			return
		}
	}
}

// queuePrivacy asks a site in pull mode for its settings forms with its next poll. The attempt
// counts at once, so the request is not queued again in the next round.
func (a *App) queuePrivacy(site store.Site) {
	cmd := privacyCommand(site)
	if a.pull.pending(site.ID, cmd) != nil {
		return
	}
	a.Store.SetPrivacyFetchError(site.ID, lang.Ref("privacy.waiting_for_poll", nil))
	pc := &pullCmd{cmd: cmd, args: map[string]any{"api": SettingsAPI}, actor: "lighthouse", expires: time.Now().Add(pullQueueLifetime), done: make(chan pullResult, 1)}
	pc.handler = func(data json.RawMessage, err error) {
		if err != nil {
			a.Store.SetPrivacyFetchError(site.ID, err.Error())
			return
		}
		a.storePrivacy(site, data)
	}
	a.pull.add(site.ID, pc)
}
