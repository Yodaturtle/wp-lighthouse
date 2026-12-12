package auth_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
	"lighthouse/internal/store"
)

func TestKeycloakRealm(t *testing.T) {
	for issuer, want := range map[string][2]string{
		"https://id.example.org/realms/main":         {"https://id.example.org", "main"},
		"https://id.example.org/realms/main/":        {"https://id.example.org", "main"},
		"https://example.org/auth/realms/test-realm": {"https://example.org/auth", "test-realm"},
	} {
		base, realm, ok := auth.KeycloakRealm(issuer)
		if !ok || base != want[0] || realm != want[1] {
			t.Errorf("%s: %s %s %v", issuer, base, realm, ok)
		}
	}
	for _, bad := range []string{"https://login.microsoftonline.com/tenant/v2.0", "https://id.example.org/realms/", "https://id.example.org/realms/a/b"} {
		if _, _, ok := auth.KeycloakRealm(bad); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestKeycloakClaims(t *testing.T) {
	sources := []map[string]any{
		{"groups": []any{"/Company/Office/Team", "Ohne-Pfad"}, "resource_access": map[string]any{
			"Lighthouse": map[string]any{"roles": []any{"Systemadministrator"}}, "other": map[string]any{"roles": []any{"Fremdrolle"}}}},
		{"groups": []any{"/Company/Teams"}, "realm_access": map[string]any{"roles": []any{"Realmrolle"}}},
	}
	var got []string
	claims := auth.KeycloakClaims(sources, "Lighthouse")
	for _, c := range claims {
		got = append(got, c.Type+":"+c.Name)
	}
	want := "client-role:Systemadministrator|group:/Company/Office/Team|realm-role:Realmrolle|group:/Company/Teams"
	if strings.Join(got, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}

	// A group covers its subgroups when the mapping says so, and never a group that only
	// starts with the same letters. A mapping by name alone does not reach realm roles.
	grants := func(m store.RoleMapping) bool {
		m.Right = "sysadmin"
		return auth.ComputeGrants(claims, []store.RoleMapping{m}).Sysadmin
	}
	for name, tc := range map[string]struct {
		m    store.RoleMapping
		want bool
	}{
		"parent with subgroups":    {store.RoleMapping{ClaimValue: "/Company", KCType: "group", IncludeChildren: true}, true},
		"parent without subgroups": {store.RoleMapping{ClaimValue: "/Company", KCType: "group"}, false},
		"exact group":              {store.RoleMapping{ClaimValue: "/Company/Teams", KCType: "group"}, true},
		"same beginning":           {store.RoleMapping{ClaimValue: "/Company/Team", KCType: "group", IncludeChildren: true}, false},
		"path by name":             {store.RoleMapping{ClaimValue: "/Company/Office", IncludeChildren: true}, true},
		"client role by name":      {store.RoleMapping{ClaimValue: "Systemadministrator"}, true},
		"client role as realm":     {store.RoleMapping{ClaimValue: "Systemadministrator", KCType: "realm-role"}, false},
		"realm role by name":       {store.RoleMapping{ClaimValue: "Realmrolle"}, false},
		"realm role as such":       {store.RoleMapping{ClaimValue: "Realmrolle", KCType: "realm-role"}, true},
		"missing entry":            {store.RoleMapping{ClaimValue: "Realmrolle", KCType: "realm-role", KCMissing: true}, false},
	} {
		if got := grants(tc.m); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
	// Entra names groups by id; the name of the mapping is only a label.
	entra := []auth.Claim{{Type: "group", ID: "0000-a"}, {Type: "app-role", Name: "Admin"}}
	if !auth.ComputeGrants(entra, []store.RoleMapping{{ClaimValue: "Label", KCType: "group", KCID: "0000-a", Right: "sysadmin"}}).Sysadmin ||
		auth.ComputeGrants(entra, []store.RoleMapping{{ClaimValue: "0000-a", KCType: "group", KCID: "0000-b", Right: "sysadmin"}}).Sysadmin ||
		!auth.ComputeGrants(entra, []store.RoleMapping{{ClaimValue: "Admin", KCType: "app-role", Right: "sysadmin"}}).Sysadmin {
		t.Error("groups of Entra are matched by id, app roles by value")
	}
}

func TestVerifyLogoutToken(t *testing.T) {
	p := oidctest.New()
	defer p.Close()
	o := &auth.OIDC{}
	s := auth.OIDCSettings{Issuer: p.URL, ClientID: "Lighthouse"}
	now := time.Now()
	base := func() map[string]any {
		return map[string]any{"iss": p.URL, "aud": "Lighthouse", "sub": "u-1", "sid": "s-1", "iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix(),
			"jti": "j-1", "events": map[string]any{auth.BackchannelLogoutEvent: map[string]any{}}}
	}
	lr, err := o.VerifyLogoutToken(context.Background(), s, p.Sign(base()), now)
	if err != nil || lr.Subject != "u-1" || lr.SID != "s-1" {
		t.Fatalf("valid token: %+v %v", lr, err)
	}
	only := base()
	delete(only, "sub")
	if lr, err = o.VerifyLogoutToken(context.Background(), s, p.Sign(only), now); err != nil || lr.Subject != "" || lr.SID != "s-1" {
		t.Fatalf("token with session only: %+v %v", lr, err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	cases := map[string]string{
		"foreign key": oidctest.SignWith(other, base()),
		"garbage":     "not.a.token",
	}
	mod := func(name string, change func(m map[string]any)) {
		m := base()
		change(m)
		cases[name] = p.Sign(m)
	}
	mod("other audience", func(m map[string]any) { m["aud"] = "Anderer" })
	mod("other issuer", func(m map[string]any) { m["iss"] = "https://evil.example" })
	mod("no event", func(m map[string]any) { delete(m, "events") })
	mod("other event", func(m map[string]any) { m["events"] = map[string]any{"urn:other": map[string]any{}} })
	mod("nonce (an ID token)", func(m map[string]any) { m["nonce"] = "n" })
	mod("neither sub nor sid", func(m map[string]any) { delete(m, "sub"); delete(m, "sid") })
	mod("too old", func(m map[string]any) { m["iat"] = now.Add(-10 * time.Minute).Unix(); delete(m, "exp") })
	mod("from the future", func(m map[string]any) { m["iat"] = now.Add(10 * time.Minute).Unix() })
	mod("expired", func(m map[string]any) {
		m["iat"] = now.Add(-4 * time.Minute).Unix()
		m["exp"] = now.Add(-3 * time.Minute).Unix()
	})
	mod("no iat", func(m map[string]any) { delete(m, "iat") })
	for name, tok := range cases {
		if _, err := o.VerifyLogoutToken(context.Background(), s, tok, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Providers differ in what they put into the token. The sign-in must not depend on the habits of one of them.
func TestExchangeWithTokensOfDifferentProviders(t *testing.T) {
	p := oidctest.New()
	defer p.Close()
	o := &auth.OIDC{}
	now := time.Now()
	base := func(extra map[string]any) map[string]any {
		claims := map[string]any{"sub": "u1", "aud": "lighthouse", "nonce": "n1", "iat": now.Add(-5 * time.Second).Unix(), "exp": now.Add(5 * time.Minute).Unix()}
		for k, v := range extra {
			claims[k] = v
		}
		return claims
	}
	// Microsoft Entra ID: app roles in "roles", groups as object ids, the name in preferred_username,
	// no time of the sign-in, an access token nobody else can verify and no usable userinfo.
	p.Codes["entra"] = base(map[string]any{"preferred_username": "anna@example.org", "name": "Anna Beispiel", "oid": "0000-1111",
		"roles": []string{"Lighthouse.Admin"}, "groups": []string{"9f2c1c2e-0000-4000-8000-000000000001", "9f2c1c2e-0000-4000-8000-000000000002"}})
	// Okta and others: groups by name, e-mail as the name, and the time of the sign-in.
	p.Codes["okta"] = base(map[string]any{"email": "ben@example.org", "groups": []string{"Everyone", "WordPress-Admins"}, "auth_time": now.Add(-2 * time.Hour).Unix()})
	// A provider with nested roles, as Keycloak does without its special mode.
	p.Codes["nested"] = base(map[string]any{"preferred_username": "cara", "realm_access": map[string]any{"roles": []string{"admin"}},
		"resource_access": map[string]any{"lighthouse": map[string]any{"roles": []string{"operator"}}}})
	settings := auth.OIDCSettings{Enabled: true, Profile: auth.ProfileGeneric, Issuer: p.URL, ClientID: "lighthouse", ClientSecret: "s", Scopes: "openid profile email", ClaimPaths: auth.DefaultClaimPaths}
	names := func(id auth.Identity) string { return strings.Join(auth.ClaimNames(id.Claims), ",") }

	id, err := o.Exchange(context.Background(), settings, "http://localhost/cb", "entra", "n1", "verifier")
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "u1" || id.Username != "anna@example.org" || id.DisplayName != "Anna Beispiel" || !strings.Contains(names(id), "Lighthouse.Admin") || !strings.Contains(names(id), "9f2c1c2e-0000-4000-8000-000000000002") {
		t.Fatalf("Entra through the generic profile: %+v", id)
	}
	if d := now.Unix() - id.AuthTime; d < 0 || d > 30 {
		t.Fatalf("without auth_time the time of issue counts: %d", id.AuthTime)
	}
	id, err = o.Exchange(context.Background(), settings, "http://localhost/cb", "okta", "n1", "verifier")
	if err != nil || id.Username != "ben@example.org" || names(id) != "Everyone,WordPress-Admins" || now.Unix()-id.AuthTime < 7000 || id.EmailVerified {
		t.Fatalf("Okta: %+v %v", id, err)
	}
	id, err = o.Exchange(context.Background(), settings, "http://localhost/cb", "nested", "n1", "verifier")
	if err != nil || id.Username != "cara" || !strings.Contains(names(id), "admin") || !strings.Contains(names(id), "operator") {
		t.Fatalf("nested roles: %+v %v", id, err)
	}
	// The generic profile reads name and address from the claims that are configured.
	p.Codes["custom"] = base(map[string]any{"login": "dora", "full": "Dora D.", "mail": "dora@example.org", "email_verified": true, "preferred_username": "ignored"})
	custom := settings
	custom.ClaimUsername, custom.ClaimName, custom.ClaimEmail = "login", "full", "mail"
	id, err = o.Exchange(context.Background(), custom, "http://localhost/cb", "custom", "n1", "verifier")
	if err != nil || id.Username != "dora" || id.DisplayName != "Dora D." || id.Email != "dora@example.org" || !id.EmailVerified {
		t.Fatalf("configured claims: %+v %v", id, err)
	}

	// The Keycloak profile tells groups, realm roles and roles of the own client apart.
	p.Codes["kc"] = base(map[string]any{"preferred_username": "emil", "email": "emil@example.org", "email_verified": true, "groups": []string{"/Staff/Office", "loose"},
		"realm_access": map[string]any{"roles": []string{"admin"}}, "resource_access": map[string]any{"lighthouse": map[string]any{"roles": []string{"operator"}}, "account": map[string]any{"roles": []string{"view-profile"}}}})
	kc := settings
	kc.Profile = auth.ProfileKeycloak
	id, err = o.Exchange(context.Background(), kc, "http://localhost/cb", "kc", "n1", "verifier")
	var typed []string
	for _, c := range id.Claims {
		typed = append(typed, c.Type+":"+c.Name)
	}
	if err != nil || id.Subject != "u1" || !id.EmailVerified || strings.Join(typed, ",") != "realm-role:admin,client-role:operator,group:/Staff/Office" {
		t.Fatalf("Keycloak profile: %v %+v %v", typed, id, err)
	}

	// The Entra profile: the key is tenant and object id, groups are ids, app roles are values.
	tenant := "11111111-2222-4333-8444-555555555555"
	entra := settings
	entra.Profile, entra.Tenant = auth.ProfileEntra, tenant
	entraToken := func(extra map[string]any) map[string]any {
		m := base(map[string]any{"tid": tenant, "oid": "AAAAAAAA-0000-4000-8000-00000000000A", "preferred_username": "Fee@Example.org", "name": "Fee",
			"roles": []string{"Lighthouse.Admin"}, "groups": []string{"9F2C1C2E-0000-4000-8000-000000000001"}, "sid": "sess-1"})
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	p.Codes["e1"] = entraToken(nil)
	id, err = o.Exchange(context.Background(), entra, "http://localhost/cb", "e1", "n1", "verifier")
	if err != nil || id.Subject != tenant+"/aaaaaaaa-0000-4000-8000-00000000000a" || id.LegacySubject != "u1" || id.Email != "Fee@Example.org" || !id.EmailVerified || id.SID != "sess-1" || id.Overage ||
		len(id.Claims) != 2 || id.Claims[0] != (auth.Claim{Type: "group", ID: "9f2c1c2e-0000-4000-8000-000000000001"}) || id.Claims[1] != (auth.Claim{Type: "app-role", Name: "Lighthouse.Admin"}) {
		t.Fatalf("Entra profile: %+v %v", id, err)
	}
	p.Codes["e2"] = entraToken(map[string]any{"groups": nil, "_claim_names": map[string]any{"groups": "src1"},
		"_claim_sources": map[string]any{"src1": map[string]any{"endpoint": "https://graph.example/users/x/getMemberObjects"}}})
	if id, err = o.Exchange(context.Background(), entra, "http://localhost/cb", "e2", "n1", "verifier"); err != nil || !id.Overage {
		t.Fatalf("too many groups for the token must be reported: %+v %v", id, err)
	}
	for name, extra := range map[string]map[string]any{
		"other tenant":    {"tid": "99999999-2222-4333-8444-555555555555"},
		"no object id":    {"oid": ""},
		"other client":    {"azp": "someone-else"},
		"from the future": {"iat": now.Add(10 * time.Minute).Unix()},
	} {
		p.Codes["bad"] = entraToken(extra)
		if _, err := o.Exchange(context.Background(), entra, "http://localhost/cb", "bad", "n1", "verifier"); err == nil {
			t.Errorf("%s: token accepted", name)
		}
	}
	// A clock that runs behind by less than the tolerance still signs in; without tolerance it does not.
	p.Codes["late"] = entraToken(map[string]any{"exp": now.Add(-20 * time.Second).Unix()})
	if _, err := o.Exchange(context.Background(), entra, "http://localhost/cb", "late", "n1", "verifier"); err == nil {
		t.Error("expired token accepted without tolerance")
	}
	tolerant := entra
	tolerant.Tolerance = time.Minute
	p.Codes["late"] = entraToken(map[string]any{"exp": now.Add(-20 * time.Second).Unix()})
	if _, err := o.Exchange(context.Background(), tolerant, "http://localhost/cb", "late", "n1", "verifier"); err != nil {
		t.Errorf("token within the tolerance refused: %v", err)
	}
	if _, err = o.Exchange(context.Background(), settings, "http://localhost/cb", "entra", "other-nonce", "verifier"); err == nil {
		t.Fatal("token with a foreign nonce accepted")
	}
}
