// Package wporg is the adapter for the public plugin directory of WordPress.org.
// Lighthouse only reads from it; installations are always performed by the sites themselves.
package wporg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultAPI is the public plugin information endpoint.
const DefaultAPI = "https://api.wordpress.org/plugins/info/1.2/"

// Plugin is the subset of directory data shown in the store view.
type Plugin struct {
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	Version        string `json:"version"`
	Author         string `json:"author"`
	Summary        string `json:"summary"`
	Description    string `json:"description,omitempty"`
	Rating         int    `json:"rating"`
	NumRatings     int    `json:"num_ratings"`
	ActiveInstalls int    `json:"active_installs"`
	LastUpdated    string `json:"last_updated"`
	Requires       string `json:"requires"`
	Tested         string `json:"tested"`
	RequiresPHP    string `json:"requires_php"`
	Icon           string `json:"icon"`
	// Versions: the versions the directory still offers, newest first; only with the details of one plugin.
	Versions []string `json:"versions,omitempty"`
}

// SearchResult is one page of search results.
type SearchResult struct {
	Plugins []Plugin `json:"plugins"`
	Page    int      `json:"page"`
	Pages   int      `json:"pages"`
	Total   int      `json:"total"`
}

// Theme is what the theme directory says about a theme, as far as the choice of one needs it.
type Theme struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Author  string `json:"author"`
	// ActiveInstalls is the number the directory publishes, rounded down by the directory.
	ActiveInstalls int `json:"active_installs"`
}

type cacheEntry struct {
	at   time.Time
	data []byte
}

// Client talks to the directory and caches answers briefly to spare the public service.
type Client struct {
	API   string
	HTTP  *http.Client
	mu    sync.Mutex
	cache map[string]cacheEntry
}

// New creates a client for the given endpoint; an empty endpoint selects the public one.
func New(api string) *Client {
	if api == "" {
		api = DefaultAPI
	}
	return &Client{API: api, HTTP: &http.Client{Timeout: 20 * time.Second}, cache: map[string]cacheEntry{}}
}

const cacheTTL = 10 * time.Minute

func (c *Client) fetch(ctx context.Context, params url.Values) ([]byte, error) {
	return c.fetchFrom(ctx, c.API, params)
}

// themesAPI is the endpoint of the theme directory next to the one for plugins.
func (c *Client) themesAPI() string {
	return strings.Replace(c.API, "/plugins/", "/themes/", 1)
}

func (c *Client) fetchFrom(ctx context.Context, api string, params url.Values) ([]byte, error) {
	key := params.Encode()
	if api != c.API {
		key = "themes&" + key
	}
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.at) < cacheTTL {
		c.mu.Unlock()
		return e.data, nil
	}
	c.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Lighthouse")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("@sources.wporg_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(lang.Ref("sources.wporg_status", lang.Params{"status": resp.StatusCode}))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if len(c.cache) > 500 {
		c.cache = map[string]cacheEntry{}
	}
	c.cache[key] = cacheEntry{at: time.Now(), data: data}
	c.mu.Unlock()
	return data, nil
}

// ErrNotFound is returned when the directory does not know a plugin.
var ErrNotFound = errors.New("plugin not found")

type rawPlugin struct {
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Version          string          `json:"version"`
	Author           string          `json:"author"`
	ShortDescription string          `json:"short_description"`
	Rating           float64         `json:"rating"`
	NumRatings       float64         `json:"num_ratings"`
	ActiveInstalls   float64         `json:"active_installs"`
	LastUpdated      string          `json:"last_updated"`
	Requires         json.RawMessage `json:"requires"`
	Tested           json.RawMessage `json:"tested"`
	RequiresPHP      json.RawMessage `json:"requires_php"`
	Icons            json.RawMessage `json:"icons"`
	Sections         json.RawMessage `json:"sections"`
	Versions         json.RawMessage `json:"versions"`
	Error            string          `json:"error"`
}

var tagPattern = regexp.MustCompile(`<[^>]*>`)

// plain turns directory HTML into plain text; the interface never renders foreign HTML.
func plain(s string) string {
	s = regexp.MustCompile(`(?i)<\s*(br|/p|/li|/h[1-6])[^>]*>`).ReplaceAllString(s, "\n")
	s = html.UnescapeString(tagPattern.ReplaceAllString(s, ""))
	lines := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// str reads a field that the directory delivers as string or as false.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func (r rawPlugin) convert(withDescription bool) Plugin {
	p := Plugin{
		Slug: r.Slug, Name: plain(r.Name), Version: r.Version, Author: plain(r.Author), Summary: plain(r.ShortDescription),
		Rating: int(r.Rating), NumRatings: int(r.NumRatings), ActiveInstalls: int(r.ActiveInstalls),
		LastUpdated: r.LastUpdated, Requires: str(r.Requires), Tested: str(r.Tested), RequiresPHP: str(r.RequiresPHP),
	}
	icons := map[string]string{}
	if json.Unmarshal(r.Icons, &icons) == nil {
		for _, key := range []string{"svg", "2x", "1x", "default"} {
			// Only images from the directory's own asset hosts are passed on.
			if u, err := url.Parse(icons[key]); err == nil && u.Scheme == "https" && (u.Host == "ps.w.org" || u.Host == "s.w.org") {
				p.Icon = u.String()
				break
			}
		}
	}
	if withDescription {
		sections := map[string]string{}
		if json.Unmarshal(r.Sections, &sections) == nil {
			p.Description = plain(sections["description"])
			if len(p.Description) > 6000 {
				p.Description = p.Description[:6000] + " …"
			}
		}
	}
	return p
}

// Search returns one page of plugins matching the query; an empty query lists popular plugins.
func (c *Client) Search(ctx context.Context, query string, page int) (SearchResult, error) {
	var out SearchResult
	if page < 1 {
		page = 1
	}
	params := url.Values{"action": {"query_plugins"}, "request[per_page]": {"24"}, "request[page]": {fmt.Sprint(page)}}
	if query = strings.TrimSpace(query); query != "" {
		params.Set("request[search]", query)
	} else {
		params.Set("request[browse]", "popular")
	}
	data, err := c.fetch(ctx, params)
	if err != nil {
		return out, err
	}
	var raw struct {
		Info struct {
			Page    int `json:"page"`
			Pages   int `json:"pages"`
			Results int `json:"results"`
		} `json:"info"`
		Plugins json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return out, errors.New("@sources.wporg_unexpected")
	}
	var list []rawPlugin
	if json.Unmarshal(raw.Plugins, &list) != nil {
		// Older API variants deliver an object keyed by position.
		keyed := map[string]rawPlugin{}
		if json.Unmarshal(raw.Plugins, &keyed) == nil {
			for _, p := range keyed {
				list = append(list, p)
			}
		}
	}
	out.Page, out.Pages, out.Total = raw.Info.Page, raw.Info.Pages, raw.Info.Results
	out.Plugins = make([]Plugin, 0, len(list))
	for _, r := range list {
		if r.Slug != "" {
			out.Plugins = append(out.Plugins, r.convert(false))
		}
	}
	return out, nil
}

// SearchThemes looks for themes in the directory; without a query it lists the popular ones.
func (c *Client) SearchThemes(ctx context.Context, query string) ([]Theme, error) {
	params := url.Values{"action": {"query_themes"}, "request[per_page]": {"24"}, "request[fields][active_installs]": {"1"}}
	if query = strings.TrimSpace(query); query != "" {
		params.Set("request[search]", query)
	} else {
		params.Set("request[browse]", "popular")
	}
	data, err := c.fetchFrom(ctx, c.themesAPI(), params)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Themes []struct {
			Slug           string          `json:"slug"`
			Name           string          `json:"name"`
			Version        string          `json:"version"`
			Author         json.RawMessage `json:"author"`
			ActiveInstalls float64         `json:"active_installs"`
		} `json:"themes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("@sources.wporg_unexpected")
	}
	out := make([]Theme, 0, len(raw.Themes))
	for _, t := range raw.Themes {
		if !slugPattern.MatchString(t.Slug) {
			continue
		}
		// The author is a name or an object with the name to display.
		author := str(t.Author)
		var named struct {
			DisplayName string `json:"display_name"`
			Nicename    string `json:"user_nicename"`
		}
		if author == "" && json.Unmarshal(t.Author, &named) == nil {
			if author = named.DisplayName; author == "" {
				author = named.Nicename
			}
		}
		out = append(out, Theme{Slug: t.Slug, Name: plain(t.Name), Version: t.Version, Author: plain(author), ActiveInstalls: int(t.ActiveInstalls)})
	}
	return out, nil
}

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// Info returns the details of one plugin.
func (c *Client) Info(ctx context.Context, slug string) (Plugin, error) {
	if !slugPattern.MatchString(slug) {
		return Plugin{}, ErrNotFound
	}
	data, err := c.fetch(ctx, url.Values{"action": {"plugin_information"}, "request[slug]": {slug}, "request[fields][sections]": {"1"}, "request[fields][icons]": {"1"}, "request[fields][short_description]": {"1"}, "request[fields][versions]": {"1"}})
	if err != nil {
		return Plugin{}, err
	}
	var raw rawPlugin
	if err := json.Unmarshal(data, &raw); err != nil || raw.Slug == "" || raw.Error != "" {
		return Plugin{}, ErrNotFound
	}
	p := raw.convert(true)
	// The directory lists its versions as an object of version and address, or as an empty list.
	versions := map[string]string{}
	if json.Unmarshal(raw.Versions, &versions) == nil {
		for v := range versions {
			if versionPattern.MatchString(v) {
				p.Versions = append(p.Versions, v)
			}
		}
		sort.Slice(p.Versions, func(i, j int) bool { return repo.CompareVersions(p.Versions[i], p.Versions[j]) > 0 })
		if len(p.Versions) > 200 {
			p.Versions = p.Versions[:200]
		}
	}
	return p, nil
}

// versionPattern holds the versions with a number; "trunk" is none.
var versionPattern = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,39}$`)

// Status is what the directory says about the upkeep of a plugin.
type Status struct {
	LastUpdated time.Time
	Closed      bool
	ClosedDate  string
	Reason      string // key of the reason, for example "security-issue"
	ReasonText  string
}

// Status asks the directory whether a plugin is still available and when it was last
// updated. A plugin the directory does not know at all yields ErrNotFound.
func (c *Client) Status(ctx context.Context, slug string) (Status, error) {
	if !slugPattern.MatchString(slug) {
		return Status{}, ErrNotFound
	}
	params := url.Values{"action": {"plugin_information"}, "request[slug]": {slug}, "request[fields][sections]": {"0"}, "request[fields][icons]": {"0"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.API+"?"+params.Encode(), nil)
	if err != nil {
		return Status{}, err
	}
	req.Header.Set("User-Agent", "Lighthouse")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Status{}, errors.New("@sources.wporg_unreachable")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Status{}, err
	}
	var raw struct {
		Slug        string `json:"slug"`
		Error       string `json:"error"`
		Closed      bool   `json:"closed"`
		ClosedDate  string `json:"closed_date"`
		Reason      string `json:"reason"`
		ReasonText  string `json:"reason_text"`
		LastUpdated string `json:"last_updated"`
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return Status{}, errors.New(lang.Ref("sources.wporg_status", lang.Params{"status": resp.StatusCode}))
	}
	if json.Unmarshal(data, &raw) != nil {
		return Status{}, errors.New("@sources.wporg_unreadable")
	}
	if raw.Closed || raw.Error == "closed" {
		return Status{Closed: true, ClosedDate: raw.ClosedDate, Reason: raw.Reason, ReasonText: raw.ReasonText}, nil
	}
	if raw.Error != "" || raw.Slug == "" {
		return Status{}, ErrNotFound
	}
	st := Status{}
	// The directory writes dates like "2025-10-20 3:12pm GMT".
	if t, err := time.Parse("2006-01-02 3:04pm MST", raw.LastUpdated); err == nil {
		st.LastUpdated = t
	} else if len(raw.LastUpdated) >= 10 {
		if t, err := time.Parse("2006-01-02", raw.LastUpdated[:10]); err == nil {
			st.LastUpdated = t
		}
	}
	return st, nil
}
