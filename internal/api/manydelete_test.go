package api_test

import (
	"fmt"
	"strings"
	"testing"
)

// Many plugins of a site are deleted as one job, far more than fit on a page of the list.
// Only an absurd number is refused.
func TestManyPluginsAtOnce(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.themeUpdate = ""
	f.plugins, f.active = map[string]string{}, map[string]bool{}
	var files []string
	for i := 0; i < 40; i++ {
		slug := fmt.Sprintf("tool%02d", i)
		f.plugins[slug] = "1.0.0"
		files = append(files, slug+"/"+slug+".php")
	}
	id := h.addSite(f, "Alpha", 1, "stable")
	var res struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{id}, "files": files}, &res)
	done := h.waitJob(res.ID)
	f.mu.Lock()
	left := len(f.plugins)
	f.mu.Unlock()
	if done.OK != 40 || done.Failed != 0 || left != 0 {
		t.Fatalf("40 plugins at once: %+v, %d left", done, left)
	}
	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("x%d/x%d.php", i, i)
	}
	if status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{id}, "files": tooMany}, nil); status != 400 || !strings.Contains(message, "höchstens 500") {
		t.Fatalf("501 plugins at once: %d %s", status, message)
	}
}

// Theme folders keep the case and dots their makers gave them; such themes are activated and
// deleted like any other, but a name never leads out of the theme directory.
func TestThemeFoldersWithCapitalsAndDots(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.29.0", ""
	f.themes = map[string]string{"Studio": "7.11", "Studio-Child-Theme": "1.0", "my.theme_2": "2.0"}
	id := h.addSite(f, "Alpha", 1, "stable")
	job := func(body map[string]any) (int, string) {
		var res struct {
			ID int64 `json:"id"`
		}
		status, message := h.refusal("POST", "/api/jobs", body, &res)
		if status == 200 {
			if done := h.waitJob(res.ID); done.Failed != 0 {
				return 500, fmt.Sprintf("%+v", done)
			}
		}
		return status, message
	}
	if status, message := job(map[string]any{"action": "theme.delete", "site_ids": []string{id}, "theme": "Studio-Child-Theme"}); status != 200 {
		t.Fatalf("theme with capitals not deleted: %d %s", status, message)
	}
	if status, message := job(map[string]any{"action": "theme.delete", "site_ids": []string{id}, "themes": []string{"Studio", "my.theme_2"}}); status != 200 {
		t.Fatalf("several themes with capitals and dots not deleted: %d %s", status, message)
	}
	f.mu.Lock()
	left := len(f.themes)
	f.mu.Unlock()
	if left != 0 {
		t.Fatalf("themes left: %d", left)
	}
	for _, bad := range []string{"../base", "..", ".hidden", "a/b", `a\b`, "C:evil"} {
		if status, message := job(map[string]any{"action": "theme.delete", "site_ids": []string{id}, "theme": bad}); status != 400 || !strings.Contains(message, "kein Theme angegeben") {
			t.Fatalf("theme name %q: %d %s", bad, status, message)
		}
	}
	// Installing from WordPress.org still takes only names of the form used there.
	if status, _ := job(map[string]any{"action": "theme.install", "site_ids": []string{id}, "theme": "Studio"}); status != 400 {
		t.Fatalf("install of a name WordPress.org does not use accepted: %d", status)
	}
}
