package auth

import (
	"testing"
	"time"

	"lighthouse/internal/store"
)

func TestPasswordHashing(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "correct horse battery") {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword(hash, "wrong") || VerifyPassword("garbage", "x") || VerifyPassword("", "") {
		t.Fatal("wrong password accepted")
	}
	if ValidatePassword("short") == nil || ValidatePassword("long enough password") != nil {
		t.Fatal("password rule not applied")
	}
}

func TestComputeGrants(t *testing.T) {
	g1, g2 := int64(1), int64(2)
	mappings := []store.RoleMapping{
		{ClaimValue: "admins", Right: "sysadmin"},
		{ClaimValue: "crew-ops", Right: "update", GroupID: &g1},
		{ClaimValue: "crew-ops", Right: "login", GroupID: &g1},
		{ClaimValue: "crew-leads", Right: "manage", GroupID: &g1},
		{ClaimValue: "viewers", Right: "read"},
		{ClaimValue: "packagers", Right: "repository"},
	}

	none := ComputeGrants(Names("unrelated"), mappings)
	if none.Any() || none.Level(g1) != LevelNone || none.CanLogin(g1) || none.CanRepository() {
		t.Fatalf("account without mapping must have no rights: %+v", none)
	}

	ops := ComputeGrants(Names("crew-ops", "viewers"), mappings)
	if ops.Sysadmin || ops.Level(g1) != LevelUpdate || ops.Level(g2) != LevelRead || !ops.CanLogin(g1) || ops.CanLogin(g2) || ops.CanRepository() {
		t.Fatalf("wrong grants for ops: %+v", ops)
	}

	lead := ComputeGrants(Names("crew-ops", "crew-leads"), mappings)
	if lead.Level(g1) != LevelManage || lead.Level(g2) != LevelNone {
		t.Fatalf("highest level must win: %+v", lead)
	}

	admin := ComputeGrants(Names("admins"), mappings)
	if !admin.Sysadmin || admin.Level(g2) != LevelManage || !admin.CanLogin(g2) || !admin.CanRepository() {
		t.Fatalf("sysadmin must be allowed everything: %+v", admin)
	}
}

func TestCollectClaimValues(t *testing.T) {
	sources := []map[string]any{
		{"groups": []any{"/org/team-a", "/org/team-b"}},
		{
			"realm_access":    map[string]any{"roles": []any{"offline_access", "staff"}},
			"resource_access": map[string]any{"my.client": map[string]any{"roles": []any{"operator"}}, "other": map[string]any{"roles": []any{"nope"}}},
			"roles":           "single-role",
		},
	}
	got := CollectClaimValues(sources, DefaultClaimPaths, "my.client")
	want := map[string]bool{"/org/team-a": true, "/org/team-b": true, "offline_access": true, "staff": true, "operator": true, "single-role": true}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for _, v := range got {
		if !want[v] {
			t.Fatalf("unexpected value %q in %v", v, got)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(3, 50*time.Millisecond)
	for i := 0; i < 3; i++ {
		if !l.Allow("k") {
			t.Fatal("limit hit too early")
		}
	}
	if l.Allow("k") {
		t.Fatal("limit not enforced")
	}
	if !l.Allow("other") {
		t.Fatal("keys must be independent")
	}
	time.Sleep(70 * time.Millisecond)
	if !l.Allow("k") {
		t.Fatal("window did not expire")
	}
	l.Reset("k")
	if !l.Allow("k") {
		t.Fatal("reset failed")
	}
}
