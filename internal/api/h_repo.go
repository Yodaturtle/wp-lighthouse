package api

import (
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

func (s *Server) requireRepoRead(c *reqCtx) error {
	if !c.grants.Any() {
		return forbidden()
	}
	return nil
}

func (s *Server) requireRepoWrite(c *reqCtx) error {
	if !c.grants.CanRepository() {
		return forbidden()
	}
	return nil
}

func (s *Server) repoPlugins(c *reqCtx) (any, error) {
	if err := s.requireRepoRead(c); err != nil {
		return nil, err
	}
	return s.app.PluginsWithLatest()
}

type installView struct {
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	Channel  string `json:"channel"`
	Version  string `json:"version"`
	Active   bool   `json:"active"`
	Update   string `json:"update_version"`
	Ignored  bool   `json:"update_ignored"`
	File     string `json:"file"`
	Group    string `json:"group_name"`
	Level    int    `json:"level"`
}

func (s *Server) repoPlugin(c *reqCtx) (any, error) {
	if err := s.requireRepoRead(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	plugin, err := s.app.Store.Plugin(id)
	if err != nil {
		return nil, err
	}
	versions, err := s.app.SortedVersions(id)
	if err != nil {
		return nil, err
	}
	sites, _ := s.app.Store.Sites()
	byID := map[string]store.Site{}
	for _, site := range sites {
		byID[site.ID] = site
	}
	installs := []installView{}
	if plugin.Kind == store.KindTheme {
		themes, _ := s.app.Store.AllSiteThemes()
		for _, t := range themes {
			site, ok := byID[t.SiteID]
			if t.Slug != plugin.Slug || !ok || c.grants.On(site) < auth.LevelRead {
				continue
			}
			installs = append(installs, installView{SiteID: site.ID, SiteName: site.Name, Channel: site.Channel, Version: t.Version, Active: t.Active, Update: t.UpdateVersion, Ignored: t.UpdateIgnored,
				Group: site.GroupName, Level: s.viewSite(c, site).Level})
		}
	}
	all, _ := s.app.Store.AllSitePlugins()
	for _, p := range all {
		site, ok := byID[p.SiteID]
		if plugin.Kind == store.KindTheme || p.Slug != plugin.Slug || !ok || c.grants.On(site) < auth.LevelRead {
			continue
		}
		installs = append(installs, installView{SiteID: site.ID, SiteName: site.Name, Channel: site.Channel, Version: p.Version, Active: p.Active, Update: p.UpdateVersion, Ignored: p.UpdateIgnored, File: p.File,
			Group: site.GroupName, Level: s.viewSite(c, site).Level})
	}
	docs, _ := s.app.Store.PluginDocs(id)
	plugin.Replaces, _ = s.app.Store.PluginPredecessors(id)
	out := map[string]any{"plugin": plugin, "versions": versions, "installs": installs, "docs": docs}
	if src, err := s.app.Store.PluginSource(id); err == nil {
		out["source"] = src
	}
	return out, nil
}

// repoDocUpload attaches one or more documents to a plugin.
func (s *Server) repoDocUpload(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	plugin, err := s.app.Store.Plugin(id)
	if err != nil {
		return nil, notFound()
	}
	// replace: the document the uploaded one is the new edition of; it goes with a single file.
	var old *store.PluginDoc
	if raw := c.r.URL.Query().Get("replace"); raw != "" {
		docID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, notFound()
		}
		d, err := s.app.Store.PluginDoc(docID)
		if err != nil || d.PluginID != plugin.ID {
			return nil, notFound()
		}
		old = &d
	}
	reader, err := c.r.MultipartReader()
	if err != nil {
		return nil, app.Invalid("errors.no_file")
	}
	type result struct {
		File    string `json:"file"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	results := []result{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, app.Invalid("errors.upload_aborted")
		}
		if part.FormName() != "files" || part.FileName() == "" {
			part.Close()
			continue
		}
		name := part.FileName()
		data, err := io.ReadAll(io.LimitReader(part, app.MaxDocSize+1))
		part.Close()
		if err != nil {
			results = append(results, result{File: name, Message: "@upload.unreadable"})
			continue
		}
		if old != nil {
			if _, err := s.app.ReplacePluginDoc(plugin, *old, name, data, c.actor()); err != nil {
				results = append(results, result{File: name, Message: err.Error()})
				continue
			}
			results = append(results, result{File: name, OK: true, Message: lang.Ref("upload.replaced_doc", lang.Params{"name": old.Filename})})
			old = nil
			continue
		}
		if _, err := s.app.AddPluginDoc(plugin, name, data, c.actor()); err != nil {
			results = append(results, result{File: name, Message: err.Error()})
			continue
		}
		results = append(results, result{File: name, OK: true, Message: "@upload.added_doc"})
	}
	return map[string]any{"results": results}, nil
}

// maxDocNames bounds the file names of one question.
const maxDocNames = 200

// repoDocsMatch says which plugin the documents about to be uploaded seem to belong to.
func (s *Server) repoDocsMatch(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	var in struct {
		Names    []string `json:"names"`
		PluginID int64    `json:"plugin_id"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if len(in.Names) > maxDocNames {
		return nil, app.InvalidP("errors.too_many_files", lang.Params{"max": maxDocNames})
	}
	list, err := s.app.ProposeDocs(in.Names, in.PluginID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"files": list}, nil
}

func (s *Server) loadDoc(c *reqCtx) (store.Plugin, store.PluginDoc, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.Plugin{}, store.PluginDoc{}, err
	}
	d, err := s.app.Store.PluginDoc(id)
	if err != nil {
		return store.Plugin{}, d, notFound()
	}
	p, err := s.app.Store.Plugin(d.PluginID)
	if err != nil {
		return p, d, notFound()
	}
	return p, d, nil
}

// repoDocDownload serves a document, always as a download.
func (s *Server) repoDocDownload(c *reqCtx) (any, error) {
	if err := s.requireRepoRead(c); err != nil {
		return nil, err
	}
	_, d, err := s.loadDoc(c)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(s.app.DocPath(d))
	if err != nil {
		return nil, notFound()
	}
	defer f.Close()
	c.w.Header().Set("Content-Type", app.DocContentType(d.Filename))
	c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Filename}))
	c.w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(c.w, c.r, "", time.Unix(d.UploadedAt, 0), f)
	return nil, errHandled
}

func (s *Server) repoDocDelete(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	p, d, err := s.loadDoc(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.DeletePluginDoc(p, d, c.actor())
}

func (s *Server) repoPluginUpdate(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	plugin, err := s.app.Store.Plugin(id)
	if err != nil {
		return nil, err
	}
	in := struct {
		Category string `json:"category"`
		Tags     string `json:"tags"`
		Notes    string `json:"notes"`
	}{plugin.CategoryName, plugin.Tags, plugin.Notes}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	var categoryID *int64
	if name := strings.TrimSpace(in.Category); name != "" {
		cid, err := s.app.Store.EnsureCategory(name)
		if err != nil {
			return nil, err
		}
		categoryID = &cid
	}
	s.app.Store.Audit(c.actor(), c.ip, "repo.update_plugin", plugin.Slug, "@auditlog.repo_update_plugin")
	return nil, s.app.Store.UpdatePluginMeta(id, categoryID, strings.TrimSpace(in.Tags), in.Notes)
}

func (s *Server) repoPluginDelete(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	plugin, err := s.app.Store.Plugin(id)
	if err != nil {
		return nil, err
	}
	return nil, s.app.DeletePlugin(plugin, c.actor())
}

// repoPluginArchive puts a plugin into the archive or takes it out again.
func (s *Server) repoPluginArchive(archive bool) func(c *reqCtx) (any, error) {
	return func(c *reqCtx) (any, error) {
		if err := s.requireRepoWrite(c); err != nil {
			return nil, err
		}
		id, err := c.pathInt("id")
		if err != nil {
			return nil, err
		}
		plugin, err := s.app.Store.Plugin(id)
		if err != nil {
			return nil, err
		}
		if archive {
			return nil, s.app.ArchivePlugin(plugin, c.actor())
		}
		return nil, s.app.RestorePlugin(plugin, c.actor())
	}
}

// repoPluginSuccessor names the plugin that takes the place of this one; 0 takes the note back.
func (s *Server) repoPluginSuccessor(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	var in struct {
		SuccessorID int64 `json:"successor_id"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	plugin, err := s.app.Store.Plugin(id)
	if err != nil {
		return nil, err
	}
	return nil, s.app.SetSuccessor(plugin, in.SuccessorID, c.actor())
}

// repoUpload accepts one or more ZIP files. Each file is handled on its own so one
// broken archive does not stop the others.
func (s *Server) repoUpload(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	reader, err := c.r.MultipartReader()
	if err != nil {
		return nil, app.Invalid("errors.no_file")
	}
	replace := c.r.URL.Query().Get("replace") == "1"
	only := c.r.URL.Query().Get("slug")
	results := []app.UploadResult{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, app.Invalid("errors.upload_aborted")
		}
		if part.FormName() != "files" || part.FileName() == "" {
			part.Close()
			continue
		}
		name := part.FileName()
		data, err := io.ReadAll(io.LimitReader(part, repo.MaxPackageSize+1))
		part.Close()
		switch {
		case err != nil:
			results = append(results, app.UploadResult{File: name, Message: "@upload.unreadable"})
		case len(data) > repo.MaxPackageSize:
			results = append(results, app.UploadResult{File: name, Message: "@upload.too_big"})
		default:
			results = append(results, s.app.UploadAs(name, data, c.actor(), replace, only))
		}
		if len(results) >= 200 {
			break
		}
	}
	if len(results) == 0 {
		return nil, app.Invalid("errors.no_file")
	}
	return map[string]any{"results": results}, nil
}

func (s *Server) loadVersion(c *reqCtx) (store.PluginVersion, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.PluginVersion{}, err
	}
	return s.app.Store.Version(id)
}

func (s *Server) repoRelease(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	v, err := s.loadVersion(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.ReleaseVersion(v, c.actor())
}

// repoWithdraw takes the release of a version back.
func (s *Server) repoWithdraw(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	v, err := s.loadVersion(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.WithdrawRelease(v, c.actor())
}

func (s *Server) repoVersionDelete(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	v, err := s.loadVersion(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.DeleteVersion(v, c.actor())
}

func (s *Server) repoDownload(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	v, err := s.loadVersion(c)
	if err != nil {
		return nil, err
	}
	s.servePackage(c.w, c.r, v)
	return nil, errHandled
}

func (s *Server) categories(c *reqCtx) (any, error) {
	if err := s.requireRepoRead(c); err != nil {
		return nil, err
	}
	return s.app.Store.Categories()
}

func (s *Server) categoryDelete(c *reqCtx) (any, error) {
	if err := s.requireRepoWrite(c); err != nil {
		return nil, err
	}
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	return nil, s.app.Store.DeleteCategory(id)
}
