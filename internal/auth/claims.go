package auth

import (
	"errors"
	"sort"
	"strings"

	"lighthouse/internal/store"
)

// Kinds of groups and roles an identity provider knows.
const (
	ClaimGroup      = "group"
	ClaimRealmRole  = "realm-role"
	ClaimClientRole = "client-role"
	ClaimAppRole    = "app-role"
)

// Claim is one group or role of a signed-in person. Keycloak names them, Entra gives groups
// by id. A claim of the generic profile has no type.
type Claim struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
}

// Label is the text shown for a claim.
func (c Claim) Label() string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

// ClaimNames lists the names a sign-in carried, for suggestions in the permission editor.
func ClaimNames(claims []Claim) []string {
	out := []string{}
	for _, c := range claims {
		if c.Name != "" {
			out = append(out, c.Name)
		}
	}
	sort.Strings(out)
	return out
}

// Names turns plain values into claims without a kind, as the generic profile reads them.
func Names(values ...string) []Claim {
	out := make([]Claim, 0, len(values))
	for _, v := range values {
		out = append(out, Claim{Name: v})
	}
	return out
}

// mappingMatches reports whether a mapping applies to a claim. A mapping bound to an entry of
// the directory compares the id where the token carries one and the current name otherwise;
// a mapping by name compares the name, for groups and for roles of the application. A group
// path also covers its subgroups when the mapping says so: /a/b covers /a/b/c, never /a/bc.
func mappingMatches(m store.RoleMapping, c Claim) bool {
	if m.KCMissing {
		return false
	}
	if m.KCType != "" {
		if c.Type != "" && c.Type != m.KCType {
			return false
		}
		if c.ID != "" {
			return m.KCID != "" && c.ID == m.KCID
		}
	} else {
		// A mapping by name alone never reaches a role of the whole realm: such roles exist
		// in every realm under common names and have to be chosen as what they are.
		if c.Type == ClaimRealmRole {
			return false
		}
		if c.ID != "" {
			return strings.EqualFold(c.ID, m.ClaimValue)
		}
	}
	if c.Name == "" || m.ClaimValue == "" {
		return false
	}
	if c.Name == m.ClaimValue {
		return true
	}
	groupLike := m.KCType == ClaimGroup || (m.KCType == "" && strings.HasPrefix(m.ClaimValue, "/"))
	return groupLike && m.IncludeChildren && strings.HasPrefix(c.Name, strings.TrimRight(m.ClaimValue, "/")+"/")
}

// MatchMappings returns the mappings that apply to the claims of a sign-in.
func MatchMappings(claims []Claim, mappings []store.RoleMapping) []store.RoleMapping {
	out := []store.RoleMapping{}
	for _, m := range mappings {
		for _, c := range claims {
			if mappingMatches(m, c) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// entraIdentity reads what is particular to tokens of Microsoft Entra ID: the lasting key is
// the tenant with the object id, groups come as object ids and app roles as values.
func entraIdentity(id *Identity, claims map[string]any, tenant string) error {
	tid, _ := claims["tid"].(string)
	oid, _ := claims["oid"].(string)
	if tid == "" || oid == "" {
		return errors.New("ID token without tenant or object id")
	}
	if !strings.EqualFold(tid, tenant) {
		return errors.New("ID token of another tenant")
	}
	id.LegacySubject = id.Subject
	id.Subject = strings.ToLower(tid) + "/" + strings.ToLower(oid)
	if id.Email == "" && strings.Contains(id.Username, "@") {
		id.Email = id.Username
	}
	// The account belongs to the configured tenant; its address is managed there.
	id.EmailVerified = true
	for _, g := range resolve(claims, []string{"groups"}) {
		id.Claims = append(id.Claims, Claim{Type: ClaimGroup, ID: strings.ToLower(g)})
	}
	for _, r := range resolve(claims, []string{"roles"}) {
		id.Claims = append(id.Claims, Claim{Type: ClaimAppRole, Name: r})
	}
	if names, ok := claims["_claim_names"].(map[string]any); ok {
		if _, over := names["groups"]; over {
			id.Overage = true
		}
	}
	if v, ok := claims["hasgroups"].(bool); ok && v {
		id.Overage = true
	}
	return nil
}
