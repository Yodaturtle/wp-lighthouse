package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// ManageMinConnector is the first connector version with the standard management.
const ManageMinConnector = "0.7.0"

// MaxMediaSize limits a single media upload through Lighthouse.
const MaxMediaSize = 64 << 20

// maxManageArgs keeps a command below the size a connector accepts.
const maxManageArgs = 900 << 10

// ManageSpec describes one command of the standard management.
type ManageSpec struct {
	Cap    string // capability the site has to grant
	Level  int    // permission level on the site group
	StepUp bool   // needs a fresh sign-in
	Change bool   // changes the site and is written to the log
	Area   string // log action: site.content, site.media, site.users, site.roles
	// MinConnector is the first connector version that knows the command, when it is newer
	// than the standard management.
	MinConnector string
}

// RolesMinConnector is the first connector version that edits roles and capabilities.
const RolesMinConnector = "0.31.0"

// ManageCommands lists what the standard management may send to a site.
var ManageCommands = map[string]ManageSpec{
	"content.list":    {Cap: protocol.CapContent, Level: auth.LevelRead},
	"content.get":     {Cap: protocol.CapContent, Level: auth.LevelRead},
	"content.save":    {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.content"},
	"content.trash":   {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.content"},
	"content.restore": {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.content"},
	"content.delete":  {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.content"},
	"media.list":      {Cap: protocol.CapContent, Level: auth.LevelRead},
	"media.update":    {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.media"},
	"media.delete":    {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.media"},
	"media.usage":     {Cap: protocol.CapContent, Level: auth.LevelRead},
	"users.list":      {Cap: protocol.CapUsers, Level: auth.LevelManage},
	"users.create":    {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.users"},
	"users.update":    {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.users"},
	"users.delete":    {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.users"},
	"users.reset":     {Cap: protocol.CapUsers, Level: auth.LevelManage, Change: true, Area: "site.users"},
	"users.logout":    {Cap: protocol.CapUsers, Level: auth.LevelManage, Change: true, Area: "site.users"},
	// Roles fall under the right to manage users: whoever may create an administrator may also
	// shape the roles.
	"roles.list":       {Cap: protocol.CapUsers, Level: auth.LevelManage, MinConnector: RolesMinConnector},
	"roles.save":       {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.roles", MinConnector: RolesMinConnector},
	"roles.create":     {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.roles", MinConnector: RolesMinConnector},
	"roles.delete":     {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.roles", MinConnector: RolesMinConnector},
	"roles.cap_add":    {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.roles", MinConnector: RolesMinConnector},
	"roles.cap_remove": {Cap: protocol.CapUsers, Level: auth.LevelManage, StepUp: true, Change: true, Area: "site.roles", MinConnector: RolesMinConnector},
	// Menus and navigations belong to the content of a site.
	"menus.list":      {Cap: protocol.CapContent, Level: auth.LevelRead, MinConnector: MenusMinConnector},
	"menus.get":       {Cap: protocol.CapContent, Level: auth.LevelRead, MinConnector: MenusMinConnector},
	"menus.search":    {Cap: protocol.CapContent, Level: auth.LevelRead, MinConnector: MenusMinConnector},
	"menus.save":      {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.menus", MinConnector: MenusMinConnector},
	"menus.delete":    {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.menus", MinConnector: MenusMinConnector},
	"menus.locations": {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.menus", MinConnector: MenusMinConnector},
	// Comments are content as well. They name persons with their address, so reading them takes
	// the right to manage the site.
	"comments.list":    {Cap: protocol.CapContent, Level: auth.LevelManage, MinConnector: CommentsMinConnector},
	"comments.get":     {Cap: protocol.CapContent, Level: auth.LevelManage, MinConnector: CommentsMinConnector},
	"comments.authors": {Cap: protocol.CapContent, Level: auth.LevelManage, MinConnector: CommentsMinConnector},
	"comments.set":     {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.comments", MinConnector: CommentsMinConnector},
	"comments.clear":   {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.comments", MinConnector: CommentsMinConnector},
	"comments.save":    {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.comments", MinConnector: CommentsMinConnector},
	"comments.reply":   {Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.comments", MinConnector: CommentsMinConnector},
}

// MenusMinConnector is the first connector version that manages menus.
const MenusMinConnector = "0.46.0"

// MediaUploadSpec is the rule for uploads, which travel as files instead of plain commands.
var MediaUploadSpec = ManageSpec{Cap: protocol.CapContent, Level: auth.LevelManage, Change: true, Area: "site.media"}

// CheckManage reports why a site cannot take a command of the standard management.
func CheckManage(site store.Site, spec ManageSpec) error {
	if site.RemoteID == 0 && repo.CompareVersions(site.ConnectorVersion, ManageMinConnector) < 0 {
		return FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.manage_connector_too_old", lang.Params{"min": ManageMinConnector})
	}
	if spec.MinConnector != "" && site.RemoteID == 0 && repo.CompareVersions(site.ConnectorVersion, spec.MinConnector) < 0 {
		return FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.manage_connector_too_old", lang.Params{"min": spec.MinConnector})
	}
	if !SiteHasCap(site, spec.Cap) {
		key := "errors.content_cap_off"
		if spec.Cap == protocol.CapUsers {
			key = "errors.users_cap_off"
		}
		return Fail(http.StatusConflict, "NOT_ALLOWED", key)
	}
	return nil
}

// Manage sends a command of the standard management to a site, or hands it to the
// instance that owns the site.
func (a *App) Manage(ctx context.Context, site store.Site, command string, args map[string]any, actor string) (json.RawMessage, error) {
	spec, ok := ManageCommands[command]
	if !ok {
		return nil, Invalid("errors.unknown_action")
	}
	if err := CheckManage(site, spec); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	if raw, _ := json.Marshal(args); len(raw) > maxManageArgs {
		return nil, Invalid("errors.content_too_large")
	}
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/manage", map[string]any{"command": command, "args": args}, &out, actor)
		if err == nil {
			a.noteComments(site, command, out)
		}
		return out, remoteTooOld(err, ri)
	}
	data, err := a.SendCommand(ctx, site, command, args, actor, 60*time.Second)
	if err == nil {
		a.noteComments(site, command, data)
	}
	return data, err
}

// remoteTooOld turns the "unknown endpoint" of an older coupled instance into a clear message.
func remoteTooOld(err error, ri store.RemoteInstance) error {
	if unknownEndpoint(err) {
		return FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.11"})
	}
	return err
}

// ManageSummary describes a changing command for the log. Content never appears in it.
func ManageSummary(command string, args map[string]any) string {
	str := func(key string) string {
		v, _ := args[key].(string)
		return strings.TrimSpace(v)
	}
	id := ""
	if v, ok := args["id"].(float64); ok && v > 0 {
		id = fmt.Sprintf(" #%d", int64(v))
	}
	kind := map[string]string{"page": "@auditlog.kind_page", "post": "@auditlog.kind_post"}[str("type")]
	if kind == "" {
		kind = "@auditlog.kind_content"
	}
	title := ""
	if t := str("title"); t != "" {
		title = lang.Ref("texts.quoted_after", lang.Params{"text": clip(t, 80)})
	}
	p := lang.Params{"id": id, "title": title}
	switch command {
	case "content.save":
		if id == "" {
			return lang.Ref("auditlog.content_created", lang.Params{"kind": kind, "title": title})
		}
		return lang.Ref("auditlog.content_saved", p)
	case "content.trash":
		return lang.Ref("auditlog.content_trashed", p)
	case "content.restore":
		return lang.Ref("auditlog.content_restored", p)
	case "content.delete":
		return lang.Ref("auditlog.content_deleted", p)
	case "media.update":
		return lang.Ref("auditlog.media_updated", p)
	case "media.delete":
		return lang.Ref("auditlog.media_deleted", p)
	case "users.create":
		key := "auditlog.user_created"
		if b, _ := args["notify"].(bool); b {
			key = "auditlog.user_created_mail"
		}
		return lang.Ref(key, lang.Params{"login": clip(str("login"), 60), "role": clip(str("role"), 40)})
	case "users.update":
		fields := []string{}
		for _, k := range []string{"email", "first_name", "last_name", "name", "role"} {
			if _, ok := args[k]; ok {
				fields = append(fields, map[string]string{"email": "@auditlog.field_email", "first_name": "@auditlog.field_first_name", "last_name": "@auditlog.field_last_name", "name": "@auditlog.field_name", "role": lang.Ref("auditlog.field_role", lang.Params{"role": clip(str("role"), 40)})}[k])
			}
		}
		return lang.Ref("auditlog.user_updated", lang.Params{"id": id, "fields": fields})
	case "users.delete":
		if str("content") == "reassign" {
			return lang.Ref("auditlog.user_deleted_reassign", p)
		}
		return lang.Ref("auditlog.user_deleted", p)
	case "users.reset":
		return lang.Ref("auditlog.user_reset", p)
	case "users.logout":
		return lang.Ref("auditlog.user_logout", p)
	case "roles.save", "roles.delete":
		return lang.Ref("auditlog.role_request", lang.Params{"role": clip(str("role"), 60)})
	case "menus.save":
		name := lang.Params{"id": id, "name": clip(str("name"), 80)}
		if id == "" {
			return lang.Ref("auditlog.menu_created", name)
		}
		return lang.Ref("auditlog.menu_saved", name)
	case "menus.delete":
		return lang.Ref("auditlog.menu_deleted", p)
	case "menus.locations":
		return lang.Ref("auditlog.menu_locations", nil)
	case "roles.create":
		return lang.Ref("auditlog.role_request", lang.Params{"role": clip(str("name"), 80)})
	case "comments.set", "comments.clear", "comments.save", "comments.reply":
		return commentsSummary(command, args, id)
	case "roles.cap_add", "roles.cap_remove":
		if list, ok := args["caps"].([]any); ok && command == "roles.cap_remove" {
			return lang.Ref("auditlog.caps_request", lang.Params{"count": len(list)})
		}
		return lang.Ref("auditlog.cap_request", lang.Params{"cap": clip(str("cap"), 120)})
	}
	return command
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

var loginTargets = regexp.MustCompile(`^(post\.php\?post=\d+&action=edit|post-new\.php(\?post_type=page)?|edit\.php(\?post_type=page)?|upload\.php(\?item=\d+)?|users\.php|user-edit\.php\?user_id=\d+|user-new\.php|plugins\.php|themes\.php|options-general\.php|update-core\.php|site-health\.php|nav-menus\.php|widgets\.php|customize\.php|site-editor\.php|view\?post=\d+|home)$`)

// pluginPages are pages plugins add to the backend menu. The connector (from 0.16) opens only
// those it saw in the menu itself; anything else leads to the dashboard.
var pluginPages = regexp.MustCompile(`^[a-z0-9-]{1,40}\.php\?(post_type=[A-Za-z0-9_-]{1,40}&)?page=[A-Za-z0-9_./-]{1,120}$`)

// LoginTarget reports whether a backend screen may be opened directly after the sign-in.
func LoginTarget(to string) bool {
	return to == "" || loginTargets.MatchString(to) || (pluginPages.MatchString(to) && !strings.Contains(to, ".."))
}

/* ------------------------------------------------------------------ transfers */

// transfer is a file that waits to be fetched by a site, for example a media upload.
type transfer struct {
	path    string
	name    string
	siteID  string
	expires time.Time
}

type transfers struct {
	mu    sync.Mutex
	items map[string]transfer
}

func (a *App) transferDir() string { return filepath.Join(a.Cfg.DataDir, "tmp") }

// CleanTransfers removes files nobody fetched. It also runs at the start, when files of a
// previous run may be left over.
func (a *App) CleanTransfers(all bool) {
	a.transfers.mu.Lock()
	defer a.transfers.mu.Unlock()
	now := time.Now()
	for hash, t := range a.transfers.items {
		if all || t.expires.Before(now) {
			os.Remove(t.path)
			delete(a.transfers.items, hash)
		}
	}
	if all {
		os.RemoveAll(a.transferDir())
	}
}

func (a *App) addTransfer(siteID, name string, data []byte) (token string, err error) {
	if err := os.MkdirAll(a.transferDir(), 0o750); err != nil {
		return "", err
	}
	token = keys.RandomToken(32)
	path := filepath.Join(a.transferDir(), keys.RandomToken(12))
	if err := os.WriteFile(path, data, 0o640); err != nil {
		return "", err
	}
	a.transfers.mu.Lock()
	if a.transfers.items == nil {
		a.transfers.items = map[string]transfer{}
	}
	a.transfers.items[keys.HashToken(token)] = transfer{path: path, name: name, siteID: siteID, expires: time.Now().Add(10 * time.Minute)}
	a.transfers.mu.Unlock()
	return token, nil
}

func (a *App) dropTransfer(token string) {
	a.transfers.mu.Lock()
	defer a.transfers.mu.Unlock()
	hash := keys.HashToken(token)
	if t, ok := a.transfers.items[hash]; ok {
		os.Remove(t.path)
		delete(a.transfers.items, hash)
	}
}

// Transfer returns the file behind a transfer token. The token stays valid until its
// command has finished, so a site can retry a broken download.
func (a *App) Transfer(token string) (path, name string, ok bool) {
	a.transfers.mu.Lock()
	defer a.transfers.mu.Unlock()
	t, found := a.transfers.items[keys.HashToken(token)]
	if !found || t.expires.Before(time.Now()) {
		return "", "", false
	}
	return t.path, t.name, true
}

// MediaUpload adds a file to the media library of a site.
func (a *App) MediaUpload(ctx context.Context, site store.Site, name, title, alt string, data []byte, actor string) (json.RawMessage, error) {
	if err := CheckManage(site, MediaUploadSpec); err != nil {
		return nil, err
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || len(name) > 200 {
		return nil, Invalid("errors.filename_invalid")
	}
	if len(data) == 0 {
		return nil, Invalid("errors.file_empty")
	}
	if len(data) > MaxMediaSize {
		return nil, Invalid("errors.file_over_64mb")
	}
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		q := url.Values{"name": {name}, "title": {title}, "alt": {alt}}
		var out json.RawMessage
		err = a.remoteDo(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/media?"+q.Encode(), data, "application/octet-stream", &out, actor)
		return out, remoteTooOld(err, ri)
	}
	token, err := a.addTransfer(site.ID, name, data)
	if err != nil {
		return nil, Fail(http.StatusInternalServerError, "STORAGE", "errors.file_buffer_failed")
	}
	defer a.dropTransfer(token)
	sum := sha256.Sum256(data)
	return a.SendCommand(ctx, site, "media.upload", map[string]any{
		"name": name, "title": title, "alt": alt,
		"sha256": hex.EncodeToString(sum[:]), "size": len(data),
		"download_url": a.BaseURL() + "/connector/v1/transfer/" + token,
	}, actor, 5*time.Minute)
}

// roleChanges is what the connector reports about a change of roles or capabilities.
type roleChanges struct {
	Role        string   `json:"role"`
	NameBefore  string   `json:"name_before"`
	NameAfter   string   `json:"name_after"`
	CopyFrom    string   `json:"copy_from"`
	Added       []string `json:"added"`
	Removed     []string `json:"removed"`
	Replacement string   `json:"replacement"`
	Users       int      `json:"users"`
	Moved       int      `json:"moved"`
	Cap         string   `json:"cap"`
	Caps        []string `json:"caps"`
	Roles       []string `json:"roles"`
}

// capList joins capability names for the log; very long lists are cut with their number.
func capList(caps []string) string {
	const shown = 60
	if len(caps) == 0 {
		return "–"
	}
	if len(caps) <= shown {
		return strings.Join(caps, ", ")
	}
	return strings.Join(caps[:shown], ", ") + lang.Ref("auditlog.role_caps_more", lang.Params{"count": len(caps) - shown})
}

// ManageResultSummary describes a changing command for the log with what the site reports it
// did. For roles that is the state before and after, for comments their number; other commands
// keep ManageSummary.
func ManageResultSummary(command string, args map[string]any, data json.RawMessage) string {
	if strings.HasPrefix(command, "comments.") && len(data) > 0 {
		return commentsResult(command, args, data)
	}
	if !strings.HasPrefix(command, "roles.") || len(data) == 0 {
		return ManageSummary(command, args)
	}
	var res struct {
		Changes roleChanges `json:"changes"`
	}
	if json.Unmarshal(data, &res) != nil {
		return ManageSummary(command, args)
	}
	ch := res.Changes
	role := clip(ch.Role, 60)
	switch command {
	case "roles.save":
		parts := []string{}
		if ch.NameBefore != ch.NameAfter && ch.NameAfter != "" {
			parts = append(parts, lang.Ref("auditlog.role_renamed", lang.Params{"before": clip(ch.NameBefore, 80), "after": clip(ch.NameAfter, 80)}))
		}
		if len(ch.Added) > 0 {
			parts = append(parts, lang.Ref("auditlog.role_caps_added", lang.Params{"caps": capList(ch.Added)}))
		}
		if len(ch.Removed) > 0 {
			parts = append(parts, lang.Ref("auditlog.role_caps_removed", lang.Params{"caps": capList(ch.Removed)}))
		}
		if len(parts) == 0 {
			return lang.Ref("auditlog.role_unchanged", lang.Params{"role": role})
		}
		return lang.Ref("auditlog.role_saved", lang.Params{"role": role, "changes": parts})
	case "roles.create":
		key := "auditlog.role_created"
		if ch.CopyFrom != "" {
			key = "auditlog.role_copied"
		}
		return lang.Ref(key, lang.Params{"role": role, "name": clip(ch.NameAfter, 80), "from": clip(ch.CopyFrom, 60), "caps": capList(ch.Added)})
	case "roles.delete":
		if ch.Users > 0 {
			return lang.Ref("auditlog.role_deleted_users", lang.Params{"role": role, "name": clip(ch.NameBefore, 80), "caps": capList(ch.Removed), "count": ch.Users, "replacement": clip(ch.Replacement, 60)})
		}
		return lang.Ref("auditlog.role_deleted", lang.Params{"role": role, "name": clip(ch.NameBefore, 80), "caps": capList(ch.Removed)})
	case "roles.cap_add":
		return lang.Ref("auditlog.cap_created", lang.Params{"cap": clip(ch.Cap, 120)})
	case "roles.cap_remove":
		if len(ch.Caps) > 1 {
			return lang.Ref("auditlog.caps_removed", lang.Params{"caps": capList(ch.Caps), "roles": strings.Join(ch.Roles, ", ")})
		}
		return lang.Ref("auditlog.cap_removed", lang.Params{"cap": clip(ch.Cap, 120), "roles": strings.Join(ch.Roles, ", ")})
	}
	return ManageSummary(command, args)
}
