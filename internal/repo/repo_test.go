package repo

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// BuildZip creates a plugin archive for tests.
func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(content))
	}
	zw.Close()
	return buf.Bytes()
}

const header = "<?php\n/**\n * Plugin Name: Example Tool\n * Description: Does things.\n * Version: 1.4.0\n * Author: Example Author\n * Requires at least: 6.0\n * Requires PHP: 8.1\n * Update URI: false\n */\n"

func TestInspectValidPlugin(t *testing.T) {
	data := buildZip(t, map[string]string{
		"example-tool/example-tool.php": header,
		"example-tool/includes/a.php":   "<?php // helper",
		"example-tool/readme.txt":       "=== Example ===\n\n== Changelog ==\n\n= 1.4.0 =\n* Added things\n* Fixed stuff\n\n= 1.3.0 =\n* Old\n\n== Upgrade Notice ==\nnone\n",
	})
	info, err := Inspect(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.Slug != "example-tool" || info.Name != "Example Tool" || info.Version != "1.4.0" || info.MainFile != "example-tool/example-tool.php" {
		t.Fatalf("wrong info: %+v", info)
	}
	if info.RequiresPHP != "8.1" || info.RequiresWP != "6.0" || info.Author != "Example Author" || info.UpdateURI != "false" {
		t.Fatalf("wrong header fields: %+v", info)
	}
	if !strings.Contains(info.Changelog, "Added things") || strings.Contains(info.Changelog, "Old") {
		t.Fatalf("wrong changelog: %q", info.Changelog)
	}
}

func TestInspectRejectsBadArchives(t *testing.T) {
	cases := map[string]map[string]string{
		"two top folders":   {"a/a.php": header, "b/b.php": header},
		"file at top level": {"plugin.php": header},
		"path traversal":    {"a/../../evil.php": header},
		"no plugin header":  {"a/a.php": "<?php echo 1;"},
		"no version":        {"a/a.php": "<?php\n/*\nPlugin Name: X\n*/"},
		"bad slug":          {"a b/a.php": header},
		"header in subdir":  {"a/inc/a.php": header},
	}
	for name, files := range cases {
		if _, err := Inspect(buildZip(t, files)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := Inspect([]byte("not a zip")); err == nil {
		t.Error("garbage: expected an error")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.10", "1.9", 1},
		{"2.0", "10.0", -1},
		{"1.0", "1.0.0", -1},
		{"1.0-rc1", "1.0", -1},
		{"1.0-beta2", "1.0-rc1", -1},
		{"1.0-alpha", "1.0-beta", -1},
		{"1.0.0-dev", "1.0.0-alpha", -1},
		{"1.0pl1", "1.0", 1},
		{"1.0rc1", "1.0rc2", -1},
		{"3.2.1", "3.2.1-rc.1", 1},
		{"0.9", "1.0", -1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q,%q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := CompareVersions(c.b, c.a); got != -c.want {
			t.Errorf("CompareVersions(%q,%q) = %d, want %d", c.b, c.a, got, -c.want)
		}
	}
}
