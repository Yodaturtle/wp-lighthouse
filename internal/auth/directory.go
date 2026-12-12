package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/lang"
)

// DirectoryEntry is a group or role of the identity provider.
type DirectoryEntry struct {
	Type        string `json:"type"` // one of the Claim kinds
	ID          string `json:"id"`
	Name        string `json:"name"` // role name or full group path
	Description string `json:"description,omitempty"`
}

// Parts of a directory that can be unreadable on their own.
const (
	PartGroups     = "groups"
	PartRealmRoles = "realm_roles"
	PartAppRoles   = "app_roles"
	PartUsers      = "users"
)

// Directory is a snapshot of the groups and roles.
type Directory struct {
	Entries []DirectoryEntry `json:"entries"`
	// GroupsReadable is false when the groups could not be read; group links are then left alone.
	GroupsReadable bool `json:"groups_readable"`
	// UsersReadable tells whether members and single accounts can be looked up.
	UsersReadable bool `json:"users_readable"`
	// Missing names the parts the service account may not read.
	Missing  []string `json:"missing"`
	LoadedAt int64    `json:"loaded_at"`
}

// Count returns the number of groups and roles.
func (d Directory) Count() (groups, roles int) {
	for _, e := range d.Entries {
		if e.Type == ClaimGroup {
			groups++
		} else {
			roles++
		}
	}
	return
}

// Readable reports whether entries of the kind were read, so that a missing one is known to
// be gone.
func (d Directory) Readable(kind string) bool {
	part := map[string]string{ClaimGroup: PartGroups, ClaimRealmRole: PartRealmRoles, ClaimAppRole: PartAppRoles}[kind]
	if kind == ClaimGroup && !d.GroupsReadable {
		return false
	}
	for _, m := range d.Missing {
		if m == part {
			return false
		}
	}
	return true
}

func (d *Directory) sortEntries() {
	sort.Slice(d.Entries, func(i, j int) bool {
		if d.Entries[i].Type != d.Entries[j].Type {
			return d.Entries[i].Type < d.Entries[j].Type
		}
		return strings.ToLower(d.Entries[i].Name) < strings.ToLower(d.Entries[j].Name)
	})
}

// DirectoryUser is an account as the directory lists it. Subject is the key a sign-in of the
// same account carries.
type DirectoryUser struct {
	Subject  string `json:"-"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	// EmailVerified tells whether the directory vouches for the address.
	EmailVerified bool `json:"email_verified"`
}

// MemberQuery names a group or role whose members are wanted.
type MemberQuery struct {
	Entry           DirectoryEntry
	IncludeChildren bool
}

// DirectoryReader reads the directory of an identity provider. It never changes anything there.
type DirectoryReader interface {
	// Load returns the groups and roles, from memory when they are younger than maxAge.
	Load(ctx context.Context, o *OIDC, s OIDCSettings, maxAge time.Duration) (Directory, error)
	// Members lists the accounts that hold one of the groups or roles.
	Members(ctx context.Context, o *OIDC, s OIDCSettings, queries []MemberQuery) ([]DirectoryUser, error)
	// Existing reports which of the subjects still have an account.
	Existing(ctx context.Context, o *OIDC, s OIDCSettings, subjects []string) (map[string]bool, error)
	// ClaimsOf returns the groups and roles an account holds right now.
	ClaimsOf(ctx context.Context, o *OIDC, s OIDCSettings, subject string) ([]Claim, error)
}

// DirectoryError is a failure with a message for the administrator.
type DirectoryError struct{ Message string }

func (e *DirectoryError) Error() string { return e.Message }

var (
	errForbidden = errors.New("forbidden")
	errNotFound  = errors.New("not found")
)

// maxDirectoryBody bounds a single answer of a directory.
const maxDirectoryBody = 16 << 20

// directoryKeys are the messages of one kind of directory.
type directoryKeys struct{ unreachable, status, unreadable string }

var (
	keycloakKeys = directoryKeys{"errors.keycloak_admin_unreachable", "errors.keycloak_admin_status", "errors.keycloak_admin_unreadable"}
	graphKeys    = directoryKeys{"errors.graph_unreachable", "errors.graph_status", "errors.graph_unreadable"}
)

// directoryJSON sends a request to a directory and decodes the answer.
func directoryJSON(client *http.Client, req *http.Request, out any, keys directoryKeys) error {
	resp, err := client.Do(req)
	if err != nil {
		return &DirectoryError{"@" + keys.unreachable}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxDirectoryBody))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errForbidden
	case resp.StatusCode == http.StatusNotFound:
		return errNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return &DirectoryError{lang.Ref(keys.status, lang.Params{"status": resp.StatusCode})}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &DirectoryError{"@" + keys.unreadable}
	}
	return nil
}

// uniqueUsers drops repeated accounts and sorts by name.
func uniqueUsers(list []DirectoryUser) []DirectoryUser {
	seen := map[string]bool{}
	out := []DirectoryUser{}
	for _, u := range list {
		if u.Subject == "" || seen[u.Subject] {
			continue
		}
		seen[u.Subject] = true
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Username) < strings.ToLower(out[j].Username) })
	return out
}
