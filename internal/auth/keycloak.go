package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Reading the directory of Keycloak: the groups and roles of the realm and the roles of the
// own client, so that rights can be assigned by picking instead of typing, and the accounts
// behind them. The service account of the client only needs reading rights; nothing is ever
// changed in Keycloak.

// KeycloakRealm splits an issuer of the form <base>/realms/<realm>.
func KeycloakRealm(issuer string) (base, realm string, ok bool) {
	issuer = strings.TrimRight(issuer, "/")
	i := strings.LastIndex(issuer, "/realms/")
	if i < 0 {
		return "", "", false
	}
	realm = issuer[i+len("/realms/"):]
	if realm == "" || strings.Contains(realm, "/") {
		return "", "", false
	}
	return issuer[:i], realm, true
}

// denied turns a refusal into the message for the administrator.
func denied(err error) error {
	if err == errForbidden {
		return &DirectoryError{"@errors.keycloak_forbidden"}
	}
	return err
}

// Keycloak reads the directory of a Keycloak realm and caches the groups and roles for the
// current settings.
type Keycloak struct {
	HTTP *http.Client

	mu  sync.Mutex
	key string
	dir Directory
	at  time.Time
}

const (
	maxGroups = 5000
	maxDepth  = 20
	pageSize  = 100
	// maxMembers bounds the accounts read for one preview.
	maxMembers = 5000
)

// Load returns the directory, from memory when it is younger than maxAge.
func (k *Keycloak) Load(ctx context.Context, o *OIDC, s OIDCSettings, maxAge time.Duration) (Directory, error) {
	key := s.Issuer + "\x00" + s.ClientID + "\x00" + s.ClientSecret
	k.mu.Lock()
	if k.key == key && time.Since(k.at) < maxAge {
		d := k.dir
		k.mu.Unlock()
		return d, nil
	}
	k.mu.Unlock()

	d, err := k.read(ctx, o, s)
	if err != nil {
		return d, err
	}
	k.mu.Lock()
	k.key, k.dir, k.at = key, d, time.Now()
	k.mu.Unlock()
	return d, nil
}

// kcAdmin is an authenticated connection to the admin API of the realm.
type kcAdmin struct {
	ctx        context.Context
	client     *http.Client
	base       string
	token      string
	clientUUID string
}

func (a *kcAdmin) get(path string, out any) error {
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		return err
	}
	return directoryJSON(a.client, req, out, keycloakKeys)
}

// pages reads a list page by page until a page comes back short or the limit is reached.
func kcPages[T any](a *kcAdmin, path string, limit int) ([]T, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var all []T
	for first := 0; len(all) < limit; first += pageSize {
		var page []T
		if err := a.get(fmt.Sprintf("%s%sfirst=%d&max=%d", path, sep, first, pageSize), &page); err != nil {
			return all, err
		}
		all = append(all, page...)
		if len(page) < pageSize {
			break
		}
	}
	return all, nil
}

// admin signs in with the service account of the client and finds the client in the realm.
func (k *Keycloak) admin(ctx context.Context, o *OIDC, s OIDCSettings) (*kcAdmin, error) {
	base, realm, ok := KeycloakRealm(s.Issuer)
	if !ok {
		return nil, &DirectoryError{"@errors.keycloak_not_realm"}
	}
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return nil, &DirectoryError{"@errors.keycloak_unreachable"}
	}
	if k.HTTP != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, k.HTTP)
	}
	cc := clientcredentials.Config{ClientID: s.ClientID, ClientSecret: s.ClientSecret, TokenURL: p.Endpoint().TokenURL}
	tok, err := cc.Token(ctx)
	if err != nil {
		return nil, &DirectoryError{"@errors.keycloak_no_service_token"}
	}
	a := &kcAdmin{ctx: ctx, client: cc.Client(ctx), base: base + "/admin/realms/" + url.PathEscape(realm), token: tok.AccessToken}
	var clients []struct {
		ID       string `json:"id"`
		ClientID string `json:"clientId"`
	}
	if err := a.get("/clients?clientId="+url.QueryEscape(s.ClientID), &clients); err != nil {
		return nil, denied(err)
	}
	for _, c := range clients {
		if c.ClientID == s.ClientID {
			a.clientUUID = c.ID
		}
	}
	if a.clientUUID == "" {
		return nil, &DirectoryError{lang.Ref("errors.keycloak_unknown_client", lang.Params{"client": s.ClientID})}
	}
	return a, nil
}

type kcRole struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type kcGroup struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Path          string    `json:"path"`
	SubGroupCount int       `json:"subGroupCount"`
	SubGroups     []kcGroup `json:"subGroups"`
}

type kcUser struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
	// EmailVerified tells whether the provider vouches for the address.
	EmailVerified bool `json:"emailVerified"`
}

func (u kcUser) directoryUser() DirectoryUser {
	return DirectoryUser{Subject: u.ID, Username: u.Username, Name: strings.TrimSpace(u.FirstName + " " + u.LastName), Email: u.Email, EmailVerified: u.EmailVerified}
}

func (k *Keycloak) read(ctx context.Context, o *OIDC, s OIDCSettings) (Directory, error) {
	d := Directory{Entries: []DirectoryEntry{}, Missing: []string{}}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	a, err := k.admin(ctx, o, s)
	if err != nil {
		return d, err
	}
	roles, err := kcPages[kcRole](a, "/clients/"+url.PathEscape(a.clientUUID)+"/roles?briefRepresentation=true", 1000)
	if err != nil {
		return d, denied(err)
	}
	for _, r := range roles {
		d.Entries = append(d.Entries, DirectoryEntry{Type: ClaimClientRole, ID: r.ID, Name: r.Name, Description: r.Description})
	}
	// Realm roles need a right of their own; without it the rest is still read.
	realmRoles, err := kcPages[kcRole](a, "/roles?briefRepresentation=true", 1000)
	switch {
	case err == errForbidden:
		d.Missing = append(d.Missing, PartRealmRoles)
	case err != nil:
		return d, err
	}
	for _, r := range realmRoles {
		d.Entries = append(d.Entries, DirectoryEntry{Type: ClaimRealmRole, ID: r.ID, Name: r.Name, Description: r.Description})
	}
	rolesRead := len(d.Entries)

	var walk func(list []kcGroup, depth int) error
	walk = func(list []kcGroup, depth int) error {
		for _, g := range list {
			if len(d.Entries) >= maxGroups+rolesRead {
				return nil
			}
			d.Entries = append(d.Entries, DirectoryEntry{Type: ClaimGroup, ID: g.ID, Name: g.Path})
			if depth >= maxDepth {
				continue
			}
			children := g.SubGroups
			if len(children) == 0 && g.SubGroupCount > 0 {
				var err error
				if children, err = kcPages[kcGroup](a, "/groups/"+url.PathEscape(g.ID)+"/children?briefRepresentation=true", maxGroups); err != nil {
					return err
				}
			}
			if err := walk(children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	top, err := kcPages[kcGroup](a, "/groups?briefRepresentation=true", maxGroups)
	if err == nil {
		err = walk(top, 1)
	}
	groupsDenied := false
	switch {
	case err == errForbidden:
		groupsDenied = true
		d.Entries = d.Entries[:rolesRead]
	case err != nil:
		return d, err
	}

	groups, _ := d.Count()
	d.UsersReadable = canViewUsers(a.token)
	d.GroupsReadable = !groupsDenied && (groups > 0 || d.UsersReadable)
	if !d.GroupsReadable {
		d.Missing = append(d.Missing, PartGroups)
	}
	if !d.UsersReadable {
		d.Missing = append(d.Missing, PartUsers)
	}
	d.sortEntries()
	d.LoadedAt = time.Now().Unix()
	return d, nil
}

// Members lists the accounts in the given groups and roles. A role given to a group counts
// for the members of that group.
func (k *Keycloak) Members(ctx context.Context, o *OIDC, s OIDCSettings, queries []MemberQuery) ([]DirectoryUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	a, err := k.admin(ctx, o, s)
	if err != nil {
		return nil, err
	}
	dir, err := k.Load(ctx, o, s, time.Minute)
	if err != nil {
		return nil, err
	}
	var all []DirectoryUser
	add := func(users []kcUser) {
		for _, u := range users {
			all = append(all, u.directoryUser())
		}
	}
	groupMembers := func(id, path string, children bool) error {
		ids := []string{id}
		if children && path != "" {
			for _, e := range dir.Entries {
				if e.Type == ClaimGroup && strings.HasPrefix(e.Name, strings.TrimRight(path, "/")+"/") {
					ids = append(ids, e.ID)
				}
			}
		}
		for _, gid := range ids {
			users, err := kcPages[kcUser](a, "/groups/"+url.PathEscape(gid)+"/members?briefRepresentation=true", maxMembers)
			if err != nil {
				return err
			}
			add(users)
		}
		return nil
	}
	for _, q := range queries {
		if len(all) >= maxMembers {
			break
		}
		var err error
		switch q.Entry.Type {
		case ClaimGroup:
			err = groupMembers(q.Entry.ID, q.Entry.Name, q.IncludeChildren)
		case ClaimRealmRole, ClaimClientRole:
			role := "/roles/" + url.PathEscape(q.Entry.Name)
			if q.Entry.Type == ClaimClientRole {
				role = "/clients/" + url.PathEscape(a.clientUUID) + role
			}
			var users []kcUser
			if users, err = kcPages[kcUser](a, role+"/users", maxMembers); err != nil {
				break
			}
			add(users)
			var groups []kcGroup
			if groups, err = kcPages[kcGroup](a, role+"/groups?briefRepresentation=true", maxGroups); err != nil {
				break
			}
			for _, g := range groups {
				if err = groupMembers(g.ID, g.Path, true); err != nil {
					break
				}
			}
		}
		if err != nil {
			return nil, denied(err)
		}
	}
	return uniqueUsers(all), nil
}

// Existing looks every subject up; the subject of a Keycloak account is its id.
func (k *Keycloak) Existing(ctx context.Context, o *OIDC, s OIDCSettings, subjects []string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	a, err := k.admin(ctx, o, s)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, sub := range subjects {
		var u kcUser
		switch err := a.get("/users/"+url.PathEscape(sub), &u); {
		case err == nil:
			out[sub] = true
		case err == errNotFound:
			out[sub] = false
		default:
			return nil, denied(err)
		}
	}
	return out, nil
}

// ClaimsOf returns the groups and the effective roles of an account.
func (k *Keycloak) ClaimsOf(ctx context.Context, o *OIDC, s OIDCSettings, subject string) ([]Claim, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	a, err := k.admin(ctx, o, s)
	if err != nil {
		return nil, err
	}
	user := "/users/" + url.PathEscape(subject)
	claims := []Claim{}
	groups, err := kcPages[kcGroup](a, user+"/groups?briefRepresentation=true", maxGroups)
	if err != nil {
		return nil, denied(err)
	}
	for _, g := range groups {
		claims = append(claims, Claim{Type: ClaimGroup, Name: g.Path})
	}
	var realm, client []kcRole
	if err := a.get(user+"/role-mappings/realm/composite", &realm); err != nil {
		return nil, denied(err)
	}
	if err := a.get(user+"/role-mappings/clients/"+url.PathEscape(a.clientUUID)+"/composite", &client); err != nil {
		return nil, denied(err)
	}
	for _, r := range realm {
		claims = append(claims, Claim{Type: ClaimRealmRole, Name: r.Name})
	}
	for _, r := range client {
		claims = append(claims, Claim{Type: ClaimClientRole, Name: r.Name})
	}
	return claims, nil
}

// canViewUsers reads from the token of the service account whether it may look up accounts.
func canViewUsers(accessToken string) bool {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		ResourceAccess map[string]struct {
			Roles []string `json:"roles"`
		} `json:"resource_access"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return false
	}
	for _, r := range claims.ResourceAccess["realm-management"].Roles {
		if r == "view-users" || r == "manage-users" || r == "realm-admin" {
			return true
		}
	}
	return false
}

// KeycloakClaims collects the realm roles, the roles of the client and the group paths of a
// Keycloak user. Groups count only as full paths; anything else could not be told apart
// from a role name.
func KeycloakClaims(sources []map[string]any, clientID string) []Claim {
	seen := map[string]bool{}
	out := []Claim{}
	add := func(kind, v string) {
		if v != "" && !seen[kind+"\x00"+v] {
			seen[kind+"\x00"+v] = true
			out = append(out, Claim{Type: kind, Name: v})
		}
	}
	for _, src := range sources {
		for _, r := range resolve(src, []string{"realm_access", "roles"}) {
			add(ClaimRealmRole, r)
		}
		for _, r := range resolve(src, []string{"resource_access", clientID, "roles"}) {
			add(ClaimClientRole, r)
		}
		for _, g := range resolve(src, []string{"groups"}) {
			if strings.HasPrefix(g, "/") {
				add(ClaimGroup, g)
			}
		}
	}
	return out
}
