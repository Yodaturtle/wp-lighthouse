package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"

	"github.com/go-jose/go-jose/v4"
)

// GraphUser is an account of the simulated tenant.
type GraphUser struct {
	ID, Name, Mail, UPN string
	// Groups are the ids of the groups the account is in, nested ones included.
	Groups []string
}

// Tenant simulates what the application uses of Microsoft Entra ID and Microsoft Graph: the
// sign-in of one tenant and the directory behind it.
type Tenant struct {
	URL    string
	ID     string
	Key    *rsa.PrivateKey
	Secret string
	// Codes maps authorization codes to the claims of the ID token they yield.
	Codes map[string]map[string]any
	// Groups maps ids to names, AppRoles ids to values.
	Groups   map[string]string
	AppRoles map[string]string
	Users    []GraphUser
	// Assigned maps the id of an app role to the ids of the accounts and groups that hold it.
	Assigned map[string][]string
	// Denied names the parts of the directory the application may not read: "groups",
	// "app_roles", "users".
	Denied map[string]bool
	// Calls counts the requests to the directory.
	Calls int
	srv   *httptest.Server
}

// Authority and Graph are the addresses to configure in place of the public ones.
func (t *Tenant) Authority() string { return t.URL }
func (t *Tenant) Graph() string     { return t.URL + "/graph/v1.0" }

// Issuer is the issuer of the tokens of the tenant.
func (t *Tenant) Issuer() string { return t.URL + "/" + t.ID + "/v2.0" }

// Close stops the tenant.
func (t *Tenant) Close() { t.srv.Close() }

// Sign returns a token signed by the tenant.
func (t *Tenant) Sign(claims map[string]any) string { return SignWith(t.Key, claims) }

// NewTenant starts a simulated tenant.
func NewTenant(id string) *Tenant {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	t := &Tenant{ID: id, Key: key, Secret: "tenant-secret", Codes: map[string]map[string]any{}, Groups: map[string]string{}, AppRoles: map[string]string{},
		Assigned: map[string][]string{}, Denied: map[string]bool{}}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/"+id+"/v2.0/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{
			"issuer": t.Issuer(), "authorization_endpoint": t.URL + "/" + id + "/oauth2/v2.0/authorize", "token_endpoint": t.URL + "/" + id + "/oauth2/v2.0/token",
			"end_session_endpoint": t.URL + "/" + id + "/oauth2/v2.0/logout", "jwks_uri": t.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		write(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/"+id+"/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		_, secret, basic := r.BasicAuth()
		if !basic {
			secret = r.FormValue("client_secret")
		}
		if r.FormValue("grant_type") == "client_credentials" {
			if secret != t.Secret {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				write(w, map[string]string{"error": "invalid_client", "error_description": "AADSTS7000215: Invalid client secret provided."})
				return
			}
			if !strings.HasSuffix(r.FormValue("scope"), "/.default") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				write(w, map[string]string{"error": "invalid_scope"})
				return
			}
			write(w, map[string]any{"access_token": "graph-token", "token_type": "Bearer", "expires_in": 300})
			return
		}
		claims, ok := t.Codes[r.FormValue("code")]
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims["iss"] = t.Issuer()
		write(w, map[string]any{"access_token": "opaque-for-another-resource", "token_type": "Bearer", "expires_in": 300, "id_token": t.Sign(claims)})
	})

	graph := func(part string, h func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			t.Calls++
			if r.Header.Get("Authorization") != "Bearer graph-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if t.Denied[part] {
				w.WriteHeader(http.StatusForbidden)
				write(w, map[string]any{"error": map[string]string{"code": "Authorization_RequestDenied"}})
				return
			}
			h(w, r)
		}
	}
	user := func(u GraphUser) map[string]any {
		return map[string]any{"@odata.type": "#microsoft.graph.user", "id": u.ID, "displayName": u.Name, "mail": u.Mail, "userPrincipalName": u.UPN}
	}
	find := func(id string) (GraphUser, bool) {
		for _, u := range t.Users {
			if strings.EqualFold(u.ID, id) {
				return u, true
			}
		}
		return GraphUser{}, false
	}
	mux.HandleFunc("GET /graph/v1.0/groups", graph("groups", func(w http.ResponseWriter, r *http.Request) {
		// Two pages, so that following the link to the next one is exercised.
		ids := make([]string, 0, len(t.Groups))
		for gid := range t.Groups {
			ids = append(ids, gid)
		}
		sort.Strings(ids)
		list := []map[string]string{}
		for _, gid := range ids {
			list = append(list, map[string]string{"id": gid, "displayName": t.Groups[gid]})
		}
		if r.URL.Query().Get("page") == "" && len(list) > 1 {
			write(w, map[string]any{"value": list[:1], "@odata.nextLink": t.Graph() + "/groups?page=2"})
			return
		}
		if r.URL.Query().Get("page") == "2" {
			list = list[1:]
		}
		write(w, map[string]any{"value": list})
	}))
	mux.HandleFunc("GET /graph/v1.0/{object}", graph("app_roles", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.PathValue("object"), "servicePrincipals(appId='") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		roles := []map[string]any{}
		for rid, value := range t.AppRoles {
			roles = append(roles, map[string]any{"id": rid, "value": value, "displayName": value, "isEnabled": true})
		}
		write(w, map[string]any{"id": "sp-1", "appRoles": roles})
	}))
	mux.HandleFunc("GET /graph/v1.0/servicePrincipals/sp-1/appRoleAssignedTo", graph("app_roles", func(w http.ResponseWriter, r *http.Request) {
		list := []map[string]string{}
		for role, holders := range t.Assigned {
			for _, h := range holders {
				kind := "Group"
				if _, ok := find(h); ok {
					kind = "User"
				}
				list = append(list, map[string]string{"appRoleId": role, "principalId": h, "principalType": kind})
			}
		}
		write(w, map[string]any{"value": list})
	}))
	mux.HandleFunc("GET /graph/v1.0/users", graph("users", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"value": []any{}})
	}))
	mux.HandleFunc("GET /graph/v1.0/users/{id}", graph("users", func(w http.ResponseWriter, r *http.Request) {
		u, ok := find(r.PathValue("id"))
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		write(w, user(u))
	}))
	mux.HandleFunc("GET /graph/v1.0/groups/{id}/transitiveMembers", graph("users", func(w http.ResponseWriter, r *http.Request) {
		list := []map[string]any{{"@odata.type": "#microsoft.graph.group", "id": "nested-group"}}
		for _, u := range t.Users {
			for _, g := range u.Groups {
				if strings.EqualFold(g, r.PathValue("id")) {
					list = append(list, user(u))
				}
			}
		}
		write(w, map[string]any{"value": list})
	}))
	mux.HandleFunc("POST /graph/v1.0/users/{id}/getMemberObjects", graph("users", func(w http.ResponseWriter, r *http.Request) {
		u, ok := find(r.PathValue("id"))
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		write(w, map[string]any{"value": append([]string{}, u.Groups...)})
	}))
	mux.HandleFunc("POST /graph/v1.0/directoryObjects/getByIds", graph("users", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []string `json:"ids"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		list := []map[string]any{}
		for _, id := range in.IDs {
			if u, ok := find(id); ok {
				list = append(list, user(u))
			}
		}
		write(w, map[string]any{"value": list})
	}))
	t.srv = httptest.NewServer(mux)
	t.URL = t.srv.URL
	return t
}
