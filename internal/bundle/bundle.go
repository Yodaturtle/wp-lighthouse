// Package bundle packs the plugins that belong to this build of Lighthouse, the connector and
// the restore plugin, as installable plugin archives.
package bundle

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"regexp"
	"sort"
	"time"

	"lighthouse/plugins"
)

var files = plugins.Files

// Slug is the plugin slug of the connector.
const Slug = "lighthouse-connector"

var versionPattern = regexp.MustCompile(`(?m)^\s*\*\s*Version:\s*([0-9][0-9A-Za-z.\-]*)\s*$`)

// RestoreSlug is the plugin slug of the restore plugin.
const RestoreSlug = "lighthouse-restore"

// Connector returns the shipped connector as a plugin archive together with its version.
// The archive is built the same way every time, so its checksum stays the same.
func Connector() ([]byte, string, bool) {
	return ConnectorWith(nil)
}

// Restore returns the shipped restore plugin as a plugin archive together with its version.
func Restore() ([]byte, string, bool) {
	return pack(RestoreSlug, nil)
}

// ConnectorWith is Connector with further files inside the plugin folder: name inside the
// folder => content.
func ConnectorWith(extra map[string][]byte) ([]byte, string, bool) {
	return pack(Slug, extra)
}

// pack builds the archive of a plugin from its folder.
func pack(slug string, extra map[string][]byte) ([]byte, string, bool) {
	main, err := files.ReadFile(slug + "/" + slug + ".php")
	if err != nil {
		return nil, "", false
	}
	m := versionPattern.FindSubmatch(main)
	if m == nil {
		return nil, "", false
	}
	var names []string
	fs.WalkDir(files, slug, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return nil
	})
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	stamp := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range names {
		data, err := files.ReadFile(name)
		if err != nil {
			return nil, "", false
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: stamp})
		if err != nil {
			return nil, "", false
		}
		w.Write(data)
	}
	extras := make([]string, 0, len(extra))
	for name := range extra {
		extras = append(extras, name)
	}
	sort.Strings(extras)
	for _, name := range extras {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: slug + "/" + name, Method: zip.Deflate, Modified: stamp})
		if err != nil {
			return nil, "", false
		}
		w.Write(extra[name])
	}
	if zw.Close() != nil {
		return nil, "", false
	}
	return buf.Bytes(), string(m[1]), true
}
