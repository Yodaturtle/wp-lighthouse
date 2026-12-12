package app

import (
	"context"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
)

// directoryAge is how long a read directory is reused, at sign-in and in the permission editor.
const directoryAge = time.Minute

// directoryReader returns the reader for the directory of the provider, or nil when the
// directory is not to be read or the profile has none.
func (a *App) directoryReader() auth.DirectoryReader {
	c := a.SignInConfig()
	if !c.Directory {
		return nil
	}
	switch c.Profile {
	case auth.ProfileKeycloak:
		return a.Keycloak
	case auth.ProfileEntra:
		return a.Entra
	}
	return nil
}

// DirectoryEnabled reports whether groups, roles and accounts are read at the provider.
func (a *App) DirectoryEnabled() bool { return a.directoryReader() != nil }

// Directory reads the groups and roles of the provider and brings the permission mappings up
// to date with renamed or deleted groups and roles.
func (a *App) Directory(ctx context.Context, maxAge time.Duration) (auth.Directory, error) {
	reader := a.directoryReader()
	s := a.OIDCSettings()
	if reader == nil || s.Issuer == "" {
		return auth.Directory{}, Invalid("errors.directory_off")
	}
	dir, err := reader.Load(ctx, a.OIDC, s, maxAge)
	if err != nil {
		if de, ok := err.(*auth.DirectoryError); ok {
			return dir, Fail(502, "DIRECTORY", de.Message)
		}
		return dir, err
	}
	a.syncMappings(dir)
	return dir, nil
}

// syncMappings binds mappings to the entries of the directory: a mapping by name gets the id
// of its entry, a bound one follows a new name, and one whose entry is gone is marked and
// grants nothing until it is removed.
func (a *App) syncMappings(dir auth.Directory) {
	mappings, err := a.Store.RoleMappings()
	if err != nil {
		return
	}
	byID, byName := map[string]auth.DirectoryEntry{}, map[string]auth.DirectoryEntry{}
	for _, e := range dir.Entries {
		byID[e.Type+"|"+e.ID] = e
		byName[e.Type+"|"+e.Name] = e
	}
	for _, m := range mappings {
		if m.KCID != "" {
			if !dir.Readable(m.KCType) {
				continue // unknown, not deleted
			}
			e, ok := byID[m.KCType+"|"+m.KCID]
			switch {
			case !ok && !m.KCMissing:
				a.Store.LinkRoleMapping(m.ID, m.KCType, m.KCID, m.ClaimValue, true)
				a.Store.Audit(systemActor, "", "mapping.missing", m.ClaimValue, "@auditlog.mapping_missing")
			case ok && (e.Name != m.ClaimValue || m.KCMissing || m.Source != "directory"):
				a.Store.LinkRoleMapping(m.ID, m.KCType, m.KCID, e.Name, false)
				if e.Name != m.ClaimValue && m.Source == "directory" {
					a.Store.Audit(systemActor, "", "mapping.renamed", e.Name, lang.Ref("auditlog.previously", lang.Params{"value": m.ClaimValue}))
				}
			}
			continue
		}
		if e, ok := entryByName(m.KCType, m.ClaimValue, byName); ok {
			a.Store.LinkRoleMapping(m.ID, e.Type, e.ID, e.Name, false)
		}
	}
}

// entryByName finds the entry a mapping by name belongs to; byName is keyed by kind and
// name. With a kind only that kind counts. Without one a role of the application comes
// before a group, as names of roles carry no slash, and a realm role never counts: a name
// alone grants nothing through a realm role, so it is not bound to one either.
func entryByName(kind, name string, byName map[string]auth.DirectoryEntry) (auth.DirectoryEntry, bool) {
	kinds := []string{kind}
	if kind == "" {
		kinds = []string{auth.ClaimClientRole, auth.ClaimAppRole, auth.ClaimGroup}
	}
	for _, k := range kinds {
		if e, ok := byName[k+"|"+name]; ok {
			return e, true
		}
	}
	return auth.DirectoryEntry{}, false
}

// DirectoryEntry looks up a group or role by id for a new mapping.
func (a *App) DirectoryEntry(ctx context.Context, kind, id string) (auth.DirectoryEntry, error) {
	dir, err := a.Directory(ctx, directoryAge)
	if err != nil {
		return auth.DirectoryEntry{}, err
	}
	for _, e := range dir.Entries {
		if e.Type == kind && e.ID == id {
			return e, nil
		}
	}
	return auth.DirectoryEntry{}, Invalid("errors.directory_entry_missing")
}

// RefreshDirectoryForLogin brings the mappings up to date before the rights of a sign-in are
// computed, at most once a minute. When the directory cannot be read, the last known names
// are used.
func (a *App) RefreshDirectoryForLogin(ctx context.Context) {
	if !a.DirectoryEnabled() {
		return
	}
	if _, err := a.Directory(ctx, directoryAge); err != nil {
		a.Log.Warn("directory not readable at sign-in", "error", err.Error())
	}
}
