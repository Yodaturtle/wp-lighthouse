package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lighthouse/internal/lang"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
	"lighthouse/internal/wid"
)

// Security advisories of CERT-Bund: fetched regularly, kept for half a year and compared
// with the versions installed on the sites.

const (
	advisoryPrefix = "advisory:"
	// DefaultAdvisoryMonths is how far back advisories are read unless set otherwise.
	DefaultAdvisoryMonths = 6
	advisoryInterval      = 10 * time.Minute
	advisoryRewalk        = 7 * 24 * time.Hour
	advisoryPages         = 12 // pages of the list per run while the history is still being read
)

// AdvisorySettings is what an administrator can set about the advisories.
type AdvisorySettings struct {
	Enabled  bool   `json:"enabled"`
	Keywords string `json:"keywords"`
	Mail     bool   `json:"mail"`
	// Plugins: look the installed plugins up in the WPVulnerability database.
	Plugins bool `json:"plugins"`
	// Months: how far back advisories are read and kept (1 to 36).
	Months int `json:"months"`
}

// advisoryWindow is the age up to which advisories are read and kept.
func (a *App) advisoryWindow() time.Duration {
	return time.Duration(a.AdvisorySettings().Months) * 30 * 24 * time.Hour
}

// AdvisorySettings returns the stored settings.
func (a *App) AdvisorySettings() AdvisorySettings {
	return AdvisorySettings{
		Enabled:  a.Store.Setting("advisories_enabled", "1") == "1",
		Keywords: a.Store.Setting("advisories_keywords", "WordPress, PHP"),
		Mail:     a.Store.Setting("advisories_mail", "0") == "1",
		Plugins:  a.Store.Setting("advisories_plugins", "0") == "1",
		Months:   advisoryMonths(a.Store.Setting("advisories_months", "")),
	}
}

func advisoryMonths(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 36 {
		return DefaultAdvisoryMonths
	}
	return n
}

func splitKeywords(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		k = strings.TrimSpace(k)
		if k != "" && !seen[strings.ToLower(k)] {
			seen[strings.ToLower(k)] = true
			out = append(out, k)
		}
	}
	return out
}

// SaveAdvisorySettings stores the settings. Other keywords mean another selection of
// advisories, so the stored ones are dropped and the history is read again.
func (a *App) SaveAdvisorySettings(in AdvisorySettings) error {
	keywords := splitKeywords(in.Keywords)
	if len(keywords) > 20 {
		return Invalid("errors.keywords_too_many")
	}
	for _, k := range keywords {
		if len([]rune(k)) < 2 || len([]rune(k)) > 40 {
			return Invalid("errors.keyword_length")
		}
	}
	old := a.AdvisorySettings()
	if in.Months == 0 {
		in.Months = old.Months
	}
	if in.Months < 1 || in.Months > 36 {
		return Invalid("errors.advisory_months_range")
	}
	normal := strings.Join(keywords, ", ")
	a.Store.SetSetting("advisories_enabled", boolFlag(in.Enabled))
	a.Store.SetSetting("advisories_keywords", normal)
	a.Store.SetSetting("advisories_mail", boolFlag(in.Mail))
	a.Store.SetSetting("advisories_plugins", boolFlag(in.Plugins))
	a.Store.SetSetting("advisories_months", strconv.Itoa(in.Months))
	if old.Plugins && !in.Plugins {
		a.resetPluginVulns()
	}
	if normal != strings.Join(splitKeywords(old.Keywords), ", ") || in.Enabled != old.Enabled || in.Months != old.Months {
		a.resetAdvisories()
	}
	return nil
}

func boolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// resetAdvisories forgets the stored advisories; the next run reads the history again.
func (a *App) resetAdvisories() {
	a.Store.ClearAdvisories()
	for _, k := range []string{"advisories_newest", "advisories_page", "advisories_backfilled", "advisories_run_at", "advisories_walk_at", "advisories_error"} {
		a.Store.SetSetting(k, "")
	}
	a.advisories.invalidate()
	a.recomputeOwnSites(true)
}

// RecomputeOwnSites evaluates the own sites again after a setting changed, without mail:
// nothing happened on the sites.
func (a *App) RecomputeOwnSites() { a.recomputeOwnSites(true) }

func (a *App) recomputeOwnSites(quiet ...bool) {
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	for _, site := range sites {
		if site.RemoteID == 0 {
			a.RecomputeSecurity(site.ID, quiet...)
		}
	}
}

// AdvisoryState describes the fetching for the settings page.
type AdvisoryState struct {
	Count      int    `json:"count"`
	LastRun    int64  `json:"last_run"`
	Error      string `json:"error"`
	Backfilled bool   `json:"backfilled"`
	// Plugins is the state of the second source, the lookups per plugin.
	Plugins PluginVulnState `json:"plugins"`
}

// AdvisoryState returns the state of the fetching.
func (a *App) AdvisoryState() AdvisoryState {
	run, _ := strconv.ParseInt(a.Store.Setting("advisories_run_at", "0"), 10, 64)
	return AdvisoryState{Count: len(a.cachedAdvisories()), LastRun: run, Error: a.Store.Setting("advisories_error", ""), Backfilled: a.Store.Setting("advisories_backfilled", "") == "1", Plugins: a.PluginVulnState()}
}

// parsedAdvisory is a stored advisory with its products decoded.
type parsedAdvisory struct {
	store.Advisory
	products []wid.Product
	cves     []string
}

// releasedAt is the day the advisory first came out; the list of CERT-Bund only names the
// day of the latest revision, the document itself the first one.
func (p parsedAdvisory) releasedAt() int64 {
	if p.Released > 0 {
		return p.Released
	}
	return p.Published
}

// updatedAt is the day of the latest revision, when there was one at least a day after the first.
func (p parsedAdvisory) updatedAt() int64 {
	if p.Released > 0 && p.Published-p.Released >= 86400 {
		return p.Published
	}
	return 0
}

// ref is what a person looks an advisory up by: its CVE number, with the count of further
// ones, or the number of the advisory itself when it names none.
func (p parsedAdvisory) ref() string { return advisoryRef(p.cves, p.Name) }

func advisoryRef(cves []string, name string) string {
	switch len(cves) {
	case 0:
		return name
	case 1:
		return cves[0]
	}
	return fmt.Sprintf("%s +%d", cves[0], len(cves)-1)
}

type advisoryCache struct {
	mu     sync.Mutex
	loaded bool
	list   []parsedAdvisory
}

func (c *advisoryCache) invalidate() {
	c.mu.Lock()
	c.loaded, c.list = false, nil
	c.mu.Unlock()
}

// cachedAdvisories returns the stored advisories; they are read from the database once
// and again after a run changed them.
func (a *App) cachedAdvisories() []parsedAdvisory {
	c := &a.advisories
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return c.list
	}
	rows, err := a.Store.Advisories()
	if err != nil {
		return nil
	}
	list := make([]parsedAdvisory, 0, len(rows))
	for _, r := range rows {
		p := parsedAdvisory{Advisory: r}
		json.Unmarshal([]byte(r.Products), &p.products)
		json.Unmarshal([]byte(r.CVEs), &p.cves)
		list = append(list, p)
	}
	c.loaded, c.list = true, list
	return list
}

// AdvisoryMatch is an advisory that applies to a site, with the installed and the fixing version.
type AdvisoryMatch struct {
	Name      string `json:"name"`
	Title     string `json:"title"`
	Severity  string `json:"severity"`
	URL       string `json:"url"`
	Published int64  `json:"published"`
	Updated   int64  `json:"updated,omitempty"`
	Product   string `json:"product"`
	Version   string `json:"version"`
	FixedIn   string `json:"fixed_in"`
	// Ref is the CVE number the advisory is known by, see parsedAdvisory.ref.
	Ref string `json:"ref,omitempty"`
}

func advisorySeverity(s string) string {
	switch s {
	case "kritisch", "hoch":
		return SevHigh
	case "mittel":
		return SevMedium
	}
	return SevLow
}

// matchAdvisories compares the advisories with what is installed on a site. An advisory
// that hits becomes a finding; one that the installed version already fixes is returned as
// covered, as long as it is recent.
func matchAdvisories(site store.Site, rep Report, plugins []store.SitePlugin, advisories []parsedAdvisory, now time.Time, window time.Duration) (hits []Finding, covered []AdvisoryMatch) {
	recent := now.Add(-window).Unix()
	for _, adv := range advisories {
		var hit, safe *AdvisoryMatch
		remedy, remedyLabel, note, subject := "", "", "", ""
		for _, p := range adv.products {
			product, version, about := "", "", ""
			switch {
			case p.Vendor == "Open Source" && p.Name == "WordPress":
				product, version, about = "WordPress", rep.WPVersion, subjectWordPress
			case p.Vendor == "Open Source" && p.Name == "PHP":
				product, version, about = "PHP", rep.PHPVersion, subjectPHP
			default:
				for _, pl := range plugins {
					if wid.SameProduct(p, pl.Slug, pl.Name) {
						product, version, about = pl.Name, pl.Version, subjectPlugin+pl.File
						if pl.UpdateVersion != "" && SiteHasCap(site, protocol.CapUpdates) {
							remedy, remedyLabel = "job:update.all", "@checks.remedy_updates"
						}
						break
					}
				}
			}
			verdict, fixedIn := wid.Judge(version, p.Fixed)
			if verdict == "" {
				continue
			}
			// CERT-Bund names every PHP branch that gets a fix ("<8.4.22", "<8.5.7"). An older branch
			// that still receives security updates and is not named is not affected; one without
			// support is reported as such by the check of the PHP version.
			if verdict == wid.Affected && product == "PHP" && phpBranchUnnamed(version, p.Fixed, now) {
				verdict, fixedIn = wid.Covered, "@checks.not_affected"
			}
			m := &AdvisoryMatch{Name: adv.Name, Title: adv.Title, Severity: advisorySeverity(adv.Severity), URL: webLink(adv.URL), Published: adv.releasedAt(), Updated: adv.updatedAt(), Product: product, Version: version, FixedIn: fixedIn, Ref: adv.ref()}
			if verdict == wid.Affected && hit == nil {
				hit, subject = m, about
				switch product {
				case "WordPress":
					if site.CoreUpdate != "" && SiteHasCap(site, protocol.CapUpdates) {
						remedy, remedyLabel = "job:core.update", "@jobs.title_core"
					}
				case "PHP":
					note = "php"
				}
			} else if verdict == wid.Covered && safe == nil {
				safe = m
			}
		}
		switch {
		case hit != nil:
			hits = append(hits, Finding{
				Key: advisoryPrefix + adv.Name, Severity: hit.Severity, Title: adv.Title,
				Detail: lang.Ref("checks.advisory_detail", lang.Params{"product": hit.Product, "version": hit.Version, "fixed": hit.FixedIn, "name": adv.Name}),
				Why:    adv.Summary, Fix: advisoryFix(hit.Product, hit.FixedIn, note),
				URL: webLink(adv.URL), Remedy: remedy, RemedyLabel: remedyLabel, Source: SourceAdvisory, Ref: hit.Ref,
				Published: adv.releasedAt(), Updated: adv.updatedAt(),
				Subject: subject, SubjectName: hit.Product, SubjectVersion: hit.Version,
			})
		case safe != nil && max(adv.Released, adv.Published) >= recent && (adv.Released == 0 || adv.Released >= recent):
			covered = append(covered, *safe)
		}
	}
	return hits, covered
}

/* -------------------------------------------------------------------- fetching */

// advisoryRelevant reports whether an entry of the list concerns this instance: one of
// its products matches a keyword, or looks like a plugin installed on one of the sites.
func advisoryRelevant(item wid.ListItem, keywords []string, plugins [][2]string) bool {
	texts := item.Products
	if len(texts) == 0 {
		texts = []string{item.Title} // the RSS feed carries the title only
	}
	for _, text := range texts {
		for _, k := range keywords {
			if wid.MatchKeyword(text, k) {
				return true
			}
		}
		// The list writes vendor and product in one name; every tail of it is a candidate product.
		words := wid.Words(text)
		for i := 0; i < len(words) && i < 4; i++ {
			tail := strings.Join(words[i:], " ")
			for _, pl := range plugins {
				if wid.SameProduct(wid.Product{Name: tail, IDs: []string{strings.Join(words[i:], "-")}}, pl[0], pl[1]) {
					return true
				}
			}
		}
	}
	return false
}

// SyncAdvisories fetches new advisories. It reports whether the stored ones changed.
func (a *App) SyncAdvisories(ctx context.Context, now time.Time) bool {
	settings := a.AdvisorySettings()
	keywords := splitKeywords(settings.Keywords)
	plugins, _ := a.Store.PluginNames()
	cutoff := now.Add(-a.advisoryWindow())
	newest, _ := strconv.ParseInt(a.Store.Setting("advisories_newest", "0"), 10, 64)
	page, _ := strconv.Atoi(a.Store.Setting("advisories_page", "0"))
	backfilled := a.Store.Setting("advisories_backfilled", "") == "1"
	// Once a week the whole window is read again: plugins installed since then may match older advisories.
	if walk, _ := strconv.ParseInt(a.Store.Setting("advisories_walk_at", "0"), 10, 64); backfilled && now.Unix()-walk > int64(advisoryRewalk.Seconds()) {
		backfilled, page = false, 0
	}
	first := a.Store.Setting("advisories_walk_at", "") == ""

	var fresh []store.Advisory
	changed, problem := false, ""
	take := func(item wid.ListItem) {
		if !advisoryRelevant(item, keywords, plugins) {
			return
		}
		known := a.Store.AdvisoryPublished(item.Name)
		if known != 0 && known >= item.Published.Unix() {
			return
		}
		adv, err := a.WID.Advisory(ctx, item.Name)
		if errors.Is(err, wid.ErrNoDetail) {
			// Listed without details: kept with what the list says, so it shows up; nothing can be matched.
			adv, err = wid.Advisory{Name: item.Name, Title: item.Title, Severity: item.Severity, URL: a.WID.Base + "/portal/wid/securityadvisory?name=" + item.Name}, nil
			for _, name := range item.Products {
				adv.Products = append(adv.Products, wid.Product{Name: name})
			}
		}
		if err != nil {
			problem = lang.Pair(item.Name, err.Error())
			return
		}
		// Kept are the products this instance can do something with.
		var products []wid.Product
		for _, p := range adv.Products {
			relevant := len(p.Fixed) > 0 && len(products) < 40
			for _, k := range keywords {
				relevant = relevant || wid.MatchKeyword(p.Vendor+" "+p.Name, k)
			}
			if relevant {
				products = append(products, p)
			}
		}
		rawProducts, _ := json.Marshal(products)
		rawCVEs, _ := json.Marshal(adv.CVEs)
		row := store.Advisory{Name: item.Name, Title: adv.Title, Severity: adv.Severity, Status: item.Status, Published: item.Published.Unix(), Released: adv.Released.Unix(),
			Summary: truncateText(adv.Summary, 1200), URL: webLink(adv.URL), CVEs: string(rawCVEs), Products: string(rawProducts)}
		if row.Severity == "" {
			row.Severity = item.Severity
		}
		if adv.Released.IsZero() {
			row.Released = 0
		}
		if a.Store.SaveAdvisory(row) == nil {
			changed = true
			if known == 0 {
				fresh = append(fresh, row)
			}
		}
	}

	top := int64(0)
	walk := func(start, pages int, until int64) (next int, done bool, err error) {
		for p := start; p < start+pages; p++ {
			items, more, err := a.WID.List(ctx, p, 100)
			if err != nil {
				return p, false, err
			}
			for _, item := range items {
				t := item.Published.Unix()
				if p == 0 && t > top {
					top = t
				}
				if item.Published.Before(cutoff) || t <= until {
					return p, true, nil
				}
				take(item)
			}
			if !more {
				return p, true, nil
			}
		}
		return start + pages, false, nil
	}

	var err error
	if backfilled {
		// Catch up from the front until the newest advisory of the previous run.
		_, _, err = walk(0, advisoryPages, newest-3600)
		if err == nil && top > 0 {
			a.Store.SetSetting("advisories_newest", strconv.FormatInt(top, 10))
		}
	} else {
		var next int
		var done bool
		next, done, err = walk(page, advisoryPages, 0)
		if err == nil {
			if page == 0 && top > 0 && newest == 0 {
				a.Store.SetSetting("advisories_newest", strconv.FormatInt(top, 10))
			}
			a.Store.SetSetting("advisories_page", strconv.Itoa(next))
			if done {
				a.Store.SetSetting("advisories_backfilled", "1")
				a.Store.SetSetting("advisories_page", "0")
				a.Store.SetSetting("advisories_walk_at", strconv.FormatInt(now.Unix(), 10))
			}
		}
	}
	if err != nil {
		// The list is not a documented interface; the RSS feed is, and carries the newest entries.
		problem = err.Error()
		if items, ferr := a.WID.Feed(ctx); ferr == nil {
			problem = ""
			for _, item := range items {
				if !item.Published.Before(cutoff) {
					take(item)
				}
			}
		}
	}
	if a.Store.PurgeAdvisories(cutoff.Unix()) > 0 {
		changed = true
	}
	a.Store.SetSetting("advisories_run_at", strconv.FormatInt(now.Unix(), 10))
	a.Store.SetSetting("advisories_error", problem)
	if !changed {
		return false
	}
	a.advisories.invalidate()
	a.recomputeOwnSites(first)
	// While the history is read for the first time nothing is announced: that is not news.
	if settings.Mail && !first && len(fresh) > 0 {
		a.announceAdvisories(fresh)
	}
	return true
}

// announceAdvisories sends one e-mail about new advisories and says which sites they hit.
func (a *App) announceAdvisories(fresh []store.Advisory) {
	affected := map[string][]store.Site{}
	sites, _ := a.Store.Sites()
	states, _ := a.Store.AllSiteSecurity()
	for _, site := range sites {
		var findings []Finding
		json.Unmarshal([]byte(states[site.ID].Findings), &findings)
		for _, f := range findings {
			if name, ok := strings.CutPrefix(f.Key, advisoryPrefix); ok {
				affected[name] = append(affected[name], site)
			}
		}
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].Published > fresh[j].Published })
	// text lists the advisories with the sites a recipient may hear about; a recipient who hears
	// only about some sites gets only the advisories that hit one of them.
	text := func(keep Keep, scoped bool) (string, bool) {
		var b strings.Builder
		told := 0
		for _, adv := range fresh {
			var names []string
			for _, site := range affected[adv.Name] {
				if keep(site.ID, site.GroupID) {
					names = append(names, site.Name)
				}
			}
			if scoped && len(names) == 0 {
				continue
			}
			told++
			fmt.Fprintf(&b, "%s (%s, %s)\n%s\n", adv.Title, adv.Name, adv.Severity, adv.URL)
			if len(names) > 0 {
				b.WriteString(lang.T("mail_texts.advisory_affected", lang.Params{"sites": names}) + "\n")
			} else {
				b.WriteString(lang.T("mail_texts.advisory_none", nil) + "\n")
			}
			b.WriteString("\n")
		}
		return strings.TrimSpace(b.String()), told > 0
	}
	subject := lang.T("mail_texts.advisory_subject_one", lang.Params{"title": fresh[0].Title})
	if len(fresh) > 1 {
		subject = lang.T("mail_texts.advisory_subject_many", lang.Params{"count": len(fresh)})
	}
	body, _ := text(func(string, int64) bool { return true }, false)
	a.announce(Note{Event: EventAdvisory, Level: LevelWarn, Subject: subject, Body: body, Text: text})
}

// syncAdvisoriesDue runs the fetching when it is time: every ten minutes, and round
// after round while the history is still being read.
func (a *App) syncAdvisoriesDue(now time.Time) {
	if !a.AdvisorySettings().Enabled || !a.VulnsEnabled() {
		return
	}
	last, _ := strconv.ParseInt(a.Store.Setting("advisories_run_at", "0"), 10, 64)
	backfilled := a.Store.Setting("advisories_backfilled", "") == "1"
	if backfilled && now.Unix()-last < int64(advisoryInterval.Seconds()) {
		return
	}
	// After an error the next try waits, also during the first reading.
	if !backfilled && a.Store.Setting("advisories_error", "") != "" && now.Unix()-last < 300 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	a.SyncAdvisories(ctx, now)
}

// phpBranchUnnamed reports whether a PHP version lies in a branch older than every branch an
// advisory names, and that branch still receives security updates.
func phpBranchUnnamed(version string, fixed []string, now time.Time) bool {
	branch := wid.BranchOf(version)
	for _, f := range fixed {
		if wid.BranchOf(f) == branch || repo.CompareVersions(branch, wid.BranchOf(f)) > 0 {
			return false
		}
	}
	_, end, known := phpSupportEnd(version)
	return len(fixed) > 0 && known && end.After(now)
}

// advisoryFix says how to close an advisory; for PHP from a distribution the fix may be there already.
func advisoryFix(product, fixed, note string) string {
	key := "checks.advisory_fix"
	if note == "php" {
		key = "checks.advisory_fix_php"
	}
	return lang.Ref(key, lang.Params{"product": product, "fixed": fixed})
}
