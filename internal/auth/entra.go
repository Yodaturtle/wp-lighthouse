package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Reading the directory of Microsoft Entra ID through Microsoft Graph: the groups of the
// tenant, the app roles of the own application and the accounts behind them. The application
// only holds reading permissions; nothing is ever changed in the tenant.

// Public addresses of Microsoft Entra ID and Microsoft Graph.
const (
	EntraAuthority = "https://login.microsoftonline.com"
	GraphBase      = "https://graph.microsoft.com/v1.0"
)

var tenantID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidTenant reports whether the value is a directory id. Names of tenants are not taken:
// the issuer of the tokens always carries the id.
func ValidTenant(v string) bool { return tenantID.MatchString(v) }

// Entra reads the directory of a tenant and caches groups and app roles for the current settings.
type Entra struct {
	// Authority and Graph are the addresses of sign-in and directory; empty means the public ones.
	Authority string
	Graph     string
	HTTP      *http.Client

	mu  sync.Mutex
	key string
	dir Directory
	sp  string // object id of the service principal of the application
	at  time.Time
}

// Issuer returns the issuer of the tokens of a tenant.
func (e *Entra) Issuer(tenant string) string {
	return strings.TrimRight(orDefault(e.Authority, EntraAuthority), "/") + "/" + strings.ToLower(tenant) + "/v2.0"
}

func (e *Entra) graph() string { return strings.TrimRight(orDefault(e.Graph, GraphBase), "/") }

// graphClient is an authenticated connection to Microsoft Graph.
type graphClient struct {
	ctx    context.Context
	client *http.Client
	base   string
}

// credentials builds the token request of the application for the directory.
func (e *Entra) credentials(s OIDCSettings) (clientcredentials.Config, string, error) {
	if !ValidTenant(s.Tenant) {
		return clientcredentials.Config{}, "", &DirectoryError{"@errors.entra_tenant_invalid"}
	}
	base := e.graph()
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return clientcredentials.Config{}, "", &DirectoryError{"@errors.graph_unreachable"}
	}
	return clientcredentials.Config{
		ClientID: s.ClientID, ClientSecret: s.ClientSecret,
		TokenURL: strings.TrimRight(orDefault(e.Authority, EntraAuthority), "/") + "/" + strings.ToLower(s.Tenant) + "/oauth2/v2.0/token",
		Scopes:   []string{u.Scheme + "://" + u.Host + "/.default"},
	}, base, nil
}

func (e *Entra) connect(ctx context.Context, s OIDCSettings) (*graphClient, error) {
	cc, base, err := e.credentials(s)
	if err != nil {
		return nil, err
	}
	if e.HTTP != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, e.HTTP)
	}
	if _, err := cc.Token(ctx); err != nil {
		return nil, &DirectoryError{"@errors.entra_no_service_token"}
	}
	return &graphClient{ctx: ctx, client: cc.Client(ctx), base: base}, nil
}

// CheckClient asks the tenant for a token of the application and reports whether client id
// and secret were accepted.
func (e *Entra) CheckClient(ctx context.Context, s OIDCSettings) (ClientState, string) {
	cc, _, err := e.credentials(s)
	if err != nil {
		return ClientUnverified, ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if e.HTTP != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, e.HTTP)
	}
	_, err = cc.Token(ctx)
	return tokenState(err)
}

func (g *graphClient) do(method, target string, body, out any) error {
	var rd *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(g.ctx, method, target, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return directoryJSON(g.client, req, out, graphKeys)
}

// list reads a collection page by page. A link to the next page is only followed when it
// stays with the directory, so the access token never goes elsewhere.
func graphList[T any](g *graphClient, path string, limit int) ([]T, error) {
	var all []T
	next := g.base + path
	for next != "" && len(all) < limit {
		var page struct {
			Value []T    `json:"value"`
			Next  string `json:"@odata.nextLink"`
		}
		if err := g.do(http.MethodGet, next, nil, &page); err != nil {
			return all, err
		}
		all = append(all, page.Value...)
		next = page.Next
		if next != "" && !strings.HasPrefix(next, g.base+"/") {
			break
		}
	}
	return all, nil
}

func graphDenied(err error) error {
	if err == errForbidden {
		return &DirectoryError{"@errors.graph_forbidden"}
	}
	if err == errNotFound {
		return &DirectoryError{"@errors.graph_not_found"}
	}
	return err
}

type graphGroup struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type graphObject struct {
	Type              string `json:"@odata.type"`
	ID                string `json:"id"`
	DisplayName       string `json:"displayName"`
	Mail              string `json:"mail"`
	UserPrincipalName string `json:"userPrincipalName"`
}

func (o graphObject) directoryUser(tenant string) DirectoryUser {
	email := o.Mail
	if email == "" && strings.Contains(o.UserPrincipalName, "@") {
		email = o.UserPrincipalName
	}
	return DirectoryUser{Subject: strings.ToLower(tenant) + "/" + strings.ToLower(o.ID), Username: o.UserPrincipalName, Name: o.DisplayName, Email: email, EmailVerified: true}
}

type graphAssignment struct {
	AppRoleID     string `json:"appRoleId"`
	PrincipalID   string `json:"principalId"`
	PrincipalType string `json:"principalType"`
}

const userSelect = "$select=id,displayName,mail,userPrincipalName&$top=999"

// servicePrincipal reads the application in the tenant with its app roles.
func (g *graphClient) servicePrincipal(clientID string) (id string, roles []DirectoryEntry, err error) {
	var sp struct {
		ID       string `json:"id"`
		AppRoles []struct {
			ID          string `json:"id"`
			Value       string `json:"value"`
			DisplayName string `json:"displayName"`
			IsEnabled   bool   `json:"isEnabled"`
		} `json:"appRoles"`
	}
	if err := g.do(http.MethodGet, g.base+"/servicePrincipals(appId='"+url.PathEscape(clientID)+"')?$select=id,appRoles", nil, &sp); err != nil {
		return "", nil, err
	}
	for _, r := range sp.AppRoles {
		if r.IsEnabled && r.Value != "" {
			roles = append(roles, DirectoryEntry{Type: ClaimAppRole, ID: strings.ToLower(r.ID), Name: r.Value, Description: r.DisplayName})
		}
	}
	return sp.ID, roles, nil
}

// Load returns groups and app roles, from memory when they are younger than maxAge.
func (e *Entra) Load(ctx context.Context, _ *OIDC, s OIDCSettings, maxAge time.Duration) (Directory, error) {
	key := s.Tenant + "\x00" + s.ClientID + "\x00" + s.ClientSecret
	e.mu.Lock()
	if e.key == key && time.Since(e.at) < maxAge {
		d := e.dir
		e.mu.Unlock()
		return d, nil
	}
	e.mu.Unlock()

	d := Directory{Entries: []DirectoryEntry{}, Missing: []string{}}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	g, err := e.connect(ctx, s)
	if err != nil {
		return d, err
	}
	// Each part needs a permission of its own; what is there is used.
	groups, err := graphList[graphGroup](g, "/groups?$select=id,displayName&$top=999", maxGroups)
	switch {
	case err == errForbidden:
		d.Missing = append(d.Missing, PartGroups)
	case err != nil:
		return d, graphDenied(err)
	default:
		d.GroupsReadable = true
		for _, gr := range groups {
			d.Entries = append(d.Entries, DirectoryEntry{Type: ClaimGroup, ID: strings.ToLower(gr.ID), Name: gr.DisplayName})
		}
	}
	sp, roles, err := g.servicePrincipal(s.ClientID)
	switch {
	case err == errForbidden || err == errNotFound:
		d.Missing = append(d.Missing, PartAppRoles)
	case err != nil:
		return d, err
	default:
		d.Entries = append(d.Entries, roles...)
	}
	// Reading one page of accounts shows whether accounts can be looked up.
	if _, err := graphList[graphObject](g, "/users?$select=id&$top=1", 1); err == nil {
		d.UsersReadable = true
	} else if err == errForbidden {
		d.Missing = append(d.Missing, PartUsers)
	} else {
		return d, graphDenied(err)
	}
	if len(d.Missing) == 3 {
		return d, &DirectoryError{"@errors.graph_forbidden"}
	}
	d.sortEntries()
	d.LoadedAt = time.Now().Unix()
	e.mu.Lock()
	e.key, e.dir, e.sp, e.at = key, d, sp, time.Now()
	e.mu.Unlock()
	return d, nil
}

func (g *graphClient) groupUsers(groupID, tenant string) ([]DirectoryUser, error) {
	objects, err := graphList[graphObject](g, "/groups/"+url.PathEscape(groupID)+"/transitiveMembers?"+userSelect, maxMembers)
	if err != nil {
		return nil, err
	}
	var users []DirectoryUser
	for _, o := range objects {
		if strings.HasSuffix(o.Type, ".user") {
			users = append(users, o.directoryUser(tenant))
		}
	}
	return users, nil
}

// Members lists the accounts in the given groups, nested groups included, and the accounts
// an app role is assigned to, directly or through a group.
func (e *Entra) Members(ctx context.Context, _ *OIDC, s OIDCSettings, queries []MemberQuery) ([]DirectoryUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	g, err := e.connect(ctx, s)
	if err != nil {
		return nil, err
	}
	var all []DirectoryUser
	var assignments []graphAssignment
	spID := ""
	for _, q := range queries {
		if len(all) >= maxMembers {
			break
		}
		switch q.Entry.Type {
		case ClaimGroup:
			users, err := g.groupUsers(q.Entry.ID, s.Tenant)
			if err != nil {
				return nil, graphDenied(err)
			}
			all = append(all, users...)
		case ClaimAppRole:
			if spID == "" {
				if spID, _, err = g.servicePrincipal(s.ClientID); err != nil {
					return nil, graphDenied(err)
				}
				if assignments, err = graphList[graphAssignment](g, "/servicePrincipals/"+url.PathEscape(spID)+"/appRoleAssignedTo?$top=999", maxMembers); err != nil {
					return nil, graphDenied(err)
				}
			}
			for _, a := range assignments {
				if !strings.EqualFold(a.AppRoleID, q.Entry.ID) {
					continue
				}
				switch a.PrincipalType {
				case "User":
					var o graphObject
					if err := g.do(http.MethodGet, g.base+"/users/"+url.PathEscape(a.PrincipalID)+"?$select=id,displayName,mail,userPrincipalName", nil, &o); err == nil {
						all = append(all, o.directoryUser(s.Tenant))
					} else if err != errNotFound {
						return nil, graphDenied(err)
					}
				case "Group":
					users, err := g.groupUsers(a.PrincipalID, s.Tenant)
					if err != nil {
						return nil, graphDenied(err)
					}
					all = append(all, users...)
				}
			}
		}
	}
	return uniqueUsers(all), nil
}

// objectID returns the object id of a subject of this tenant.
func objectID(subject, tenant string) (string, bool) {
	prefix := strings.ToLower(tenant) + "/"
	if !strings.HasPrefix(subject, prefix) {
		return "", false
	}
	return strings.TrimPrefix(subject, prefix), true
}

// Existing asks the directory which of the accounts still exist, in batches.
func (e *Entra) Existing(ctx context.Context, _ *OIDC, s OIDCSettings, subjects []string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	g, err := e.connect(ctx, s)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	bySubject := map[string]string{}
	var ids []string
	for _, sub := range subjects {
		if oid, ok := objectID(sub, s.Tenant); ok && ValidTenant(oid) {
			bySubject[oid] = sub
			ids = append(ids, oid)
			out[sub] = false
		}
	}
	for start := 0; start < len(ids); start += 1000 {
		batch := ids[start:min(start+1000, len(ids))]
		var res struct {
			Value []graphObject `json:"value"`
		}
		if err := g.do(http.MethodPost, g.base+"/directoryObjects/getByIds", map[string]any{"ids": batch, "types": []string{"user"}}, &res); err != nil {
			return nil, graphDenied(err)
		}
		for _, o := range res.Value {
			if sub, ok := bySubject[strings.ToLower(o.ID)]; ok {
				out[sub] = true
			}
		}
	}
	return out, nil
}

// ClaimsOf returns the groups of an account, nested ones included, and the app roles assigned
// to it directly or through one of its groups.
func (e *Entra) ClaimsOf(ctx context.Context, o *OIDC, s OIDCSettings, subject string) ([]Claim, error) {
	oid, ok := objectID(subject, s.Tenant)
	if !ok || !ValidTenant(oid) {
		return nil, &DirectoryError{"@errors.graph_not_found"}
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	g, err := e.connect(ctx, s)
	if err != nil {
		return nil, err
	}
	var member struct {
		Value []string `json:"value"`
	}
	if err := g.do(http.MethodPost, g.base+"/users/"+url.PathEscape(oid)+"/getMemberObjects", map[string]any{"securityEnabledOnly": false}, &member); err != nil {
		return nil, graphDenied(err)
	}
	claims := []Claim{}
	holder := map[string]bool{oid: true}
	for _, id := range member.Value {
		id = strings.ToLower(id)
		holder[id] = true
		claims = append(claims, Claim{Type: ClaimGroup, ID: id})
	}
	spID, roles, err := g.servicePrincipal(s.ClientID)
	if err == errForbidden || err == errNotFound {
		return claims, nil // app roles are not readable; the groups stand
	}
	if err != nil {
		return nil, err
	}
	assignments, err := graphList[graphAssignment](g, "/servicePrincipals/"+url.PathEscape(spID)+"/appRoleAssignedTo?$top=999", maxMembers)
	if err != nil {
		return nil, graphDenied(err)
	}
	value := map[string]string{}
	for _, r := range roles {
		value[r.ID] = r.Name
	}
	seen := map[string]bool{}
	for _, a := range assignments {
		name := value[strings.ToLower(a.AppRoleID)]
		if name != "" && holder[strings.ToLower(a.PrincipalID)] && !seen[name] {
			seen[name] = true
			claims = append(claims, Claim{Type: ClaimAppRole, Name: name})
		}
	}
	return claims, nil
}
