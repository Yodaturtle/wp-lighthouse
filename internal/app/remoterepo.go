package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// The repository of a coupled instance as a source for the own sites.
//
// A plugin has one home: the instance where it is uploaded and released. Another instance that
// may read that repository lists its plugins next to its own and installs and updates them on
// its own sites, without anybody uploading them a second time. The package itself is fetched
// from the home when a site first needs it and kept from then on; the release state is the one
// of the home.
//
// Nothing is passed on: an instance only offers what was uploaded to it, never what it uses
// from a third one.

// ConnectorSlug is the plugin every instance carries itself; it is never taken from another one.
const ConnectorSlug = "lighthouse-connector"

// ErrForeignPackage rejects changes to a plugin that is maintained elsewhere.
var ErrForeignPackage = Fail(http.StatusConflict, "FOREIGN", "errors.plugin_foreign_repo")

// OfferedPlugin is a plugin as an instance offers it to a coupled one.
type OfferedPlugin struct {
	// Kind is "theme" for a theme; instances before 0.45 send none and know only plugins.
	Kind        string           `json:"kind,omitempty"`
	Slug        string           `json:"slug"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Author      string           `json:"author"`
	Versions    []OfferedVersion `json:"versions"`
}

// OfferedVersion is one version of an offered plugin.
type OfferedVersion struct {
	ID          int64  `json:"id"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	RequiresWP  string `json:"requires_wp"`
	RequiresPHP string `json:"requires_php"`
	Changelog   string `json:"changelog"`
	Name        string `json:"name"`
	Stage       string `json:"stage"`
	UploadedAt  int64  `json:"uploaded_at"`
	ReleasedAt  int64  `json:"released_at"`
}

// OwnRepository lists what this instance offers to a coupled one: the plugins uploaded here.
//
// Themes are offered only to an instance that asks for them: an older one would take a theme for a plugin.
func (a *App) OwnRepository(themes bool) ([]OfferedPlugin, error) {
	plugins, err := a.Store.Plugins()
	if err != nil {
		return nil, err
	}
	out := []OfferedPlugin{}
	for _, p := range plugins {
		if p.RemoteID != 0 || p.ArchivedAt != 0 || (p.Kind == store.KindTheme && !themes) {
			continue
		}
		versions, err := a.Store.Versions(p.ID)
		if err != nil {
			return nil, err
		}
		kind := ""
		if p.Kind == store.KindTheme {
			kind = store.KindTheme
		}
		entry := OfferedPlugin{Kind: kind, Slug: p.Slug, Name: p.Name, Description: p.Description, Author: p.Author, Versions: []OfferedVersion{}}
		for _, v := range versions {
			entry.Versions = append(entry.Versions, OfferedVersion{ID: v.ID, Version: v.Version, SHA256: v.SHA256, Size: v.Size, RequiresWP: v.RequiresWP,
				RequiresPHP: v.RequiresPHP, Changelog: v.Changelog, Name: v.Name, Stage: v.Stage, UploadedAt: v.UploadedAt, ReleasedAt: v.ReleasedAt})
		}
		if len(entry.Versions) > 0 {
			out = append(out, entry)
		}
	}
	return out, nil
}

var (
	sha256Hex     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	versionString = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,39}$`)
)

// syncRemoteRepo takes over the list of plugins the other instance offers. Only descriptions
// are stored; every value is checked, because the other side is trusted for its packages, not
// for the shape of what it sends.
func (a *App) syncRemoteRepo(ctx context.Context, ri store.RemoteInstance) error {
	var offered []OfferedPlugin
	if err := a.remoteCall(ctx, ri, http.MethodGet, "/repository?themes=1", nil, &offered, systemActor); err != nil {
		return err
	}
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()

	existing, err := a.Store.RemotePlugins(ri.ID)
	if err != nil {
		return err
	}
	mine := map[string]store.Plugin{}
	for _, p := range existing {
		mine[p.Slug] = p
	}
	changed := false
	seen := map[string]bool{}
	var skipped []string
	for _, op := range offered {
		if op.Kind == "" {
			op.Kind = store.KindPlugin // instances that know only plugins name no kind
		}
		if !repo.ValidSlug(op.Slug) || seen[op.Slug] || (op.Kind != store.KindPlugin && op.Kind != store.KindTheme) {
			continue
		}
		seen[op.Slug] = true
		plugin, known := mine[op.Slug]
		if !known {
			if other, err := a.Store.PluginBySlug(op.Slug); err == nil {
				// The plugin already has a home here: the own repository or another instance that came first.
				if other.Slug != ConnectorSlug {
					where := lang.T("remote_texts.slug_own", nil)
					if other.RemoteID != 0 {
						where = lang.T("remote_texts.slug_other", lang.Params{"instance": other.RemoteName})
					}
					skipped = append(skipped, op.Slug+" ("+where+")")
				}
				continue
			}
			id, err := a.Store.CreateRemotePlugin(ri.ID, op.Slug, truncateText(op.Name, 200), truncateText(op.Description, 4000), truncateText(op.Author, 200), op.Kind)
			if err != nil {
				return err
			}
			plugin, changed = store.Plugin{ID: id, Slug: op.Slug, Kind: op.Kind}, true
		} else if plugin.Name != op.Name || plugin.Description != truncateText(op.Description, 4000) || plugin.Author != op.Author {
			a.Store.UpdatePluginHeader(plugin.ID, truncateText(op.Name, 200), truncateText(op.Description, 4000), truncateText(op.Author, 200))
		}

		have, err := a.Store.Versions(plugin.ID)
		if err != nil {
			return err
		}
		byVersion := map[string]store.PluginVersion{}
		for _, v := range have {
			byVersion[v.Version] = v
		}
		offeredVersions := map[string]bool{}
		for _, ov := range op.Versions {
			if !versionString.MatchString(ov.Version) || !sha256Hex.MatchString(ov.SHA256) || ov.Size <= 0 || ov.Size > repo.MaxPackageSize ||
				(ov.Stage != "test" && ov.Stage != "stable") || ov.ID <= 0 || offeredVersions[ov.Version] {
				continue
			}
			offeredVersions[ov.Version] = true
			old, had := byVersion[ov.Version]
			if had && old.SHA256 == ov.SHA256 && old.Stage == ov.Stage && old.RemoteVersionID == ov.ID && old.Changelog == truncateText(ov.Changelog, 20000) {
				continue
			}
			v := store.PluginVersion{
				PluginID: plugin.ID, Slug: op.Slug, Version: ov.Version, Filename: repo.PackageFileName(op.Slug, ov.Version), SHA256: ov.SHA256, Size: ov.Size,
				// The sites here trust this instance only: it vouches for the package with its own signature.
				Signature:  a.Keys.Sign(protocol.Manifest(plugin.Kind, op.Slug, ov.Version, ov.SHA256, ov.Size)),
				RequiresWP: truncateText(ov.RequiresWP, 20), RequiresPHP: truncateText(ov.RequiresPHP, 20), Changelog: truncateText(ov.Changelog, 20000),
				Name: truncateText(ov.Name, 200), Stage: ov.Stage, UploadedBy: ri.Name, UploadedAt: ov.UploadedAt, ReleasedAt: ov.ReleasedAt, RemoteVersionID: ov.ID,
			}
			if ov.Stage == "stable" {
				v.ReleasedBy = ri.Name
			}
			if had && old.SHA256 != ov.SHA256 {
				// The package was replaced at its home; the copy kept here is no longer the offered one.
				os.Remove(a.PackagePath(old))
			}
			if err := a.Store.SaveRemoteVersion(old.ID, v); err != nil {
				return err
			}
			changed = true
		}
		for _, v := range have {
			if !offeredVersions[v.Version] {
				a.Store.DeleteVersion(v.ID)
				os.Remove(a.PackagePath(v))
				changed = true
			}
		}
	}
	for slug, p := range mine {
		if !seen[slug] {
			a.Store.DeletePlugin(p.ID)
			os.RemoveAll(a.packageDir(slug))
			changed = true
		}
	}
	// A plugin without any usable version is not listed.
	if left, err := a.Store.RemotePlugins(ri.ID); err == nil {
		for _, p := range left {
			if p.VersionCount == 0 {
				a.Store.DeletePlugin(p.ID)
			}
		}
	}
	sort.Strings(skipped)
	if note := strings.Join(skipped, ", "); note != ri.RepoNote {
		a.Store.SetRemoteRepoNote(ri.ID, note)
	}
	if changed {
		a.Store.Audit(systemActor, "", "coupling.repo", ri.Name, "@auditlog.repo_synced")
		a.RecomputeRepoUpdates()
	}
	return nil
}

// dropRemoteRepo removes what was taken from the repository of a coupled instance, once it
// is no longer used or no longer allowed.
func (a *App) dropRemoteRepo(ri store.RemoteInstance) {
	plugins, err := a.Store.RemotePlugins(ri.ID)
	if err != nil || len(plugins) == 0 {
		if ri.RepoNote != "" {
			a.Store.SetRemoteRepoNote(ri.ID, "")
		}
		return
	}
	a.uploadMu.Lock()
	for _, p := range plugins {
		a.Store.DeletePlugin(p.ID)
		os.RemoveAll(a.packageDir(p.Slug))
	}
	a.uploadMu.Unlock()
	a.Store.SetRemoteRepoNote(ri.ID, "")
	a.Store.Audit(systemActor, "", "coupling.repo", ri.Name, "@auditlog.repo_unused")
	a.RecomputeRepoUpdates()
}

// PackageFile returns the path of the package of a version. A package from the repository of a
// coupled instance is fetched from there on first use and checked against the description that
// was signed for the sites.
func (a *App) PackageFile(ctx context.Context, v store.PluginVersion) (string, error) {
	path := a.PackagePath(v)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if v.RemoteID == 0 {
		return "", Fail(http.StatusNotFound, "PACKAGE", "errors.package_missing")
	}
	a.fetchMu.Lock()
	defer a.fetchMu.Unlock()
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	ri, err := a.Store.RemoteInstance(v.RemoteID)
	if err != nil {
		return "", Fail(http.StatusConflict, "REMOTE", "errors.package_instance_gone")
	}
	token, err := a.Keys.Decrypt(ri.Token)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s%s/repository/versions/%d/download", ri.URL, RemoteAPI, v.RemoteVersionID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := newRemoteClient()
	client.Timeout = 0 // large packages: the context of the caller limits the transfer
	resp, err := client.Do(req)
	if err != nil {
		return "", FailP(http.StatusBadGateway, "REMOTE", "errors.remote_package_fetch", lang.Params{"name": ri.Name})
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", FailP(http.StatusBadGateway, "REMOTE", "errors.remote_package_status", lang.Params{"name": ri.Name, "status": resp.StatusCode})
	}
	if err := os.MkdirAll(a.packageDir(v.Slug), 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(a.packageDir(v.Slug), ".fetch-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(resp.Body, v.Size+1))
	tmp.Close()
	if err != nil {
		return "", FailP(http.StatusBadGateway, "REMOTE", "errors.remote_package_aborted", lang.Params{"name": ri.Name})
	}
	if n != v.Size || hex.EncodeToString(sum.Sum(nil)) != v.SHA256 {
		a.Store.Audit(systemActor, "", "coupling.repo", ri.Name, lang.Ref("auditlog.package_mismatch", lang.Params{"slug": v.Slug, "version": v.Version}))
		return "", FailP(http.StatusBadGateway, "REMOTE", "errors.remote_package_mismatch", lang.Params{"name": ri.Name})
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	a.Store.Audit(systemActor, "", "coupling.repo", ri.Name, lang.Ref("auditlog.package_fetched", lang.Params{"slug": v.Slug, "version": v.Version}))
	return filepath.Clean(path), nil
}
