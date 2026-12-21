package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"sort"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// Settings of several sites are saved as a job: the window is free at once and the result
// stands per site in the job. The values may hold secrets, so they stay in memory and never
// reach the stored job; after a restart of Lighthouse such a job cannot finish.

// SettingsRequest is the part of a job request that changes settings and rights on sites.
type SettingsRequest struct {
	// Slug: the plugin whose settings change; Values the changed fields, the same for every site.
	Slug   string         `json:"slug"`
	Values map[string]any `json:"values"`
	// Hashes: the state of the settings each site was read with, by site.
	Hashes map[string]string `json:"hashes"`
	// Caps: the rights of this instance to set, by site (system administrators only).
	Caps map[string][]string `json:"caps"`
	// API: the version of the settings interface the values were read in.
	API string `json:"api"`
	// ref: where the values wait while the job runs.
	ref string
}

// SettingsApply is the job action and the command of its parts.
const SettingsApply = "settings.apply"

type pendingValues struct {
	mu    sync.Mutex
	items map[string]pendingEntry
}

type pendingEntry struct {
	values  map[string]any
	expires time.Time
}

func (p *pendingValues) put(values map[string]any) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = map[string]pendingEntry{}
	}
	now := time.Now()
	for k, e := range p.items {
		if e.expires.Before(now) {
			delete(p.items, k)
		}
	}
	ref := keys.RandomToken(16)
	p.items[ref] = pendingEntry{values: values, expires: now.Add(6 * time.Hour)}
	return ref
}

func (p *pendingValues) get(ref string) (map[string]any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.items[ref]
	return e.values, ok && e.expires.After(time.Now())
}

// planSettings plans the parts of a settings job for one site.
func (a *App) planSettings(req JobRequest, site store.Site, actor string) ([]plannedItem, string) {
	r := req.Settings
	if r == nil {
		return nil, "@jobs.reason_no_changes"
	}
	caps, setCaps := r.Caps[site.ID]
	hasValues := len(r.Values) > 0 && r.Slug != ""
	if !setCaps && !hasValues {
		return nil, "@jobs.reason_no_changes_site"
	}
	if setCaps && site.RemoteID != 0 {
		return nil, "@jobs.reason_caps_remote"
	}
	if setCaps {
		var rep struct {
			CapsLocked bool `json:"caps_locked"`
		}
		if json.Unmarshal([]byte(site.Report), &rep) == nil && rep.CapsLocked {
			return nil, "@jobs.reason_caps_locked"
		}
	}
	if hasValues && !SiteHasCap(site, protocol.CapSettings) {
		return nil, "@jobs.reason_not_allowed"
	}
	args := map[string]any{"slug": r.Slug, "base_hash": r.Hashes[site.ID], "api": ClampSettingsAPI(r.API)}
	label := "@jobs.label_caps"
	if setCaps {
		args["caps"] = normalizeCaps(caps)

	}
	if hasValues {
		args["ref"] = r.ref
		fields := make([]string, 0, len(r.Values))
		for k := range r.Values {
			fields = append(fields, k)
		}
		sort.Strings(fields)
		args["fields"] = fields
		label = lang.Ref("jobs.label_settings", lang.Params{"slug": r.Slug})
		if setCaps {
			label = lang.Ref("jobs.label_caps_settings", lang.Params{"slug": r.Slug})
		}
	}
	return []plannedItem{{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: SettingsApply, Label: label, Args: itemArgs(actor, args)}}}, ""
}

// runSettings saves the rights and settings of one site.
func (a *App) runSettings(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	finish := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		return status, message
	}
	var done []string
	ref, _ := args["ref"].(string)
	slug, _ := args["slug"].(string)
	hash, _ := args["base_hash"].(string)
	api, _ := args["api"].(string)
	if raw, ok := args["caps"]; ok {
		var caps []string
		b, _ := json.Marshal(raw)
		json.Unmarshal(b, &caps)
		// When settings follow, they are checked first: settings that were changed on the site in
		// the meantime stop the part before anything of it is done.
		if ref != "" && hash != "" {
			if current, err := a.settingsHash(ctx, site, slug, actor, api); err == nil && current != "" && current != hash {
				return finish("failed", "@jobs.msg_settings_changed")
			}
		}
		// The rights alone: whether the technical user is hidden is a setting of the site and stays.
		if err := a.SetCapabilities(ctx, site, caps, nil, actor, ""); err != nil {
			return finish("failed", lang.Pair("@jobs.label_caps", err.Error()))
		}
		done = append(done, "@jobs.msg_caps_set")
		if fresh, err := a.Store.Site(site.ID); err == nil {
			site = fresh
		}
	}
	if ref != "" {
		values, ok := a.pendingValues.get(ref)
		if !ok {
			return finish("failed", "@jobs.msg_values_gone")
		}
		if !SiteHasCap(site, protocol.CapSettings) {
			return finish("failed", "@jobs.msg_settings_not_allowed")
		}
		// The settings were as expected before the rights changed. Should the new rights have
		// changed what the form offers, its state as of now is the one to save over.
		if len(done) > 0 && hash != "" {
			if current, err := a.settingsHash(ctx, site, slug, actor, api); err == nil && current != "" {
				hash = current
			}
		}
		data, err := a.SaveSiteSettings(ctx, site, slug, values, hash, actor, ClampSettingsAPI(api))
		if err != nil {
			return finish("failed", err.Error())
		}
		var res struct {
			Changed []string `json:"changed"`
		}
		json.Unmarshal(data, &res)
		if len(res.Changed) > 0 {
			done = append(done, lang.Ref("jobs.msg_saved_fields", lang.Params{"fields": res.Changed}))
		} else {
			done = append(done, "@jobs.msg_no_change")
		}
	}
	if len(done) == 2 {
		return finish("ok", lang.Ref("texts.two", lang.Params{"first": done[0], "second": done[1]}))
	}
	return finish("ok", strings.Join(done, ""))
}

// settingsHash asks a site for the state of one of its settings forms, as the site sums it up.
func (a *App) settingsHash(ctx context.Context, site store.Site, slug, actor, api string) (string, error) {
	data, err := a.SiteSettings(ctx, site, actor, ClampSettingsAPI(api))
	if err != nil {
		return "", err
	}
	var list struct {
		Providers []struct {
			Slug string `json:"slug"`
			Hash string `json:"hash"`
		} `json:"providers"`
	}
	if json.Unmarshal(data, &list) != nil {
		return "", &CommandError{"BAD_ANSWER", "@command.unexpected"}
	}
	for _, p := range list.Providers {
		if p.Slug == slug {
			return p.Hash, nil
		}
	}
	return "", nil
}
