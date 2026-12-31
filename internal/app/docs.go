package app

import (
	"lighthouse/internal/lang"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// MaxDocSize is the largest document that can be attached to a plugin.
const MaxDocSize = 25 << 20

// docTypes lists the accepted document types with the content type they are served with.
// Formats a browser would run as a page (HTML, SVG) are not accepted.
var docTypes = map[string]string{
	".pdf": "application/pdf", ".txt": "text/plain; charset=utf-8", ".md": "text/markdown; charset=utf-8", ".csv": "text/csv; charset=utf-8",
	".doc": "application/msword", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls": "application/vnd.ms-excel", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt": "application/vnd.ms-powerpoint", ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".odt": "application/vnd.oasis.opendocument.text", ".ods": "application/vnd.oasis.opendocument.spreadsheet", ".odp": "application/vnd.oasis.opendocument.presentation",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".zip": "application/zip", ".json": "application/json",
}

// DocContentType returns the content type a document is served with.
func DocContentType(name string) string {
	if t, ok := docTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

func (a *App) docDir(pluginID int64) string {
	return filepath.Join(a.Cfg.DataDir, "docs", strconv.FormatInt(pluginID, 10))
}

// DocPath returns the location of a stored document.
func (a *App) DocPath(d store.PluginDoc) string {
	return filepath.Join(a.docDir(d.PluginID), d.Stored)
}

// cleanFileName keeps the name of an uploaded file readable and harmless.
func cleanFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if unicode.IsPrint(r) && !strings.ContainsRune(`/\:*?"<>|`, r) {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len([]rune(out)) > 150 {
		out = string([]rune(out)[:150])
	}
	return out
}

// AddPluginDoc stores a document for a repository plugin.
func (a *App) AddPluginDoc(plugin store.Plugin, fileName string, data []byte, actor string) (store.PluginDoc, error) {
	name := cleanFileName(fileName)
	ext := strings.ToLower(filepath.Ext(name))
	if name == "" || name == "." {
		return store.PluginDoc{}, Invalid("errors.filename_missing")
	}
	if _, ok := docTypes[ext]; !ok {
		return store.PluginDoc{}, InvalidP("errors.file_type_refused", lang.Params{"type": ext})
	}
	if len(data) == 0 {
		return store.PluginDoc{}, Invalid("errors.file_empty")
	}
	if len(data) > MaxDocSize {
		return store.PluginDoc{}, Invalid("errors.file_over_25mb")
	}
	dir := a.docDir(plugin.ID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return store.PluginDoc{}, Fail(http.StatusInternalServerError, "STORAGE", "errors.docs_dir_not_writable")
	}
	stored := keys.RandomToken(16) + ext
	if err := os.WriteFile(filepath.Join(dir, stored), data, 0o640); err != nil {
		return store.PluginDoc{}, Fail(http.StatusInternalServerError, "STORAGE", "errors.doc_save_failed")
	}
	d := store.PluginDoc{PluginID: plugin.ID, Filename: name, Stored: stored, Size: int64(len(data)), UploadedBy: actor}
	id, err := a.Store.CreatePluginDoc(d)
	if err != nil {
		os.Remove(filepath.Join(dir, stored))
		return d, err
	}
	a.Store.Audit(actor, "", "repo.doc_add", plugin.Slug, lang.Ref("auditlog.doc_added", lang.Params{"name": name}))
	return a.Store.PluginDoc(id)
}

// ReplacePluginDoc stores a new edition of a document and removes the one before. The old one goes
// only once the new one is in place.
func (a *App) ReplacePluginDoc(plugin store.Plugin, old store.PluginDoc, fileName string, data []byte, actor string) (store.PluginDoc, error) {
	if old.PluginID != plugin.ID {
		return store.PluginDoc{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.not_found")
	}
	d, err := a.AddPluginDoc(plugin, fileName, data, actor)
	if err != nil {
		return d, err
	}
	return d, a.DeletePluginDoc(plugin, old, actor)
}

// DeletePluginDoc removes a document.
func (a *App) DeletePluginDoc(plugin store.Plugin, d store.PluginDoc, actor string) error {
	if err := a.Store.DeletePluginDoc(d.ID); err != nil {
		return err
	}
	os.Remove(a.DocPath(d))
	a.Store.Audit(actor, "", "repo.doc_delete", plugin.Slug, lang.Ref("auditlog.doc_removed", lang.Params{"name": d.Filename}))
	return nil
}
