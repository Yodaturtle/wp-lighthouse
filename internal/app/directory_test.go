package app

import (
	"testing"

	"lighthouse/internal/auth"
)

// A mapping by name is bound to the entry of the directory it means. A name without a kind
// never ends up at a realm role, even when one carries that name.
func TestEntryByName(t *testing.T) {
	byName := map[string]auth.DirectoryEntry{}
	for _, e := range []auth.DirectoryEntry{
		{Type: auth.ClaimRealmRole, ID: "r1", Name: "admin"},
		{Type: auth.ClaimClientRole, ID: "c1", Name: "editor"},
		{Type: auth.ClaimRealmRole, ID: "r2", Name: "editor"},
		{Type: auth.ClaimGroup, ID: "g1", Name: "/team"},
		{Type: auth.ClaimAppRole, ID: "a1", Name: "Reader"},
	} {
		byName[e.Type+"|"+e.Name] = e
	}
	cases := []struct {
		kind, name, want string
	}{
		{"", "admin", ""},                    // only a realm role has the name
		{auth.ClaimRealmRole, "admin", "r1"}, // asked for as a realm role
		{"", "editor", "c1"},                 // the role of the application, not the realm role
		{auth.ClaimRealmRole, "editor", "r2"},
		{"", "/team", "g1"},
		{"", "Reader", "a1"},
		{auth.ClaimGroup, "editor", ""}, // a kind counts only for itself
		{"", "unknown", ""},
	}
	for _, c := range cases {
		e, ok := entryByName(c.kind, c.name, byName)
		if (c.want == "") == ok || e.ID != c.want {
			t.Errorf("entryByName(%q, %q) = %q, %v; want %q", c.kind, c.name, e.ID, ok, c.want)
		}
	}
}
