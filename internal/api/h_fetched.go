package api

import (
	"io"
	"mime"
	"os"
	"strconv"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// fetchedAllowed tells whether the account may have the archive: it manages the site the
// archive came from, or the site is gone and the account is a system administrator.
func (s *Server) fetchedAllowed(c *reqCtx, f store.FetchedFile) bool {
	if c.remote {
		return false
	}
	site, err := s.app.Store.Site(f.SiteID)
	if err != nil {
		return c.grants.Sysadmin
	}
	return s.visible(c, site) && s.viewSite(c, site).Level >= auth.LevelManage
}

// jobFiles lists the archives the parts of a job fetched, as far as the account may have them.
func (s *Server) jobFiles(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	files, err := s.app.Store.FetchedFiles(id)
	if err != nil {
		return nil, err
	}
	out := []store.FetchedFile{}
	for _, f := range files {
		if id != 0 && s.fetchedAllowed(c, f) {
			out = append(out, f)
		}
	}
	return out, nil
}

// fetchedDownload hands out an archive as a file to save; the browser never shows it.
func (s *Server) fetchedDownload(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	f, err := s.app.Store.FetchedFile(id)
	if err != nil || !s.fetchedAllowed(c, f) {
		return nil, notFound()
	}
	file, err := os.Open(s.app.FetchedPath(f))
	if err != nil {
		return nil, notFound()
	}
	defer file.Close()
	s.app.Store.Audit(c.actor(), c.ip, "fetched.download", f.SiteName, f.Name)
	c.w.Header().Set("Content-Type", "application/zip")
	c.w.Header().Set("X-Content-Type-Options", "nosniff")
	c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	c.w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
	io.Copy(c.w, file)
	return nil, errHandled
}
