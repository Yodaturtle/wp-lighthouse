package app

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
	"lighthouse/internal/store"
)

// The privacy report of a whole site: what runs on it – WordPress, plugins with their makers,
// must-use plugins, drop-ins, themes –, the settings of WordPress that matter for a privacy
// statement, and the privacy reports the plugins hand out. It is built from the last inventory
// of the site, so nobody has to look at the site itself.

// gdprInventory is the part of an inventory report the site privacy report uses.
type gdprInventory struct {
	Name       string `json:"name"`
	HomeURL    string `json:"home_url"`
	SiteURL    string `json:"site_url"`
	WPVersion  string `json:"wp_version"`
	PHPVersion string `json:"php_version"`
	DBVersion  string `json:"db_version"`
	Server     string `json:"server"`
	Locale     string `json:"locale"`
	Timezone   string `json:"timezone"`
	Multisite  bool   `json:"multisite"`
	Users      int    `json:"users"`
	Connector  string `json:"connector_version"`
	Plugins    []struct {
		File    string `json:"file"`
		Slug    string `json:"slug"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Active  bool   `json:"active"`
		Source  string `json:"source"`
		URI     string `json:"uri"`
		Author  string `json:"author"`
		About   string `json:"about"`
	} `json:"plugins"`
	Themes []struct {
		Slug    string `json:"slug"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Active  bool   `json:"active"`
		Source  string `json:"source"`
		URI     string `json:"uri"`
		Author  string `json:"author"`
		About   string `json:"about"`
	} `json:"themes"`
	MUPlugins []GDPRExtension `json:"mu_plugins"`
	Dropins   []GDPRExtension `json:"dropins"`
	Facts     *GDPRFacts      `json:"privacy_facts"`
	Rest      *struct {
		OnlySignedIn bool `json:"only_signed_in"`
	} `json:"rest"`
}

// GDPRFacts are the settings of WordPress that matter for a privacy statement (connector 1.4).
type GDPRFacts struct {
	Registration      bool           `json:"registration"`
	DefaultRole       string         `json:"default_role"`
	CommentsOpen      bool           `json:"comments_open"`
	CommentsSignedIn  bool           `json:"comments_signed_in"`
	CommentsNameEmail bool           `json:"comments_name_email"`
	CommentsCookies   bool           `json:"comments_cookies"`
	CommentsCount     int            `json:"comments_count"`
	Avatars           bool           `json:"avatars"`
	EmojiCDN          bool           `json:"emoji_cdn"`
	SearchEngines     bool           `json:"search_engines"`
	PrivacyPage       string         `json:"privacy_page"`
	Roles             map[string]int `json:"roles"`
}

// GDPRExtension is a plugin, must-use plugin, drop-in or theme in the site privacy report.
type GDPRExtension struct {
	Kind    string `json:"kind"` // plugin, mu, dropin, theme
	File    string `json:"file"`
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Active  bool   `json:"active"`
	Source  string `json:"source"`
	URI     string `json:"uri"`
	Author  string `json:"author"`
	About   string `json:"about"`
	// Report is the title of the privacy report the plugin hands out; empty: none.
	Report string `json:"report"`
}

// SiteGDPR is the site privacy report as the interface shows it.
type SiteGDPR struct {
	Facts      []pdfdoc.Pair   `json:"facts"`
	Settings   []pdfdoc.Pair   `json:"settings"`
	Extensions []GDPRExtension `json:"extensions"`
	// Detailed: the connector reports makers, must-use plugins and the settings (1.4 and later).
	Detailed  bool   `json:"detailed"`
	ReportAt  int64  `json:"report_at"`
	Problem   string `json:"problem"`
	FetchedAt int64  `json:"fetched_at"`
}

// GDPRMinConnector is the first connector that reports what the site privacy report needs in full.
const GDPRMinConnector = "1.4.0"

func yesNo(b bool) string {
	if b {
		return lang.T("common.yes", nil)
	}
	return lang.T("common.no", nil)
}

// SiteGDPR builds the privacy report of a site. With refresh the privacy reports of the plugins
// are read anew first; a site that cannot hand them out still gets the report of its inventory.
func (a *App) SiteGDPR(ctx context.Context, site store.Site, actor string, refresh bool) (SiteGDPR, error) {
	out := SiteGDPR{ReportAt: site.ReportAt, Extensions: []GDPRExtension{}}
	if refresh {
		if reason := privacyAllowed(site); reason != "" {
			out.Problem = lang.Render(reason)
		} else if _, err := a.FetchPrivacy(ctx, site, actor); err != nil {
			out.Problem = lang.Render(lang.Ref("gdpr.reports_unread", lang.Params{"error": truncateText(err.Error(), 200)}))
		}
	} else if reason := privacyAllowed(site); reason != "" {
		out.Problem = lang.Render(reason)
	}
	if f, ok := a.privacyFetchOf(site.ID); ok {
		out.FetchedAt = f.OKAt
		if out.Problem == "" && f.Error != "" && f.TriedAt > f.OKAt {
			out.Problem = lang.Render(f.Error)
		}
	}
	var inv gdprInventory
	json.Unmarshal([]byte(site.Report), &inv)
	out.Detailed = inv.Facts != nil

	reports := map[string]string{}
	all, _ := a.Store.PrivacyReports()
	for _, r := range all {
		if r.SiteID == site.ID {
			reports[r.Slug] = r.Title
		}
	}
	activeTheme := ""
	for _, p := range inv.Plugins {
		out.Extensions = append(out.Extensions, GDPRExtension{Kind: "plugin", File: p.File, Slug: p.Slug, Name: p.Name, Version: p.Version, Active: p.Active,
			Source: p.Source, URI: pluginPage(p.URI), Author: p.Author, About: p.About, Report: reports[p.Slug]})
	}
	for _, m := range inv.MUPlugins {
		m.Kind, m.Active, m.URI = "mu", true, pluginPage(m.URI)
		out.Extensions = append(out.Extensions, m)
	}
	for _, d := range inv.Dropins {
		d.Kind, d.Active, d.URI = "dropin", true, pluginPage(d.URI)
		out.Extensions = append(out.Extensions, d)
	}
	for _, t := range inv.Themes {
		if t.Active {
			activeTheme = t.Name
		}
		out.Extensions = append(out.Extensions, GDPRExtension{Kind: "theme", Slug: t.Slug, Name: t.Name, Version: t.Version, Active: t.Active,
			Source: t.Source, URI: pluginPage(t.URI), Author: t.Author, About: t.About, Report: reports[t.Slug]})
	}

	address := inv.HomeURL
	if address == "" {
		address = site.URL
	}
	add := func(list *[]pdfdoc.Pair, key, value string) {
		if value != "" {
			*list = append(*list, pdfdoc.Pair{Label: lang.T("gdpr."+key, nil), Value: value})
		}
	}
	name := inv.Name
	if name == "" {
		name = site.Name
	}
	add(&out.Facts, "f_name", name)
	add(&out.Facts, "f_address", address)
	if inv.SiteURL != "" && inv.SiteURL != address {
		add(&out.Facts, "f_wp_address", inv.SiteURL)
	}
	add(&out.Facts, "f_wordpress", inv.WPVersion)
	add(&out.Facts, "f_php", inv.PHPVersion)
	add(&out.Facts, "f_database", inv.DBVersion)
	add(&out.Facts, "f_server", inv.Server)
	add(&out.Facts, "f_locale", inv.Locale)
	add(&out.Facts, "f_timezone", inv.Timezone)
	if inv.Multisite {
		add(&out.Facts, "f_multisite", yesNo(true))
	}
	add(&out.Facts, "f_theme", activeTheme)
	plugins, active := 0, 0
	for _, e := range out.Extensions {
		if e.Kind == "plugin" {
			plugins++
			if e.Active {
				active++
			}
		}
	}
	add(&out.Facts, "f_plugins", lang.T("gdpr.plugins_count", map[string]any{"count": plugins, "active": active}))
	add(&out.Facts, "f_users", strconv.Itoa(inv.Users))
	add(&out.Facts, "f_managed", lang.T("gdpr.managed_by", map[string]any{"version": inv.Connector}))
	if site.ReportAt > 0 {
		add(&out.Facts, "f_inventory", lang.DateTimeZone(time.Unix(site.ReportAt, 0).In(time.Local)))
	}

	if f := inv.Facts; f != nil {
		reg := yesNo(f.Registration)
		if f.Registration && f.DefaultRole != "" {
			reg = lang.T("gdpr.registration_role", map[string]any{"role": f.DefaultRole})
		}
		add(&out.Settings, "s_registration", reg)
		if len(f.Roles) > 0 {
			names := make([]string, 0, len(f.Roles))
			for role := range f.Roles {
				names = append(names, role)
			}
			sort.Strings(names)
			parts := make([]string, 0, len(names))
			for _, role := range names {
				parts = append(parts, role+" "+strconv.Itoa(f.Roles[role]))
			}
			add(&out.Settings, "s_roles", strings.Join(parts, ", "))
		}
		comments := yesNo(f.CommentsOpen)
		if f.CommentsOpen && f.CommentsSignedIn {
			comments = lang.T("gdpr.comments_signed_in", nil)
		}
		add(&out.Settings, "s_comments", comments)
		add(&out.Settings, "s_comments_count", strconv.Itoa(f.CommentsCount))
		add(&out.Settings, "s_comments_name_email", yesNo(f.CommentsNameEmail))
		add(&out.Settings, "s_comments_cookies", yesNo(f.CommentsCookies))
		add(&out.Settings, "s_avatars", yesNo(f.Avatars))
		add(&out.Settings, "s_emoji", yesNo(f.EmojiCDN))
		add(&out.Settings, "s_search_engines", yesNo(f.SearchEngines))
		page := f.PrivacyPage
		if page == "" {
			page = lang.T("gdpr.no_privacy_page", nil)
		}
		add(&out.Settings, "s_privacy_page", page)
	}
	if inv.Rest != nil {
		add(&out.Settings, "s_rest_guests", yesNo(!inv.Rest.OnlySignedIn))
	}
	return out, nil
}

// privacyFetchOf gives the last attempt to read the privacy reports of a site.
func (a *App) privacyFetchOf(siteID string) (store.PrivacyFetch, bool) {
	fetches, err := a.Store.PrivacyFetches()
	if err != nil {
		return store.PrivacyFetch{}, false
	}
	f, ok := fetches[siteID]
	return f, ok
}

// gdprSourceText names where an extension comes from.
func gdprSourceText(e GDPRExtension) string {
	switch e.Source {
	case "wporg":
		return lang.T("gdpr.source_wporg", nil)
	case "repository", "foreign":
		return lang.T("gdpr.source_repository", nil)
	}
	return lang.T("gdpr.source_other", nil)
}

func gdprStateText(e GDPRExtension) string {
	switch {
	case e.Kind == "mu" || e.Kind == "dropin":
		return lang.T("gdpr.state_always", nil)
	case e.Active:
		return lang.T("gdpr.state_active", nil)
	}
	return lang.T("gdpr.state_inactive", nil)
}

// SiteGDPRDocument puts the site privacy report into a document: the site, its settings, all
// extensions, then the overview of the transfers and the privacy reports of the plugins.
func (a *App) SiteGDPRDocument(ctx context.Context, site store.Site, actor string) (pdfdoc.Document, error) {
	view, err := a.SiteGDPR(ctx, site, actor, true)
	if err != nil {
		return pdfdoc.Document{}, err
	}
	title := lang.T("gdpr.report_title", map[string]any{"site": site.Name})
	var picks []PrivacyPick
	all, _ := a.Store.PrivacyReports()
	for _, r := range all {
		if r.SiteID == site.ID {
			picks = append(picks, PrivacyPick{SiteID: site.ID, Slug: r.Slug})
		}
	}
	var d pdfdoc.Document
	if len(picks) > 0 {
		if d, err = a.privacyDocument(title, lang.T("gdpr.scope", nil), false, picks); err != nil {
			return d, err
		}
	} else {
		created := a.Clock().In(time.Local)
		d = pdfdoc.Document{Title: title, Author: "WP Lighthouse (" + a.AppName() + ")", Created: created, PageLabel: lang.T("privacy.pdf_page", nil),
			Header: title + " · " + lang.Date(created)}
	}
	created := a.Clock().In(time.Local)
	d.Facts = []pdfdoc.Pair{
		{Label: lang.T("privacy.meta_created", nil), Value: lang.DateTimeZone(created)},
		{Label: lang.T("privacy.meta_created_by", nil), Value: "WP Lighthouse " + a.Version + " (" + a.AppName() + ")"},
		{Label: lang.T("privacy.meta_scope", nil), Value: lang.T("gdpr.scope", nil)},
	}
	var head []pdfdoc.Section
	head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_site", nil), Level: 1, Blocks: []pdfdoc.Block{{Pairs: view.Facts}}})
	if !view.Detailed {
		head[0].Blocks = append(head[0].Blocks, pdfdoc.Block{Text: lang.T("gdpr.not_detailed", map[string]any{"version": GDPRMinConnector})})
	}
	if view.Problem != "" {
		head[0].Blocks = append(head[0].Blocks, pdfdoc.Block{Text: lang.T("gdpr.problem", map[string]any{"problem": view.Problem})})
	}
	if len(view.Settings) > 0 {
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_settings", nil), Level: 2, Blocks: []pdfdoc.Block{{Pairs: view.Settings}}})
	}
	table := func(kind string, withReport bool) *pdfdoc.Table {
		cols := []string{lang.T("gdpr.col_name", nil), lang.T("gdpr.col_version", nil), lang.T("gdpr.col_author", nil), lang.T("gdpr.col_state", nil), lang.T("gdpr.col_source", nil)}
		if withReport {
			cols = append(cols, lang.T("gdpr.col_report", nil))
		}
		t := &pdfdoc.Table{Columns: cols}
		for _, e := range view.Extensions {
			if e.Kind != kind {
				continue
			}
			row := []string{e.Name, e.Version, e.Author, gdprStateText(e), gdprSourceText(e)}
			if withReport {
				row = append(row, yesNo(e.Report != ""))
			}
			t.Rows = append(t.Rows, row)
		}
		return t
	}
	about := func(kinds ...string) []pdfdoc.Pair {
		var pairs []pdfdoc.Pair
		for _, e := range view.Extensions {
			for _, k := range kinds {
				if e.Kind == k && (e.About != "" || e.URI != "") {
					text := e.About
					if e.URI != "" {
						text = strings.TrimSpace(text + " (" + e.URI + ")")
					}
					pairs = append(pairs, pdfdoc.Pair{Label: e.Name, Value: text})
				}
			}
		}
		return pairs
	}
	if t := table("plugin", true); len(t.Rows) > 0 {
		blocks := []pdfdoc.Block{{Table: t}}
		if pairs := about("plugin"); len(pairs) > 0 {
			blocks = append(blocks, pdfdoc.Block{Text: lang.T("gdpr.about_plugins", nil)}, pdfdoc.Block{Pairs: pairs})
		}
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_plugins", nil), Level: 2, Blocks: blocks})
	}
	if t := table("mu", false); len(t.Rows) > 0 {
		blocks := []pdfdoc.Block{{Text: lang.T("gdpr.mu_text", nil)}, {Table: t}}
		if pairs := about("mu"); len(pairs) > 0 {
			blocks = append(blocks, pdfdoc.Block{Pairs: pairs})
		}
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_mu", nil), Level: 2, Blocks: blocks})
	}
	if t := table("dropin", false); len(t.Rows) > 0 {
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_dropins", nil), Level: 2, Blocks: []pdfdoc.Block{{Text: lang.T("gdpr.dropin_text", nil)}, {Table: t}}})
	}
	if t := table("theme", false); len(t.Rows) > 0 {
		blocks := []pdfdoc.Block{{Table: t}}
		if pairs := about("theme"); len(pairs) > 0 {
			blocks = append(blocks, pdfdoc.Block{Pairs: pairs})
		}
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_themes", nil), Level: 2, Blocks: blocks})
	}
	var without []string
	for _, e := range view.Extensions {
		if e.Kind == "plugin" && e.Report == "" {
			without = append(without, e.Name)
		}
	}
	if len(without) > 0 {
		head = append(head, pdfdoc.Section{Title: lang.T("gdpr.h_without", nil), Level: 2, Blocks: []pdfdoc.Block{
			{Text: lang.T("gdpr.without_text", nil)}, {Text: strings.Join(without, ", ")}}})
	}
	d.Sections = append(head, d.Sections...)
	return d, nil
}
