package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"lighthouse/internal/gateway"
	"lighthouse/internal/lang"
	"lighthouse/internal/objstore"
	"lighthouse/internal/storage"
	"lighthouse/internal/store"
)

// StorageInput is what is given when a storage is created or changed. Secrets that are empty
// keep the ones stored, unless an address changes: then they have to be given again.
type StorageInput struct {
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	GroupID int64           `json:"group_id"`
	Config  storage.Config  `json:"config"`
	Secrets storage.Secrets `json:"secrets"`
}

// StorageView is a storage as the interface shows it: its settings, which secrets it holds and
// what uses it.
type StorageView struct {
	store.Storage
	Config      storage.Config `json:"config"`
	HasPassword bool           `json:"has_password"`
	HasKey      bool           `json:"has_key"`
	HasSecret   bool           `json:"has_secret"`
	Connected   bool           `json:"connected"`
	Fingerprint string         `json:"fingerprint,omitempty"`
	UsedGroups  int            `json:"used_groups"`
	UsedSites   int            `json:"used_sites"`
}

// storageFolder is the folder this instance uses on every storage.
func (a *App) storageFolder() string { return "wp-lighthouse/" + a.InstanceID() }

func storageConfig(st store.Storage) storage.Config {
	var c storage.Config
	json.Unmarshal([]byte(st.Config), &c)
	c.Kind = st.Kind
	return c
}

func (a *App) storageSecrets(st store.Storage) (storage.Secrets, error) {
	var s storage.Secrets
	if st.Secret == "" {
		return s, nil
	}
	text, err := a.Keys.Decrypt(st.Secret)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(text), &s)
}

func (a *App) sealStorageSecrets(s storage.Secrets) (string, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return a.Keys.Encrypt(string(data))
}

// ViewStorage gives a storage with what the interface shows of it; secrets stay out.
func (a *App) ViewStorage(st store.Storage) StorageView {
	v := StorageView{Storage: st, Config: storageConfig(st)}
	if s, err := a.storageSecrets(st); err == nil {
		v.HasPassword, v.HasKey, v.HasSecret, v.Connected = s.Password != "", s.PrivateKey != "", s.SecretKey != "" || s.ClientSecret != "", s.Token != ""
	}
	if v.Config.HostKey != "" {
		v.Fingerprint = storage.Fingerprint(v.Config.HostKey)
	}
	v.UsedGroups, v.UsedSites = a.Store.StorageUse(st.ID)
	return v
}

func newStorageID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// publicStorageAddress reports whether a storage of a group may connect to this address.
func publicStorageAddress(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsPrivate() || sharedAddressSpace.Contains(ip) {
		return false
	}
	return true
}

// storageHostsAllowed checks where the hosts of a storage lead: a storage of a group connects
// only to public addresses; private networks are left to the central storages.
func (a *App) storageHostsAllowed(ctx context.Context, groupID int64, c storage.Config) error {
	if groupID == 0 {
		return nil
	}
	for _, host := range storage.Hosts(c) {
		if strings.EqualFold(host, "localhost") {
			return Invalid("errors.storage_private")
		}
		ips := []net.IP{net.ParseIP(host)}
		if ips[0] == nil {
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			addrs, err := net.DefaultResolver.LookupIPAddr(rctx, host)
			cancel()
			if err != nil || len(addrs) == 0 {
				return Invalid("errors.storage_host_unknown")
			}
			ips = ips[:0]
			for _, ad := range addrs {
				ips = append(ips, ad.IP)
			}
		}
		for _, ip := range ips {
			if !publicStorageAddress(ip) {
				return Invalid("errors.storage_private")
			}
		}
	}
	if c.Kind == storage.WebDAV && !strings.HasPrefix(strings.ToLower(c.URL), "https://") {
		return Invalid("errors.storage_https")
	}
	if c.Kind == storage.S3 && c.Endpoint != "" && !strings.HasPrefix(strings.ToLower(c.Endpoint), "https://") {
		return Invalid("errors.storage_https")
	}
	return nil
}

// storageFieldText names the field of a storage that is missing or wrong.
func storageFieldText(field string) string {
	return lang.Ref("errors.storage_field", lang.Params{"field": "@storages.f_" + field})
}

// prepareStorage checks the input and gives the settings and secrets to keep. before is the
// storage as it is, for a change.
func (a *App) prepareStorage(ctx context.Context, in StorageInput, before *store.Storage) (string, storage.Config, storage.Secrets, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		return "", storage.Config{}, storage.Secrets{}, Invalid("errors.name_missing")
	}
	c := in.Config
	c.Kind = in.Kind
	c.Folder = strings.Trim(strings.TrimSpace(c.Folder), "/")
	c.URL, c.Host, c.Endpoint, c.Site = strings.TrimSpace(c.URL), strings.TrimSpace(c.Host), strings.TrimSpace(c.Endpoint), strings.TrimSpace(c.Site)
	c.HostKey, c.DriveID, c.DriveType = "", "", ""
	if c.Kind != storage.Gateway {
		c.GatewayID = ""
	}
	s := in.Secrets
	if before != nil {
		old := storageConfig(*before)
		c.Kind = old.Kind
		oldSecrets, err := a.storageSecrets(*before)
		if err != nil {
			return "", c, s, err
		}
		// Secrets go only where they went before: a new address needs them again.
		sameTarget := old.URL == c.URL && old.User == c.User && old.Host == c.Host && old.Port == c.Port && old.Endpoint == c.Endpoint &&
			old.Provider == c.Provider && old.Bucket == c.Bucket && old.AccessKey == c.AccessKey && old.ClientID == c.ClientID && old.Tenant == c.Tenant && old.Site == c.Site && old.GatewayID == c.GatewayID
		if sameTarget {
			if s.Password == "" {
				s.Password = oldSecrets.Password
			}
			if s.PrivateKey == "" {
				s.PrivateKey = oldSecrets.PrivateKey
			}
			if s.SecretKey == "" {
				s.SecretKey = oldSecrets.SecretKey
			}
			if s.ClientSecret == "" {
				s.ClientSecret = oldSecrets.ClientSecret
			}
			s.Token = oldSecrets.Token
			c.HostKey, c.DriveID, c.DriveType = old.HostKey, old.DriveID, old.DriveType
		}
	}
	switch {
	case c.Kind == storage.Gateway:
		s = storage.Secrets{}
	case !storage.OAuth(c.Kind):
		s.ClientSecret, s.Token = "", ""
	default:
		s.Password, s.PrivateKey, s.SecretKey = "", "", ""
	}
	if c.Kind != storage.OneDrive {
		c.Tenant, c.Site = "", ""
	}
	if field := storage.Check(c, s); field != "" {
		return "", c, s, Invalid(storageFieldText(field))
	}
	groupID := in.GroupID
	if before != nil {
		groupID = before.GroupID
	}
	if c.Kind == storage.Gateway {
		// A gateway reaches the network it stands in: only for central storages.
		if groupID != 0 {
			return "", c, s, Invalid("errors.storage_gateway_central")
		}
		if _, err := a.Store.Gateway(c.GatewayID); err != nil {
			return "", c, s, Invalid("errors.gateway_not_found")
		}
	}
	if err := a.storageHostsAllowed(ctx, groupID, c); err != nil {
		return "", c, s, err
	}
	if c.Kind == storage.SFTP && c.HostKey == "" {
		hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		key, _, err := storage.HostKey(hctx, c.Host, c.Port)
		cancel()
		if err != nil {
			return "", c, s, Invalid(lang.Ref("errors.storage_unreachable", lang.Params{"error": truncateText(err.Error(), 160)}))
		}
		c.HostKey = key
	}
	return name, c, s, nil
}

func storageConfigJSON(c storage.Config) string {
	c.Kind = ""
	data, _ := json.Marshal(c)
	return string(data)
}

// CreateStorage stores a new storage, central (group 0) or of a group.
func (a *App) CreateStorage(ctx context.Context, in StorageInput, actor, ip string) (store.Storage, error) {
	if in.GroupID != 0 {
		if _, err := a.Store.Group(in.GroupID); err != nil {
			return store.Storage{}, Invalid("errors.group_not_found")
		}
	}
	name, c, s, err := a.prepareStorage(ctx, in, nil)
	if err != nil {
		return store.Storage{}, err
	}
	secret, err := a.sealStorageSecrets(s)
	if err != nil {
		return store.Storage{}, err
	}
	st := store.Storage{ID: newStorageID(), Name: name, Kind: c.Kind, GroupID: in.GroupID, Config: storageConfigJSON(c), Secret: secret, CreatedBy: actor}
	if err := a.Store.CreateStorage(st); err != nil {
		return st, err
	}
	a.Store.Audit(actor, ip, "storage.create", name, lang.Pair("@storages.kind_"+c.Kind, a.storageScopeText(in.GroupID)))
	return a.Store.Storage(st.ID)
}

func (a *App) storageScopeText(groupID int64) string {
	if groupID == 0 {
		return "@storages.central"
	}
	if g, err := a.Store.Group(groupID); err == nil {
		return lang.Ref("storages.of_group", lang.Params{"group": g.Name})
	}
	return ""
}

// UpdateStorage changes a storage.
func (a *App) UpdateStorage(ctx context.Context, id string, in StorageInput, actor, ip string) (store.Storage, error) {
	before, err := a.Store.Storage(id)
	if err != nil {
		return before, Fail(http.StatusNotFound, "NOT_FOUND", "errors.storage_not_found")
	}
	name, c, s, err := a.prepareStorage(ctx, in, &before)
	if err != nil {
		return before, err
	}
	secret, err := a.sealStorageSecrets(s)
	if err != nil {
		return before, err
	}
	if err := a.Store.UpdateStorage(store.Storage{ID: id, Name: name, Config: storageConfigJSON(c), Secret: secret}); err != nil {
		return before, err
	}
	a.storages.forget(id)
	a.Store.Audit(actor, ip, "storage.update", name, "@storages.kind_"+c.Kind)
	return a.Store.Storage(id)
}

// DeleteStorage removes a storage that nothing uses any more.
func (a *App) DeleteStorage(id, actor, ip string) error {
	st, err := a.Store.Storage(id)
	if err != nil {
		return Fail(http.StatusNotFound, "NOT_FOUND", "errors.storage_not_found")
	}
	groups, sites := a.Store.StorageUse(id)
	if groups > 0 || sites > 0 || st.Pools > 0 || st.Repository {
		return Fail(http.StatusConflict, "IN_USE", "errors.storage_in_use")
	}
	if err := a.Store.DeleteStorage(id); err != nil {
		return err
	}
	a.storages.forget(id)
	a.Store.Audit(actor, ip, "storage.delete", st.Name, "")
	return nil
}

// storageCache keeps opened storages; an entry is used for a while, then opened again.
type storageCache struct {
	mu    sync.Mutex
	items map[string]storageEntry
}

// storageBackend is an opened storage.
type storageBackend interface {
	objstore.Backend
	RemoveAll(ctx context.Context, dir string) error
	Test(ctx context.Context, dir string) error
}

type storageEntry struct {
	b      storageBackend
	secret string
	at     time.Time
}

const storageCacheFor = 10 * time.Minute

func (c *storageCache) forget(id string) {
	c.mu.Lock()
	delete(c.items, id)
	c.mu.Unlock()
}

// ErrStorageGone: the storage of a pool is not there any more.
var ErrStorageGone = errors.New("storage gone")

// openStorage connects a storage; a renewed access token is kept, sealed.
func (a *App) openStorage(ctx context.Context, id string) (storageBackend, error) {
	st, err := a.Store.Storage(id)
	if err != nil {
		return nil, ErrStorageGone
	}
	a.storages.mu.Lock()
	if e, ok := a.storages.items[id]; ok && e.secret == st.Secret && time.Since(e.at) < storageCacheFor {
		a.storages.mu.Unlock()
		return e.b, nil
	}
	a.storages.mu.Unlock()
	c := storageConfig(st)
	if c.Kind == storage.Gateway {
		if st.GroupID != 0 {
			return nil, Invalid("errors.storage_gateway_central")
		}
		client := a.gatewayClient(c.GatewayID)
		if client == nil {
			return nil, Invalid("errors.gateway_not_found")
		}
		return gateway.Store{C: client, Folder: strings.Trim(c.Folder, "/")}, nil
	}
	if err := a.storageHostsAllowed(ctx, st.GroupID, c); err != nil {
		return nil, err
	}
	s, err := a.storageSecrets(st)
	if err != nil {
		return nil, err
	}
	var saveMu sync.Mutex
	save := func(token string) {
		saveMu.Lock()
		defer saveMu.Unlock()
		fresh, err := a.Store.Storage(id)
		if err != nil {
			return
		}
		cur, err := a.storageSecrets(fresh)
		if err != nil || cur.Token == token {
			return
		}
		cur.Token = token
		if sealed, err := a.sealStorageSecrets(cur); err == nil && a.Store.SetStorageSecret(id, sealed) == nil {
			a.storages.mu.Lock()
			if e, ok := a.storages.items[id]; ok {
				e.secret = sealed
				a.storages.items[id] = e
			}
			a.storages.mu.Unlock()
		}
	}
	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	b, err := storage.Open(octx, c, s, save)
	if err != nil {
		return nil, err
	}
	a.storages.mu.Lock()
	if a.storages.items == nil {
		a.storages.items = map[string]storageEntry{}
	}
	a.storages.items[id] = storageEntry{b: b, secret: st.Secret, at: time.Now()}
	a.storages.mu.Unlock()
	return b, nil
}

// storageProblem says in words what went wrong with a storage.
func storageProblem(err error) string {
	var ue *Error
	switch {
	case errors.As(err, &ue):
		return ue.Message
	case errors.Is(err, storage.ErrConfig):
		return "@errors.storage_incomplete"
	case errors.Is(err, ErrStorageGone):
		return "@errors.storage_not_found"
	case errors.Is(err, gateway.ErrStoreDisabled):
		return "@errors.storage_gateway_disabled"
	}
	return lang.Ref("errors.storage_unreachable", lang.Params{"error": truncateText(err.Error(), 200)})
}

// CheckStorage writes, reads and removes a test file on a storage and notes the result.
func (a *App) CheckStorage(ctx context.Context, id string) (store.Storage, error) {
	if _, err := a.Store.Storage(id); err != nil {
		return store.Storage{}, Fail(http.StatusNotFound, "NOT_FOUND", "errors.storage_not_found")
	}
	a.storages.forget(id)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	problem := ""
	b, err := a.openStorage(ctx, id)
	if err == nil {
		err = b.Test(ctx, a.storageFolder())
	}
	if err != nil {
		problem = storageProblem(err)
	}
	a.Store.SetStorageCheck(id, problem)
	if problem == "" {
		a.syncPendingPools()
	}
	return a.Store.Storage(id)
}

// SetRepositoryStorage chooses the central storage that keeps a copy of the repository; empty: none.
func (a *App) SetRepositoryStorage(id, actor, ip string) error {
	name := ""
	if id != "" {
		st, err := a.Store.Storage(id)
		if err != nil || st.GroupID != 0 {
			return Invalid("errors.storage_not_found")
		}
		name = st.Name
	}
	if cur, ok := a.Store.RepositoryStorage(); ok && cur.ID == id || !ok && id == "" {
		return nil
	}
	if err := a.Store.SetRepositoryStorage(id); err != nil {
		return err
	}
	detail := "@auditlog.off"
	if name != "" {
		detail = name
	}
	a.Store.Audit(actor, ip, "storage.repository", "", detail)
	if id != "" {
		a.startRepositorySync()
	}
	return nil
}

// storageAuthState is a sign-in at the provider of a storage that is under way.
type storageAuthState struct {
	storageID string
	userID    int64
	verifier  string
	back      string
	until     time.Time
}

// storageRedirect is the address the provider sends the browser back to.
func (a *App) storageRedirect() string { return a.BaseURL() + "/auth/storage/callback" }

// StartStorageAuth begins the sign-in at the provider of a storage; it gives the address to open.
func (a *App) StartStorageAuth(id string, userID int64, back string) (string, string, error) {
	st, err := a.Store.Storage(id)
	if err != nil {
		return "", "", Fail(http.StatusNotFound, "NOT_FOUND", "errors.storage_not_found")
	}
	if !storage.OAuth(st.Kind) {
		return "", "", Invalid("errors.storage_no_account")
	}
	if a.BaseURL() == "" {
		return "", "", Invalid("errors.base_url_missing")
	}
	s, err := a.storageSecrets(st)
	if err != nil {
		return "", "", err
	}
	cfg, opts, err := storage.OAuthConfig(storageConfig(st), s.ClientSecret, a.storageRedirect())
	if err != nil {
		return "", "", Invalid("errors.storage_incomplete")
	}
	state := hex.EncodeToString(randomBytes(24))
	verifier := oauth2.GenerateVerifier()
	now := time.Now()
	a.storageAuth.Range(func(k, v any) bool {
		if now.After(v.(storageAuthState).until) {
			a.storageAuth.Delete(k)
		}
		return true
	})
	a.storageAuth.Store(state, storageAuthState{storageID: id, userID: userID, verifier: verifier, back: back, until: now.Add(10 * time.Minute)})
	return cfg.AuthCodeURL(state, append(opts, oauth2.S256ChallengeOption(verifier))...), state, nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// FinishStorageAuth takes the answer of the provider: it fetches the token and, for OneDrive,
// finds the drive. It gives the page to go back to.
func (a *App) FinishStorageAuth(ctx context.Context, state, code string, userID int64, actor, ip string) (string, error) {
	v, ok := a.storageAuth.LoadAndDelete(state)
	if !ok {
		return "", Invalid("errors.storage_auth_expired")
	}
	sa := v.(storageAuthState)
	if time.Now().After(sa.until) || sa.userID != userID {
		return sa.back, Invalid("errors.storage_auth_expired")
	}
	st, err := a.Store.Storage(sa.storageID)
	if err != nil {
		return sa.back, Fail(http.StatusNotFound, "NOT_FOUND", "errors.storage_not_found")
	}
	s, err := a.storageSecrets(st)
	if err != nil {
		return sa.back, err
	}
	c := storageConfig(st)
	cfg, _, err := storage.OAuthConfig(c, s.ClientSecret, a.storageRedirect())
	if err != nil {
		return sa.back, Invalid("errors.storage_incomplete")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(sa.verifier))
	if err != nil {
		a.Store.SetStorageCheck(st.ID, storageProblem(err))
		return sa.back, Invalid("errors.storage_auth_failed")
	}
	if c.Kind == storage.OneDrive {
		driveID, driveType, err := storage.OneDriveDrive(ctx, cfg.Client(ctx, tok), c.Site)
		if err != nil {
			a.Store.SetStorageCheck(st.ID, storageProblem(err))
			return sa.back, Invalid("errors.storage_drive_missing")
		}
		c.DriveID, c.DriveType = driveID, driveType
	}
	if s.Token, err = storage.TokenJSON(tok); err != nil {
		return sa.back, err
	}
	sealed, err := a.sealStorageSecrets(s)
	if err != nil {
		return sa.back, err
	}
	if err := a.Store.UpdateStorage(store.Storage{ID: st.ID, Name: st.Name, Config: storageConfigJSON(c), Secret: sealed}); err != nil {
		return sa.back, err
	}
	a.storages.forget(st.ID)
	a.Store.Audit(actor, ip, "storage.connect", st.Name, "@storages.kind_"+st.Kind)
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		a.CheckStorage(context.Background(), st.ID)
	}()
	return sa.back, nil
}

// CancelStorageAuth ends a sign-in the provider did not complete; it gives the page to go back to.
func (a *App) CancelStorageAuth(state string, userID int64) string {
	v, ok := a.storageAuth.LoadAndDelete(state)
	if !ok {
		return ""
	}
	sa := v.(storageAuthState)
	if sa.userID == userID {
		a.Store.SetStorageCheck(sa.storageID, "@errors.storage_auth_failed")
	}
	return sa.back
}

// storageFor gives a storage that can take the backups of a site of the group: a central one or one of that group.
func (a *App) storageFor(id string, groupID int64) (store.Storage, bool) {
	st, err := a.Store.Storage(id)
	if err != nil || (st.GroupID != 0 && st.GroupID != groupID) {
		return st, false
	}
	return st, true
}

// backupTarget gives the storage the backups of a site go to; empty: this instance. A storage of
// another group than the one of the site, or one that is gone, is not used.
func (a *App) backupTarget(site store.Site) (string, bool) {
	id := a.Store.SiteBackupSettings(site.ID).Storage
	switch id {
	case "local":
		return "", true
	case "group", "":
		g, err := a.Store.Group(site.GroupID)
		if err != nil || g.BackupStorage == "" {
			return "", true
		}
		id = g.BackupStorage
	}
	if _, ok := a.storageFor(id, site.GroupID); !ok {
		return "", false
	}
	return id, true
}

// remotePoolOf is the pool of the backups of a site on a storage, with its folder there.
func (a *App) remotePoolOf(siteID, storageID string) (string, string) {
	return siteID + "-" + storageID, a.storageFolder() + "/backups/" + siteID
}

// SetGroupBackupStorage sets the storage the backups of a group go to; empty: this instance.
func (a *App) SetGroupBackupStorage(group store.SiteGroup, id, actor, ip string) error {
	if id == group.BackupStorage {
		return nil
	}
	detail := "@storages.local"
	if id != "" {
		st, ok := a.storageFor(id, group.ID)
		if !ok {
			return Invalid("errors.storage_not_found")
		}
		detail = st.Name
	}
	if err := a.Store.SetGroupBackupStorage(group.ID, id); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "group.backup_storage", group.Name, detail)
	return nil
}

var (
	_ storageBackend = (*storage.Backend)(nil)
	_ storageBackend = gateway.Store{}
)

// gatewayStorages counts the storages that lie on a gateway.
func (a *App) gatewayStorages(id string) int {
	storages, _ := a.Store.Storages()
	n := 0
	for _, st := range storages {
		if c := storageConfig(st); c.Kind == storage.Gateway && c.GatewayID == id {
			n++
		}
	}
	return n
}
