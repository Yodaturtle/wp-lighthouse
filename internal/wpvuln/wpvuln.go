// Package wpvuln reads the known vulnerabilities of a WordPress plugin from the open
// WPVulnerability database. The database is asked per plugin, by its slug.
package wpvuln

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/repo"
)

// DefaultBase is the public address of the database.
const DefaultBase = "https://www.wpvulnerability.net"

// Client talks to the database.
type Client struct {
	Base string
	HTTP *http.Client
}

// New creates a client; an empty base means the public database.
func New(base string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// Vulnerability is one entry of a plugin: the versions it concerns and where it is described.
type Vulnerability struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// The affected range. An empty bound is open; MaxInclusive says whether the upper bound
	// itself is still affected ("<= 1.2.3") or already fixed ("< 1.2.4").
	Min          string `json:"min,omitempty"`
	MinInclusive bool   `json:"min_inclusive,omitempty"`
	Max          string `json:"max,omitempty"`
	MaxInclusive bool   `json:"max_inclusive,omitempty"`
	// Unfixed: no version without the issue has been published.
	Unfixed   bool     `json:"unfixed,omitempty"`
	CVEs      []string `json:"cves,omitempty"`
	URL       string   `json:"url,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	Severity  string   `json:"severity,omitempty"` // critical, high, medium, low or empty
	Score     string   `json:"score,omitempty"`
	Published int64    `json:"published,omitempty"`
}

// Plugin is what the database knows about a plugin.
type Plugin struct {
	Slug   string
	Known  bool
	Vulns  []Vulnerability
	Closed bool
}

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,199}$`)
	cvePattern  = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)
	langPrefix  = regexp.MustCompile(`^\[[a-z]{2}\]\s*`)
	spaces      = regexp.MustCompile(`\s+`)
)

// ValidSlug reports whether a slug can be asked for. Anything else never leaves the instance.
func ValidSlug(slug string) bool { return slugPattern.MatchString(slug) }

// flexible reads a value the database sends as a string, a number or null.
type flexible string

func (f *flexible) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flexible(v)
		return nil
	}
	*f = flexible(s)
	return nil
}

type rawScore struct {
	Score    flexible `json:"score"`
	Severity flexible `json:"severity"`
}

type rawPlugin struct {
	Error   flexible `json:"error"`
	Message flexible `json:"message"`
	Data    *struct {
		Name          flexible `json:"name"`
		Closed        flexible `json:"closed"`
		Vulnerability []struct {
			UUID     string   `json:"uuid"`
			Name     flexible `json:"name"`
			Operator struct {
				MinVersion  flexible `json:"min_version"`
				MinOperator flexible `json:"min_operator"`
				MaxVersion  flexible `json:"max_version"`
				MaxOperator flexible `json:"max_operator"`
				Unfixed     flexible `json:"unfixed"`
			} `json:"operator"`
			Source []struct {
				ID          flexible `json:"id"`
				Name        flexible `json:"name"`
				Link        flexible `json:"link"`
				Description flexible `json:"description"`
				Date        flexible `json:"date"`
			} `json:"source"`
			// An object, or an empty list when nothing is known.
			Impact json.RawMessage `json:"impact"`
		} `json:"vulnerability"`
	} `json:"data"`
}

func clean(s string, limit int) string {
	s = spaces.ReplaceAllString(strings.TrimSpace(html.UnescapeString(html.UnescapeString(s))), " ")
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return s
}

func severityWord(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "c", "critical":
		return "critical"
	case "h", "high":
		return "high"
	case "m", "medium":
		return "medium"
	case "l", "low":
		return "low"
	}
	return ""
}

// rating picks score and severity from the newest scoring the entry carries.
func rating(raw json.RawMessage) (severity, score string) {
	var blocks map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return "", ""
	}
	for _, key := range []string{"cvss4", "cvss3", "cvss", "cvss2"} {
		var b rawScore
		if json.Unmarshal(blocks[key], &b) != nil {
			continue
		}
		if sev := severityWord(string(b.Severity)); sev != "" {
			return sev, strings.TrimSpace(string(b.Score))
		}
	}
	return "", ""
}

// Parse reads an answer of the database.
func Parse(slug string, body []byte) (Plugin, error) {
	var raw rawPlugin
	if err := json.Unmarshal(body, &raw); err != nil {
		return Plugin{}, errors.New("@sources.vulndb_unreadable")
	}
	if e := string(raw.Error); e != "" && e != "0" {
		return Plugin{}, errors.New(lang.Ref("sources.vulndb_says", lang.Params{"message": clean(string(raw.Message), 120)}))
	}
	out := Plugin{Slug: slug}
	if raw.Data == nil || raw.Data.Name == "" && raw.Data.Vulnerability == nil {
		return out, nil
	}
	out.Known = true
	out.Closed = raw.Data.Closed == "1"
	for _, v := range raw.Data.Vulnerability {
		if v.UUID == "" {
			continue
		}
		// The database's own name carries the slug in brackets; a person does not need it.
		item := Vulnerability{
			ID: v.UUID, Title: clean(strings.Replace(html.UnescapeString(string(v.Name)), " ["+slug+"]", "", 1), 200),
			Min: strings.TrimSpace(string(v.Operator.MinVersion)), MinInclusive: v.Operator.MinOperator != "gt",
			Max: strings.TrimSpace(string(v.Operator.MaxVersion)), MaxInclusive: v.Operator.MaxOperator == "le",
			Unfixed: v.Operator.Unfixed == "1",
		}
		// The plain CVE record describes the issue in neutral words and is the reference people
		// search for; the specialised databases give the better title and the page worth reading.
		titled, detailed := false, false
		for _, s := range v.Source {
			id, link, name, text := strings.TrimSpace(string(s.ID)), strings.TrimSpace(string(s.Link)), clean(string(s.Name), 200), clean(langPrefix.ReplaceAllString(strings.TrimSpace(string(s.Description)), ""), 600)
			isCVE := cvePattern.MatchString(id)
			if isCVE {
				item.CVEs = append(item.CVEs, id)
			} else if name != "" && !titled {
				item.Title, titled = name, true
			}
			if strings.HasPrefix(link, "https://") {
				if !isCVE && !detailed {
					item.URL, detailed = link, true
				} else if item.URL == "" {
					item.URL = link
				}
			}
			if text != "" && (item.Summary == "" || isCVE) {
				item.Summary = text
			}
			if t, err := time.Parse("2006-01-02", strings.TrimSpace(string(s.Date))); err == nil && (item.Published == 0 || t.Unix() < item.Published) {
				item.Published = t.Unix()
			}
		}
		sort.Strings(item.CVEs)
		item.Severity, item.Score = rating(v.Impact)
		if item.Max == "" && item.Min == "" && !item.Unfixed {
			continue // without a range nothing can be compared
		}
		out.Vulns = append(out.Vulns, item)
	}
	return out, nil
}

// Plugin asks the database about one plugin.
func (c *Client) Plugin(ctx context.Context, slug string) (Plugin, error) {
	if !ValidSlug(slug) {
		return Plugin{Slug: slug}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/plugin/"+slug+"/", nil)
	if err != nil {
		return Plugin{}, err
	}
	req.Header.Set("User-Agent", "Lighthouse")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Plugin{}, errors.New("@sources.vulndb_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Plugin{}, errors.New(lang.Ref("sources.vulndb_status", lang.Params{"status": resp.StatusCode}))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Plugin{}, errors.New("@sources.vulndb_incomplete")
	}
	return Parse(slug, body)
}

// Affects reports whether an installed version lies in the affected range.
func (v Vulnerability) Affects(version string) bool {
	version = strings.TrimSpace(version)
	if version == "" {
		return false
	}
	if v.Min != "" {
		if c := repo.CompareVersions(version, v.Min); c < 0 || c == 0 && !v.MinInclusive {
			return false
		}
	}
	if v.Max != "" {
		if c := repo.CompareVersions(version, v.Max); c > 0 || c == 0 && !v.MaxInclusive {
			return false
		}
	}
	return v.Max != "" || v.Min != "" || v.Unfixed
}

// FixedIn is the first version without the issue, if the database names one.
func (v Vulnerability) FixedIn() string {
	if v.Unfixed || v.MaxInclusive {
		return ""
	}
	return v.Max
}
