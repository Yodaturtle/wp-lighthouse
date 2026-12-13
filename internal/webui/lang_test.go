package webui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Keys that are put together at runtime: the server names notices by key, and some texts
// are chosen by a value. Every key below these prefixes counts as used.
var dynamicPrefixes = []string{
	"notices.", "mail_errors.", "mail_check.",
	"mail_settings.status_", "mail_settings.mode_", "mail_settings.method_", "mail_settings.connect_",
	"mail_log.status_", "mail_log.trigger_",
	"privacy.term_", "privacy.c_", "signin_mappings.status_", "signin_orphans.reason_", "signin_provider.step_", "signin_provision.status_", "signin_test.action_", "plugin_history.ended_", "languages.",
	"storages.kind_", "storages.vendor_", "storages.f_", "gdpr.kind_", "gdpr.f_", "gdpr.s_", "activity.k_", "activity.f_", "activity.cs_", "activity.o_", "activity.s_", "activity.cat_", "activity.via_", "activity.delivery_", "activity.src_",
}

// Namespaces of the pack that hold texts of the server. Other namespaces share names with
// identifiers of the server (such as the action "login.failed") and are not looked at there.
var serverNamespaces = map[string]bool{
	"errors": true, "mail_errors": true, "mail_settings": true, "mail_check": true, "mail_texts": true, "notices": true,
	"jobs": true, "checks": true, "texts": true, "auditlog": true, "command": true, "upload": true,
	"remote_texts": true, "embed_check": true, "monitor": true,
	"signin_check": true, "signin_settings": true, "signin_test": true, "privacy": true,
}

// Literals in the Go code of the server that name a key of the pack: "namespace.key".
var goKey = regexp.MustCompile(`"(@?)([a-z][a-z0-9_]*)\.([a-z0-9_]+)"`)

// Any quoted key in the interface counts as used (keys chosen by a condition).
var quotedKey = regexp.MustCompile(`'([a-z0-9_]+\.[a-z0-9_]+)'`)

var keyUse = regexp.MustCompile(`\btr\(\s*'([a-z0-9_]+\.[a-z0-9_]+)'\s*[,)]`)

// flatten turns the nested language file into "namespace.key" entries.
func flatten(prefix string, in map[string]any, out map[string]string) {
	for k, v := range in {
		switch val := v.(type) {
		case map[string]any:
			flatten(prefix+k+".", val, out)
		case string:
			out[prefix+k] = val
		}
	}
}

// Every key used in the interface exists in the language pack, and the pack holds no key
// that nothing uses.
func TestLanguagePackMatchesCode(t *testing.T) {
	src := filepath.Join("..", "..", "web", "src")
	raw, err := os.ReadFile(filepath.Join("..", "lang", "de.json"))
	if err != nil {
		t.Fatal(err)
	}
	var nested map[string]any
	if err := json.Unmarshal(raw, &nested); err != nil {
		t.Fatalf("de.json: %v", err)
	}
	pack := map[string]string{}
	flatten("", nested, pack)
	namespaces := nested

	used := map[string][]string{}
	mentioned := map[string]bool{}
	err = filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(path, ".svelte") || strings.HasSuffix(path, ".js")) {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range keyUse.FindAllStringSubmatch(string(body), -1) {
			used[m[1]] = append(used[m[1]], filepath.Base(path))
		}
		for _, m := range quotedKey.FindAllStringSubmatch(string(body), -1) {
			mentioned[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The server renders and returns keys too; a literal in one of its namespaces must exist.
	goRoot := filepath.Join("..")
	err = filepath.WalkDir(goRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range goKey.FindAllStringSubmatch(string(body), -1) {
			key := m[2] + "." + m[3]
			if strings.HasSuffix(key, "_") {
				// The start of a key completed at run time.
				continue
			}
			// A reference ("@…") or a literal in a namespace of the server must exist; any other
			// literal that names an existing key counts as a use of it.
			_, known := namespaces[m[2]]
			if m[2] == "odata" {
				continue // a field name of Microsoft Graph, not a text
			}
			if m[1] == "@" || serverNamespaces[m[2]] || known && (pack[key] != "" || pack[key+"_one"] != "") {
				used[key] = append(used[key], filepath.Base(path))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var missing, orphaned []string
	for k, files := range used {
		_, ok := pack[k]
		_, plural := pack[k+"_one"]
		if !ok && !plural {
			missing = append(missing, k+" ("+files[0]+")")
		}
	}
	for k := range pack {
		base := strings.TrimSuffix(strings.TrimSuffix(k, "_one"), "_other")
		_, direct := used[k]
		_, viaBase := used[base]
		if direct || viaBase || mentioned[k] {
			continue
		}
		dynamic := false
		for _, p := range dynamicPrefixes {
			dynamic = dynamic || strings.HasPrefix(k, p)
		}
		if !dynamic {
			orphaned = append(orphaned, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(orphaned)
	if len(missing) > 0 {
		t.Errorf("%d keys used but missing in de.json:\n%s", len(missing), strings.Join(missing, "\n"))
	}
	if len(orphaned) > 0 {
		t.Errorf("%d keys in de.json that nothing uses:\n%s", len(orphaned), strings.Join(orphaned, "\n"))
	}
}
