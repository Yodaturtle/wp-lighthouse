package api_test

import (
	"net/http"
	"testing"
)

// The settings tab names the plugins first and reads the settings of one plugin when it is opened.
func TestSettingsReadPerPlugin(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.ownFields = []any{map[string]any{"key": "settings_locked", "type": "bool", "value": false}}
	f.settingsForms = []map[string]any{{"slug": "demo", "title": "Demo", "hash": "hd", "fields": []any{map[string]any{"key": "a", "type": "text", "value": "x"}}}}
	f.caps = []string{"inventory", "updates", "settings"}
	id := h.addSite(f, "Alpha", 1, "stable")

	type list struct {
		Providers []struct {
			Slug    string `json:"slug"`
			Partial bool   `json:"partial"`
			Fields  []any  `json:"fields"`
		} `json:"providers"`
	}
	last := func() map[string]any {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.listArgs[len(f.listArgs)-1]
	}
	var index list
	h.must("GET", "/api/sites/"+id+"/settings?index=1", nil, &index)
	if len(index.Providers) != 2 || !index.Providers[0].Partial || len(index.Providers[1].Fields) != 0 || last()["index"] != true {
		t.Fatalf("index: %+v %v", index, last())
	}
	var one list
	h.must("GET", "/api/sites/"+id+"/settings?plugin=demo", nil, &one)
	if len(one.Providers) != 1 || one.Providers[0].Slug != "demo" || len(one.Providers[0].Fields) != 1 || last()["only"] != "demo" {
		t.Fatalf("one plugin: %+v %v", one, last())
	}
	var all list
	h.must("GET", "/api/sites/"+id+"/settings", nil, &all)
	if len(all.Providers) != 2 || len(all.Providers[0].Fields) != 1 || last()["only"] != nil || last()["index"] != nil {
		t.Fatalf("all: %+v %v", all, last())
	}
	if status, _ := h.call("GET", "/api/sites/"+id+"/settings?plugin=../x", nil, nil); status != http.StatusBadRequest {
		t.Fatalf("bad slug: %d", status)
	}
}
