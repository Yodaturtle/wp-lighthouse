package app

import (
	"net/http"
	"regexp"
	"strings"

	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// maxBundleName bounds the name of a bundle.
const maxBundleName = 80

var (
	slugPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)
	versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,39}$`)
)

// SaveBundle creates a bundle (ID 0) or replaces it. Its plugins come from the own repository
// or from WordPress.org; a plugin of the repository has to exist there, a pinned version of it too.
func (a *App) SaveBundle(in store.Bundle, actor string) (store.Bundle, error) {
	in.Name, in.Note = strings.TrimSpace(in.Name), strings.TrimSpace(in.Note)
	if in.Name == "" || len([]rune(in.Name)) > maxBundleName {
		return store.Bundle{}, Invalid("errors.bundle_name")
	}
	if len([]rune(in.Note)) > 500 {
		return store.Bundle{}, Invalid("errors.bundle_note")
	}
	if len(in.Items) == 0 {
		return store.Bundle{}, Invalid("errors.no_plugin_chosen")
	}
	if len(in.Items) > maxPluginChoices {
		return store.Bundle{}, Invalid("errors.too_many_plugins")
	}
	seen := map[string]bool{}
	items := make([]store.BundleItem, 0, len(in.Items))
	for _, it := range in.Items {
		it.Slug, it.Version, it.Name = strings.TrimSpace(it.Slug), strings.TrimSpace(it.Version), strings.TrimSpace(it.Name)
		if !slugPattern.MatchString(it.Slug) || (it.Version != "" && !versionPattern.MatchString(it.Version)) {
			return store.Bundle{}, Invalid("errors.bundle_item")
		}
		if seen[it.Slug] {
			// One plugin, one source: the same slug from two places would fight over one folder.
			return store.Bundle{}, InvalidP("errors.bundle_twice", lang.Params{"name": it.Slug})
		}
		seen[it.Slug] = true
		switch it.Source {
		case "repo":
			p, err := a.Store.PluginBySlug(it.Slug)
			if err != nil || p.Kind != store.KindPlugin {
				return store.Bundle{}, InvalidP("errors.bundle_unknown", lang.Params{"name": it.Slug})
			}
			if p.ArchivedAt != 0 {
				return store.Bundle{}, InvalidP("errors.bundle_archived", lang.Params{"name": p.Name})
			}
			if it.Version != "" {
				if _, err := a.Store.VersionOf(it.Slug, it.Version); err != nil {
					return store.Bundle{}, InvalidP("errors.version_of_missing", lang.Params{"name": it.Slug, "version": it.Version})
				}
			}
			it.Name = p.Name
		case "wporg":
			if it.Name == "" {
				it.Name = it.Slug
			}
			if len([]rune(it.Name)) > 200 {
				it.Name = string([]rune(it.Name)[:200])
			}
		default:
			return store.Bundle{}, Invalid("errors.unknown_source")
		}
		items = append(items, it)
	}
	in.Items = items
	id, err := a.Store.SaveBundle(in, actor)
	switch err {
	case nil:
	case store.ErrConflict:
		return store.Bundle{}, FailP(http.StatusConflict, "NAME_TAKEN", "errors.bundle_name_taken", lang.Params{"name": in.Name})
	case store.ErrNotFound:
		return store.Bundle{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.bundle_missing")
	default:
		return store.Bundle{}, err
	}
	action, text := "repo.bundle_create", "auditlog.bundle_created"
	if in.ID != 0 {
		action, text = "repo.bundle_update", "auditlog.bundle_changed"
	}
	a.Store.Audit(actor, "", action, in.Name, lang.Ref(text, lang.Params{"count": len(items)}))
	return a.Store.Bundle(id)
}

// DeleteBundle removes a bundle; the plugins it brought to sites stay there.
func (a *App) DeleteBundle(id int64, actor string) error {
	b, err := a.Store.Bundle(id)
	if err != nil {
		return Fail(http.StatusNotFound, "NOT_FOUND", "errors.bundle_missing")
	}
	if err := a.Store.DeleteBundle(id); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.bundle_delete", b.Name, "@auditlog.bundle_deleted")
	return nil
}

// bundleRequest turns a request that names a bundle into the installation of its plugins: each
// plugin is a step of its own, and a plugin a site has already is left alone there.
func (a *App) bundleRequest(req JobRequest) (JobRequest, store.Bundle, error) {
	b, err := a.Store.Bundle(req.BundleID)
	if err != nil {
		return req, b, Fail(http.StatusNotFound, "NOT_FOUND", "errors.bundle_missing")
	}
	req.Action, req.Missing, req.Plugins = InstallPlugins, true, nil
	for _, it := range b.Items {
		req.Plugins = append(req.Plugins, PluginChoice{Source: it.Source, Slug: it.Slug, Version: it.Version})
	}
	return req, b, nil
}
