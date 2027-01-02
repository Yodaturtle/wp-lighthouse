package api

import (
	"encoding/json"
	"errors"
	"io"
	"lighthouse/internal/lang"
	"mime"
	"net/http"
	"os"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/store"
)

// loadManageSite loads the site and checks everything a command of the standard
// management needs: the permission level, a fresh sign-in where required and the
// capability granted on the site.
func (s *Server) loadManageSite(c *reqCtx, spec app.ManageSpec) (store.Site, error) {
	site, err := s.loadSite(c, spec.Level)
	if err != nil {
		return site, err
	}
	if err := app.CheckManage(site, spec); err != nil {
		return site, err
	}
	if spec.StepUp {
		if err := s.requireStepUp(c); err != nil {
			return site, err
		}
	}
	return site, nil
}

// manageError turns a refusal of the site (wrong input, conflict, protected account) into an
// ordinary client error; only real transport problems stay gateway errors.
func manageError(err error) error {
	var ce *app.CommandError
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Code {
	case "CONFLICT":
		return app.Fail(http.StatusConflict, ce.Code, ce.Message)
	case "MISSING":
		return app.Fail(http.StatusGone, ce.Code, ce.Message)
	case "REJECTED", "ARGS", "PROTECTED", "STATE", "SIZE", "NOT_ALLOWED", "ACTION":
		return app.Fail(http.StatusUnprocessableEntity, ce.Code, ce.Message)
	}
	return err
}

// siteManage runs one command of the standard management (pages, posts, media, users).
func (s *Server) siteManage(c *reqCtx) (any, error) {
	var in struct {
		Command string         `json:"command"`
		Args    map[string]any `json:"args"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	spec, ok := app.ManageCommands[in.Command]
	if !ok {
		return nil, app.Invalid("errors.unknown_action")
	}
	site, err := s.loadManageSite(c, spec)
	if err != nil {
		return nil, err
	}
	data, err := s.app.Manage(c.r.Context(), site, in.Command, in.Args, c.actor())
	err = manageError(err)
	if spec.Change {
		if err != nil {
			// What was asked for; the site did nothing of it.
			s.app.Store.Audit(c.actor(), c.ip, spec.Area+"_failed", site.Name, lang.Pair(app.ManageSummary(in.Command, in.Args), err.Error()))
		} else {
			s.app.Store.Audit(c.actor(), c.ip, spec.Area, site.Name, app.ManageResultSummary(in.Command, in.Args, data))
		}
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// siteMediaUpload adds files to the media library of a site. The browser sends a form with
// one or more files; a coupled instance sends one file as the plain body.
func (s *Server) siteMediaUpload(c *reqCtx) (any, error) {
	site, err := s.loadManageSite(c, app.MediaUploadSpec)
	if err != nil {
		return nil, err
	}
	type result struct {
		File    string `json:"file"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	results := []result{}
	upload := func(name, title, alt string, data []byte) {
		_, err := s.app.MediaUpload(c.r.Context(), site, name, title, alt, data, c.actor())
		if err = manageError(err); err != nil {
			s.app.Store.Audit(c.actor(), c.ip, "site.media_failed", site.Name, lang.Ref("auditlog.media_upload_failed", lang.Params{"name": name, "error": err.Error()}))
			results = append(results, result{File: name, Message: err.Error()})
			return
		}
		s.app.Store.Audit(c.actor(), c.ip, "site.media", site.Name, lang.Ref("auditlog.media_uploaded", lang.Params{"name": name}))
		results = append(results, result{File: name, OK: true, Message: "@upload.uploaded"})
	}

	kind, _, _ := mime.ParseMediaType(c.r.Header.Get("Content-Type"))
	if kind != "multipart/form-data" {
		data, err := io.ReadAll(io.LimitReader(c.r.Body, app.MaxMediaSize+1))
		if err != nil {
			return nil, app.Invalid("errors.upload_aborted")
		}
		q := c.r.URL.Query()
		upload(q.Get("name"), q.Get("title"), q.Get("alt"), data)
		if !results[0].OK {
			return nil, app.Fail(http.StatusUnprocessableEntity, "UPLOAD", results[0].Message)
		}
		return map[string]any{"results": results}, nil
	}

	reader, err := c.r.MultipartReader()
	if err != nil {
		return nil, app.Invalid("errors.no_file")
	}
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
		data, err := io.ReadAll(io.LimitReader(part, app.MaxMediaSize+1))
		part.Close()
		if err != nil {
			results = append(results, result{File: name, Message: "@upload.unreadable"})
			continue
		}
		upload(name, "", "", data)
	}
	if len(results) == 0 {
		return nil, app.Invalid("errors.no_file")
	}
	return map[string]any{"results": results}, nil
}

// connectorTransfer hands a waiting file (for example a media upload) to the site that
// was told about it in a signed command. The token in the address is the credential.
func (s *Server) connectorTransfer(w http.ResponseWriter, r *http.Request) {
	path, name, ok := s.app.Transfer(r.PathValue("token"))
	if !ok {
		// Only requests without a valid token count towards the limit of the address.
		if !s.connLimiter.Allow("dl:" + s.clientIP(r)) {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.NewReplacer(`"`, "", "\\", "", "\r", "", "\n", "").Replace(name)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", info.ModTime(), f)
}
