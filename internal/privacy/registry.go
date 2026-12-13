// Package privacy is the register of the kinds of data Lighthouse processes. The privacy
// report in the settings, its Markdown export and the test that every database column is
// classified are all built from it. It describes kinds of data, never the data of a person.
//
// Whoever adds or changes stored, logged or transmitted data updates this register in the
// same step: the column map in columns.go for the database, the categories below for
// everything else (log output, files, browser storage, transfers to other systems).
package privacy

import (
	"strings"

	"lighthouse/internal/lang"
	rp "lighthouse/internal/privacyreport"
)

// Categories of the report. The column map refers to those kept in the database.
const (
	Accounts      = "accounts"
	Credentials   = "credentials"
	Sessions      = "sessions"
	Audit         = "audit"
	Jobs          = "jobs"
	Mail          = "mail"
	Configuration = "configuration"
	Sites         = "sites"
	Repository    = "repository"
	Coupling      = "coupling"
	Passthrough   = "passthrough"
	AppLog        = "app_log"
	LoginLog      = "login_log"
	Browser       = "browser"
	External      = "external"
	Environment   = "environment"
	Notifications = "notifications"
	Fetched       = "fetched"
	Backups       = "backups"
	Activity      = "activity"
)

// Values are the settings in force that the report shows instead of fixed texts.
type Values struct {
	AuditDays   int
	JobDays     int
	HistoryDays int
	MailLogDays int
	// NotificationDays is how long notifications are kept.
	NotificationDays int
	// ActivityDays is how long the activity log of the sites is kept.
	ActivityDays int
	// FetchedDays is how long archives fetched from sites are kept.
	FetchedDays int
	// BackupDays is how long backups of sites are kept.
	BackupDays   int
	SessionHours int
	IdleHours    int
	// MailMode is off, simulation or live; MailTarget names where live mail goes: the host of
	// the SMTP server, or empty for Microsoft.
	MailMode   string
	MailTarget string
	// SignIn is whether the central sign-in is active; Issuer is the address of its provider.
	SignIn    bool
	Issuer    string
	Directory bool
	// OrphanDays is after how many days accounts of the provider without access are removed;
	// 0 when they are kept.
	OrphanDays int
	LoginLog   bool
	// Advisories and PluginVulns are whether public vulnerability advisories and the known
	// vulnerabilities of plugins are fetched.
	Advisories  bool
	PluginVulns bool
	// Sources: plugins of the repository are fetched from addresses an administrator named.
	Sources bool
	// Coupled is whether other instances are coupled in either direction.
	Coupled bool
	// MailMicrosoft is whether mail goes through Microsoft instead of an SMTP server.
	MailMicrosoft bool
	// Storages are the storages outside this instance that hold backups or the copy of the repository.
	Storages []StorageUse
}

// StorageUse is a storage outside this instance and what lies on it.
type StorageUse struct {
	Name string
	// Kind: webdav, sftp, s3, drive, dropbox or onedrive; Host the server it connects to, if known.
	Kind       string
	Host       string
	Backups    bool
	Repository bool
}

// storageRecipient names a storage in a transfer, and where it lies.
func storageRecipient(st StorageUse) rp.Transfer {
	name := st.Name + " (" + lang.T("storages.kind_"+st.Kind, nil)
	if st.Host != "" {
		name += ", " + st.Host
	}
	name += ")"
	t := rp.Transfer{Recipient: name, Kind: "other", Location: "unknown", State: "active"}
	switch st.Kind {
	case "drive", "dropbox", "onedrive":
		t.Kind, t.Location, t.Country = "external_api", "third_country", "USA"
	case "gateway":
		t.Kind, t.Location = "own_application", "operator"
	}
	return t
}

// Labels names the fixed terms of the report structure from the language pack: the key
// "flag.forever" is the text "privacy.term_flag_forever".
func Labels(key string) string {
	return lang.T("privacy.term_"+strings.ReplaceAll(key, ".", "_"), nil)
}

// tx is a text of a category: "privacy.c_<id>_<name>".
func tx(id, name string, params ...lang.Params) string {
	var p lang.Params
	if len(params) > 0 {
		p = params[0]
	}
	return lang.T("privacy.c_"+id+"_"+name, p)
}

// list splits a text of the language pack into its entries, which ";" separates.
func list(text string) []string {
	out := []string{}
	for _, part := range strings.Split(text, ";") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// fields reads the data fields of a category. An entry may end in its flags in square
// brackets: "IP-Adresse [identifier]".
func fields(id string) []rp.Field {
	out := []rp.Field{}
	for _, part := range list(tx(id, "fields")) {
		f := rp.Field{Name: part, Flags: []string{}}
		if i := strings.LastIndex(part, "["); i > 0 && strings.HasSuffix(part, "]") {
			f.Name = strings.TrimSpace(part[:i])
			for _, flag := range strings.Split(part[i+1:len(part)-1], ",") {
				f.Flags = append(f.Flags, strings.TrimSpace(flag))
			}
		}
		out = append(out, f)
	}
	return out
}

// base starts a category with the texts every category has.
func base(id, typ string) rp.Category {
	return rp.Category{ID: id, Type: typ, State: "active", Title: tx(id, "title"), Persons: list(tx(id, "persons")), Fields: fields(id),
		Purpose: tx(id, "purpose"), Access: list(tx(id, "access")), Transfer: []rp.Transfer{}}
}

func terms(pairs ...string) []rp.Term {
	out := []rp.Term{}
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, rp.Term{Term: pairs[i], Text: pairs[i+1]})
	}
	return out
}

// days is a retention period in days that a setting holds; 0 days means kept for good.
func days(n int, from, text, forever string) rp.Retention {
	where := lang.T("privacy.where_retention", nil)
	if n == 0 {
		return rp.Retention{Kind: "forever", Setting: where, Text: forever}
	}
	value, unit := rp.Days(n)
	return rp.Retention{Kind: "period", Value: value, Unit: unit, From: from, Setting: where, Text: text}
}

// deletionFor says how entries with a retention period go: by themselves after the period,
// or not at all when they are kept for good.
func deletionFor(n int, text string) rp.Term {
	if n == 0 {
		return rp.Term{Term: "none", Text: lang.T("privacy.deletion_forever", nil)}
	}
	return rp.Term{Term: "automatic", Text: text}
}

// Categories builds the categories of the report for the settings in force.
func Categories(v Values) []rp.Category {
	where := lang.Params{"where": lang.T("privacy.where_retention", nil)}
	sites := lang.T("privacy.recipient_sites", nil)
	coupled := lang.T("privacy.recipient_coupled", nil)

	accounts := base(Accounts, "accounts")
	accounts.Origin = terms("admin", "")
	accounts.Storage = terms("database", "")
	accounts.Retention = rp.Retention{Kind: "forever", Text: tx(Accounts, "retention")}
	accounts.Deletion = rp.Term{Term: "manual", Text: tx(Accounts, "deletion")}
	if v.SignIn {
		accounts.Origin = terms("admin", "", "identity_provider", tx(Accounts, "origin_provider"))
	}
	if v.OrphanDays > 0 {
		accounts.Retention.Text = tx(Accounts, "retention_orphans", lang.Params{"days": v.OrphanDays})
		accounts.Deletion.Text += " " + tx(Accounts, "deletion_orphans")
	}

	credentials := base(Credentials, "accounts")
	credentials.Origin = terms("self", "", "admin", "", "system", "")
	credentials.Storage = terms("database", "")
	credentials.Retention = rp.Retention{Kind: "with_object", Text: tx(Credentials, "retention")}
	credentials.Deletion = rp.Term{Term: "with_object", Text: tx(Credentials, "deletion")}

	sessions := base(Sessions, "sessions")
	sessions.Origin = terms("system", "")
	sessions.Storage = terms("database", "", "cookie", tx(Sessions, "storage_cookie"), "memory", tx(Sessions, "storage_memory"))
	hours, unit := rp.Hours(v.SessionHours)
	sessions.Retention = rp.Retention{Kind: "period", Value: hours, Unit: unit, From: "created", Text: tx(Sessions, "retention", lang.Params{"hours": v.SessionHours, "idle": v.IdleHours})}
	sessions.Deletion = rp.Term{Term: "automatic", Text: tx(Sessions, "deletion")}
	if v.SignIn {
		sessions.Origin = terms("system", "", "identity_provider", "")
		sessions.Transfer = append(sessions.Transfer, rp.Transfer{Recipient: v.Issuer, Kind: "identity_provider", Data: tx(Sessions, "transfer_data"),
			Purpose: tx(Sessions, "transfer_purpose"), Location: "unknown", State: "active"})
	}

	audit := base(Audit, "logs")
	audit.Origin = terms("system", "")
	audit.Storage = terms("database", "", "files", tx(Audit, "storage_export"))
	audit.Retention = days(v.AuditDays, "created", tx(Audit, "retention", lang.Params{"days": v.AuditDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	audit.Deletion = deletionFor(v.AuditDays, lang.T("privacy.deletion_daily", nil))

	jobs := base(Jobs, "logs")
	jobs.Origin = terms("system", "", "external", lang.T("privacy.origin_sites", nil))
	jobs.Storage = terms("database", "")
	jobs.Retention = days(v.JobDays, "end", tx(Jobs, "retention", lang.Params{"days": v.JobDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	jobs.Deletion = deletionFor(v.JobDays, lang.T("privacy.deletion_daily", nil))
	jobs.Transfer = append(jobs.Transfer, rp.Transfer{Recipient: sites, Kind: "own_application", Data: tx(Jobs, "transfer_data"), Purpose: tx(Jobs, "transfer_purpose"), Location: "unknown", State: "active"})

	notes := base(Notifications, "logs")
	notes.Origin = terms("system", "", "external", lang.T("privacy.origin_sites", nil))
	notes.Storage = terms("database", "")
	notes.Retention = days(v.NotificationDays, "created", tx(Notifications, "retention", lang.Params{"days": v.NotificationDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	notes.Deletion = deletionFor(v.NotificationDays, lang.T("privacy.deletion_daily", nil))

	activity := base(Activity, "logs")
	activity.Origin = terms("external", lang.T("privacy.origin_sites", nil))
	activity.Storage = terms("database", "")
	activity.Retention = days(v.ActivityDays, "created", tx(Activity, "retention", lang.Params{"days": v.ActivityDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	activity.Deletion = deletionFor(v.ActivityDays, lang.T("privacy.deletion_daily", nil))
	activity.Note = tx(Activity, "note")

	mail := base(Mail, "communication")
	mail.Origin = terms("admin", "", "system", "")
	mail.Storage = terms("database", "")
	mail.Retention = days(v.MailLogDays, "created", tx(Mail, "retention", lang.Params{"days": v.MailLogDays, "where": where["where"]}), tx(Mail, "retention_forever", where))
	mail.Deletion = deletionFor(v.MailLogDays, lang.T("privacy.deletion_daily", nil))
	recipient := v.MailTarget
	if v.MailMicrosoft {
		recipient = tx(Mail, "recipient_microsoft")
	}
	if recipient != "" {
		state := "disabled"
		if v.MailMode == "live" {
			state = "active"
		}
		mail.Transfer = append(mail.Transfer, rp.Transfer{Recipient: recipient, Kind: "mail_service", Data: tx(Mail, "transfer_data"), Purpose: tx(Mail, "transfer_purpose"), Location: "unknown", State: state})
	}

	configuration := base(Configuration, "technical")
	configuration.Origin = terms("admin", "")
	configuration.Storage = terms("database", tx(Configuration, "storage_key"))
	configuration.Retention = rp.Retention{Kind: "forever", Text: tx(Configuration, "retention")}
	configuration.Deletion = rp.Term{Term: "manual", Text: lang.T("privacy.deletion_admins", nil)}

	managed := base(Sites, "content")
	managed.Origin = terms("admin", "", "external", lang.T("privacy.origin_sites", nil))
	managed.Storage = terms("database", "")
	managed.Retention = rp.Retention{Kind: "with_object", Text: tx(Sites, "retention") + " " + tx(Sites, "retention_history", lang.Params{"days": v.HistoryDays})}
	if v.HistoryDays == 0 {
		managed.Retention.Text = tx(Sites, "retention") + " " + tx(Sites, "retention_history_forever")
	}
	managed.Retention.Setting = where["where"].(string)
	managed.Deletion = rp.Term{Term: "with_object", Text: tx(Sites, "deletion")}

	repository := base(Repository, "files")
	repository.Origin = terms("admin", tx(Repository, "origin"))
	repository.Storage = terms("database", "", "files", lang.T("privacy.storage_data_dir", nil))
	repository.Retention = rp.Retention{Kind: "forever", Text: tx(Repository, "retention")}
	repository.Deletion = rp.Term{Term: "manual", Text: tx(Repository, "deletion")}
	repository.Transfer = append(repository.Transfer, rp.Transfer{Recipient: sites, Kind: "own_application", Data: tx(Repository, "transfer_data"), Purpose: tx(Repository, "transfer_purpose"), Location: "unknown", State: "active"})

	fetched := base(Fetched, "files")
	fetched.Origin = terms("external", lang.T("privacy.origin_sites", nil))
	fetched.Storage = terms("database", "", "files", lang.T("privacy.storage_data_dir", nil))
	fetched.Retention = days(v.FetchedDays, "created", tx(Fetched, "retention", lang.Params{"days": v.FetchedDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	fetched.Deletion = deletionFor(v.FetchedDays, lang.T("privacy.deletion_daily", nil))

	backups := base(Backups, "content")
	backups.Origin = terms("external", lang.T("privacy.origin_sites", nil))
	backups.Storage = terms("database", "", "files", lang.T("privacy.storage_data_dir", nil))
	backups.Retention = days(v.BackupDays, "created", tx(Backups, "retention", lang.Params{"days": v.BackupDays, "where": where["where"]}), lang.T("privacy.retention_forever", where))
	backups.Deletion = deletionFor(v.BackupDays, lang.T("privacy.deletion_daily", nil))
	for _, st := range v.Storages {
		t := storageRecipient(st)
		if st.Backups {
			t.Data, t.Purpose = tx(Backups, "transfer_storage_data"), tx(Backups, "transfer_storage_purpose")
			backups.Transfer = append(backups.Transfer, t)
		}
		if st.Repository {
			t.Data, t.Purpose = tx(Repository, "transfer_storage_data"), tx(Repository, "transfer_storage_purpose")
			repository.Transfer = append(repository.Transfer, t)
		}
	}
	if len(backups.Transfer) > 0 {
		backups.Storage = append(backups.Storage, terms("external", tx(Backups, "storage_external"))...)
	}

	coupling := base(Coupling, "technical")
	coupling.Origin = terms("admin", "", "system", "")
	coupling.Storage = terms("database", "")
	coupling.Retention = rp.Retention{Kind: "with_object", Text: tx(Coupling, "retention")}
	coupling.Deletion = rp.Term{Term: "manual", Text: lang.T("privacy.deletion_admins", nil)}
	if v.Coupled {
		managed.Transfer = append(managed.Transfer, rp.Transfer{Recipient: coupled, Kind: "own_application", Data: tx(Sites, "transfer_data"), Purpose: tx(Sites, "transfer_purpose"), Location: "unknown", State: "active"})
		repository.Transfer = append(repository.Transfer, rp.Transfer{Recipient: coupled, Kind: "own_application", Data: tx(Repository, "transfer_coupled_data"), Purpose: tx(Repository, "transfer_purpose"), Location: "unknown", State: "active"})
		coupling.Transfer = append(coupling.Transfer, rp.Transfer{Recipient: coupled, Kind: "own_application", Data: tx(Coupling, "transfer_data"), Purpose: tx(Coupling, "transfer_purpose"), Location: "unknown", State: "active"})
	}

	passthrough := base(Passthrough, "content")
	passthrough.Origin = terms("external", lang.T("privacy.origin_sites", nil), "admin", "")
	passthrough.Storage = terms("memory", "", "files", tx(Passthrough, "storage_files"))
	passthrough.Retention = rp.Retention{Kind: "none", Text: tx(Passthrough, "retention")}
	passthrough.Deletion = rp.Term{Term: "automatic", Text: tx(Passthrough, "deletion")}
	passthrough.Transfer = append(passthrough.Transfer, rp.Transfer{Recipient: sites, Kind: "own_application", Data: tx(Passthrough, "transfer_data"), Purpose: tx(Passthrough, "transfer_purpose"), Location: "unknown", State: "active"})

	appLog := base(AppLog, "logs")
	appLog.Origin = terms("system", "")
	appLog.Storage = terms("stdout", "")
	appLog.Retention = rp.Retention{Kind: "environment", Text: lang.T("privacy.retention_environment", nil)}
	appLog.Deletion = rp.Term{Term: "environment", Text: ""}

	loginLog := base(LoginLog, "logs")
	loginLog.Origin = terms("system", "")
	loginLog.Storage = terms("log_file", tx(LoginLog, "storage"))
	loginLog.Retention = rp.Retention{Kind: "environment", Text: lang.T("privacy.retention_environment", nil)}
	loginLog.Deletion = rp.Term{Term: "environment", Text: ""}
	if !v.LoginLog {
		loginLog.State = "disabled"
		loginLog.Note = tx(LoginLog, "note_off")
	}

	browser := base(Browser, "sessions")
	browser.Origin = terms("system", "", "self", "")
	browser.Storage = terms("cookie", tx(Browser, "storage_cookie"), "browser", tx(Browser, "storage_browser"))
	hours, unit = rp.Hours(v.SessionHours)
	browser.Retention = rp.Retention{Kind: "period", Value: hours, Unit: unit, From: "created", Text: tx(Browser, "retention", lang.Params{"hours": v.SessionHours})}
	browser.Deletion = rp.Term{Term: "automatic", Text: tx(Browser, "deletion")}

	external := base(External, "technical")
	external.Origin = terms("system", "")
	external.Storage = terms("database", tx(External, "storage"))
	external.Retention = rp.Retention{Kind: "with_object", Text: tx(External, "retention")}
	external.Deletion = rp.Term{Term: "automatic", Text: tx(External, "deletion")}
	external.Transfer = append(external.Transfer,
		rp.Transfer{Recipient: "WordPress.org", Kind: "external_api", Data: tx(External, "transfer_wporg_data"), Purpose: tx(External, "transfer_wporg_purpose"), Location: "third_country", Country: "USA", State: "active"},
		rp.Transfer{Recipient: sites, Kind: "own_application", Data: tx(External, "transfer_sites_data"), Purpose: tx(External, "transfer_sites_purpose"), Location: "unknown", State: "active"})
	if v.Advisories {
		external.Transfer = append(external.Transfer, rp.Transfer{Recipient: "CERT-Bund", Kind: "external_api", Data: tx(External, "transfer_server_data"), Purpose: tx(External, "transfer_advisories_purpose"), Location: "eu", State: "active"})
	}
	if v.PluginVulns {
		external.Transfer = append(external.Transfer, rp.Transfer{Recipient: "WPVulnerability", Kind: "external_api", Data: tx(External, "transfer_wporg_data"), Purpose: tx(External, "transfer_vulns_purpose"), Location: "unknown", State: "active"})
	}
	if v.Sources {
		external.Transfer = append(external.Transfer, rp.Transfer{Recipient: tx(External, "transfer_sources_recipient"), Kind: "external_api", Data: tx(External, "transfer_server_data"), Purpose: tx(External, "transfer_sources_purpose"), Location: "unknown", State: "active"})
	}
	if v.SignIn {
		external.Persons = append(external.Persons, tx(External, "persons_sign_in"))
		data := tx(External, "transfer_provider_data")
		if v.Directory {
			data += " " + tx(External, "transfer_directory_data")
		}
		external.Transfer = append(external.Transfer, rp.Transfer{Recipient: v.Issuer, Kind: "identity_provider", Data: data, Purpose: tx(External, "transfer_provider_purpose"), Location: "unknown", State: "active"})
	}

	environment := base(Environment, "environment")
	environment.Origin = terms("other", tx(Environment, "origin"))
	environment.Storage = terms("external", tx(Environment, "storage"))
	environment.Retention = rp.Retention{Kind: "environment", Text: lang.T("privacy.retention_environment", nil)}
	environment.Deletion = rp.Term{Term: "environment", Text: ""}

	return []rp.Category{managed, backups, passthrough, accounts, credentials, mail, repository, fetched, audit, jobs, notes, activity, appLog, loginLog, sessions, browser, configuration, coupling, external, environment}
}
