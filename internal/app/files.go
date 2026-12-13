package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// FilesMinConnector is the first connector that opens the files of the WordPress folder.
const FilesMinConnector = "0.44.0"

// Bounds of the file access: the piece Lighthouse sends, the largest piece it takes, the
// largest file it passes on, the largest text it opens for editing, and the entries of a folder.
const (
	filesPieceOut  = 512 << 10
	filesPieceIn   = 1 << 20
	FilesMaxUpload = 2 << 30
	FilesMaxText   = 1 << 20
	filesMaxList   = 5000
)

// FileEntry is one entry of a folder of a site. Everything in it is what the site says.
type FileEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // dir, file, link
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	MTime    int64  `json:"mtime"`
	Perms    string `json:"perms"`
	Writable bool   `json:"writable"`
	// Guarded: the connector lies here; the site refuses to delete it.
	Guarded bool `json:"guarded"`
}

// FileListing is a folder of a site.
type FileListing struct {
	Path      string      `json:"path"`
	Entries   []FileEntry `json:"entries"`
	Truncated bool        `json:"truncated"`
	Writable  bool        `json:"writable"`
}

// FilesAllowed tells whether the files of a site can be worked with from here.
func FilesAllowed(site store.Site) error {
	switch {
	case site.RemoteID != 0 && site.RemoteLevel < auth.LevelManage:
		// On a site of a coupled instance the access to that instance has to reach as far.
		return Fail(http.StatusConflict, "NOT_ALLOWED", "errors.files_remote")
	case site.Status != "paired":
		return Fail(http.StatusConflict, "NOT_ALLOWED", "errors.files_cap_off")
	case repo.CompareVersions(site.ConnectorVersion, FilesMinConnector) < 0:
		return FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.manage_connector_too_old", lang.Params{"min": FilesMinConnector})
	case !SiteHasCap(site, protocol.CapFiles):
		return Fail(http.StatusConflict, "NOT_ALLOWED", "errors.files_cap_off")
	case site.Mode == "pull":
		return Fail(http.StatusConflict, "NOT_ALLOWED", "errors.files_pull")
	}
	return nil
}

// SitePath cleans a path inside the WordPress folder of a site: parts separated by slashes,
// no steps upwards, nothing a file system could read as something else. The site checks again.
func SitePath(path string) (string, error) {
	path = strings.Trim(path, "/")
	if len(path) > 1000 || !utf8.ValidString(path) || strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || r == '\\' }) {
		return "", Invalid("errors.files_path")
	}
	if path == "" {
		return "", nil
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 || strings.HasPrefix(part, ".lhc-part-") {
			return "", Invalid("errors.files_path")
		}
	}
	return path, nil
}

// CodeCommands are the commands that reach the files of a site in pieces. A coupled instance
// passes them on one by one to the instance that owns the site.
var CodeCommands = map[string]bool{
	"files.list": true, "files.read": true, "files.write": true, "files.delete": true, "files.mkdir": true,
	"pack.start": true, "pack.read": true, "pack.end": true,
	"backup.start": true, "backup.step": true, "backup.read": true, "backup.done": true, "backup.cancel": true, "backup.list": true, "backup.want": true,
}

// CodeCommandAllowed tells whether such a command may go to a site from here.
func CodeCommandAllowed(site store.Site, command string) error {
	if !CodeCommands[command] {
		return Invalid("errors.unknown_action")
	}
	if strings.HasPrefix(command, "files.") {
		return FilesAllowed(site)
	}
	reason := packAllowed(site)
	if strings.HasPrefix(command, "backup.") {
		reason = backupAllowed(site)
	}
	if reason != "" {
		return &Error{Status: http.StatusConflict, Code: "NOT_ALLOWED", Message: lang.Render(reason)}
	}
	return nil
}

// SiteCodeCommand sends one of these commands to a site: signed to an own site, through the
// owning instance to a site of a coupled one.
func (a *App) SiteCodeCommand(ctx context.Context, site store.Site, command string, args map[string]any, actor string) (json.RawMessage, error) {
	if site.RemoteID == 0 {
		return a.sendCommand(ctx, site, command, args, actor, 2*time.Minute, keys.RandomToken(16))
	}
	ri, err := a.remoteOf(site)
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/command", map[string]any{"command": command, "args": args}, &out, actor)
	if unknownEndpoint(err) {
		return nil, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.60"})
	}
	return out, err
}

// fileCommand sends one command of the file access.
func (a *App) fileCommand(ctx context.Context, site store.Site, command string, args map[string]any, actor string, out any) error {
	if err := FilesAllowed(site); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	data, err := a.SiteCodeCommand(cctx, site, command, args, actor)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil {
		return &CommandError{"BAD_ANSWER", "@command.unexpected"}
	}
	return nil
}

// FilesList reads a folder of a site. Names the interface could not hand back unchanged are
// left out; the rest is bounded and sorted, folders first.
func (a *App) FilesList(ctx context.Context, site store.Site, path, actor string) (FileListing, error) {
	var raw FileListing
	out := FileListing{Path: path, Entries: []FileEntry{}}
	if err := a.fileCommand(ctx, site, "files.list", map[string]any{"path": path}, actor, &raw); err != nil {
		return out, err
	}
	out.Truncated, out.Writable = raw.Truncated, raw.Writable
	for _, e := range raw.Entries {
		if len(out.Entries) >= filesMaxList {
			out.Truncated = true
			break
		}
		if clean, err := SitePath(e.Name); err != nil || clean != e.Name || strings.Contains(e.Name, "/") || e.Name == "" {
			continue
		}
		if e.Type != "dir" && e.Type != "file" && e.Type != "link" {
			continue
		}
		e.Perms = truncateText(strings.Map(func(r rune) rune {
			if r >= '0' && r <= '7' {
				return r
			}
			return -1
		}, e.Perms), 4)
		e.Size, e.MTime = max(e.Size, 0), max(e.MTime, 0)
		out.Entries = append(out.Entries, e)
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		if out.Entries[i].Dir != out.Entries[j].Dir {
			return out.Entries[i].Dir
		}
		return strings.ToLower(out.Entries[i].Name) < strings.ToLower(out.Entries[j].Name)
	})
	return out, nil
}

// filePiece is what the site answers when a file is read.
type filePiece struct {
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"`
}

// SiteFile is a file of a site that is being read, piece by piece.
type SiteFile struct {
	Size  int64
	MTime int64
	first []byte
	next  func(offset int64) ([]byte, error)
}

// FilesOpen asks for the first piece of a file, which tells its size.
func (a *App) FilesOpen(ctx context.Context, site store.Site, path, actor string) (*SiteFile, error) {
	read := func(offset int64) (filePiece, []byte, error) {
		var p filePiece
		if err := a.fileCommand(ctx, site, "files.read", map[string]any{"path": path, "offset": offset}, actor, &p); err != nil {
			return p, nil, err
		}
		data, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil || p.Offset != offset || len(data) > filesPieceIn || p.Size < 0 || offset+int64(len(data)) > p.Size || (len(data) == 0 && offset < p.Size) {
			return p, nil, &CommandError{"BAD_ANSWER", "@command.unexpected"}
		}
		return p, data, nil
	}
	head, data, err := read(0)
	if err != nil {
		return nil, err
	}
	f := &SiteFile{Size: head.Size, MTime: head.MTime, first: data}
	f.next = func(offset int64) ([]byte, error) {
		p, data, err := read(offset)
		if err != nil {
			return nil, err
		}
		// A file that changes while it is read would arrive as a mixture of two states.
		if p.Size != head.Size || p.MTime != head.MTime {
			return nil, &CommandError{"CONFLICT", "@errors.files_changed"}
		}
		return data, nil
	}
	return f, nil
}

// WriteTo hands the file on as it arrives; nothing of it is kept here.
func (f *SiteFile) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(f.first)
	offset := int64(n)
	for err == nil && offset < f.Size {
		var data []byte
		if data, err = f.next(offset); err == nil {
			n, err = w.Write(data)
			offset += int64(n)
		}
	}
	return offset, err
}

// FileText is a file opened for editing.
type FileText struct {
	Path   string `json:"path"`
	Text   string `json:"text"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
}

// FilesText reads a file as text for the editor: of limited size, and only if it is text.
func (a *App) FilesText(ctx context.Context, site store.Site, path, actor string) (FileText, error) {
	out := FileText{Path: path}
	f, err := a.FilesOpen(ctx, site, path, actor)
	if err != nil {
		return out, err
	}
	if f.Size > FilesMaxText {
		return out, Fail(http.StatusUnprocessableEntity, "SIZE", "errors.files_text_large")
	}
	var buf strings.Builder
	if _, err := f.WriteTo(&buf); err != nil {
		return out, err
	}
	text := buf.String()
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return out, Fail(http.StatusUnprocessableEntity, "REJECTED", "errors.files_not_text")
	}
	sum := sha256.Sum256([]byte(text))
	out.Text, out.SHA256, out.Size, out.MTime = text, hex.EncodeToString(sum[:]), f.Size, f.MTime
	return out, nil
}

// FilesWrite passes a file on to the site in pieces. The site puts it in place only when the
// last piece arrived and size and hash fit. expect names the hash the file there must still
// have, for saving from the editor.
func (a *App) FilesWrite(ctx context.Context, site store.Site, path string, r io.Reader, overwrite bool, expect, actor string) (int64, error) {
	if err := FilesAllowed(site); err != nil {
		return 0, err
	}
	// The site knows the pieces of one upload by this name.
	name := sha256.Sum256([]byte(keys.RandomToken(32)))
	id := hex.EncodeToString(name[:16])
	hash := sha256.New()
	buf := make([]byte, filesPieceOut)
	var offset int64
	for {
		n, rerr := io.ReadFull(r, buf)
		last := errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF)
		if rerr != nil && !last {
			return offset, Fail(http.StatusBadRequest, "INVALID", "errors.files_upload_broken")
		}
		if offset+int64(n) > FilesMaxUpload {
			return offset, Fail(http.StatusRequestEntityTooLarge, "SIZE", "errors.files_upload_large")
		}
		hash.Write(buf[:n])
		args := map[string]any{"path": path, "id": id, "offset": offset, "data": base64.StdEncoding.EncodeToString(buf[:n]), "overwrite": overwrite}
		if last {
			args["last"], args["size"], args["sha256"] = true, offset+int64(n), hex.EncodeToString(hash.Sum(nil))
			if expect != "" {
				args["expect"] = expect
			}
		}
		var done map[string]any
		if err := a.fileCommand(ctx, site, "files.write", args, actor, &done); err != nil {
			return offset, err
		}
		offset += int64(n)
		if last {
			return offset, nil
		}
	}
}

// FilesDelete removes a file, a link or a folder of a site.
func (a *App) FilesDelete(ctx context.Context, site store.Site, path string, recursive bool, actor string) (int, error) {
	var out struct {
		Removed int `json:"removed"`
	}
	err := a.fileCommand(ctx, site, "files.delete", map[string]any{"path": path, "recursive": recursive}, actor, &out)
	return out.Removed, err
}

// FilesMkdir creates a folder on a site.
func (a *App) FilesMkdir(ctx context.Context, site store.Site, path, actor string) error {
	var out map[string]any
	return a.fileCommand(ctx, site, "files.mkdir", map[string]any{"path": path}, actor, &out)
}
