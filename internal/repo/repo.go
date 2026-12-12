// Package repo inspects uploaded WordPress plugin and theme packages and compares versions.
package repo

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Limits protect against oversized or malicious archives.
const (
	MaxPackageSize   = 200 << 20 // compressed
	maxUnpackedSize  = 1 << 30
	maxArchiveFiles  = 30000
	maxHeaderRead    = 8192
	maxChangelogSize = 20000
)

var slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// versionPattern is what a version may look like: it becomes part of a file name and of the
// text the instance signs for the package.
var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,39}$`)

// ValidSlug reports whether s can be the folder name of a plugin.
func ValidSlug(s string) bool { return slugPattern.MatchString(s) }

// Info describes a plugin package.
type Info struct {
	Slug        string
	MainFile    string
	Name        string
	Version     string
	Description string
	Author      string
	RequiresWP  string
	RequiresPHP string
	UpdateURI   string
	Changelog   string
	// Kind is "plugin" or "theme". A theme names its parent in Template, if it has one.
	Kind     string
	Template string
	// Replaces lists the plugins this one takes the place of ("Lighthouse Replaces" in the header).
	Replaces []string
}

// Inspect validates a plugin ZIP and extracts its metadata.
// The archive must contain exactly one top level folder, which is the slug.
func Inspect(data []byte) (Info, error) {
	var info Info
	if len(data) > MaxPackageSize {
		return info, errors.New("@upload.too_big")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return info, errors.New("@upload.not_zip")
	}
	if len(zr.File) == 0 {
		return info, errors.New("@upload.empty")
	}
	if len(zr.File) > maxArchiveFiles {
		return info, errors.New("@upload.too_many_files")
	}
	var total uint64
	var candidates []*zip.File
	var readme, style *zip.File
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		if strings.HasPrefix(name, "/") || strings.Contains(name, "../") || strings.HasSuffix(name, "/..") || strings.ContainsRune(name, 0) {
			return info, errors.New("@upload.bad_paths")
		}
		if f.Mode()&0o170000 == 0o120000 { // symbolic link
			return info, errors.New("@upload.links")
		}
		parts := strings.SplitN(name, "/", 2)
		if len(parts) < 2 {
			if f.FileInfo().IsDir() {
				continue
			}
			return info, errors.New("@upload.one_folder")
		}
		if info.Slug == "" {
			info.Slug = parts[0]
		} else if info.Slug != parts[0] {
			return info, errors.New("@upload.one_folder")
		}
		total += f.UncompressedSize64
		if total > maxUnpackedSize {
			return info, errors.New("@upload.too_big_unpacked")
		}
		rest := parts[1]
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}
		lower := strings.ToLower(rest)
		if strings.HasSuffix(lower, ".php") {
			candidates = append(candidates, f)
		}
		if lower == "readme.txt" {
			readme = f
		}
		if lower == "style.css" {
			style = f
		}
	}
	if !slugPattern.MatchString(info.Slug) {
		return info, errors.New("@upload.bad_slug")
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })
	for _, f := range candidates {
		head, err := readHead(f, maxHeaderRead)
		if err != nil {
			continue
		}
		headers := parseHeaders(head)
		if headers["plugin name"] == "" {
			continue
		}
		info.MainFile = info.Slug + "/" + strings.SplitN(strings.ReplaceAll(f.Name, `\`, "/"), "/", 2)[1]
		info.Name = headers["plugin name"]
		info.Version = headers["version"]
		info.Description = headers["description"]
		info.Author = headers["author"]
		info.RequiresWP = headers["requires at least"]
		info.RequiresPHP = headers["requires php"]
		info.UpdateURI = headers["update uri"]
		info.Kind = "plugin"
		for _, r := range strings.Split(headers["lighthouse replaces"], ",") {
			if r = strings.TrimSpace(r); r != "" && slugPattern.MatchString(r) && r != info.Slug && len(info.Replaces) < 10 {
				info.Replaces = append(info.Replaces, r)
			}
		}
		break
	}
	// Without a plugin header the package may be a theme: style.css in the main folder names it.
	if info.MainFile == "" && style != nil {
		if head, err := readHead(style, maxHeaderRead); err == nil {
			if headers := parseHeaders(head); headers["theme name"] != "" {
				info.MainFile = info.Slug + "/style.css"
				info.Name = headers["theme name"]
				info.Version = headers["version"]
				info.Description = headers["description"]
				info.Author = headers["author"]
				info.RequiresWP = headers["requires at least"]
				info.RequiresPHP = headers["requires php"]
				info.UpdateURI = headers["update uri"]
				info.Template = headers["template"]
				info.Kind = "theme"
			}
		}
	}
	if info.MainFile == "" {
		return info, errors.New("@upload.no_header")
	}
	if info.Template != "" && !slugPattern.MatchString(info.Template) {
		return info, errors.New("@upload.bad_template")
	}
	if info.Version == "" {
		return info, errors.New("@upload.no_version")
	}
	if !versionPattern.MatchString(info.Version) {
		return info, errors.New("@upload.bad_version")
	}
	if readme != nil {
		if head, err := readHead(readme, 200000); err == nil {
			info.Changelog = changelogFor(string(head), info.Version)
		}
	}
	return info, nil
}

func readHead(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

var headerLine = regexp.MustCompile(`(?mi)^[ \t/*#@]*(plugin name|theme name|version|description|author|requires at least|requires php|update uri|template|lighthouse replaces)[ \t]*:(.*)$`)

func parseHeaders(head []byte) map[string]string {
	out := map[string]string{}
	text := strings.ReplaceAll(string(head), "\r", "\n")
	for _, m := range headerLine.FindAllStringSubmatch(text, -1) {
		key := strings.ToLower(m[1])
		if _, done := out[key]; done {
			continue
		}
		val := strings.TrimSpace(m[2])
		val = strings.TrimSpace(strings.TrimSuffix(val, "*/"))
		out[key] = val
	}
	return out
}

// changelogFor extracts the readme.txt changelog section of one version.
func changelogFor(readme, version string) string {
	text := strings.ReplaceAll(readme, "\r\n", "\n")
	idx := regexp.MustCompile(`(?mi)^==\s*changelog\s*==\s*$`).FindStringIndex(text)
	if idx == nil {
		return ""
	}
	section := text[idx[1]:]
	if next := regexp.MustCompile(`(?m)^==[^=].*==\s*$`).FindStringIndex(section); next != nil {
		section = section[:next[0]]
	}
	var out []string
	inside := false
	for _, line := range strings.Split(section, "\n") {
		if m := regexp.MustCompile(`^=\s*(.+?)\s*=\s*$`).FindStringSubmatch(line); m != nil {
			inside = strings.Contains(m[1], version)
			continue
		}
		if inside && strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimSpace(line))
		}
	}
	res := strings.Join(out, "\n")
	if len(res) > maxChangelogSize {
		res = res[:maxChangelogSize]
	}
	return res
}

// CompareVersions orders two version strings the way PHP's version_compare does.
// It returns -1, 0 or 1.
func CompareVersions(a, b string) int {
	pa, pb := canonical(a), canonical(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y string
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if c := comparePart(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func canonical(v string) []string {
	var b strings.Builder
	var prev rune
	for _, r := range strings.ToLower(strings.TrimSpace(v)) {
		switch {
		case r == '-' || r == '_' || r == '+':
			r = '.'
		case prev != 0 && prev != '.' && r != '.' && unicode.IsDigit(prev) != unicode.IsDigit(r):
			b.WriteRune('.')
		}
		b.WriteRune(r)
		prev = r
	}
	parts := []string{}
	for _, p := range strings.Split(b.String(), ".") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

// partOrder ranks the special version words; a plain number ranks as "#".
func partOrder(p string) int {
	if _, err := strconv.Atoi(p); err == nil {
		return -2
	}
	switch {
	case strings.HasPrefix(p, "dev"):
		return -6
	case p == "alpha" || p == "a":
		return -5
	case p == "beta" || p == "b":
		return -4
	case p == "rc" || p == "c":
		return -3
	case p == "pl" || p == "p":
		return 1
	}
	return -7
}

func comparePart(x, y string) int {
	nx, errX := strconv.Atoi(x)
	ny, errY := strconv.Atoi(y)
	switch {
	case errX == nil && errY == nil:
		return sign(nx - ny)
	case x == "" && errY == nil:
		return -1 // "1.0" < "1.0.0"
	case y == "" && errX == nil:
		return 1
	case x == "":
		return sign(-2 - partOrder(y)) // "1.0" > "1.0-rc1", "1.0" < "1.0pl1"
	case y == "":
		return sign(partOrder(x) + 2)
	}
	return sign(partOrder(x) - partOrder(y))
}

func sign(n int) int {
	if n < 0 {
		return -1
	}
	if n > 0 {
		return 1
	}
	return 0
}

// PackageFileName returns the storage file name of a package.
func PackageFileName(slug, version string) string {
	return fmt.Sprintf("%s-%s.zip", slug, version)
}
