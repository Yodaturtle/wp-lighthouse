package app

import (
	"context"
	"lighthouse/internal/lang"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Which plugins of the own repository a coupled instance receives on its own.
const (
	PushNone     = 0
	PushAll      = 1
	PushSelected = 2
)

// pushRetry is how long a version that did not arrive is left alone before the next attempt.
const pushRetry = 30 * time.Minute

// pushSoon hands over what is due without making the caller wait: after an upload or a release.
func (a *App) pushSoon() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		a.PushDue(ctx, false)
	}()
}

// PushDue hands over to every coupled instance the plugins marked for it. With force, versions
// that failed recently are tried again at once.
func (a *App) PushDue(ctx context.Context, force bool) {
	remotes, err := a.Store.RemoteInstances()
	if err != nil {
		return
	}
	for _, ri := range remotes {
		a.pushTo(ctx, ri, force)
	}
}

// pushTo hands the newest version and the newest released version of every marked plugin over to
// one instance. What arrived in its current release state is not sent again. The plugin becomes
// one of the other instance: that is the difference to a repository it merely reads.
func (a *App) pushTo(ctx context.Context, ri store.RemoteInstance, force bool) {
	if ri.PushMode == PushNone {
		if ri.PushNote != "" {
			a.Store.SetRemotePushNote(ri.ID, "")
		}
		return
	}
	a.pushMu.Lock()
	defer a.pushMu.Unlock()
	if ri.Packages == 0 {
		a.Store.SetRemotePushNote(ri.ID, "@remote_texts.push_no_packages")
		return
	}
	plugins, err := a.Store.Plugins()
	if err != nil {
		return
	}
	selected := map[int64]bool{}
	if ri.PushMode == PushSelected {
		ids, _ := a.Store.RemotePushPlugins(ri.ID)
		for _, id := range ids {
			selected[id] = true
		}
	}
	sent, _ := a.Store.RemotePushed(ri.ID)
	now := a.Clock()
	var problems []string
	for _, p := range plugins {
		if p.RemoteID != 0 || p.ArchivedAt != 0 || p.Slug == ConnectorSlug || (ri.PushMode == PushSelected && !selected[p.ID]) {
			continue
		}
		// An instance before the repository knew themes would take a theme package for a broken plugin.
		if p.Kind == store.KindTheme && repo.CompareVersions(ri.RemoteVersion, ThemesRepoMinInstance) < 0 {
			continue
		}
		versions, err := a.Store.Versions(p.ID)
		if err != nil {
			continue
		}
		for _, v := range pushCandidates(versions) {
			last, tried := sent[v.ID]
			if tried && last.Stage == v.Stage {
				if last.Error == "" {
					continue
				}
				if !force && last.At > now.Add(-pushRetry).Unix() {
					problems = append(problems, p.Name+" "+v.Version+": "+lang.Render(last.Error))
					continue
				}
			}
			errText := ""
			if _, err := a.sendPackage(ctx, ri, v, systemActor); err != nil {
				errText = err.Error()
				problems = append(problems, p.Name+" "+v.Version+": "+lang.Render(errText))
			} else {
				a.Store.Audit(systemActor, "", "coupling.push", p.Slug, lang.Ref("auditlog.pushed", lang.Params{"version": v.Version, "instance": ri.Name}))
			}
			a.Store.SaveRemotePushed(ri.ID, v.ID, v.Stage, errText, now.Unix())
		}
	}
	a.Store.SetRemotePushNote(ri.ID, truncateText(strings.Join(problems, " · "), 600))
}

// pushCandidates picks the newest released version and the newest version at all, oldest first.
func pushCandidates(versions []store.PluginVersion) []store.PluginVersion {
	var newest, stable *store.PluginVersion
	for i, v := range versions {
		if newest == nil || repo.CompareVersions(v.Version, newest.Version) > 0 {
			newest = &versions[i]
		}
		if v.Stage == "stable" && (stable == nil || repo.CompareVersions(v.Version, stable.Version) > 0) {
			stable = &versions[i]
		}
	}
	var out []store.PluginVersion
	if stable != nil {
		out = append(out, *stable)
	}
	if newest != nil && (stable == nil || newest.ID != stable.ID) {
		out = append(out, *newest)
	}
	sort.Slice(out, func(i, j int) bool { return repo.CompareVersions(out[i].Version, out[j].Version) < 0 })
	return out
}

// checkPush validates what is to be handed over to a coupled instance and returns the plugins to store.
func (a *App) checkPush(mode int, ids []int64) ([]int64, error) {
	switch mode {
	case PushNone, PushAll:
		return nil, nil
	case PushSelected:
	default:
		return nil, Invalid("errors.transfer_selection_invalid")
	}
	if len(ids) == 0 {
		return nil, Invalid("errors.transfer_choose_plugin")
	}
	for _, id := range ids {
		p, err := a.Store.Plugin(id)
		if err != nil {
			return nil, Invalid("errors.transfer_plugin_missing")
		}
		if p.RemoteID != 0 || p.Slug == ConnectorSlug {
			return nil, InvalidP("errors.transfer_not_own", lang.Params{"name": p.Name})
		}
	}
	return ids, nil
}
