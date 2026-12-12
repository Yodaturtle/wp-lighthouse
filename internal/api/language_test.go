package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/lang"
)

// The language of the instance is chosen at setup and in the settings; a person may choose
// another one for their account, and exports follow the person.
func TestLanguageOfInstanceAndAccount(t *testing.T) {
	h := newHarness(t)
	defer lang.SetDefault(lang.Base)

	var state struct {
		Language  string   `json:"language"`
		Languages []string `json:"languages"`
	}
	h.must("GET", "/api/state", nil, &state)
	if state.Language != "de" || strings.Join(state.Languages, ",") != "de,en" {
		t.Fatalf("state before setup: %+v", state)
	}
	if status, body := h.call("POST", "/api/setup", map[string]string{"app_name": "Test", "base_url": h.srv.URL, "username": "admin", "password": "a-long-test-password", "language": "xx"}, nil); status != http.StatusBadRequest || h.app.Initialized() {
		t.Fatalf("setup with an unknown language: %d %s", status, body)
	}
	h.must("POST", "/api/setup", map[string]string{"app_name": "Test", "base_url": h.srv.URL, "username": "admin", "password": "a-long-test-password", "language": "en"}, nil)
	h.must("GET", "/api/state", nil, &state)
	if state.Language != "en" || lang.Default().Code() != "en" {
		t.Fatalf("the instance does not use the language chosen at setup: %+v", state)
	}
	groups, err := h.app.Store.Groups()
	if err != nil || len(groups) != 1 || groups[0].Name != "Default" {
		t.Fatalf("the first site group is not named in the chosen language: %+v %v", groups, err)
	}

	var session struct {
		Language string `json:"language"`
		User     struct {
			Language string `json:"language"`
		} `json:"user"`
	}
	h.must("GET", "/api/session", nil, &session)
	if session.Language != "en" || session.User.Language != "" {
		t.Fatalf("session follows the instance: %+v", session)
	}
	h.must("PUT", "/api/account/language", map[string]string{"language": "de"}, nil)
	h.must("GET", "/api/session", nil, &session)
	if session.Language != "de" || session.User.Language != "de" {
		t.Fatalf("session after the own choice: %+v", session)
	}
	if status, _ := h.call("PUT", "/api/account/language", map[string]string{"language": "xx"}, nil); status != http.StatusBadRequest {
		t.Fatalf("an unknown language is accepted for the account: %d", status)
	}
	export := func() string {
		resp, err := h.client.Get(h.srv.URL + "/api/export/sites.csv")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
	if body := export(); !strings.Contains(body, "Seitengruppe") {
		t.Fatalf("the export does not follow the language of the person: %.200s", body)
	}
	h.must("PUT", "/api/account/language", map[string]string{"language": ""}, nil)
	if body := export(); !strings.Contains(body, "Site group") {
		t.Fatalf("the export does not follow the language of the instance: %.200s", body)
	}

	var settings struct {
		Language string `json:"language"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Language != "en" {
		t.Fatalf("settings: %+v", settings)
	}
	general := map[string]any{"app_name": "Test", "base_url": h.srv.URL, "stepup_required": false, "language": "xx"}
	if status, _ := h.call("PUT", "/api/settings/general", general, nil); status != http.StatusBadRequest {
		t.Fatalf("an unknown language is accepted for the instance: %d", status)
	}
	general["language"] = "de"
	h.must("PUT", "/api/settings/general", general, nil)
	h.must("GET", "/api/state", nil, &state)
	if state.Language != "de" || lang.Default().Code() != "de" {
		t.Fatalf("the instance does not use the language from the settings: %+v", state)
	}
}
