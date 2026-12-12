package api

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// fileTicket lets one account fetch one file of one site once, shortly after it asked for it.
// The download itself is a plain link of the browser; the ticket carries the confirmed sign-in
// of the request that issued it.
type fileTicket struct {
	siteID  string
	path    string
	userID  int64
	expires time.Time
}

var fileTickets = struct {
	sync.Mutex
	items map[string]fileTicket
}{items: map[string]fileTicket{}}

// loadFilesSite loads a site whose files the account may work with: it manages the site, the
// site grants the right, and for everything but looking at a folder the sign-in is confirmed.
func (s *Server) loadFilesSite(c *reqCtx, confirmed bool) (store.Site, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return site, err
	}
	if c.remote {
		return site, forbidden()
	}
	if site.RemoteID != 0 && s.viewSite(c, site).Level < auth.LevelManage {
		return site, forbidden()
	}
	if err := app.FilesAllowed(site); err != nil {
		return site, err
	}
	if confirmed {
		if err := s.requireStepUp(c); err != nil {
			return site, err
		}
	}
	return site, nil
}

// remoteSiteCommand takes one command for the files of an own site from a coupled instance
// whose access manages the site. The instance at the other end shows the files to its users;
// what was read, written or deleted is noted here with the account it names.
func (s *Server) remoteSiteCommand(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Command string         `json:"command"`
		Args    map[string]any `json:"args"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := app.CodeCommandAllowed(site, in.Command); err != nil {
		return nil, err
	}
	if in.Args == nil {
		in.Args = map[string]any{}
	}
	where, _ := in.Args["path"].(string)
	if strings.HasPrefix(in.Command, "files.") {
		if where, err = app.SitePath(where); err != nil {
			return nil, err
		}
		in.Args["path"] = where
	}
	data, err := s.app.SiteCodeCommand(c.r.Context(), site, in.Command, in.Args, c.actor())
	if err != nil {
		return nil, manageError(err)
	}
	offset, _ := in.Args["offset"].(float64)
	switch {
	case in.Command == "files.read" && offset == 0:
		s.app.Store.Audit(c.actor(), c.ip, "files.read", site.Name, where)
	case in.Command == "files.write" && in.Args["last"] == true:
		s.app.Store.Audit(c.actor(), c.ip, "files.write", site.Name, where)
	case in.Command == "files.delete":
		s.app.Store.Audit(c.actor(), c.ip, "files.delete", site.Name, where)
	case in.Command == "files.mkdir":
		s.app.Store.Audit(c.actor(), c.ip, "files.mkdir", site.Name, where)
	case in.Command == "backup.start":
		// A whole backup of the site leaves through this access.
		s.app.Store.Audit(c.actor(), c.ip, "backup.fetch", site.Name, "")
	case in.Command == "pack.start":
		file, _ := in.Args["file"].(string)
		slug, _ := in.Args["slug"].(string)
		s.app.Store.Audit(c.actor(), c.ip, "fetched.download", site.Name, file+slug)
	}
	return json.RawMessage(data), nil
}

// filesConfirm answers once the sign-in is confirmed, so an upload that follows is not turned
// away halfway.
func (s *Server) filesConfirm(c *reqCtx) (any, error) {
	if _, err := s.loadFilesSite(c, true); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) filesList(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, false)
	if err != nil {
		return nil, err
	}
	where, err := app.SitePath(c.r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	list, err := s.app.FilesList(c.r.Context(), site, where, c.actor())
	return list, manageError(err)
}

func (s *Server) filesText(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	where, err := app.SitePath(c.r.URL.Query().Get("path"))
	if err != nil || where == "" {
		return nil, app.Invalid("errors.files_path")
	}
	text, err := s.app.FilesText(c.r.Context(), site, where, c.actor())
	if err != nil {
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.read", site.Name, where)
	return text, nil
}

func (s *Server) filesSave(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		Path   string `json:"path"`
		Text   string `json:"text"`
		SHA256 string `json:"sha256"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	where, err := app.SitePath(in.Path)
	if err != nil || where == "" || len(in.Text) > app.FilesMaxText || len(in.SHA256) != 64 {
		return nil, app.Invalid("errors.files_path")
	}
	// Saving replaces the file only if it still is the one that was opened.
	if _, err := s.app.FilesWrite(c.r.Context(), site, where, strings.NewReader(in.Text), true, strings.ToLower(in.SHA256), c.actor()); err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "files.write_failed", site.Name, where)
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.write", site.Name, where)
	text, err := s.app.FilesText(c.r.Context(), site, where, c.actor())
	return text, manageError(err)
}

func (s *Server) filesTicket(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	where, err := app.SitePath(in.Path)
	if err != nil || where == "" {
		return nil, app.Invalid("errors.files_path")
	}
	token := keys.RandomToken(32)
	fileTickets.Lock()
	for k, t := range fileTickets.items {
		if t.expires.Before(time.Now()) {
			delete(fileTickets.items, k)
		}
	}
	fileTickets.items[token] = fileTicket{siteID: site.ID, path: where, userID: c.user.ID, expires: time.Now().Add(time.Minute)}
	fileTickets.Unlock()
	return map[string]string{"ticket": token}, nil
}

// filesDownload hands a file of a site to the browser as it arrives from the site: as a file
// to save, never as something the browser shows.
func (s *Server) filesDownload(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, false)
	if err != nil {
		return nil, err
	}
	token := c.r.URL.Query().Get("ticket")
	fileTickets.Lock()
	ticket, ok := fileTickets.items[token]
	delete(fileTickets.items, token)
	fileTickets.Unlock()
	if !ok || ticket.siteID != site.ID || ticket.userID != c.user.ID || ticket.expires.Before(time.Now()) {
		return nil, notFound()
	}
	file, err := s.app.FilesOpen(c.r.Context(), site, ticket.path, c.actor())
	if err != nil {
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.read", site.Name, ticket.path)
	c.w.Header().Set("Content-Type", "application/octet-stream")
	c.w.Header().Set("X-Content-Type-Options", "nosniff")
	c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(ticket.path)}))
	c.w.Header().Set("Content-Length", strconv.FormatInt(file.Size, 10))
	if _, err := file.WriteTo(c.w); err != nil {
		// The headers are out; a file that ends early must not look complete.
		panic(http.ErrAbortHandler)
	}
	return nil, errHandled
}

func (s *Server) filesUpload(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	where, err := app.SitePath(q.Get("path"))
	if err != nil || where == "" {
		return nil, app.Invalid("errors.files_path")
	}
	size, err := s.app.FilesWrite(c.r.Context(), site, where, c.r.Body, q.Get("overwrite") == "1", "", c.actor())
	io.Copy(io.Discard, c.r.Body)
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "files.write_failed", site.Name, where)
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.write", site.Name, where)
	return map[string]any{"path": where, "size": size}, nil
}

func (s *Server) filesDelete(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	where, err := app.SitePath(q.Get("path"))
	if err != nil || where == "" {
		return nil, app.Invalid("errors.files_path")
	}
	removed, err := s.app.FilesDelete(c.r.Context(), site, where, q.Get("recursive") == "1", c.actor())
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "files.delete_failed", site.Name, where)
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.delete", site.Name, where)
	return map[string]int{"removed": removed}, nil
}

func (s *Server) filesMkdir(c *reqCtx) (any, error) {
	site, err := s.loadFilesSite(c, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	where, err := app.SitePath(in.Path)
	if err != nil || where == "" {
		return nil, app.Invalid("errors.files_path")
	}
	if err := s.app.FilesMkdir(c.r.Context(), site, where, c.actor()); err != nil {
		return nil, manageError(err)
	}
	s.app.Store.Audit(c.actor(), c.ip, "files.mkdir", site.Name, where)
	return map[string]bool{"ok": true}, nil
}
