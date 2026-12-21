package app

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/store"
)

var severityRank = map[string]int{SevHigh: 0, SevMedium: 1, SevLow: 2, SevAdvice: 3}

// SecurityView is the security state of a site as shown in the interface.
type SecurityView struct {
	// ProbeMode is how the site is checked from outside; ProbeFrom names the other instance
	// whose choice that is.
	ProbeMode   string          `json:"probe_mode,omitempty"`
	ProbeFrom   string          `json:"probe_from,omitempty"`
	Findings    json.RawMessage `json:"findings"`
	Passed      int             `json:"passed"`
	PassedList  json.RawMessage `json:"passed_list"`
	Covered     json.RawMessage `json:"covered"`
	ProbeAt     int64           `json:"probe_at"`
	ScanAt      int64           `json:"scan_at"`
	EvaluatedAt int64           `json:"evaluated_at"`
	// Gone lists the findings that are no longer reported, with the reason. An instance that
	// passes the view on to a coupled one leaves it out; the copy keeps its own history.
	Gone []store.GoneFinding `json:"gone,omitempty"`
}

// SiteSecurityView loads the security state of a site.
func (a *App) SiteSecurityView(siteID string) SecurityView {
	sec := a.Store.SiteSecurity(siteID)
	findings := json.RawMessage(sec.Findings)
	if !json.Valid(findings) {
		findings = json.RawMessage("[]")
	}
	list := func(v string) json.RawMessage {
		if v == "" || !json.Valid([]byte(v)) {
			return json.RawMessage("[]")
		}
		return json.RawMessage(v)
	}
	v := SecurityView{Findings: findings, Passed: sec.Passed, PassedList: list(sec.PassedList), Covered: list(sec.Covered), ProbeAt: sec.ProbeAt, ScanAt: sec.ScanAt, EvaluatedAt: sec.EvaluatedAt}
	if site, err := a.Store.Site(siteID); err == nil && site.RemoteID == 0 {
		v.ProbeMode, v.ProbeFrom = a.ProbeModeFrom(site)
	}
	v.Gone = a.GoneFindings(siteID)
	return v
}

// RecomputeSecurity evaluates a site of this instance again and stores the findings.
// New findings of the highest severity are logged and reported by e-mail.
//
// With quiet nobody is alerted, for example while the history of advisories is read for the first time.
func (a *App) RecomputeSecurity(siteID string, quiet ...bool) {
	// Findings are derived from what the store holds now; two recomputations run one after the other.
	mu := a.siteLock("findings", siteID)
	mu.Lock()
	defer mu.Unlock()
	site, err := a.Store.Site(siteID)
	if err != nil || site.RemoteID != 0 || site.Report == "" {
		return
	}
	var rep Report
	if json.Unmarshal([]byte(site.Report), &rep) != nil {
		return
	}
	state := a.Store.SiteSecurity(siteID)
	if !a.SecurityOn(site) {
		// Switched off: nothing is listed and nothing reported. The decisions stay, so the check
		// takes them up again when it is switched on.
		if state.Findings != "[]" || site.SecurityFindings != -1 {
			scanAt := int64(0)
			if rep.Scan != nil {
				scanAt = rep.Scan.At
			}
			a.Store.SaveFindings(siteID, "[]", "[]", "[]", -1, 0, scanAt)
			a.shareSecurity(site)
		}
		return
	}
	vulns := a.VulnsOn(site)
	in := secInput{site: site, rep: rep, now: a.Clock(), except: a.Store.ScanExceptionsFor(siteID), backupDays: a.BackupMaxAge(), advisoryWindow: a.advisoryWindow()}
	// What other instances of the site noted applies here too, unless this instance set it aside.
	ignores := a.Store.ForeignIgnores(siteID)
	for _, x := range foreignExceptions(rep, ignores) {
		if x.Ignored {
			continue
		}
		if in.except[x.Key] == nil {
			in.except[x.Key] = map[string]bool{}
		}
		in.except[x.Key][x.Path] = true
	}
	foreign := foreignDecisions(rep, ignores, in.now)
	in.plugins, _ = a.Store.SitePlugins(siteID)
	in.themes, _ = a.Store.SiteThemes(siteID)
	if state.Probe != "" {
		var p ProbeResult
		if json.Unmarshal([]byte(state.Probe), &p) == nil {
			in.probe = &p
		}
	}
	if all, err := a.Store.WPOrgStatuses(); err == nil && len(all) > 0 {
		in.wporg = all
	}
	findings, passed := evaluateSecurity(in)
	// Advisories that name the versions installed here: the ones that hit become findings,
	// the ones the installed versions already fix are kept for display.
	var hits []Finding
	var covered []AdvisoryMatch
	advisories := a.cachedAdvisories()
	if vulns {
		hits, covered = matchAdvisories(site, rep, in.plugins, advisories, in.now, in.advisoryWindow)
	}
	findings = append(findings, hits...)
	// The same for the vulnerabilities looked up per plugin; what an advisory reported is not listed twice.
	if vulns := a.cachedPluginVulns(); len(vulns) > 0 && a.VulnsOn(site) {
		reported := map[string]bool{}
		for _, h := range hits {
			for _, adv := range advisories {
				if advisoryPrefix+adv.Name == h.Key {
					for _, cve := range adv.cves {
						reported[cve] = true
					}
				}
			}
		}
		findings = append(findings, matchPluginVulns(site, in.plugins, vulns, reported)...)
	}
	for _, c := range manualChecks {
		findings = append(findings, Finding{Key: c.Key, Severity: c.Severity, Title: c.Title, Detail: "@checks.not_automatic", Why: c.Why, Fix: c.Fix, Manual: true})
	}

	before, _ := a.Store.FindingStates(siteID)
	keys := make([]string, 0, len(findings))
	for _, f := range findings {
		keys = append(keys, f.Key)
	}
	// Without the matching, the findings from vulnerability reports are not gone, only not looked
	// at: their decisions stay and they do not enter the history as dealt with.
	kept := keys
	if !vulns {
		kept = append([]string{}, keys...)
		for key := range before {
			if strings.HasPrefix(key, advisoryPrefix) {
				kept = append(kept, key)
			}
		}
	}
	if err := a.Store.SyncFindingStates(siteID, kept); err != nil {
		return
	}
	states, _ := a.Store.FindingStates(siteID)
	open := 0
	advisoryMail := a.AdvisorySettings().Mail
	var fresh, reopened []Finding
	for i := range findings {
		f := &findings[i]
		st := states[f.Key]
		f.Since = st.FirstSeen
		// A confirmation by hand does not hold forever: after a year the check is open again.
		if st.Decision == DecisionConfirmed && in.now.Sub(time.Unix(st.AcceptedAt, 0)) > ManualValidity {
			a.Store.DecideFinding(siteID, f.Key, "", "", "", "")
			f.Detail = lang.Ref("checks.confirmation_expired", lang.Params{"date": lang.Date(time.Unix(st.AcceptedAt, 0))})
			st = store.FindingState{Key: f.Key, FirstSeen: st.FirstSeen}
		}
		// A decision about files holds for the files it was made for. A new file opens the finding again.
		// Decisions from before 0.19 named no files; they are tied to the files of today.
		if st.Decision != "" && fileFindings[f.Key] && st.Basis == "" {
			a.Store.SetFindingBasis(siteID, f.Key, basisOf(f.Files))
		} else if st.Decision != "" && fileFindings[f.Key] && newFiles(st.Basis, f.Files) {
			a.Store.DecideFinding(siteID, f.Key, "", "", "", "")
			st = store.FindingState{Key: f.Key, FirstSeen: st.FirstSeen}
			reopened = append(reopened, *f)
		}
		if fc, ok := foreign[f.Key]; ok && st.Decision == "" && foreignApplies(fc, *f) {
			f.Accepted, f.Decision, f.AcceptedBy, f.AcceptedAt, f.Note, f.DecidedIn = true, fc.Decision, fc.By, fc.At, fc.Note, fc.Instance
		} else if st.Decision != "" {
			f.Accepted, f.Decision, f.AcceptedBy, f.AcceptedAt, f.Note = true, st.Decision, st.AcceptedBy, st.AcceptedAt, st.Note
		} else if f.Severity != SevAdvice {
			// Recommendations are listed, but they are no open findings.
			open++
		}
		if f.Remedy == "" {
			f.Remedy, f.RemedyLabel = remedyFor(site, f.Key)
		}
		if f.Key == "headers" {
			decorateHeaders(f, site, in.probe, rep)
		}
		// New advisories have their own e-mail when that is switched on; they are not reported twice.
		// A vulnerability looked up per plugin has no such e-mail and is reported like any other finding.
		ownMail := advisoryMail && strings.HasPrefix(f.Key, advisoryPrefix) && !strings.HasPrefix(f.Key, advisoryPrefix+pluginVulnPrefix)
		if _, known := before[f.Key]; !known && f.Severity == SevHigh && !f.Manual && !ownMail {
			fresh = append(fresh, *f)
		}
	}
	order := func(f Finding) int {
		if i, ok := securityIndex[f.Key]; ok {
			return i
		}
		if f.Manual {
			return 2000
		}
		return 1000 // advisories follow the checks of their severity
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return severityRank[findings[i].Severity] < severityRank[findings[j].Severity]
		}
		return order(findings[i]) < order(findings[j])
	})
	passedList := make([]PassedCheck, 0, len(passed))
	for _, key := range passed {
		title := checkTopics[key]
		if title == "" {
			title = key
		}
		why := ""
		if i, ok := securityIndex[key]; ok {
			why = securityChecks[i].Why
		}
		pc := PassedCheck{Key: key, Title: title, Why: why}
		if key == "headers" {
			pc.Headers = headerStates(in.probe, rep.Headers)
			if in.probe != nil {
				pc.HeadersChecked = in.probe.Checked
			}
		}
		passedList = append(passedList, pc)
	}
	if covered == nil {
		covered = []AdvisoryMatch{}
	}
	raw, _ := json.Marshal(findings)
	rawPassed, _ := json.Marshal(passedList)
	rawCovered, _ := json.Marshal(covered)
	scanAt := int64(0)
	if rep.Scan != nil {
		scanAt = rep.Scan.At
	}
	if err := a.Store.SaveFindings(siteID, string(raw), string(rawPassed), string(rawCovered), open, len(passed), scanAt); err != nil {
		return
	}
	// What the last evaluation listed and this one does not goes into the history.
	nowKeys, nowPassed := map[string]bool{}, map[string]bool{}
	for _, k := range kept {
		nowKeys[k] = true
	}
	for _, k := range passed {
		nowPassed[k] = true
	}
	a.noteGoneFindings(site, state.Findings, nowKeys, nowPassed, in.plugins)
	// The other instances of the site learn what this one decided.
	a.shareSecurity(site)
	// A finding that was decided and now names further files is reported like a new one.
	for _, f := range reopened {
		if f.Severity == SevHigh {
			fresh = append(fresh, f)
		}
	}
	// The very first evaluation of a site only takes stock; nobody is alerted about it.
	if state.EvaluatedAt == 0 || len(fresh) == 0 || (len(quiet) > 0 && quiet[0]) {
		return
	}
	// A site reports about itself as often as it likes. One that flips a fact back and forth
	// must not fill the log and the mailbox: the same finding of a site is reported once a day,
	// the list of findings shows the current state in any case.
	due := fresh[:0]
	for _, f := range fresh {
		if a.alertDue(siteID, f.Key) {
			due = append(due, f)
		}
	}
	if fresh = due; len(fresh) == 0 {
		return
	}
	lines := make([]string, 0, len(fresh))
	for _, f := range fresh {
		line := f.Title
		if f.Detail != "" {
			line = lang.Ref("checks.title_detail", lang.Params{"title": f.Title, "detail": f.Detail})
		}
		a.Store.Audit(systemActor, "", "site.finding", site.Name, line)
		lines = append(lines, "- "+lang.Render(line)+"\n  "+lang.Render(f.Fix))
	}
	a.notifySite(EventFindings, LevelWarn, site, lang.T("mail_texts.finding_subject", lang.Params{"site": site.Name}), lang.T("mail_texts.finding_body", lang.Params{"site": site.Name, "url": site.URL, "lines": strings.Join(lines, "\n")}))
}

// basisOf is what a decision about a file finding rests on: the files it named.
func basisOf(files []FindingFile) string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	sort.Strings(paths)
	return strings.Join(paths, "\n")
}

// newFiles reports whether a finding names a file its decision did not cover.
func newFiles(basis string, files []FindingFile) bool {
	known := map[string]bool{}
	for _, p := range strings.Split(basis, "\n") {
		known[p] = true
	}
	for _, f := range files {
		if !known[f.Path] {
			return true
		}
	}
	return false
}

// findingFiles returns the files the stored finding of a site names.
func (a *App) findingFiles(siteID, key string) []FindingFile {
	var findings []Finding
	if json.Unmarshal([]byte(a.Store.SiteSecurity(siteID).Findings), &findings) != nil {
		return nil
	}
	for _, f := range findings {
		if f.Key == key {
			return f.Files
		}
	}
	return nil
}
