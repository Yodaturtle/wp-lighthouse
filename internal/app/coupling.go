package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// Coupling of instances: an instance hands out coupling accesses (tokens with a scope); another
// instance uses such a token to show the sites here and to forward actions. Every action is
// planned and executed by the owning instance, so its rules always apply.

// TokenPrefix marks coupling tokens.
const TokenPrefix = "lhc_"

// RemoteAPI is the path prefix of the endpoints for coupled instances.
const RemoteAPI = "/api/remote/v1"

// remoteSyncInterval is the time between two synchronisations of a coupled instance.
const remoteSyncInterval = 2 * time.Minute

// KeySeparator joins the keys of the two accesses of an instance into the one string that is handed over.
const KeySeparator = "+"

// repoPart reports whether an access covers the repository: reading it or handing plugins over.
func repoPart(t store.AccessToken) bool { return t.Repo || t.Packages > 0 }

// CreateAccess creates the accesses for another instance. Sites and repository are separate
// accesses with a key each, so one can be withdrawn or get lost without touching the other.
// Both keys are returned as one string, which is shown only once.
func (a *App) CreateAccess(t store.AccessToken, actor, ip string) (string, []int64, error) {
	t.Name = strings.TrimSpace(t.Name)
	existing, _ := a.Store.AccessTokens()
	for _, e := range existing {
		if !strings.EqualFold(e.Name, t.Name) {
			continue
		}
		if t.Sites && e.Sites {
			return "", nil, InvalidP("errors.access_sites_exists", lang.Params{"name": e.Name})
		}
		if repoPart(t) && repoPart(e) {
			return "", nil, InvalidP("errors.access_repo_exists", lang.Params{"name": e.Name})
		}
	}
	var parts []store.AccessToken
	if t.Sites {
		p := t
		p.Repo, p.Packages = false, 0
		parts = append(parts, p)
	}
	if repoPart(t) {
		p := t
		p.Sites = false
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		// Reports the missing name or the empty scope.
		_, _, err := a.CreateAccessToken(t, actor, ip)
		return "", nil, err
	}
	var keysOut []string
	var ids []int64
	for _, p := range parts {
		key, id, err := a.CreateAccessToken(p, actor, ip)
		if err != nil {
			for _, done := range ids {
				a.Store.DeleteAccessToken(done)
			}
			return "", nil, err
		}
		keysOut, ids = append(keysOut, key), append(ids, id)
	}
	return strings.Join(keysOut, KeySeparator), ids, nil
}

// RevokeAccess withdraws an access, or with part "sites" or "repo" only that part of an access
// from before 0.19 that still covers both.
func (a *App) RevokeAccess(id int64, part, actor, ip string) error {
	t, err := a.Store.AccessToken(id)
	if err != nil {
		return err
	}
	detail := "@auditlog.token_deleted"
	switch {
	case part == "sites" && t.Sites && repoPart(t):
		err, detail = a.Store.SetAccessTokenScope(id, false, t.Repo, t.Packages), "@auditlog.token_sites_removed"
	case part == "repo" && t.Sites && repoPart(t):
		err, detail = a.Store.SetAccessTokenScope(id, true, false, 0), "@auditlog.token_repo_removed"
	default:
		_, err = a.Store.DeleteAccessToken(id)
	}
	if err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "coupling.token_delete", t.Name, detail)
	return nil
}

// AcceptsPackagesFrom reports whether the instance behind an access may bring plugins into the
// repository: through this access, or through the access to the repository that was issued for
// the same instance. Without it the instance cannot distribute packages to the sites it sees.
func (a *App) AcceptsPackagesFrom(t store.AccessToken) bool {
	if t.Packages > 0 {
		return true
	}
	all, _ := a.Store.AccessTokens()
	now := time.Now().Unix()
	for _, o := range all {
		if o.ID != t.ID && strings.EqualFold(o.Name, t.Name) && o.Packages > 0 && (o.ExpiresAt == 0 || o.ExpiresAt > now) {
			return true
		}
	}
	return false
}

// CreateAccessToken creates one coupling access and returns the token, which is shown only once.
func (a *App) CreateAccessToken(t store.AccessToken, actor, ip string) (string, int64, error) {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return "", 0, Invalid("errors.name_missing")
	}
	if !t.Sites && !t.Repo && t.Packages == 0 {
		return "", 0, Invalid("errors.access_grants_nothing")
	}
	if !t.Sites {
		// Without sites there is no right on sites and no sign-in to them.
		t.Level, t.Login, t.GroupIDs = auth.LevelRead, false, []int64{}
	}
	if t.Level < auth.LevelRead || t.Level > auth.LevelManage {
		return "", 0, Invalid("errors.right_invalid")
	}
	if t.ExpiresAt != 0 && t.ExpiresAt < time.Now().Unix() {
		return "", 0, Invalid("errors.expiry_in_past")
	}
	groups, _ := a.Store.Groups()
	known := map[int64]bool{}
	for _, g := range groups {
		known[g.ID] = true
	}
	for _, id := range t.GroupIDs {
		if !known[id] {
			return "", 0, Invalid("errors.a_group_missing")
		}
	}
	token := TokenPrefix + keys.RandomToken(32)
	t.TokenHash, t.CreatedBy = keys.HashToken(token), actor
	id, err := a.Store.CreateAccessToken(t)
	if err != nil {
		return "", 0, err
	}
	what := "@auditlog.token_repo_created"
	if t.Sites {
		what = "@auditlog.token_sites_created"
	}
	a.Store.Audit(actor, ip, "coupling.token_create", t.Name, what)
	return token, id, nil
}

// TokenGrants translates the scope of a coupling access into grants. A token never
// carries administrative or repository rights.
func TokenGrants(t store.AccessToken) auth.Grants {
	if !t.Sites {
		// An access for the repository alone sees no site at all.
		return auth.Grants{}
	}
	if len(t.GroupIDs) == 0 {
		return auth.Grants{All: t.Level, AllLogin: t.Login}
	}
	g := auth.Grants{Groups: map[int64]int{}, Login: map[int64]bool{}}
	for _, id := range t.GroupIDs {
		g.Groups[id] = t.Level
		if t.Login {
			g.Login[id] = true
		}
	}
	return g
}

// remoteSite is a site as the owning instance reports it.
type remoteSite struct {
	store.Site
	Level    int  `json:"level"`
	CanLogin bool `json:"can_login"`
}

type remoteInfo struct {
	InstanceID string `json:"instance_id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Packages   int    `json:"packages"`
	// What the access allows. Instances from before this distinction always showed their sites
	// and never their repository; a missing value means exactly that.
	Sites *bool `json:"sites"`
	Repo  bool  `json:"repo"`
}

func (i remoteInfo) grantsSites() bool { return i.Sites == nil || *i.Sites }

func newRemoteClient() *http.Client {
	return &http.Client{
		Timeout: 6 * time.Minute,
		// The token must only ever reach the configured instance.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// remoteCall performs a request against the API of a coupled instance.
func (a *App) remoteCall(ctx context.Context, ri store.RemoteInstance, method, path string, body, out any, actor string) error {
	var raw []byte
	contentType := ""
	if body != nil {
		raw, _ = json.Marshal(body)
		contentType = "application/json"
	}
	return a.remoteDo(ctx, ri, method, path, raw, contentType, out, actor)
}

// remoteRaw posts a package to a coupled instance.
func (a *App) remoteRaw(ctx context.Context, ri store.RemoteInstance, path string, data []byte, out any, actor string) error {
	return a.remoteDo(ctx, ri, http.MethodPost, path, data, "application/zip", out, actor)
}

func (a *App) remoteDo(ctx context.Context, ri store.RemoteInstance, method, path string, body []byte, contentType string, out any, actor string) error {
	if method != http.MethodGet && a.Paused() && !strings.HasSuffix(path, "/cancel") {
		return Fail(http.StatusConflict, "PAUSED", "errors.paused_no_commands")
	}
	token, err := a.Keys.Decrypt(ri.Token)
	if err != nil || token == "" {
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_token_unreadable", lang.Params{"name": ri.Name})
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, ri.URL+RemoteAPI+path, rd)
	if err != nil {
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_url_invalid", lang.Params{"name": ri.Name})
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Lighthouse-Actor", actor)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.remoteHTTP.Do(req)
	if err != nil {
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_unreachable", lang.Params{"name": ri.Name})
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_answer_incomplete", lang.Params{"name": ri.Name})
	}
	if resp.StatusCode >= 400 {
		var e struct {
			Error struct{ Code, Message, Key string }
		}
		json.Unmarshal(raw, &e)
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			return FailP(http.StatusBadGateway, "REMOTE_AUTH", "errors.remote_refuses_token", lang.Params{"name": ri.Name})
		case e.Error.Message != "":
			status := resp.StatusCode
			if status >= 500 {
				status = http.StatusBadGateway
			}
			fail := Fail(status, e.Error.Code, ri.Name+": "+e.Error.Message)
			fail.Key = e.Error.Key
			return fail
		}
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_http_error", lang.Params{"name": ri.Name, "status": resp.StatusCode})
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_answer_unreadable", lang.Params{"name": ri.Name})
		}
	}
	return nil
}

// RemoteInput describes a coupled instance in the settings.
type RemoteInput struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	GroupID int64  `json:"group_id"`
	// UseSites: show the sites of the other instance here. UseRepo: use its repository as a
	// source for the own sites. Both only as far as the access of the other instance allows.
	UseSites bool `json:"use_sites"`
	UseRepo  bool `json:"use_repo"`
	// PushMode and PushPluginIDs: which own plugins are handed over to the other instance on
	// their own, as far as its access accepts plugins.
	PushMode      int     `json:"push_mode"`
	PushPluginIDs []int64 `json:"push_plugin_ids"`
}

// splitKeys separates the keys of a string as CreateAccess hands it out.
func splitKeys(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool { return r == '+' || r == ',' || r == ';' || unicode.IsSpace(r) })
}

// repoUse reports whether a coupling concerns the repository of the other instance: it takes
// plugins from there, hands plugins over, or is the coupling that only holds the access for it.
func repoUse(ri store.RemoteInstance) bool {
	return ri.UseRepo || ri.PushMode != PushNone || !ri.UseSites
}

// AddRemote couples another instance. Its sites and its repository become separate couplings,
// each with its own key when the other instance handed out two; every key is verified first.
// It returns the ids of the couplings it created.
func (a *App) AddRemote(ctx context.Context, in RemoteInput, actor, ip string) ([]int64, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, Invalid("errors.name_missing")
	}
	base, err := a.NormalizeURL(in.URL)
	if err != nil {
		return nil, Invalid("errors.instance_url_invalid")
	}
	tokens := splitKeys(in.Token)
	if len(tokens) == 0 || len(tokens) > 2 {
		return nil, Invalid("errors.key_format_invalid")
	}
	for _, t := range tokens {
		if !strings.HasPrefix(t, TokenPrefix) {
			return nil, Invalid("errors.key_format_invalid")
		}
	}
	// The sites arrive in the site groups they have at home; this group only stands in for a site without one.
	if in.GroupID == 0 {
		if groups, _ := a.Store.Groups(); len(groups) > 0 {
			in.GroupID = groups[0].ID
		}
	}
	if _, err := a.Store.Group(in.GroupID); err != nil {
		return nil, Invalid("errors.group_missing")
	}
	wantRepo := in.UseRepo || in.PushMode != PushNone
	if !in.UseSites && !wantRepo {
		return nil, Invalid("errors.coupling_uses_nothing")
	}
	pushIDs, err := a.checkPush(in.PushMode, in.PushPluginIDs)
	if err != nil {
		return nil, err
	}
	// Every key is asked what it covers.
	type probed struct {
		enc  string
		info remoteInfo
	}
	var keysIn []probed
	for _, t := range tokens {
		enc, err := a.Keys.Encrypt(t)
		if err != nil {
			return nil, err
		}
		var info remoteInfo
		if err := a.remoteCall(ctx, store.RemoteInstance{Name: in.Name, URL: base, Token: enc}, http.MethodGet, "/info", nil, &info, actor); err != nil {
			return nil, err
		}
		if info.InstanceID == "" {
			return nil, Fail(http.StatusBadGateway, "REMOTE", "errors.no_instance_at_url")
		}
		if info.InstanceID == a.InstanceID() {
			return nil, Invalid("errors.coupling_self")
		}
		if len(keysIn) > 0 && keysIn[0].info.InstanceID != info.InstanceID {
			return nil, Invalid("errors.keys_different_instances")
		}
		keysIn = append(keysIn, probed{enc, info})
	}
	// The key that covers a part is used for it; without one the first key stands in, and the
	// coupling shows that the other instance does not grant the part.
	pick := func(covers func(remoteInfo) bool) probed {
		for _, k := range keysIn {
			if covers(k.info) {
				return k
			}
		}
		return keysIn[0]
	}
	// A key that covers the repository is kept as its own coupling even when nothing of it is
	// used yet: plugins sent to a site of the other instance travel through it.
	repoKey := false
	for _, k := range keysIn {
		repoKey = repoKey || k.info.Repo || k.info.Packages > 0
	}
	addRepo := wantRepo || repoKey
	existing, _ := a.Store.RemoteInstances()
	for _, e := range existing {
		if e.RemoteInstanceID != keysIn[0].info.InstanceID {
			continue
		}
		if in.UseSites && e.UseSites {
			return nil, InvalidP("errors.remote_sites_coupled_as", lang.Params{"name": e.Name})
		}
		if repoUse(e) {
			if wantRepo {
				return nil, InvalidP("errors.remote_repo_coupled_as", lang.Params{"name": e.Name})
			}
			addRepo = false
		}
	}
	if !in.UseSites && !addRepo {
		return nil, Invalid("errors.coupling_uses_nothing")
	}
	var ids []int64
	create := func(k probed, useSites, useRepo bool) (int64, error) {
		ri := store.RemoteInstance{Name: in.Name, URL: base, Token: k.enc, GroupID: in.GroupID, UseSites: useSites, UseRepo: useRepo,
			RemoteInstanceID: k.info.InstanceID, RemoteName: k.info.Name, RemoteVersion: k.info.Version}
		id, err := a.Store.CreateRemoteInstance(ri)
		if err == nil {
			ids = append(ids, id)
		}
		return id, err
	}
	if in.UseSites {
		if _, err := create(pick(func(i remoteInfo) bool { return i.grantsSites() }), true, false); err != nil {
			return nil, err
		}
		a.Store.Audit(actor, ip, "coupling.add", in.Name, lang.Ref("auditlog.sites_added", lang.Params{"url": base}))
	}
	if addRepo {
		id, err := create(pick(func(i remoteInfo) bool { return i.Repo || i.Packages > 0 }), false, in.UseRepo)
		if err != nil {
			return ids, err
		}
		a.Store.SetRemotePush(id, in.PushMode, pushIDs)
		a.Store.Audit(actor, ip, "coupling.add", in.Name, lang.Ref("auditlog.repo_added", lang.Params{"url": base}))
	}
	for _, id := range ids {
		if ri, err := a.Store.RemoteInstance(id); err == nil {
			a.SyncRemote(ctx, ri)
		}
	}
	return ids, nil
}

// RemoveRemotePart ends a coupling, or with part "sites" or "repo" only that part of a coupling
// from before 0.19 that still covers both.
func (a *App) RemoveRemotePart(ctx context.Context, ri store.RemoteInstance, part, actor, ip string) error {
	in := RemoteInput{Name: ri.Name, GroupID: ri.GroupID, UseSites: ri.UseSites, UseRepo: ri.UseRepo, PushMode: ri.PushMode}
	in.PushPluginIDs, _ = a.Store.RemotePushPlugins(ri.ID)
	switch {
	case part == "sites" && ri.UseSites && repoUse(ri):
		in.UseSites = false
	case part == "repo" && ri.UseSites && repoUse(ri):
		in.UseRepo, in.PushMode, in.PushPluginIDs = false, PushNone, nil
	default:
		return a.RemoveRemote(ri, actor, ip)
	}
	return a.UpdateRemote(ctx, ri, in, actor, ip)
}

// packageRemote returns the coupling through which the instance of ri accepts plugins: ri
// itself, or the coupling with its repository.
func (a *App) packageRemote(ri store.RemoteInstance) store.RemoteInstance {
	if ri.Packages > 0 || ri.RemoteInstanceID == "" {
		return ri
	}
	all, _ := a.Store.RemoteInstances()
	for _, o := range all {
		if o.ID != ri.ID && o.RemoteInstanceID == ri.RemoteInstanceID && o.Packages > 0 {
			return o
		}
	}
	return ri
}

// UpdateRemote changes name, site group and optionally the token of a coupled instance.
func (a *App) UpdateRemote(ctx context.Context, ri store.RemoteInstance, in RemoteInput, actor, ip string) error {
	in.Name, in.Token = strings.TrimSpace(in.Name), strings.TrimSpace(in.Token)
	if in.Name == "" {
		return Invalid("errors.name_missing")
	}
	if _, err := a.Store.Group(in.GroupID); err != nil {
		return Invalid("errors.group_missing")
	}
	pushIDs, err := a.checkPush(in.PushMode, in.PushPluginIDs)
	if err != nil {
		return err
	}
	// Sites and repository of an instance are separate couplings; one does not take over the other.
	if others, _ := a.Store.RemoteInstances(); ri.RemoteInstanceID != "" {
		for _, e := range others {
			if e.ID == ri.ID || e.RemoteInstanceID != ri.RemoteInstanceID {
				continue
			}
			if in.UseSites && !ri.UseSites && e.UseSites {
				return Invalid("errors.coupling_sites_already")
			}
			if (in.UseRepo || in.PushMode != PushNone) && ri.UseSites && !ri.UseRepo && ri.PushMode == PushNone && repoUse(e) {
				return Invalid("errors.coupling_repo_already")
			}
		}
	}
	enc, coveredBy := "", false
	// repoKey is a key that came along and covers the repository, while this coupling is about the sites.
	repoKey := ""
	var repoInfo remoteInfo
	// A new key must belong to the same instance; otherwise the copies would silently change their
	// owner. Of the two keys of an instance the one that covers this coupling is taken.
	for _, t := range splitKeys(in.Token) {
		if !strings.HasPrefix(t, TokenPrefix) {
			return Invalid("errors.key_format_invalid")
		}
		candidate, err := a.Keys.Encrypt(t)
		if err != nil {
			return err
		}
		probe := ri
		probe.Token = candidate
		var info remoteInfo
		if err := a.remoteCall(ctx, probe, http.MethodGet, "/info", nil, &info, actor); err != nil {
			return err
		}
		if ri.RemoteInstanceID != "" && info.InstanceID != ri.RemoteInstanceID {
			return Invalid("errors.key_other_instance")
		}
		covers := (in.UseSites && info.grantsSites()) || ((in.UseRepo || in.PushMode != PushNone || !in.UseSites) && (info.Repo || info.Packages > 0))
		if covers && (enc == "" || !coveredBy) {
			enc, coveredBy = candidate, true
		} else if enc == "" {
			enc = candidate
		}
		if !covers && (info.Repo || info.Packages > 0) {
			repoKey, repoInfo = candidate, info
		}
	}
	if err := a.Store.UpdateRemoteInstance(ri.ID, in.Name, in.GroupID, enc, in.UseSites, in.UseRepo); err != nil {
		return Invalid("errors.instance_name_taken")
	}
	if err := a.Store.SetRemotePush(ri.ID, in.PushMode, pushIDs); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "coupling.update", in.Name, "@auditlog.instance_updated")
	// The key for the repository that came with a new key for the sites becomes the coupling of
	// the repository, unless there is one: plugins sent to a site of that instance travel through it.
	if repoKey != "" && ri.UseSites {
		others, _ := a.Store.RemoteInstances()
		have := repoUse(ri)
		for _, e := range others {
			have = have || (e.ID != ri.ID && e.RemoteInstanceID == ri.RemoteInstanceID && repoUse(e))
		}
		if !have {
			if id, err := a.Store.CreateRemoteInstance(store.RemoteInstance{Name: in.Name, URL: ri.URL, Token: repoKey, GroupID: in.GroupID,
				RemoteInstanceID: repoInfo.InstanceID, RemoteName: repoInfo.Name, RemoteVersion: repoInfo.Version}); err == nil {
				a.Store.Audit(actor, ip, "coupling.add", in.Name, lang.Ref("auditlog.repo_added", lang.Params{"url": ri.URL}))
				if fresh, err := a.Store.RemoteInstance(id); err == nil {
					a.SyncRemote(ctx, fresh)
				}
			}
		}
	}
	if fresh, err := a.Store.RemoteInstance(ri.ID); err == nil {
		a.SyncRemote(ctx, fresh)
	}
	return nil
}

// RemoveRemote ends the coupling and drops the copies of the sites.
func (a *App) RemoveRemote(ri store.RemoteInstance, actor, ip string) error {
	sites, _ := a.Store.RemoteSites(ri.ID)
	for _, s := range sites {
		a.Store.SkipQueuedItems(s.ID, "@remote_texts.coupling_removed")
	}
	plugins, _ := a.Store.RemotePlugins(ri.ID)
	if err := a.Store.DeleteRemoteInstance(ri.ID); err != nil {
		return err
	}
	for _, p := range plugins {
		os.RemoveAll(a.packageDir(p.Slug))
	}
	a.Store.Audit(actor, ip, "coupling.remove", ri.Name, "@auditlog.coupling_removed")
	if len(plugins) > 0 {
		a.RecomputeRepoUpdates()
	}
	return nil
}
