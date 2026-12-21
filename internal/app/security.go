package app

import (
	"context"
	"encoding/json"
	"fmt"
	"lighthouse/internal/lang"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Severity of a security finding.
const (
	SevHigh   = "high"
	SevMedium = "medium"
	SevLow    = "low"
	// SevAdvice marks a recommendation: something Lighthouse cannot check itself. It is no finding and has no severity.
	SevAdvice = "advice"
)

// FindingFile is one file named by the file check of a site.
type FindingFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size,omitempty"`
	Modified int64  `json:"modified,omitempty"`
	// Note says what Lighthouse knows about the file: the plugin it belongs to, what in its content is suspicious.
	Note string `json:"note,omitempty"`
	// Since connector 0.14, for the upload folder: the judgement of the site (suspicious,
	// unknown, plugin), the plugin or theme whose folder the file is in, and the signals found.
	Class   string   `json:"class,omitempty"`
	Owner   string   `json:"owner,omitempty"`
	Signals []string `json:"signals,omitempty"`
}

// fileFindings are the findings that list files; exceptions apply to them. The findings of the
// upload folder share their exceptions: a file stays excepted when its judgement changes.
var fileFindings = map[string]bool{"core_modified": true, "core_unknown": true, "uploads_php": true, "uploads_php_unknown": true, "uploads_php_plugin": true, "dropins": true}

// exceptionKey is the finding whose exceptions a finding uses.
func exceptionKey(key string) string {
	if strings.HasPrefix(key, "uploads_php") {
		return "uploads_php"
	}
	return key
}

// UploadsMinConnector is the first connector that judges the files of the upload folder.
const UploadsMinConnector = "0.14.0"

// signalTexts say in words what the connector found in a file.
var signalTexts = map[string]string{
	"run":        "@checks.signal_run",
	"hide":       "@checks.signal_hide",
	"request":    "@checks.signal_request",
	"files":      "@checks.signal_files",
	"load":       "@checks.signal_load",
	"dynamic":    "@checks.signal_dynamic",
	"large":      "@checks.signal_large",
	"unreadable": "@checks.signal_unreadable",
}

// signalOrder is the order the signals are named in, the weightiest first.
var signalOrder = []string{"run", "hide", "request", "files", "load", "dynamic", "large", "unreadable"}

// ageText says how long ago something was, in whole days or hours.
func ageText(seconds int64) string {
	if d := seconds / 86400; d >= 1 {
		return lang.Ref("checks.age_days", lang.Params{"count": d})
	}
	if h := seconds / 3600; h >= 2 {
		return lang.Ref("checks.age_hours", lang.Params{"count": h})
	}
	return lang.Ref("checks.age_short", nil)
}

// uploadNote describes a file of the upload folder for the list in the finding.
func uploadNote(f FindingFile) string {
	var parts []string
	for _, s := range signalOrder {
		if slices.Contains(f.Signals, s) {
			parts = append(parts, signalTexts[s])
		}
	}
	owner := reportText(f.Owner, 80)
	switch {
	case f.Class == "plugin":
		return lang.Ref("checks.upload_belongs", lang.Params{"owner": owner})
	case f.Class == "suspicious" && owner != "":
		return lang.Ref("checks.upload_suspicious_in", lang.Params{"signals": parts, "owner": owner})
	case f.Class == "suspicious":
		return lang.Ref("checks.upload_suspicious", lang.Params{"signals": parts})
	case f.Class == "unknown":
		return "@checks.upload_unknown"
	}
	return ""
}

// ScanMinConnector is the first connector version that checks the files of a site.
const ScanMinConnector = "0.8.0"

// securityInterval is the time between two checks of a site from outside.
const securityInterval = 24 * time.Hour

// Finding is one open point of the security evaluation of a site.
type Finding struct {
	Key      string `json:"key"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Why      string `json:"why"`
	Fix      string `json:"fix"`
	Since    int64  `json:"since"`
	// Accepted is true for every decision; Decision says which one: accepted (the risk is
	// taken), irrelevant, or confirmed (a check by hand that somebody vouched for).
	Accepted   bool   `json:"accepted"`
	Decision   string `json:"decision,omitempty"`
	AcceptedBy string `json:"accepted_by,omitempty"`
	AcceptedAt int64  `json:"accepted_at,omitempty"`
	Note       string `json:"note,omitempty"`
	// Manual marks a check that only a person can confirm. URL leads to further reading.
	Manual bool   `json:"manual,omitempty"`
	URL    string `json:"url,omitempty"`
	// Remedy says how Lighthouse can fix the finding on this site, if it can: "switch" for a
	// protective switch of the connector, "job:<action>" for a job.
	Remedy      string `json:"remedy,omitempty"`
	RemedyLabel string `json:"remedy_label,omitempty"`
	// Source tells a check of the site's hardening (empty) from a published advisory. Ref is
	// the number an advisory is known by, a CVE as a rule.
	Source string `json:"source,omitempty"`
	// Published is the day an advisory came out, Updated the day of its latest revision when it
	// was revised later. Both are 0 for checks of the hardening.
	Published int64 `json:"published,omitempty"`
	Updated   int64 `json:"updated,omitempty"`
	// DecidedIn names the other Lighthouse instance whose decision this instance applies.
	DecidedIn string `json:"decided_in,omitempty"`
	// Files are the files a finding of the file check is about. Method says in a sentence how
	// the check works. Excepted counts the files left out because of an exception.
	Files    []FindingFile `json:"files,omitempty"`
	Method   string        `json:"method,omitempty"`
	Excepted int           `json:"excepted,omitempty"`
	Ref      string        `json:"ref,omitempty"`
	// Subject names the product an advisory is about on this site ("wordpress", "php" or
	// "plugin:<file>"), with its name and the version installed when the finding was evaluated.
	Subject        string `json:"subject,omitempty"`
	SubjectName    string `json:"subject_name,omitempty"`
	SubjectVersion string `json:"subject_version,omitempty"`
	// For the finding about security headers: where every header comes from, what the connector
	// noted when it set them, why Lighthouse cannot set them (empty when it can), and the lines
	// for the configuration of the web server.
	Headers        []HeaderState   `json:"headers,omitempty"`
	HeadersChecked string          `json:"headers_checked,omitempty"`
	HeaderNotes    []string        `json:"header_notes,omitempty"`
	Blocked        string          `json:"blocked,omitempty"`
	Provider       *ProviderConfig `json:"provider_config,omitempty"`
}

// SourceAdvisory marks a finding that stems from an advisory of the CERT-Bund.
const SourceAdvisory = "advisory"

// HardenMinConnector is the first connector version with protective switches.
const HardenMinConnector = "0.9.0"

// hardenSwitches maps a finding to the protective switch of the connector that closes it.
var hardenSwitches = map[string][2]string{
	"file_editor":   {"harden_file_editor", "@checks.harden_file_editor"},
	"xmlrpc":        {"harden_xmlrpc", "@checks.harden_xmlrpc"},
	"rest_users":    {"harden_rest_users", "@checks.harden_rest_users"},
	"author_enum":   {"harden_author_pages", "@checks.harden_author_pages"},
	"app_passwords": {"harden_app_passwords", "@checks.harden_app_passwords"},
	"uploads_exec":  {"harden_uploads_php", "@checks.harden_uploads_php"},
	"ai_connectors": {"harden_ai", "@checks.harden_ai"},
	"pingbacks":     {"harden_pingbacks", "@checks.harden_pingbacks"},
}

// switchMinConnector is the first connector version with a switch, where it is later than HardenMinConnector.
var switchMinConnector = map[string]string{"uploads_exec": UploadsMinConnector, "ai_connectors": AIMinConnector, "pingbacks": CatalogMinConnector}

// CatalogMinConnector is the first connector that reports drop-ins, unused accounts and open
// pingbacks, and can switch pingbacks off.
const CatalogMinConnector = "1.6.0"

// AIMinConnector is the first connector that reports AI providers and can switch the AI functions of WordPress off.
const AIMinConnector = "1.1.0"

func switchAvailable(site store.Site, key string) bool {
	min := HardenMinConnector
	if v, ok := switchMinConnector[key]; ok {
		min = v
	}
	return repo.CompareVersions(site.ConnectorVersion, min) >= 0
}

// remedyFor says what Lighthouse can do about a finding on a site.
func remedyFor(site store.Site, key string) (kind, label string) {
	if sw, ok := hardenSwitches[key]; ok {
		if SiteHasCap(site, protocol.CapSettings) && switchAvailable(site, key) {
			return "switch", sw[1]
		}
		return "", ""
	}
	switch key {
	case "headers":
		if SiteHasCap(site, protocol.CapSettings) && repo.CompareVersions(site.ConnectorVersion, HeadersMinConnector) >= 0 {
			return "headers", "@checks.remedy_headers"
		}
	case "proxy_untrusted":
		if SiteHasCap(site, protocol.CapSettings) && repo.CompareVersions(site.ConnectorVersion, ProxyMinConnector) >= 0 {
			return "proxy", "@checks.remedy_proxy"
		}
	case "updates_pending":
		if SiteHasCap(site, protocol.CapUpdates) {
			return "job:update.all", "@checks.remedy_updates"
		}
	case "inactive_plugins":
		if SiteHasCap(site, protocol.CapPlugins) {
			return "job:plugins.cleanup", "@checks.remedy_cleanup"
		}
	}
	return "", ""
}

// FixFinding closes a finding by turning on the matching protective switch on the site (or,
// for a proxy seen without being trusted, by adding it to the trusted proxies), then looks at
// the site again.
func (a *App) FixFinding(ctx context.Context, site store.Site, key, actor string) (string, error) {
	if key == "proxy_untrusted" {
		return a.trustSeenProxy(ctx, site, actor)
	}
	if key == "headers" {
		return a.fixHeaders(ctx, site, actor)
	}
	sw, ok := hardenSwitches[key]
	if !ok {
		return "", Invalid("errors.finding_not_fixable")
	}
	if !switchAvailable(site, key) {
		min := HardenMinConnector
		if v, ok := switchMinConnector[key]; ok {
			min = v
		}
		return "", FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.switch_connector_too_old", lang.Params{"min": min})
	}
	if !SiteHasCap(site, protocol.CapSettings) {
		return "", Fail(http.StatusConflict, "NOT_ALLOWED", "errors.settings_cap_off")
	}
	raw, err := a.SiteSettings(ctx, site, actor, SettingsAPI)
	if err != nil {
		return "", err
	}
	var listing struct {
		Providers []struct {
			Slug string `json:"slug"`
			Hash string `json:"hash"`
		} `json:"providers"`
	}
	json.Unmarshal(raw, &listing)
	hash := ""
	for _, p := range listing.Providers {
		if p.Slug == "lighthouse-connector" {
			hash = p.Hash
		}
	}
	if hash == "" {
		return "", &CommandError{"BAD_RESPONSE", "@checks.no_switches"}
	}
	if _, err := a.SaveSiteSettings(ctx, site, "lighthouse-connector", map[string]any{sw[0]: true}, hash, actor, SettingsAPI); err != nil {
		return "", err
	}
	if _, err := a.SecurityCheckNow(ctx, site, actor); err != nil {
		return "", err
	}
	return lang.Ref("checks.switched_on", lang.Params{"switch": sw[1]}), nil
}

// BackupTool is what one backup plugin of a site records about its last backup. Unknown
// answers are nil: not every plugin keeps the outcome, the content or the storage.
type BackupTool struct {
	Plugin   string `json:"plugin"`
	Name     string `json:"name"`
	Last     int64  `json:"last"`
	OK       *bool  `json:"ok"`
	Database *bool  `json:"database"`
	Files    *bool  `json:"files"`
	Remote   *bool  `json:"remote"`
	Schedule string `json:"schedule"`
	Error    string `json:"error,omitempty"`
}

// BackupsMinConnector is the first connector that reports its backup plugins.
const BackupsMinConnector = "0.15.0"

// DefaultBackupMaxAge is how old the last backup may be before it counts as out of date.
const DefaultBackupMaxAge = 7

// BackupMaxAge returns the age in days a backup may have.
func (a *App) BackupMaxAge() int {
	n, err := strconv.Atoi(a.Store.Setting("backup_max_age", strconv.Itoa(DefaultBackupMaxAge)))
	if err != nil || n < 1 || n > 365 {
		return DefaultBackupMaxAge
	}
	return n
}

// LatestBackup is the newest backup of a site that did not fail, with the plugin that made it.
func LatestBackup(tools []BackupTool) (at int64, by string) {
	for _, t := range tools {
		if t.Last > at && (t.OK == nil || *t.OK) {
			at, by = t.Last, t.Name
		}
	}
	return at, by
}

type secCheck struct {
	Key, Severity, Title, Why, Fix string
}

// securityChecks is the catalogue of everything Lighthouse evaluates.
var securityChecks = []secCheck{
	{"no_https", SevHigh, "@checks.no_https_title", "@checks.no_https_why", "@checks.no_https_fix"},
	{"core_modified", SevHigh, "@checks.core_modified_title", "@checks.core_modified_why", "@checks.core_modified_fix"},
	{"uploads_php", SevHigh, "@checks.uploads_php_title", "@checks.uploads_php_why", "@checks.uploads_php_fix"},
	{"uploads_exec", SevMedium, "@checks.uploads_exec_title", "@checks.uploads_exec_why", "@checks.uploads_exec_fix"},
	{"uploads_php_unknown", SevMedium, "@checks.uploads_php_unknown_title", "@checks.uploads_php_unknown_why", "@checks.uploads_php_unknown_fix"},
	{"uploads_php_plugin", SevLow, "@checks.uploads_php_plugin_title", "@checks.uploads_php_plugin_why", "@checks.uploads_php_plugin_fix"},
	{"config_backup", SevHigh, "@checks.config_backup_title", "@checks.config_backup_why", "@checks.config_backup_fix"},
	{"exposed_files", SevHigh, "@checks.exposed_files_title", "@checks.exposed_files_why", "@checks.exposed_files_fix"},
	{"debug_log_public", SevHigh, "@checks.debug_log_public_title", "@checks.debug_log_public_why", "@checks.debug_log_public_fix"},
	{"php_eol", SevHigh, "@checks.php_eol_title", "@checks.php_eol_why", "@checks.php_eol_fix"},
	{"plugin_closed", SevHigh, "@checks.plugin_closed_title", "@checks.plugin_closed_why", "@checks.plugin_closed_fix"},
	{"registration_role", SevHigh, "@checks.registration_role_title", "@checks.registration_role_why", "@checks.registration_role_fix"},
	{"backup_missing", SevMedium, "@checks.backup_missing_title", "@checks.backup_missing_why", "@checks.backup_missing_fix"},
	{"updates_pending", SevMedium, "@checks.updates_pending_title", "@checks.updates_pending_why", "@checks.updates_pending_fix"},
	{"updates_hidden", SevHigh, "@checks.updates_hidden_title", "@checks.updates_hidden_why", "@checks.updates_hidden_fix"},
	{"updates_stale", SevMedium, "@checks.updates_stale_title", "@checks.updates_stale_why", "@checks.updates_stale_fix"},
	{"core_unknown", SevMedium, "@checks.core_unknown_title", "@checks.core_unknown_why", "@checks.core_unknown_fix"},
	{"default_admin_name", SevMedium, "@checks.default_admin_name_title", "@checks.default_admin_name_why", "@checks.default_admin_name_fix"},
	{"file_editor", SevMedium, "@checks.file_editor_title", "@checks.file_editor_why", "@checks.file_editor_fix"},
	{"debug_display", SevMedium, "@checks.debug_display_title", "@checks.debug_display_why", "@checks.debug_display_fix"},
	{"php_display_errors", SevMedium, "@checks.php_display_errors_title", "@checks.php_display_errors_why", "@checks.php_display_errors_fix"},
	{"rest_users", SevMedium, "@checks.rest_users_title", "@checks.rest_users_why", "@checks.rest_users_fix"},
	{"xmlrpc", SevMedium, "@checks.xmlrpc_title", "@checks.xmlrpc_why", "@checks.xmlrpc_fix"},
	{"dir_listing", SevMedium, "@checks.dir_listing_title", "@checks.dir_listing_why", "@checks.dir_listing_fix"},
	{"config_writable", SevMedium, "@checks.config_writable_title", "@checks.config_writable_why", "@checks.config_writable_fix"},
	{"open_registration", SevMedium, "@checks.open_registration_title", "@checks.open_registration_why", "@checks.open_registration_fix"},
	{"cert_expiring", SevMedium, "@checks.cert_expiring_title", "@checks.cert_expiring_why", "@checks.cert_expiring_fix"},
	{"backup_local", SevLow, "@checks.backup_local_title", "@checks.backup_local_why", "@checks.backup_local_fix"},
	{"php_eol_soon", SevLow, "@checks.php_eol_soon_title", "@checks.php_eol_soon_why", "@checks.php_eol_soon_fix"},
	{"plugin_abandoned", SevLow, "@checks.plugin_abandoned_title", "@checks.plugin_abandoned_why", "@checks.plugin_abandoned_fix"},
	{"inactive_plugins", SevLow, "@checks.inactive_plugins_title", "@checks.inactive_plugins_why", "@checks.inactive_plugins_fix"},
	{"inactive_themes", SevLow, "@checks.inactive_themes_title", "@checks.inactive_themes_why", "@checks.inactive_themes_fix"},
	{"author_enum", SevLow, "@checks.author_enum_title", "@checks.author_enum_why", "@checks.author_enum_fix"},
	{"app_passwords", SevLow, "@checks.app_passwords_title", "@checks.app_passwords_why", "@checks.app_passwords_fix"},
	{"ai_connectors", SevLow, "@checks.ai_connectors_title", "@checks.ai_connectors_why", "@checks.ai_connectors_fix"},
	{"debug_log", SevLow, "@checks.debug_log_title", "@checks.debug_log_why", "@checks.debug_log_fix"},
	{"many_admins", SevLow, "@checks.many_admins_title", "@checks.many_admins_why", "@checks.many_admins_fix"},
	{"stale_accounts", SevLow, "@checks.stale_accounts_title", "@checks.stale_accounts_why", "@checks.stale_accounts_fix"},
	{"dropins", SevLow, "@checks.dropins_title", "@checks.dropins_why", "@checks.dropins_fix"},
	{"pingbacks", SevLow, "@checks.pingbacks_title", "@checks.pingbacks_why", "@checks.pingbacks_fix"},
	{"auto_updates_off", SevLow, "@checks.auto_updates_off_title", "@checks.auto_updates_off_why", "@checks.auto_updates_off_fix"},
	{"proxy_untrusted", SevLow, "@checks.proxy_untrusted_title", "@checks.proxy_untrusted_why", "@checks.proxy_untrusted_fix"},
	{"headers", SevLow, "@checks.headers_title", "@checks.headers_why", "@checks.headers_fix"},
	{"rest_blocked", SevLow, "@checks.rest_blocked_title", "@checks.rest_blocked_why", "@checks.rest_blocked_fix"},
}

// Checks nobody can run automatically. They are recommendations, not findings: they carry no
// severity and do not count as open findings. Somebody can confirm them by hand; a
// confirmation is valid for a year.
var manualChecks = []secCheck{
	{"manual_mfa", SevAdvice, "@checks.manual_mfa_title", "@checks.manual_mfa_why", "@checks.manual_mfa_fix"},
	{"manual_backup", SevAdvice, "@checks.manual_backup_title", "@checks.manual_backup_why", "@checks.manual_backup_fix"},
	{"manual_login", SevAdvice, "@checks.manual_login_title", "@checks.manual_login_why", "@checks.manual_login_fix"},
	{"manual_accounts", SevAdvice, "@checks.manual_accounts_title", "@checks.manual_accounts_why", "@checks.manual_accounts_fix"},
}

// ManualValidity is how long a confirmation by hand counts.
const ManualValidity = 365 * 24 * time.Hour

// checkTopics names what a check looks at, for the list of checks that found nothing.
var checkTopics = map[string]string{
	"no_https":            "@checks.no_https_passed",
	"core_modified":       "@checks.core_modified_passed",
	"core_unknown":        "@checks.core_unknown_passed",
	"uploads_php":         "@checks.uploads_php_passed",
	"uploads_exec":        "@checks.uploads_exec_passed",
	"uploads_php_unknown": "@checks.uploads_php_unknown_passed",
	"uploads_php_plugin":  "@checks.uploads_php_plugin_passed",
	"config_backup":       "@checks.config_backup_passed",
	"exposed_files":       "@checks.exposed_files_passed",
	"debug_log_public":    "@checks.debug_log_public_passed",
	"debug_log":           "@checks.debug_log_passed",
	"debug_display":       "@checks.debug_display_passed",
	"php_display_errors":  "@checks.php_display_errors_passed",
	"php_eol":             "@checks.php_eol_passed",
	"updates_pending":     "@checks.updates_pending_passed",
	"updates_hidden":      "@checks.updates_hidden_passed",
	"updates_stale":       "@checks.updates_stale_passed",
	"backup_missing":      "@checks.backup_missing_passed",
	"backup_local":        "@checks.backup_local_passed",
	"auto_updates_off":    "@checks.auto_updates_off_passed",
	"plugin_closed":       "@checks.plugin_closed_passed",
	"plugin_abandoned":    "@checks.plugin_abandoned_passed",
	"inactive_plugins":    "@checks.inactive_plugins_passed",
	"inactive_themes":     "@checks.inactive_themes_passed",
	"open_registration":   "@checks.open_registration_passed",
	"default_admin_name":  "@checks.default_admin_name_passed",
	"many_admins":         "@checks.many_admins_passed",
	"stale_accounts":      "@checks.stale_accounts_passed",
	"dropins":             "@checks.dropins_passed",
	"pingbacks":           "@checks.pingbacks_passed",
	"file_editor":         "@checks.file_editor_passed",
	"config_writable":     "@checks.config_writable_passed",
	"app_passwords":       "@checks.app_passwords_passed",
	"ai_connectors":       "@checks.ai_connectors_passed",
	"xmlrpc":              "@checks.xmlrpc_passed",
	"rest_users":          "@checks.rest_users_passed",
	"author_enum":         "@checks.author_enum_passed",
	"dir_listing":         "@checks.dir_listing_passed",
	"cert_expiring":       "@checks.cert_expiring_passed",
	"headers":             "@checks.headers_passed",
	"rest_blocked":        "@checks.rest_blocked_passed",
	"proxy_untrusted":     "@checks.proxy_untrusted_passed",
}

// PassedCheck is a check that found nothing on a site.
type PassedCheck struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// Why says what the check protects against, so the list shows what is looked at.
	Why string `json:"why,omitempty"`
	// Headers: where every security header comes from (the check of the headers only).
	Headers        []HeaderState `json:"headers,omitempty"`
	HeadersChecked string        `json:"headers_checked,omitempty"`
}

var securityIndex = func() map[string]int {
	m := map[string]int{}
	for i, c := range securityChecks {
		m[c.Key] = i
	}
	return m
}()

// SecurityInfo holds reported facts that are not yes/no values (connector 0.8 and later).
type SecurityInfo struct {
	DefaultRole string `json:"default_role"`
	AdminCount  int    `json:"admin_count"`
	ContentURL  string `json:"content_url"`
	UploadsURL  string `json:"uploads_url"`
	// ExposedFiles: names of risky files in the web directory (dumps, version control, diagnostic scripts).
	ExposedFiles []string `json:"exposed_files"`
	// AIConnectors: AI providers of WordPress with credentials, while its AI support is on (connector 1.1 and later).
	AIConnectors []string `json:"ai_connectors"`
	// Dropins: the drop-ins in wp-content with the name in their header (connector 1.6 and later).
	Dropins []FindingFile `json:"dropins"`
	// Stale: accounts that may write content and have not signed in for a long time (connector
	// 1.6 and later), once the site has noted sign-ins for that long.
	Stale *StaleAccounts `json:"stale"`
}

// StaleAccounts are the accounts of a site that may write content and have not signed in for Days days.
type StaleAccounts struct {
	Days  int      `json:"days"`
	Count int      `json:"count"`
	List  []string `json:"list"`
}

// ScanResult is the file check a site ran on itself.
type ScanResult struct {
	At             int64    `json:"at"`
	Version        string   `json:"version"`
	CoreChecked    bool     `json:"core_checked"`
	Modified       []string `json:"modified"`
	ModifiedCount  int      `json:"modified_count"`
	MissingCount   int      `json:"missing_count"`
	Unknown        []string `json:"unknown"`
	UnknownCount   int      `json:"unknown_count"`
	UploadsChecked bool     `json:"uploads_checked"`
	UploadsPHP     []string `json:"uploads_php"`
	UploadsCount   int      `json:"uploads_php_count"`
	// Since connector 0.12: size and date of the reported upload files, and the language
	// editions of WordPress the core files were compared with.
	UploadsFiles []FindingFile `json:"uploads_php_files"`
	CoreEditions []string      `json:"core_editions"`
	// Since connector 0.14: the files by judgement, and whether the web server runs PHP in
	// the upload folder (yes, no, unknown).
	UploadsCounts map[string]int `json:"uploads_php_counts"`
	UploadsExec   string         `json:"uploads_exec"`
}

// ProbeResult is what Lighthouse saw when it looked at a site from outside.
type ProbeResult struct {
	At         int64 `json:"at"`
	Reachable  bool  `json:"reachable"`
	XMLRPC     bool  `json:"xmlrpc"`
	RestUsers  int   `json:"rest_users"`
	AuthorEnum bool  `json:"author_enum"`
	Full       bool  `json:"full"`
	// Level is the look that produced the result (gentle, standard or full).
	Level          string   `json:"level"`
	DebugLog       bool     `json:"debug_log"`
	DirListing     bool     `json:"dir_listing"`
	ConfigBackup   string   `json:"config_backup"`
	MissingHeaders []string `json:"missing_headers"`
	// HTTPS: the site was looked at over HTTPS, so HSTS was checked.
	HTTPS bool `json:"https"`
	// Checked is the address whose answer the headers were read from, after redirects;
	// HeaderValues are the security headers as they arrived there.
	Checked      string            `json:"checked,omitempty"`
	HeaderValues map[string]string `json:"header_values,omitempty"`
}

// phpSupportEnds lists the end of security support per PHP branch.
var phpSupportEnds = map[string]string{
	"7.4": "2022-11-28", "8.0": "2023-11-26", "8.1": "2025-12-31", "8.2": "2026-12-31",
	"8.3": "2027-12-31", "8.4": "2028-12-31", "8.5": "2029-12-31",
}

// phpSupportEnd returns the end of security support of a PHP version, if known.
func phpSupportEnd(version string) (branch string, end time.Time, known bool) {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return "", time.Time{}, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return "", time.Time{}, false
	}
	branch = fmt.Sprintf("%d.%d", major, minor)
	if major < 7 || (major == 7 && minor < 4) {
		return branch, time.Date(2021, 12, 6, 0, 0, 0, 0, time.UTC), true
	}
	if s, ok := phpSupportEnds[branch]; ok {
		t, _ := time.Parse("2006-01-02", s)
		return branch, t, true
	}
	return branch, time.Time{}, false
}

func listNames(names []string, total int) string {
	const show = 6
	if total < len(names) {
		total = len(names)
	}
	if len(names) > show {
		names = names[:show]
	}
	if total > len(names) {
		return lang.Ref("checks.list_more", lang.Params{"names": names, "count": total - len(names)})
	}
	return strings.Join(names, ", ")
}

var closeReasons = map[string]string{
	"security-issue": "@checks.closed_security", "guideline-violation": "@checks.closed_guideline", "author-request": "@checks.closed_author",
	"unused": "@checks.closed_unused", "licensing-trademark-violation": "@checks.closed_license", "merged-into-core": "@checks.closed_core",
}

type secInput struct {
	site    store.Site
	rep     Report
	plugins []store.SitePlugin
	themes  []store.SiteTheme
	probe   *ProbeResult
	wporg   map[string]store.WPOrgStatus
	now     time.Time
	// except holds the paths left out of the file findings, by finding key.
	except map[string]map[string]bool
	// backupDays is the age in days the last backup may have.
	backupDays int
	// advisoryWindow is the age up to which advisories count.
	advisoryWindow time.Duration
}
