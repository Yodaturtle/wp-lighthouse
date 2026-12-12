package app

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// PackCode is the job that fetches the folder of an installed plugin or theme as an archive.
const PackCode = "code.pack"

// PackMinConnector is the first connector that hands over archives in pieces.
const PackMinConnector = "0.43.0"

// Bounds for an archive a site hands over: its size, and the size of one piece.
const (
	packMaxBytes = 600 << 20
	packMaxPiece = 1 << 20
)

var (
	packID   = regexp.MustCompile(`^[a-z0-9]{32}$`)
	packHash = regexp.MustCompile(`^[a-f0-9]{64}$`)
	packName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// packAllowed tells why the code of a site cannot be fetched; empty when it can.
func packAllowed(site store.Site) string {
	switch {
	case site.RemoteID != 0 && site.RemoteLevel < auth.LevelManage:
		return "@jobs.reason_access"
	case !SiteHasCap(site, protocol.CapPlugins):
		return "@jobs.reason_not_allowed"
	case repo.CompareVersions(site.ConnectorVersion, PackMinConnector) < 0:
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": PackMinConnector})
	case site.Mode == "pull":
		return "@jobs.reason_not_in_pull"
	}
	return ""
}

func (a *App) fetchedDir() string { return filepath.Join(a.Cfg.DataDir, "fetched") }

// runPack lets the site build the archive, reads it piece by piece and keeps it for download.
// What arrives is taken as bytes of a file: checked against the size and hash the site named,
// bounded, never unpacked.
func (a *App) runPack(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	finish := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		return status, message
	}
	// A piece that got lost on the way is asked for again: reading does not change anything.
	send := func(command string, cargs map[string]any, out any) error {
		var err error
		for attempt := 0; attempt < 5; attempt++ {
			var data json.RawMessage
			cctx, ccancel := context.WithTimeout(ctx, 3*time.Minute)
			data, err = a.SiteCodeCommand(cctx, site, command, cargs, actor)
			ccancel()
			if err == nil {
				if json.Unmarshal(data, out) != nil {
					return &CommandError{"BAD_ANSWER", "@command.unexpected"}
				}
				return nil
			}
			ce, ok := err.(*CommandError)
			if !ok || (ce.Code != "TRANSPORT" && ce.Code != "TIMEOUT" && ce.Code != "UNAVAILABLE") || command == "pack.start" {
				return err
			}
			select {
			case <-a.stop:
				return &CommandError{"STOPPED", "@command.restarted"}
			case <-time.After(5 * time.Second):
			}
		}
		return err
	}

	var head struct {
		ID     string `json:"id"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
		Files  int    `json:"files"`
	}
	start := map[string]any{"kind": args["kind"], "file": args["file"], "slug": args["slug"]}
	if err := send("pack.start", start, &head); err != nil {
		return finish("failed", err.Error())
	}
	end := func() {
		var done map[string]any
		send("pack.end", map[string]any{"id": head.ID}, &done)
	}
	if !packID.MatchString(head.ID) || !packHash.MatchString(head.SHA256) || head.Size <= 0 {
		return finish("failed", "@command.unexpected")
	}
	if head.Size > packMaxBytes {
		end()
		return finish("failed", lang.Ref("jobs.pack_too_large", lang.Params{"size": head.Size >> 20, "max": packMaxBytes >> 20}))
	}
	if err := os.MkdirAll(a.fetchedDir(), 0o750); err != nil {
		end()
		return finish("failed", "@jobs.pack_not_stored")
	}
	file := keys.RandomToken(16) + ".zip"
	path := filepath.Join(a.fetchedDir(), file)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		end()
		return finish("failed", "@jobs.pack_not_stored")
	}
	fail := func(message string) (string, string) {
		out.Close()
		os.Remove(path)
		end()
		return finish("failed", message)
	}
	hash := sha256.New()
	var offset int64
	for offset < head.Size {
		select {
		case <-a.stop:
			return fail("@command.restarted")
		case <-ctx.Done():
			return fail("@command.timeout")
		default:
		}
		var piece struct {
			Offset int64  `json:"offset"`
			Data   string `json:"data"`
		}
		if err := send("pack.read", map[string]any{"id": head.ID, "offset": offset}, &piece); err != nil {
			return fail(err.Error())
		}
		data, derr := base64.StdEncoding.DecodeString(piece.Data)
		if derr != nil || piece.Offset != offset || len(data) == 0 || len(data) > packMaxPiece || offset+int64(len(data)) > head.Size {
			return fail("@command.unexpected")
		}
		if _, err := out.Write(data); err != nil {
			return fail("@jobs.pack_not_stored")
		}
		hash.Write(data)
		offset += int64(len(data))
		a.Store.SetItemProgress(item.ID, fmt.Sprintf("%d %%", offset*100/head.Size))
	}
	if err := out.Close(); err != nil {
		os.Remove(path)
		end()
		return finish("failed", "@jobs.pack_not_stored")
	}
	end()
	if hex.EncodeToString(hash.Sum(nil)) != head.SHA256 {
		os.Remove(path)
		return finish("failed", "@jobs.pack_damaged")
	}
	// It has to be an archive that can be opened; its content is not looked at.
	zr, err := zip.OpenReader(path)
	if err != nil {
		os.Remove(path)
		return finish("failed", "@jobs.pack_damaged")
	}
	entries := len(zr.File)
	zr.Close()

	base, _ := args["slug"].(string)
	if f, _ := args["file"].(string); f != "" {
		base = strings.TrimSuffix(filepath.Base(f), ".php")
		if dir := filepath.Dir(filepath.ToSlash(f)); dir != "." {
			base = dir
		}
	}
	if base = strings.Trim(packName.ReplaceAllString(base, "-"), "-."); base == "" {
		base = "archive"
	}
	if err := a.Store.AddFetchedFile(store.FetchedFile{ItemID: item.ID, JobID: item.JobID, SiteID: site.ID, SiteName: site.Name, Name: base + ".zip",
		Size: head.Size, SHA256: head.SHA256, File: file, CreatedBy: actor, CreatedAt: a.Clock().Unix()}); err != nil {
		os.Remove(path)
		return finish("failed", "@jobs.pack_not_stored")
	}
	return finish("ok", lang.Ref("jobs.pack_done", lang.Params{"files": entries, "size": formatBytes(head.Size)}))
}

// formatBytes names a size in KB or MB, with the decimal mark of the language of the instance.
func formatBytes(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", max(n>>10, 1))
	}
	return strings.Replace(fmt.Sprintf("%.1f MB", float64(n)/(1<<20)), ".", lang.T("format.decimal_mark", nil), 1)
}

// FetchedPath is where the archive of a part of a job lies; the name comes from the own store.
func (a *App) FetchedPath(f store.FetchedFile) string {
	return filepath.Join(a.fetchedDir(), filepath.Base(f.File))
}

// PruneFetched removes fetched archives that are older than their period, and files nobody
// knows any more.
func (a *App) PruneFetched(days int) {
	files, err := a.Store.FetchedFiles(0)
	if err != nil {
		return
	}
	known := map[string]bool{}
	limit := a.Clock().AddDate(0, 0, -days).Unix()
	for _, f := range files {
		if days != KeepForever && f.CreatedAt < limit {
			os.Remove(a.FetchedPath(f))
			a.Store.DeleteFetchedFile(f.ItemID)
			continue
		}
		known[filepath.Base(f.File)] = true
	}
	entries, _ := os.ReadDir(a.fetchedDir())
	for _, e := range entries {
		// A file without an entry is the rest of a run that was cut off.
		if info, err := e.Info(); err == nil && !known[e.Name()] && time.Since(info.ModTime()) > 2*time.Hour {
			os.Remove(filepath.Join(a.fetchedDir(), e.Name()))
		}
	}
}
