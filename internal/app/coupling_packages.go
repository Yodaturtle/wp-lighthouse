package app

import (
	"context"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"lighthouse/internal/store"
)

// ReceivePackage takes the package a coupled instance sends into the repository, as an upload
// would. A version that exists with other content is never replaced. With released set, the
// version is released for the stable channel as well (the coupling access allows it).
// from names the coupling access the package came over; the plugin shows it as its origin.
func (a *App) ReceivePackage(fileName string, data []byte, released bool, from, actor, ip string) (map[string]any, error) {
	fileName = filepath.Base(strings.TrimSpace(fileName))
	if fileName == "" || fileName == "." || fileName == "/" {
		fileName = "paket.zip"
	}
	res := a.Upload(fileName, data, actor, false)
	if !res.OK {
		if res.Conflict {
			return nil, FailP(http.StatusConflict, "CONFLICT", "errors.version_conflict", lang.Params{"text": res.Message})
		}
		return nil, Invalid(res.Message)
	}
	v, err := a.Store.Version(res.VersionID)
	if err != nil {
		return nil, err
	}
	if released && v.Stage != "stable" {
		if err := a.ReleaseVersion(v, actor); err != nil {
			return nil, err
		}
		v.Stage = "stable"
	}
	if p, err := a.Store.PluginBySlug(v.Slug); err == nil {
		a.Store.SetPluginReceivedFrom(p.ID, truncateText(from, 80))
	}
	a.Store.Audit(actor, ip, "coupling.package", v.Slug, lang.Ref("auditlog.package_received", lang.Params{"version": v.Version, "token": truncateText(from, 80)}))
	return map[string]any{"version_id": v.ID, "slug": v.Slug, "version": v.Version, "stage": v.Stage, "message": res.Message}, nil
}

// sendPackage transfers a version of the own repository to a coupled instance and returns the id
// the version has there.
func (a *App) sendPackage(ctx context.Context, ri store.RemoteInstance, v store.PluginVersion, actor string) (int64, error) {
	if v.RemoteID != 0 {
		// Nothing is passed on: a package from the repository of another instance stays between that instance and this one.
		return 0, Fail(http.StatusConflict, "FOREIGN", "errors.package_foreign_repo")
	}
	path, err := a.PackageFile(ctx, v)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, Fail(http.StatusInternalServerError, "PACKAGE", "errors.package_unreadable")
	}
	query := url.Values{"file": {v.Filename}}
	if v.Stage == "stable" {
		query.Set("released", "1")
	}
	var res struct {
		VersionID int64  `json:"version_id"`
		Stage     string `json:"stage"`
	}
	if err := a.remoteRaw(ctx, ri, "/packages?"+query.Encode(), data, &res, actor); err != nil {
		return 0, err
	}
	if res.VersionID == 0 {
		return 0, FailP(http.StatusBadGateway, "REMOTE", "errors.remote_package_refused", lang.Params{"name": ri.Name})
	}
	return res.VersionID, nil
}
