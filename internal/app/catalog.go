package app

import (
	"lighthouse/internal/lang"
	"net/http"
	"strconv"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// The catalog lets a site show updates of repository plugins in its own plugin list. The site
// reports what is installed; Lighthouse answers with the newest version the site's channel
// allows for every plugin of its repository. The package itself is requested only when an
// update starts.

// InstalledPlugin is a plugin as a site reports it for the catalog.
type InstalledPlugin struct {
	File    string `json:"file"`
	Slug    string `json:"slug"`
	Version string `json:"version"`
}

// CatalogEntry describes the version a site may get for one of its plugins.
type CatalogEntry struct {
	File        string `json:"file"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Requires    string `json:"requires"`
	RequiresPHP string `json:"requires_php"`
	Author      string `json:"author"`
	Description string `json:"description"`
	Changelog   string `json:"changelog"`
}

// CatalogStamp changes whenever the answer of the catalog may change for a site.
func (a *App) CatalogStamp(site store.Site) string {
	return a.Store.Setting("repo_stamp", "0") + "-" + site.Channel
}

func (a *App) touchCatalog() {
	a.Store.SetSetting("repo_stamp", strconv.FormatInt(time.Now().UnixNano(), 36))
}

// Catalog lists the repository versions for the plugins installed on a site. Every site of this
// instance may receive what the repository holds for its channel, from Lighthouse and from the
// plugin list of WordPress. A site whose key is in the wrong hands can therefore fetch the
// published packages of the plugins it reports.
func (a *App) Catalog(site store.Site, installed []InstalledPlugin) []CatalogEntry {
	latest := a.latestByChannel(site.Channel)
	out := []CatalogEntry{}
	if len(latest) == 0 {
		return out
	}
	bySlug := map[string]store.Plugin{}
	all, _ := a.Store.Plugins()
	for _, p := range all {
		bySlug[p.Slug] = p
	}
	for _, p := range installed {
		v, ok := latest[p.Slug]
		if !ok || p.File == "" {
			continue
		}
		plugin, known := bySlug[p.Slug]
		if !known {
			continue
		}
		out = append(out, CatalogEntry{
			File: p.File, Slug: p.Slug, Name: plugin.Name, Version: v.Version, Requires: v.RequiresWP, RequiresPHP: v.RequiresPHP,
			Author: plugin.Author, Description: truncateText(plugin.Description, 2000), Changelog: truncateText(v.Changelog, 4000),
		})
	}
	return out
}

// PackageForSite prepares the download of a repository version that a site wants to install
// as an update through its own plugin list.
func (a *App) PackageForSite(site store.Site, slug, version string) (map[string]any, error) {
	notFound := Fail(http.StatusNotFound, "NOT_FOUND", "errors.version_not_in_repo")
	plugin, err := a.Store.PluginBySlug(slug)
	// The plugin list of WordPress only updates plugins; themes come through Lighthouse.
	if err != nil || plugin.ArchivedAt != 0 || plugin.Kind == store.KindTheme {
		return nil, notFound
	}
	versions, err := a.Store.Versions(plugin.ID)
	if err != nil {
		return nil, notFound
	}
	var v *store.PluginVersion
	for i := range versions {
		if versions[i].Version == version {
			v = &versions[i]
		}
	}
	if v == nil {
		return nil, notFound
	}
	if err := VersionAllowedFor(site, *v); err != nil {
		return nil, err
	}
	// Only updates: the plugin has to be on the site already.
	installed, _ := a.Store.SitePlugins(site.ID)
	found := false
	for _, p := range installed {
		found = found || p.Slug == slug
	}
	if !found {
		return nil, Fail(http.StatusConflict, "NOT_INSTALLED", "errors.plugin_not_on_site")
	}
	token := keys.RandomToken(32)
	if err := a.Store.CreateDownloadToken(keys.HashToken(token), site.ID, v.ID, time.Now().Add(15*time.Minute).Unix()); err != nil {
		return nil, err
	}
	a.Store.Audit("connector", "", "repo.download", site.Name, lang.Ref("auditlog.fetched_by_site", lang.Params{"slug": v.Slug, "version": v.Version}))
	return map[string]any{
		"slug": v.Slug, "version": v.Version, "sha256": v.SHA256, "size": v.Size, "signature": v.Signature,
		"download_url": a.BaseURL() + "/connector/v1/download/" + token,
	}, nil
}
