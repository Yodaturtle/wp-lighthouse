package app

import (
	"crypto/sha256"
	"encoding/hex"
	"lighthouse/internal/lang"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lighthouse/internal/bundle"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// UploadResult describes what happened to one uploaded file.
type UploadResult struct {
	// Kind is "plugin" or "theme".
	Kind      string `json:"kind,omitempty"`
	File      string `json:"file"`
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	Slug      string `json:"slug,omitempty"`
	Name      string `json:"name,omitempty"`
	Version   string `json:"version,omitempty"`
	PluginID  int64  `json:"plugin_id,omitempty"`
	VersionID int64  `json:"version_id,omitempty"`
	NewPlugin bool   `json:"new_plugin,omitempty"`
	Conflict  bool   `json:"conflict,omitempty"`
	// Notes says what else the upload did or left alone, such as a successor it noted.
	Notes []string `json:"notes,omitempty"`
}

func (a *App) packageDir(slug string) string {
	return filepath.Join(a.Cfg.DataDir, "packages", slug)
}

// safePathPart reports whether s can be one name in a path: not empty, no separator, no "..".
func safePathPart(s string) bool {
	return s != "" && !strings.Contains(s, "..") && !strings.ContainsAny(s, "/\\\x00") && filepath.Base(s) == s
}

// PackagePath returns the location of a stored package.
func (a *App) PackagePath(v store.PluginVersion) string {
	return filepath.Join(a.packageDir(v.Slug), v.Filename)
}

// Upload adds a plugin package to the repository. The plugin is identified by
// the folder name inside the archive; unknown slugs create a new entry.
// A version that already exists is only replaced on request and never once it is released.
func (a *App) Upload(fileName string, data []byte, actor string, replace bool) UploadResult {
	return a.UploadAs(fileName, data, actor, replace, "")
}

// UploadAs is Upload for one plugin only: a package of another plugin is refused, so a file
// dropped on the wrong plugin does not create or change a different one.
func (a *App) UploadAs(fileName string, data []byte, actor string, replace bool, slug string) UploadResult {
	res := UploadResult{File: fileName}
	info, err := repo.Inspect(data)
	if err != nil {
		res.Message = err.Error()
		return res
	}
	res.Slug, res.Name, res.Version, res.Kind = info.Slug, info.Name, info.Version, info.Kind
	if slug != "" && info.Slug != slug {
		res.Message = lang.Ref("upload.other_plugin", lang.Params{"slug": info.Slug})
		return res
	}

	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()

	// A plugin has one home. One that comes from the repository of a coupled instance is maintained there.
	if existing, err := a.Store.PluginBySlug(info.Slug); err == nil && existing.RemoteID != 0 {
		res.Message = lang.Ref("upload.foreign", lang.Params{"instance": existing.RemoteName})
		return res
	} else if err == nil && existing.ArchivedAt != 0 {
		// An archived plugin takes no new versions; it is taken out of the archive first.
		res.Message = "@upload.archived"
		return res
	} else if err == nil && existing.Kind != info.Kind {
		// A slug is a plugin or a theme, never both.
		res.Message = lang.Ref("upload.kind_differs", lang.Params{"slug": info.Slug})
		return res
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	version := store.PluginVersion{
		Version: info.Version, Filename: repo.PackageFileName(info.Slug, info.Version), SHA256: shaHex, Size: int64(len(data)),
		Signature:  a.Keys.Sign(protocol.Manifest(info.Kind, info.Slug, info.Version, shaHex, int64(len(data)))),
		RequiresWP: info.RequiresWP, RequiresPHP: info.RequiresPHP, Changelog: info.Changelog, UploadedBy: actor, Name: info.Name,
	}

	plugin, err := a.Store.PluginBySlug(info.Slug)
	if err == store.ErrNotFound {
		id, err := a.Store.CreatePlugin(info.Slug, info.Name, info.Description, info.Author, info.Kind)
		if err != nil {
			res.Message = "@upload.plugin_failed"
			return res
		}
		plugin.ID, res.NewPlugin = id, true
	} else if err != nil {
		res.Message = "@upload.repo_unreadable"
		return res
	}
	res.PluginID = plugin.ID
	version.PluginID = plugin.ID

	existing, _ := a.Store.Versions(plugin.ID)
	var same *store.PluginVersion
	highest := ""
	for i, v := range existing {
		if v.Version == info.Version {
			same = &existing[i]
		}
		if highest == "" || repo.CompareVersions(v.Version, highest) > 0 {
			highest = v.Version
		}
	}
	if same != nil {
		res.VersionID = same.ID
		switch {
		case same.SHA256 == shaHex:
			res.OK, res.Message = true, "@upload.present"
			return res
		case same.Stage == "stable":
			res.Message = lang.Ref("upload.released", lang.Params{"version": info.Version})
			return res
		case same.WithdrawnAt != 0:
			// Sites may run the package that was released; another one under the same number would differ from it.
			res.Message = lang.Ref("upload.was_released", lang.Params{"version": info.Version})
			return res
		case !replace:
			res.Conflict, res.Message = true, lang.Ref("upload.conflict", lang.Params{"version": info.Version})
			return res
		}
	}

	// Slug and version are checked when the package is read; the path is checked again where it is built.
	if !safePathPart(info.Slug) || !safePathPart(version.Filename) {
		res.Message = "@upload.dir_not_writable"
		return res
	}
	if err := os.MkdirAll(a.packageDir(info.Slug), 0o750); err != nil {
		res.Message = "@upload.dir_not_writable"
		return res
	}
	target := filepath.Join(a.packageDir(info.Slug), version.Filename)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		res.Message = "@upload.store_failed"
		return res
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		res.Message = "@upload.store_failed"
		return res
	}

	if same != nil {
		if err := a.Store.ReplaceVersionFile(same.ID, version); err != nil {
			res.Message = "@upload.replace_failed"
			return res
		}
		res.Message = lang.Ref("upload.replaced", lang.Params{"version": info.Version})
		a.Store.ForgetPushed(same.ID)
		a.Store.Audit(actor, "", "repo.replace", info.Slug, lang.Ref("upload.replaced", lang.Params{"version": info.Version}))
	} else {
		id, err := a.Store.CreateVersion(version)
		if err != nil {
			res.Message = "@upload.version_failed"
			return res
		}
		res.VersionID = id
		res.Message = lang.Ref("upload.added", lang.Params{"version": info.Version})
		if highest != "" && repo.CompareVersions(info.Version, highest) < 0 {
			res.Message = lang.Ref("upload.added_older", lang.Params{"version": info.Version, "highest": highest})
		}
		a.Store.Audit(actor, "", "repo.upload", info.Slug, lang.Ref("auditlog.uploaded", lang.Params{"version": info.Version}))
	}
	// The newest upload defines how the plugin presents itself.
	if highest == "" || repo.CompareVersions(info.Version, highest) >= 0 {
		a.Store.UpdatePluginHeader(plugin.ID, info.Name, info.Description, info.Author)
	}
	res.OK = true
	res.Notes = a.takeOverFrom(plugin.ID, info, actor)
	a.RecomputeRepoUpdates()
	a.pushSoon()
	return res
}

// SortedVersions returns the versions of a plugin, newest first.
func (a *App) SortedVersions(pluginID int64) ([]store.PluginVersion, error) {
	list, err := a.Store.Versions(pluginID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool { return repo.CompareVersions(list[i].Version, list[j].Version) > 0 })
	return list, nil
}

// archivedSlugs names the plugins of the repository that lie in the archive.
func (a *App) archivedSlugs() map[string]bool {
	out := map[string]bool{}
	plugins, _ := a.Store.Plugins()
	for _, p := range plugins {
		if p.ArchivedAt != 0 {
			out[p.Slug] = true
		}
	}
	return out
}

// latestByChannel returns, per slug, the newest plugin version a site of the channel may receive.
// Themes have their own list, latestThemes.
// Stable sites only get released versions, test sites get everything. Archived plugins are
// left out: no site receives them.
func (a *App) latestByChannel(channel string) map[string]store.PluginVersion {
	return byKind(a.latestVersions(channel, a.archivedSlugs()), store.KindPlugin)
}

// latestThemes returns, per slug, the newest theme version a site of the channel may receive.
func (a *App) latestThemes(channel string) map[string]store.PluginVersion {
	return byKind(a.latestVersions(channel, a.archivedSlugs()), store.KindTheme)
}

// byKind keeps the versions of one kind of package.
func byKind(versions map[string]store.PluginVersion, kind string) map[string]store.PluginVersion {
	out := make(map[string]store.PluginVersion, len(versions))
	for slug, v := range versions {
		if v.Kind == kind || (kind == store.KindPlugin && v.Kind == "") {
			out[slug] = v
		}
	}
	return out
}

// latestVersions returns the newest version per slug for a channel, without the slugs to skip.
func (a *App) latestVersions(channel string, skip map[string]bool) map[string]store.PluginVersion {
	all, err := a.Store.AllVersions()
	if err != nil {
		return map[string]store.PluginVersion{}
	}
	return newestVersions(all, channel, skip)
}

// newestVersions picks the newest version per slug a site of the channel may receive.
func newestVersions(all []store.PluginVersion, channel string, skip map[string]bool) map[string]store.PluginVersion {
	out := map[string]store.PluginVersion{}
	for _, v := range all {
		if skip[v.Slug] || (channel == "stable" && v.Stage != "stable") {
			continue
		}
		if cur, ok := out[v.Slug]; !ok || repo.CompareVersions(v.Version, cur.Version) > 0 {
			out[v.Slug] = v
		}
	}
	return out
}

// repoIndex is what the repository offers the sites of one channel, read in one go: the
// packages by kind and the newest version of each a site may receive.
type repoIndex struct {
	plugins, themes             map[string]bool
	latestPlugins, latestThemes map[string]store.PluginVersion
}

// repoIndexFor reads the repository once and answers for every channel asked for.
func (a *App) repoIndexFor(channels ...string) map[string]repoIndex {
	plugins, themes, archived := map[string]bool{}, map[string]bool{}, map[string]bool{}
	list, _ := a.Store.Plugins()
	for _, p := range list {
		if p.Kind == store.KindTheme {
			themes[p.Slug] = true
		} else {
			plugins[p.Slug] = true
		}
		if p.ArchivedAt != 0 {
			archived[p.Slug] = true
		}
	}
	all, _ := a.Store.AllVersions()
	out := map[string]repoIndex{}
	for _, channel := range channels {
		latest := newestVersions(all, channel, archived)
		out[channel] = repoIndex{plugins: plugins, themes: themes, latestPlugins: byKind(latest, store.KindPlugin), latestThemes: byKind(latest, store.KindTheme)}
	}
	return out
}

// PluginsWithLatest lists the repository including the newest versions per channel.
func (a *App) PluginsWithLatest() ([]store.Plugin, error) {
	plugins, err := a.Store.Plugins()
	if err != nil {
		return nil, err
	}
	// The list shows the newest versions of archived plugins as well.
	test, stable := a.latestVersions("test", nil), a.latestVersions("stable", nil)
	replaces := map[int64][]store.PluginRef{}
	for _, p := range plugins {
		if p.SuccessorID != 0 {
			replaces[p.SuccessorID] = append(replaces[p.SuccessorID], store.PluginRef{ID: p.ID, Slug: p.Slug, Name: p.Name})
		}
	}
	for i := range plugins {
		plugins[i].LatestVersion = test[plugins[i].Slug].Version
		plugins[i].LatestStable = stable[plugins[i].Slug].Version
		plugins[i].Replaces = replaces[plugins[i].ID]
	}
	return plugins, nil
}

// SetSuccessor names the plugin that takes the place of another one, or takes that note
// back with successorID 0. The note changes nothing on any site by itself: it allows the job
// that replaces the plugin, and the replaced plugin is no longer installed on further sites.
func (a *App) SetSuccessor(p store.Plugin, successorID int64, actor string) error {
	if p.RemoteID != 0 {
		return ErrForeignPackage
	}
	if successorID == 0 {
		if p.SuccessorID == 0 {
			return nil
		}
		if err := a.Store.SetPluginSuccessor(p.ID, 0, 0, ""); err != nil {
			return err
		}
		a.Store.Audit(actor, "", "repo.successor_clear", p.Slug, lang.Ref("auditlog.successor_cleared", lang.Params{"name": p.SuccessorName}))
		return nil
	}
	if p.Slug == ConnectorSlug {
		return Invalid("errors.connector_no_successor")
	}
	if p.Kind == store.KindTheme {
		return Invalid("errors.successor_theme")
	}
	if successorID == p.ID {
		return Invalid("errors.successor_self")
	}
	next, err := a.Store.Plugin(successorID)
	if err != nil {
		return Fail(http.StatusNotFound, "NOT_FOUND", "errors.successor_missing")
	}
	if next.ArchivedAt != 0 {
		return Invalid("errors.successor_archived")
	}
	if next.Slug == ConnectorSlug {
		return Invalid("errors.connector_no_successor")
	}
	if next.Kind == store.KindTheme {
		return Invalid("errors.successor_theme")
	}
	// Following the successors from the new one must never lead back to this plugin.
	for at, steps := next, 0; at.SuccessorID != 0; steps++ {
		if at.SuccessorID == p.ID || steps > 100 {
			return Invalid("errors.successor_cycle")
		}
		if at, err = a.Store.Plugin(at.SuccessorID); err != nil {
			break
		}
	}
	if next.ID == p.SuccessorID {
		return nil
	}
	if err := a.Store.SetPluginSuccessor(p.ID, next.ID, a.Clock().Unix(), actor); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.successor_set", p.Slug, lang.Ref("auditlog.successor_set", lang.Params{"name": next.Name}))
	return nil
}

// ErrArchived refuses what would hand an archived plugin to a site.
var ErrArchived = FailP(http.StatusConflict, "ARCHIVED", "errors.plugin_archived", nil)

// PluginArchived tells whether the plugin of a version lies in the archive.
func (a *App) PluginArchived(pluginID int64) bool {
	p, err := a.Store.Plugin(pluginID)
	return err == nil && p.ArchivedAt != 0
}

// ArchivePlugin puts a plugin of the own repository into the archive: it stays with its
// versions and documents, but is neither distributed nor offered as an update. Only a
// plugin that is installed on no site can be archived.
func (a *App) ArchivePlugin(p store.Plugin, actor string) error {
	if p.RemoteID != 0 {
		return ErrForeignPackage
	}
	if p.Slug == ConnectorSlug {
		return Invalid("errors.connector_not_archivable")
	}
	if p.ArchivedAt != 0 {
		return nil
	}
	if p.InstallCount > 0 {
		return FailP(http.StatusConflict, "INSTALLED", "errors.archive_installed", lang.Params{"count": p.InstallCount})
	}
	if err := a.Store.SetPluginArchived(p.ID, a.Clock().Unix(), actor); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.archive_plugin", p.Slug, "@auditlog.plugin_archived")
	a.RecomputeRepoUpdates()
	return nil
}

// RestorePlugin takes a plugin out of the archive again.
func (a *App) RestorePlugin(p store.Plugin, actor string) error {
	if p.ArchivedAt == 0 {
		return nil
	}
	if err := a.Store.SetPluginArchived(p.ID, 0, ""); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.restore_plugin", p.Slug, "@auditlog.plugin_restored")
	a.RecomputeRepoUpdates()
	a.pushSoon()
	return nil
}

// ReleaseVersion makes a version available to sites on the stable channel.
func (a *App) ReleaseVersion(v store.PluginVersion, actor string) error {
	if v.RemoteID != 0 {
		return ErrForeignPackage
	}
	if a.PluginArchived(v.PluginID) {
		return ErrArchived
	}
	if v.Stage == "stable" {
		return Invalid("errors.version_already_released")
	}
	if err := a.Store.ReleaseVersion(v.ID, actor); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.release", v.Slug, lang.Ref("auditlog.released", lang.Params{"version": v.Version}))
	a.RecomputeRepoUpdates()
	a.pushSoon()
	return nil
}

// WithdrawRelease takes the release of a version back. Sites on the stable channel are no
// longer offered it; sites that already run it keep it.
func (a *App) WithdrawRelease(v store.PluginVersion, actor string) error {
	if v.RemoteID != 0 {
		return ErrForeignPackage
	}
	if v.Stage != "stable" {
		return Invalid("errors.version_not_released")
	}
	if err := a.Store.WithdrawVersion(v.ID, actor); err != nil {
		return err
	}
	a.Store.Audit(actor, "", "repo.withdraw", v.Slug, lang.Ref("auditlog.release_withdrawn", lang.Params{"version": v.Version}))
	a.touchCatalog()
	a.RecomputeRepoUpdates()
	a.pushSoon()
	return nil
}

// DeleteVersion removes a version and its package file.
func (a *App) DeleteVersion(v store.PluginVersion, actor string) error {
	if v.RemoteID != 0 {
		return ErrForeignPackage
	}
	if err := a.Store.DeleteVersion(v.ID); err != nil {
		return err
	}
	os.Remove(a.PackagePath(v))
	a.Store.Audit(actor, "", "repo.delete_version", v.Slug, lang.Ref("auditlog.version_deleted", lang.Params{"version": v.Version}))
	a.RecomputeRepoUpdates()
	return nil
}

// DeletePlugin removes a plugin with all packages from the repository.
// Installed copies on sites are not touched.
func (a *App) DeletePlugin(p store.Plugin, actor string) error {
	if p.RemoteID != 0 {
		return ErrForeignPackage
	}
	// The connector comes with Lighthouse and would be back with the next start.
	if p.Slug == "lighthouse-connector" {
		return Invalid("errors.connector_not_deletable")
	}
	if err := a.Store.DeletePlugin(p.ID); err != nil {
		return err
	}
	os.RemoveAll(a.packageDir(p.Slug))
	os.RemoveAll(a.docDir(p.ID))
	a.Store.Audit(actor, "", "repo.delete_plugin", p.Slug, "@auditlog.plugin_removed")
	a.RecomputeRepoUpdates()
	return nil
}

// VersionAllowedFor checks the channel rule for one site.
func VersionAllowedFor(site store.Site, v store.PluginVersion) error {
	if site.Channel == "stable" && v.Stage != "stable" {
		return FailP(http.StatusConflict, "NOT_RELEASED", "errors.not_released", lang.Params{"version": v.Version})
	}
	return nil
}

// ImportBundledConnector puts the connector shipped with this build into the repository and
// releases it, so the sites can be updated without an upload. Nothing happens when the
// repository already holds this version or a newer one.
func (a *App) ImportBundledConnector() {
	data, version, ok := bundle.Connector()
	if !ok {
		return
	}
	if p, err := a.Store.PluginBySlug(bundle.Slug); err == nil {
		versions, _ := a.Store.Versions(p.ID)
		for _, v := range versions {
			if repo.CompareVersions(v.Version, version) >= 0 {
				return
			}
		}
	}
	res := a.Upload(repo.PackageFileName(bundle.Slug, version), data, systemActor, false)
	if !res.OK {
		a.Log.Warn("bundled connector not imported", "version", version, "reason", res.Message)
		return
	}
	if v, err := a.Store.Version(res.VersionID); err == nil && v.Stage != "stable" {
		if err := a.ReleaseVersion(v, systemActor); err != nil {
			a.Log.Warn("bundled connector not released", "version", version, "error", err)
		}
	}
	a.Store.Audit(systemActor, "", "repo.bundled", bundle.Slug, lang.Ref("auditlog.bundled", lang.Params{"version": version}))
}

// ThemesRepoMinConnector is the first connector version that installs themes of the repository.
const ThemesRepoMinConnector = "0.30.0"

// ThemesRepoMinInstance is the first Lighthouse version that keeps themes in its repository.
const ThemesRepoMinInstance = "0.45.0"

// PinnedMinConnector is the first connector that installs a named version from WordPress.org.
const PinnedMinConnector = "0.39.0"

// PinnedMinInstance is the first Lighthouse that passes a named version on to its sites.
const PinnedMinInstance = "0.54.0"

// ReplaceMinInstance is the first Lighthouse version that replaces plugins on its sites.
const ReplaceMinInstance = "0.44.0"

// takeOverFrom notes the uploaded plugin as the successor of the plugins its header names
// ("Lighthouse Replaces"). A plugin that already has another successor keeps it.
func (a *App) takeOverFrom(pluginID int64, info repo.Info, actor string) []string {
	var notes []string
	for _, slug := range info.Replaces {
		old, err := a.Store.PluginBySlug(slug)
		if err != nil || old.RemoteID != 0 {
			notes = append(notes, lang.Ref("upload.replaces_unknown", lang.Params{"slug": slug}))
			continue
		}
		if old.SuccessorID == pluginID {
			continue
		}
		if old.SuccessorID != 0 {
			notes = append(notes, lang.Ref("upload.replaces_other", lang.Params{"slug": slug, "name": old.SuccessorName}))
			continue
		}
		if err := a.SetSuccessor(old, pluginID, actor); err != nil {
			notes = append(notes, lang.Ref("upload.replaces_refused", lang.Params{"slug": slug, "reason": err.Error()}))
			continue
		}
		notes = append(notes, lang.Ref("upload.replaces_set", lang.Params{"slug": slug, "name": old.Name}))
	}
	return notes
}
