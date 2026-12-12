package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

func itoa(n int) string { return strconv.Itoa(n) }

// What a sign-in through the identity provider leads to.
const (
	SignInExisting = "existing" // the linked account signs in
	SignInLink     = "link"     // a local account with the same address gets linked
	SignInCreate   = "create"   // a new account is created
	SignInDenied   = "denied"
)

// SignInResult is the outcome of a sign-in through the identity provider.
type SignInResult struct {
	Action string `json:"action"`
	// Reason is the language key of why the sign-in is refused.
	Reason  string              `json:"reason,omitempty"`
	User    store.User          `json:"-"`
	Account string              `json:"account,omitempty"`
	Claims  []auth.Claim        `json:"claims"`
	Matched []store.RoleMapping `json:"matched"`
	Grants  auth.Grants         `json:"grants"`
}

// Allowed reports whether the sign-in goes through.
func (r SignInResult) Allowed() bool { return r.Action != SignInDenied }

// ResolveSignIn decides what a completed sign-in at the provider means here: which account it
// belongs to and which rights it gets. Rights come from the mappings alone and are computed
// anew every time; without a matching mapping there is no access. With apply false nothing
// is changed and the result only tells what would happen.
func (a *App) ResolveSignIn(ctx context.Context, id auth.Identity, apply bool) (SignInResult, error) {
	cfg := a.SignInConfig()
	res := SignInResult{Action: SignInDenied, Claims: id.Claims}
	deny := func(reason string) (SignInResult, error) {
		res.Reason = reason
		return res, nil
	}

	// The address names the WordPress account the person becomes on a site. It is taken over
	// only where the provider vouches for it, unless the settings say otherwise.
	email := id.Email
	if !id.EmailVerified && !cfg.TrustEmail {
		email = ""
	}

	link, err := a.Store.LinkedAccountBySubject(id.Subject)
	linked := err == nil
	if !linked && id.LegacySubject != "" {
		// A link made before the provider profile existed carries the plain subject.
		if link, err = a.Store.LinkedAccountBySubject(id.LegacySubject); err == nil {
			linked = true
			if apply {
				if err := a.Store.RelinkSubject(link.User.ID, id.Subject); err != nil {
					return res, err
				}
			}
		}
	}

	// A provider that leaves the groups out of the token has to be asked for them.
	if id.Overage {
		reader := a.directoryReader()
		if reader == nil {
			a.Log.Warn("sign-in refused: the token carries no groups and the directory is not read", "account", id.Username)
			return deny("errors.signin_groups_overage")
		}
		claims, err := reader.ClaimsOf(ctx, a.OIDC, a.OIDCSettings(), id.Subject)
		if err != nil {
			a.Log.Warn("sign-in refused: groups not readable", "account", id.Username, "error", err.Error())
			return deny("errors.signin_groups_overage")
		}
		res.Claims = claims
	}
	a.RefreshDirectoryForLogin(ctx)
	mappings, err := a.Store.RoleMappings()
	if err != nil {
		return res, err
	}
	res.Matched = auth.MatchMappings(res.Claims, mappings)
	res.Grants = auth.GrantsOf(res.Matched)
	matched := len(res.Matched) > 0

	if linked {
		res.User, res.Account = link.User, link.User.Username
		if link.User.Disabled {
			return deny("errors.account_locked")
		}
		if !matched {
			if apply && link.OrphanedAt == 0 {
				a.Store.SetOrphan(link.User.ID, store.OrphanNoMapping)
				a.Store.Audit(systemActor, "", "user.no_access", link.User.Username, "@auditlog.orphan_no_mapping")
			}
			return deny("errors.no_access")
		}
		res.Action = SignInExisting
		if apply {
			a.Store.ClearOrphan(link.User.ID)
			if err := a.Store.UpdateLinkedUser(link.User.ID, id.Username, id.DisplayName, email); err != nil {
				return res, err
			}
			res.User, err = a.Store.User(link.User.ID)
		}
		return res, err
	}
	if !matched {
		return deny("errors.no_access")
	}

	// An unlinked local account with the same address is taken over when the provider vouches
	// for the address and exactly one such account exists. Accounts with full rights stay local.
	if cfg.LinkByEmail && id.Email != "" && id.EmailVerified {
		candidates, err := a.Store.UnlinkedLocalByEmail(id.Email)
		if err != nil {
			return res, err
		}
		if len(candidates) > 1 {
			a.Log.Warn("sign-in refused: several local accounts share the address", "account", id.Username)
			a.Store.Audit(systemActor, "", "login.failed", id.Username, "@auditlog.link_ambiguous")
			return deny("errors.no_access")
		}
		if len(candidates) == 1 {
			res.Action, res.User, res.Account = SignInLink, candidates[0], candidates[0].Username
			if apply {
				if err := a.Store.LinkLocalUser(candidates[0].ID, id.Subject); err != nil {
					return res, err
				}
				a.Store.UpdateLinkedUser(candidates[0].ID, id.Username, id.DisplayName, email)
				a.Store.Audit(systemActor, "", "user.link", candidates[0].Username, "@auditlog.user_linked_email")
				res.User, err = a.Store.User(candidates[0].ID)
			}
			return res, err
		}
	}
	if !cfg.AutoCreate {
		return deny("errors.no_access")
	}
	res.Action, res.Account = SignInCreate, a.Store.UniqueUsername(id.Username, 0)
	if apply {
		if res.User, err = a.Store.CreateLinkedUser(id.Subject, id.Username, id.DisplayName, email); err != nil {
			return res, err
		}
		a.Store.Audit(systemActor, "", "user.create", res.User.Username, "@auditlog.user_created_signin")
	}
	return res, err
}

// RememberGrants keeps the rights of a sign-in with the link, so a later evaluation can tell
// whether they changed.
func (a *App) RememberGrants(userID int64, grants auth.Grants) {
	raw, _ := json.Marshal(grants)
	a.Store.SetLinkGrants(userID, string(raw))
}

// ---- test sign-in -----------------------------------------------------------------

// SignInTest is the result of a sign-in that was run to try the settings. It signs nobody in.
type SignInTest struct {
	At      int64  `json:"at"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Subject string `json:"subject,omitempty"`
	Name    string `json:"name,omitempty"`
	Email   string `json:"email,omitempty"`
	// EmailVerified tells whether the provider vouches for the address.
	EmailVerified bool           `json:"email_verified"`
	Raw           map[string]any `json:"raw,omitempty"`
	Result        *SignInResult  `json:"result,omitempty"`
}

// signInTests keeps the results of test sign-ins in memory, by the session that ran them.
type signInTests struct {
	mu   sync.Mutex
	list map[string]SignInTest
}

const signInTestAge = 15 * time.Minute

// KeepSignInTest stores the result of a test for the session that started it.
func (a *App) KeepSignInTest(sessionRef string, t SignInTest) {
	a.tests.mu.Lock()
	defer a.tests.mu.Unlock()
	if a.tests.list == nil {
		a.tests.list = map[string]SignInTest{}
	}
	limit := a.Clock().Add(-signInTestAge).Unix()
	for ref, old := range a.tests.list {
		if old.At < limit {
			delete(a.tests.list, ref)
		}
	}
	t.At = a.Clock().Unix()
	a.tests.list[sessionRef] = t
}

// SignInTestOf returns the last test of a session.
func (a *App) SignInTestOf(sessionRef string) (SignInTest, bool) {
	a.tests.mu.Lock()
	defer a.tests.mu.Unlock()
	t, ok := a.tests.list[sessionRef]
	if ok && t.At < a.Clock().Add(-signInTestAge).Unix() {
		return SignInTest{}, false
	}
	return t, ok
}

// ---- synchronisation, accounts without access -----------------------------------------

// SyncResult tells what a synchronisation with the directory found.
type SyncResult struct {
	At     int64 `json:"at"`
	Groups int   `json:"groups"`
	Roles  int   `json:"roles"`
	// Missing names the parts of the directory that could not be read.
	Missing []string `json:"missing"`
	// Orphaned counts accounts newly without access, Returned those that have it again,
	// Deleted those removed after the period, Ended the accounts whose sessions were ended
	// because their rights changed.
	Orphaned int    `json:"orphaned"`
	Returned int    `json:"returned"`
	Deleted  int    `json:"deleted"`
	Ended    int    `json:"ended"`
	Error    string `json:"error,omitempty"`
}

// LastSync returns the result of the last synchronisation.
func (a *App) LastSync() SyncResult {
	var r SyncResult
	decodeJSON(a.Store.Setting("oidc_sync", "{}"), &r)
	return r
}

// SyncDirectory reads the directory anew, checks which accounts still exist there, evaluates
// the rights of the accounts that are signed in and removes accounts that have been without
// access for longer than the configured period.
func (a *App) SyncDirectory(ctx context.Context) (SyncResult, error) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	res := SyncResult{At: a.Clock().Unix(), Missing: []string{}}
	keep := func() { a.Store.SetSetting("oidc_sync", encodeJSON(res)) }
	reader := a.directoryReader()
	if reader == nil {
		return res, Invalid("errors.directory_off")
	}
	dir, err := a.Directory(ctx, 0)
	if err != nil {
		res.Error = err.Error()
		keep()
		return res, err
	}
	res.Groups, res.Roles = dir.Count()
	res.Missing = append(res.Missing, dir.Missing...)
	s := a.OIDCSettings()
	if dir.UsersReadable {
		accounts, err := a.Store.LinkedAccounts()
		if err != nil {
			return res, err
		}
		subjects := make([]string, 0, len(accounts))
		for _, acc := range accounts {
			subjects = append(subjects, acc.AccountLink.Subject)
		}
		existing, err := reader.Existing(ctx, a.OIDC, s, subjects)
		if err != nil {
			res.Error = err.Error()
			keep()
			return res, directoryFailure(err)
		}
		for _, acc := range accounts {
			exists, known := existing[acc.AccountLink.Subject]
			switch {
			case known && !exists && acc.OrphanReason != store.OrphanDirectory:
				a.Store.SetOrphan(acc.User.ID, store.OrphanDirectory)
				a.Store.Audit(systemActor, "", "user.no_access", acc.Username, "@auditlog.orphan_directory")
				if acc.OrphanedAt == 0 {
					res.Orphaned++
				}
			case known && exists && acc.OrphanReason == store.OrphanDirectory:
				a.Store.ClearOrphan(acc.User.ID)
				res.Returned++
			}
		}
		// Whoever is signed in is measured against the directory as it is now.
		active, _ := a.Store.SessionUsers()
		mappings, _ := a.Store.RoleMappings()
		for _, acc := range active {
			if exists, known := existing[acc.AccountLink.Subject]; known && !exists {
				continue
			}
			claims, err := reader.ClaimsOf(ctx, a.OIDC, s, acc.AccountLink.Subject)
			if err != nil {
				a.Log.Warn("rights of a signed-in account not readable", "account", acc.Username, "error", err.Error())
				continue
			}
			matched := auth.MatchMappings(claims, mappings)
			if len(matched) == 0 {
				a.Store.SetOrphan(acc.User.ID, store.OrphanNoMapping)
				a.Store.Audit(systemActor, "", "user.no_access", acc.Username, "@auditlog.orphan_no_mapping")
				res.Orphaned++
				continue
			}
			raw, _ := json.Marshal(auth.GrantsOf(matched))
			if a.Store.SetLinkGrants(acc.User.ID, string(raw)) {
				// The next request signs in again at the provider and gets the new rights.
				a.Store.EndUserSessions(acc.User.ID, "")
				a.Store.Audit(systemActor, "", "user.rights_changed", acc.Username, "@auditlog.rights_reevaluated")
				res.Ended++
			}
		}
	}
	res.Deleted = a.deleteOldOrphans()
	keep()
	return res, nil
}

func directoryFailure(err error) error {
	if de, ok := err.(*auth.DirectoryError); ok {
		return Fail(502, "DIRECTORY", de.Message)
	}
	return err
}

// deleteOldOrphans removes the accounts that have been without access for longer than the
// configured period, if that is switched on.
func (a *App) deleteOldOrphans() int {
	cfg := a.SignInConfig()
	if !cfg.OrphanDelete {
		return 0
	}
	accounts, err := a.Store.LinkedAccounts()
	if err != nil {
		return 0
	}
	limit := a.Clock().Add(-time.Duration(cfg.OrphanDays) * 24 * time.Hour).Unix()
	n := 0
	for _, acc := range accounts {
		if acc.OrphanedAt == 0 || acc.OrphanedAt > limit {
			continue
		}
		if a.Store.DeleteUser(acc.User.ID) == nil {
			a.Store.Audit(systemActor, "", "user.delete", acc.Username, lang.Ref("auditlog.orphan_deleted_auto", lang.Params{"days": cfg.OrphanDays}))
			n++
		}
	}
	return n
}

// identityTick runs what is due for the identity provider: the automatic synchronisation at
// its interval, and once a day the removal of accounts without access.
func (a *App) identityTick() {
	cfg := a.SignInConfig()
	if a.Store.Setting("oidc_enabled", "") != "1" {
		return
	}
	now := a.Clock()
	if a.DirectoryEnabled() && cfg.SyncAuto {
		if last := a.LastSync().At; now.Unix()-last >= int64(cfg.SyncMinutes)*60 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if _, err := a.SyncDirectory(ctx); err != nil {
				a.Log.Warn("automatic synchronisation failed", "error", err.Error())
			}
		}
		return
	}
	day := now.Format("2006-01-02")
	if a.Store.Setting("oidc_orphans_day", "") != day {
		a.Store.SetSetting("oidc_orphans_day", day)
		a.deleteOldOrphans()
	}
}

// Orphan is an account of the identity provider without access, as the dialog lists it.
type Orphan struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Reason      string `json:"reason"`
	OrphanedAt  int64  `json:"orphaned_at"`
	LastLoginAt int64  `json:"last_login_at"`
}

// Orphans lists the accounts without access. Where the directory is read, it is asked first.
func (a *App) Orphans(ctx context.Context) ([]Orphan, error) {
	if a.DirectoryEnabled() {
		if _, err := a.SyncDirectory(ctx); err != nil {
			return nil, err
		}
	}
	accounts, err := a.Store.LinkedAccounts()
	if err != nil {
		return nil, err
	}
	out := []Orphan{}
	for _, acc := range accounts {
		if acc.OrphanedAt != 0 {
			out = append(out, Orphan{ID: acc.User.ID, Username: acc.Username, Name: acc.DisplayName, Email: acc.Email,
				Reason: acc.OrphanReason, OrphanedAt: acc.OrphanedAt, LastLoginAt: acc.LastLoginAt})
		}
	}
	return out, nil
}

// DeleteOrphans removes the named accounts as far as they are without access.
func (a *App) DeleteOrphans(ids []int64, actor, ip string) (int, error) {
	accounts, err := a.Store.LinkedAccounts()
	if err != nil {
		return 0, err
	}
	wanted := map[int64]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	n := 0
	for _, acc := range accounts {
		if !wanted[acc.User.ID] || acc.OrphanedAt == 0 {
			continue
		}
		if err := a.Store.DeleteUser(acc.User.ID); err != nil {
			return n, err
		}
		a.Store.Audit(actor, ip, "user.delete", acc.Username, "@auditlog.orphan_deleted")
		n++
	}
	return n, nil
}

// ---- accounts created ahead of the first sign-in ------------------------------------------

// Provision states of an account of the directory.
const (
	ProvisionNew    = "new"
	ProvisionExists = "exists"
	ProvisionLink   = "link"
)

// ProvisionRow is one account of the directory in the preview.
type ProvisionRow struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Status   string `json:"status"`
	subject  string
	localID  int64
}

// EntryRef names a group or role of the directory.
type EntryRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// provisionRows reads the members of the given entries, or of everything the mappings are
// bound to, and tells for each what creating ahead would do.
func (a *App) provisionRows(ctx context.Context, entries []EntryRef) ([]ProvisionRow, error) {
	reader := a.directoryReader()
	if reader == nil {
		return nil, Invalid("errors.directory_off")
	}
	dir, err := a.Directory(ctx, directoryAge)
	if err != nil {
		return nil, err
	}
	if !dir.UsersReadable {
		return nil, Invalid("errors.directory_users_unreadable")
	}
	mappings, err := a.Store.RoleMappings()
	if err != nil {
		return nil, err
	}
	byID := map[string]auth.DirectoryEntry{}
	for _, e := range dir.Entries {
		byID[e.Type+"|"+e.ID] = e
	}
	children := map[string]bool{}
	mapped := []EntryRef{}
	for _, m := range mappings {
		if m.KCID == "" || m.KCMissing {
			continue
		}
		key := m.KCType + "|" + m.KCID
		if _, seen := children[key]; !seen {
			mapped = append(mapped, EntryRef{Type: m.KCType, ID: m.KCID})
		}
		children[key] = children[key] || m.IncludeChildren
	}
	if len(entries) == 0 {
		entries = mapped
	}
	var queries []auth.MemberQuery
	for _, ref := range entries {
		key := ref.Type + "|" + ref.ID
		e, ok := byID[key]
		include, isMapped := children[key]
		// Only what gives a right is offered; other members could not sign in anyway.
		if !ok || !isMapped {
			return nil, Invalid("errors.directory_entry_missing")
		}
		queries = append(queries, auth.MemberQuery{Entry: e, IncludeChildren: include})
	}
	users, err := reader.Members(ctx, a.OIDC, a.OIDCSettings(), queries)
	if err != nil {
		return nil, directoryFailure(err)
	}
	cfg := a.SignInConfig()
	rows := make([]ProvisionRow, 0, len(users))
	for _, u := range users {
		// As at sign-in: the address is taken over where the directory vouches for it, and only
		// such an address links an existing local account.
		email := u.Email
		if !u.EmailVerified && !cfg.TrustEmail {
			email = ""
		}
		row := ProvisionRow{Username: u.Username, Name: u.Name, Email: email, Status: ProvisionNew, subject: u.Subject}
		if _, err := a.Store.LinkedAccountBySubject(u.Subject); err == nil {
			row.Status = ProvisionExists
		} else if cfg.LinkByEmail && u.Email != "" && u.EmailVerified {
			if local, _ := a.Store.UnlinkedLocalByEmail(u.Email); len(local) == 1 {
				row.Status, row.localID = ProvisionLink, local[0].ID
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// ProvisionPreview lists what creating the accounts ahead would do.
func (a *App) ProvisionPreview(ctx context.Context, entries []EntryRef) ([]ProvisionRow, error) {
	return a.provisionRows(ctx, entries)
}

// Provision creates the accounts of the members ahead of their first sign-in, with their link
// to the directory, so that work can be assigned to them already. Accounts that exist stay
// as they are.
func (a *App) Provision(ctx context.Context, entries []EntryRef, actor, ip string) (created, linked int, err error) {
	rows, err := a.provisionRows(ctx, entries)
	if err != nil {
		return 0, 0, err
	}
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = row.Username
		}
		switch row.Status {
		case ProvisionNew:
			u, err := a.Store.CreateLinkedUser(row.subject, row.Username, name, row.Email)
			if err != nil {
				return created, linked, err
			}
			a.Store.Audit(actor, ip, "user.create", u.Username, "@auditlog.user_created_ahead")
			created++
		case ProvisionLink:
			if err := a.Store.LinkLocalUser(row.localID, row.subject); err != nil {
				return created, linked, err
			}
			a.Store.UpdateLinkedUser(row.localID, row.Username, name, row.Email)
			a.Store.Audit(actor, ip, "user.link", row.Username, "@auditlog.user_linked_email")
			linked++
		}
	}
	return created, linked, nil
}
