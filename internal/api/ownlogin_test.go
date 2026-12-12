package api_test

import "testing"

// A connector before 0.23 would sign in its technical user; Lighthouse does not ask it for a login.
func TestBackendLoginNeedsCurrentConnector(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	fake := newFakeSite(t)
	fake.connector = "0.22.0"
	id := h.addSite(fake, "Alt", 1, "stable")
	status, code := h.call("POST", "/api/sites/"+id+"/login", map[string]any{}, nil)
	if status != 400 || code != "INVALID" || len(fake.managed) != 0 {
		t.Fatalf("login with an old connector: %d %s", status, code)
	}
}
