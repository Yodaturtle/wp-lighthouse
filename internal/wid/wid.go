// Package wid reads the security advisories of the warning and information service (WID)
// of CERT-Bund: the list of recent advisories and, per advisory, the machine-readable
// CSAF document with the affected products and the versions that fix them.
package wid

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/repo"
)

// DefaultBase is the public address of the service.
const DefaultBase = "https://wid.cert-bund.de"

// ErrNoDetail means the service lists an advisory but publishes no machine-readable details for it.
var ErrNoDetail = errors.New("@sources.wid_no_detail")

var errMissing = errors.New("not present")

// Client talks to the service.
type Client struct {
	Base string
	HTTP *http.Client

	mu      sync.Mutex
	index   map[string]string // file name of the details -> path below the directory
	indexAt time.Time
}

// New creates a client; an empty base means the public service.
func New(base string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 40 * time.Second}}
}

// ListItem is one entry of the list of advisories.
type ListItem struct {
	Name      string // for example WID-SEC-2026-4684
	Title     string
	Severity  string // kritisch, hoch, mittel, niedrig
	Status    string // NEU or UPDATE
	Published time.Time
	Products  []string // empty when the entry comes from the RSS feed
}

func (c *Client) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Lighthouse")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("@sources.wid_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errMissing
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(lang.Ref("sources.wid_status", lang.Params{"status": resp.StatusCode}))
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// List returns one page of the list, newest first. It also reports whether older pages exist.
func (c *Client) List(ctx context.Context, page, size int) ([]ListItem, bool, error) {
	raw, err := c.get(ctx, fmt.Sprintf("/content/public/securityAdvisory?size=%d&page=%d&sort=published,desc", size, page), 8<<20)
	if err != nil {
		return nil, false, err
	}
	var doc struct {
		Content []struct {
			Name           string   `json:"name"`
			Title          string   `json:"title"`
			Classification string   `json:"classification"`
			Status         string   `json:"status"`
			Published      string   `json:"published"`
			ProductNames   []string `json:"productNames"`
		} `json:"content"`
		Page struct {
			Number     int `json:"number"`
			TotalPages int `json:"totalPages"`
		} `json:"page"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, errors.New("@sources.wid_list_unreadable")
	}
	out := make([]ListItem, 0, len(doc.Content))
	for _, it := range doc.Content {
		if !namePattern.MatchString(it.Name) {
			continue
		}
		t, _ := time.Parse(time.RFC3339, it.Published)
		out = append(out, ListItem{Name: it.Name, Title: it.Title, Severity: strings.ToLower(it.Classification), Status: it.Status, Published: t, Products: it.ProductNames})
	}
	return out, doc.Page.Number+1 < doc.Page.TotalPages, nil
}

var (
	namePattern  = regexp.MustCompile(`^WID-SEC-(\d{4})-(\d{1,6})$`)
	feedTitle    = regexp.MustCompile(`^\[(\w+)\]\s*\[(\w+)\]\s*(.*)$`)
	feedName     = regexp.MustCompile(`name=(WID-SEC-\d{4}-\d{1,6})`)
	versionStart = regexp.MustCompile(`^\d+(\.\d+)*`)
)

// Feed returns the newest advisories from the RSS feed. It is the fallback when the list
// is not available: the entries carry no product names, only the title.
func (c *Client) Feed(ctx context.Context) ([]ListItem, error) {
	raw, err := c.get(ctx, "/content/public/securityAdvisory/rss", 8<<20)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Items []struct {
			Title   string `xml:"title"`
			Link    string `xml:"link"`
			PubDate string `xml:"pubDate"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("@sources.wid_feed_unreadable")
	}
	var out []ListItem
	for _, it := range doc.Items {
		name := feedName.FindStringSubmatch(it.Link)
		if name == nil {
			continue
		}
		item := ListItem{Name: name[1], Title: strings.TrimSpace(it.Title)}
		if m := feedTitle.FindStringSubmatch(item.Title); m != nil {
			item.Status, item.Severity, item.Title = strings.ToUpper(m[1]), strings.ToLower(m[2]), m[3]
		}
		item.Published, _ = time.Parse(time.RFC1123, it.PubDate)
		out = append(out, item)
	}
	return out, nil
}

// Product is a product an advisory names, with the versions that fix the issue. An
// advisory lists one fixing version per maintained release branch.
type Product struct {
	Vendor string   `json:"vendor"`
	Name   string   `json:"name"`
	Fixed  []string `json:"fixed"`
	// IDs are the vendor and product parts of the CPE names in the advisory, written like
	// a plugin slug ("vendor-product-name").
	IDs []string `json:"ids,omitempty"`
}

// Advisory is the content of one advisory.
type Advisory struct {
	Name     string    `json:"name"`
	Title    string    `json:"title"`
	Severity string    `json:"severity"`
	Summary  string    `json:"summary"`
	URL      string    `json:"url"`
	Released time.Time `json:"released"`
	Updated  time.Time `json:"updated"`
	CVEs     []string  `json:"cves"`
	Products []Product `json:"products"`
}

// Advisory loads the CSAF document of an advisory.
func (c *Client) Advisory(ctx context.Context, name string) (Advisory, error) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return Advisory{}, errors.New("@sources.wid_bad_name")
	}
	// The details are filed under the year of the first release. That is the year of the
	// identifier for nearly all advisories; for the others the directory of the service knows the place.
	file := fmt.Sprintf("wid-sec-w-%s-%s.json", m[1], m[2])
	raw, err := c.get(ctx, csafRoot+m[1]+"/"+file, 16<<20)
	if errors.Is(err, errMissing) {
		path, lookupErr := c.locate(ctx, file)
		if lookupErr != nil {
			return Advisory{}, lookupErr
		}
		raw, err = c.get(ctx, csafRoot+path, 16<<20)
	}
	if errors.Is(err, errMissing) {
		return Advisory{}, ErrNoDetail
	}
	if err != nil {
		return Advisory{}, err
	}
	adv, err := ParseAdvisory(raw)
	if err != nil {
		return adv, err
	}
	adv.Name = name
	if adv.URL == "" {
		adv.URL = c.Base + "/portal/wid/securityadvisory?name=" + name
	}
	return adv, nil
}

const csafRoot = "/.well-known/csaf/white/"

// locate finds the details of an advisory in the directory of the service. The directory is
// kept for an hour, so a run with several such advisories reads it once.
func (c *Client) locate(ctx context.Context, file string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.index == nil || time.Since(c.indexAt) > time.Hour {
		raw, err := c.get(ctx, csafRoot+"index.txt", 16<<20)
		if errors.Is(err, errMissing) {
			return "", ErrNoDetail
		}
		if err != nil {
			return "", err
		}
		index := map[string]string{}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if i := strings.LastIndexByte(line, '/'); i > 0 && indexLine.MatchString(line) {
				index[line[i+1:]] = line
			}
		}
		c.index, c.indexAt = index, time.Now()
	}
	path, ok := c.index[file]
	if !ok {
		return "", ErrNoDetail
	}
	return path, nil
}

var indexLine = regexp.MustCompile(`^[0-9]{4}/wid-sec-w-[0-9]{4}-[0-9]{1,6}\.json$`)

type csafBranch struct {
	Category string       `json:"category"`
	Name     string       `json:"name"`
	Branches []csafBranch `json:"branches"`
	Product  *struct {
		Helper struct {
			CPE string `json:"cpe"`
		} `json:"product_identification_helper"`
	} `json:"product"`
}

// ParseAdvisory reads a CSAF document.
func ParseAdvisory(raw []byte) (Advisory, error) {
	var doc struct {
		Document struct {
			Title             string `json:"title"`
			AggregateSeverity struct {
				Text string `json:"text"`
			} `json:"aggregate_severity"`
			Notes []struct {
				Category string `json:"category"`
				Text     string `json:"text"`
			} `json:"notes"`
			References []struct {
				Category string `json:"category"`
				Summary  string `json:"summary"`
				URL      string `json:"url"`
			} `json:"references"`
			Tracking struct {
				ID      string `json:"id"`
				Initial string `json:"initial_release_date"`
				Current string `json:"current_release_date"`
			} `json:"tracking"`
		} `json:"document"`
		ProductTree struct {
			Branches []csafBranch `json:"branches"`
		} `json:"product_tree"`
		Vulnerabilities []struct {
			CVE string `json:"cve"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Document.Title == "" {
		return Advisory{}, errors.New("@sources.wid_unreadable")
	}
	adv := Advisory{Title: doc.Document.Title, Severity: strings.ToLower(doc.Document.AggregateSeverity.Text), Name: strings.Replace(doc.Document.Tracking.ID, "WID-SEC-W-", "WID-SEC-", 1)}
	adv.Released, _ = time.Parse(time.RFC3339, doc.Document.Tracking.Initial)
	adv.Updated, _ = time.Parse(time.RFC3339, doc.Document.Tracking.Current)
	for _, n := range doc.Document.Notes {
		if n.Category == "summary" {
			adv.Summary = strings.TrimSpace(n.Text)
		}
	}
	for _, r := range doc.Document.References {
		if r.Category == "self" && strings.Contains(r.URL, "/portal/") && strings.HasPrefix(r.URL, "https://") {
			adv.URL = r.URL
		}
	}
	for _, v := range doc.Vulnerabilities {
		if v.CVE != "" && len(adv.CVEs) < 100 {
			adv.CVEs = append(adv.CVEs, v.CVE)
		}
	}
	for _, vendor := range doc.ProductTree.Branches {
		if vendor.Category != "vendor" {
			continue
		}
		for _, product := range vendor.Branches {
			if product.Category != "product_name" {
				continue
			}
			p := Product{Vendor: vendor.Name, Name: product.Name, Fixed: []string{}}
			ids := map[string]bool{}
			for _, v := range product.Branches {
				// "cpe:/a:vendor:product:version": vendor and product often equal the slug of a plugin.
				if v.Product != nil {
					if parts := strings.Split(v.Product.Helper.CPE, ":"); len(parts) >= 4 && parts[0] == "cpe" {
						for _, id := range parts[2:4] {
							if id = strings.ReplaceAll(strings.ToLower(id), "_", "-"); id != "" && !ids[id] {
								ids[id] = true
								p.IDs = append(p.IDs, id)
							}
						}
					}
				}
				// "<8.3.37" names the first version without the issue in that branch.
				if v.Category == "product_version_range" && strings.HasPrefix(v.Name, "<") && !strings.HasPrefix(v.Name, "<=") {
					if f := versionStart.FindString(strings.TrimSpace(v.Name[1:])); f != "" {
						p.Fixed = append(p.Fixed, f)
					}
				}
			}
			sort.Slice(p.Fixed, func(i, j int) bool { return repo.CompareVersions(p.Fixed[i], p.Fixed[j]) < 0 })
			adv.Products = append(adv.Products, p)
		}
	}
	return adv, nil
}

// Verdicts of Judge.
const (
	Affected = "affected"
	Covered  = "covered"
)

// BranchOf is the release branch of a version: "8.3" for "8.3.37".
func BranchOf(version string) string { return branchOf(version) }

func branchOf(version string) string {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return version
	}
	return parts[0] + "." + parts[1]
}

// Judge compares an installed version with the fixing versions of an advisory. It returns
// Affected or Covered and the version that fixes the issue for this installation, or an
// empty verdict when nothing can be said.
//
// An advisory names one fixing version per release branch ("<7.1.5", "<7.0.9", …). An
// installation is compared with the fix of its own branch. Without one it is covered when
// it is newer than every fix, and affected otherwise: its branch got no fix.
func Judge(version string, fixed []string) (verdict, fixedIn string) {
	version = versionStart.FindString(strings.TrimSpace(version))
	if version == "" || len(fixed) == 0 {
		return "", ""
	}
	if len(fixed) > 1 {
		for _, f := range fixed {
			if branchOf(f) == branchOf(version) {
				if repo.CompareVersions(version, f) < 0 {
					return Affected, f
				}
				return Covered, f
			}
		}
	}
	for _, f := range fixed { // ascending
		if repo.CompareVersions(version, f) < 0 {
			return Affected, f
		}
	}
	return Covered, fixed[len(fixed)-1]
}

// MatchKeyword reports whether a product name or title contains the keyword as a word of
// its own: "PHP" matches "Open Source PHP" but neither "PhpStorm" nor "phpMyAdmin".
func MatchKeyword(text, keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return false
	}
	re, err := regexp.Compile(`(?i)(^|[^\pL\pN])` + regexp.QuoteMeta(keyword) + `($|[^\pL\pN])`)
	return err == nil && re.MatchString(text)
}

// Words splits a name into lower-case words for the comparison of product and plugin names.
func Words(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 127)
	})
}

// SameProduct reports whether a product named in an advisory is an installed plugin. Names
// are a weak link, so the rule is strict: the slug of the plugin equals an identifier of the
// product, the names are equal, or the plugin name starts with the product name and goes on
// with a tagline ("Shop Tool and Templates"). A plugin whose name merely
// contains the product name is a different product ("Shop Tool Payments" for "Shop Tool").
func SameProduct(p Product, pluginSlug, pluginName string) bool {
	for _, id := range p.IDs {
		if id != "" && id == strings.ToLower(pluginSlug) {
			return true
		}
	}
	a, b := Words(p.Name), Words(pluginName)
	if len(a) == 0 || len(b) < len(a) || len(strings.Join(a, "")) < 4 {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	if len(a) == len(b) {
		return true
	}
	if len(a) == 1 && len(a[0]) < 8 {
		return false
	}
	switch b[len(a)] {
	case "and", "und", "by", "von", "for", "für":
		return true
	}
	// A tagline set off by punctuation: "Name – Tagline", "Name: Tagline", "Name (Tagline)".
	rest := strings.TrimSpace(pluginName)
	for _, w := range a {
		i := strings.Index(strings.ToLower(rest), w)
		if i < 0 {
			return false
		}
		rest = rest[i+len(w):]
	}
	rest = strings.TrimSpace(rest)
	for _, sep := range []string{"–", "—", "-", ":", "|", "(", "&"} {
		if strings.HasPrefix(rest, sep) {
			return true
		}
	}
	return false
}
