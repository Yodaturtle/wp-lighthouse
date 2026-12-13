package app

import (
	"lighthouse/internal/lang"
	"strings"
	"time"
)

const insideOnly = "@checks.inside_only"

// evaluateSecurity turns everything known about a site into findings. It also counts the
// checks that could be evaluated and found nothing.
func evaluateSecurity(in secInput) (findings []Finding, passed []string) {
	add := func(key, detail string, severity ...string) {
		c := securityChecks[securityIndex[key]]
		f := Finding{Key: key, Severity: c.Severity, Title: c.Title, Detail: detail, Why: c.Why, Fix: c.Fix}
		if len(severity) > 0 {
			f.Severity = severity[0]
		}
		findings = append(findings, f)
	}
	// check records the outcome of one evaluated check.
	check := func(key string, hit bool, detail string, severity ...string) {
		if hit {
			add(key, detail, severity...)
		} else {
			passed = append(passed, key)
		}
	}
	sec, info, scan, probe := in.rep.Security, in.rep.SecurityInfo, in.rep.Scan, in.probe
	outside := probe != nil && probe.Reachable
	fact := func(key string) (value, known bool) {
		value, known = sec[key]
		return
	}

	// Backups, as far as a backup plugin the connector can read records them.
	if tools := in.rep.Backups; len(tools) > 0 {
		at, by := LatestBackup(tools)
		days := in.backupDays
		if days <= 0 {
			days = DefaultBackupMaxAge
		}
		var names, failed []string
		remoteKnown, remote := false, false
		for _, t := range tools {
			names = append(names, reportText(t.Name, 40))
			if t.OK != nil && !*t.OK && t.Last > at {
				failed = append(failed, reportText(t.Name, 40))
			}
			if t.Remote != nil {
				remoteKnown = true
				remote = remote || *t.Remote
			}
		}
		switch {
		case at == 0 && len(failed) > 0:
			check("backup_missing", true, lang.Ref("checks.backup_none_failed", lang.Params{"tools": names, "failed": failed}))
		case at == 0:
			check("backup_missing", true, lang.Ref("checks.backup_none", lang.Params{"tools": names}))
		case len(failed) > 0:
			age := in.now.Unix() - at
			check("backup_missing", age > int64(days)*86400, lang.Ref("checks.backup_last_failed", lang.Params{"age": ageText(age), "tool": reportText(by, 40), "failed": failed}))
		default:
			age := in.now.Unix() - at
			check("backup_missing", age > int64(days)*86400, lang.Ref("checks.backup_last", lang.Params{"age": ageText(age), "tool": reportText(by, 40)}))
		}
		if at > 0 && remoteKnown {
			check("backup_local", !remote, strings.Join(names, ", "))
		}
	}

	if v, ok := fact("https"); ok {
		check("no_https", !v, "")
	}
	// files records a finding of the file check: the files without the excepted ones.
	files := func(key string, names []string, total int, info []FindingFile, method, suffix string) {
		if total < len(names) {
			total = len(names)
		}
		byPath := map[string]FindingFile{}
		for _, f := range info {
			byPath[f.Path] = f
		}
		var left []FindingFile
		var paths []string
		excepted := 0
		for _, name := range names {
			if ExceptionMatches(in.except[exceptionKey(key)], name) {
				excepted++
				continue
			}
			f := byPath[name]
			f.Path = reportText(name, 300)
			if f.Size < 0 || f.Modified < 0 {
				f.Size, f.Modified = 0, 0
			}
			left, paths = append(left, f), append(paths, f.Path)
		}
		total -= excepted
		if total <= 0 {
			passed = append(passed, key)
			return
		}
		detail := listNames(paths, total)
		if suffix == "partial" {
			detail = lang.Ref("checks.partial", lang.Params{"list": detail})
		}
		add(key, detail)
		f := &findings[len(findings)-1]
		f.Files, f.Method, f.Excepted = left, method, excepted
	}
	if scan != nil && scan.CoreChecked {
		editions := "@checks.editions_one"
		if len(scan.CoreEditions) > 0 {
			list := scan.CoreEditions
			if len(list) > 4 {
				list = list[:4]
			}
			for i := range list {
				list[i] = reportText(list[i], 20)
			}
			editions = lang.Ref("checks.editions_many", lang.Params{"list": list})
		}
		files("core_modified", scan.Modified, scan.ModifiedCount, nil, lang.Ref("checks.method_core_modified", lang.Params{"version": reportText(scan.Version, 20), "editions": editions}), "")
		files("core_unknown", scan.Unknown, scan.UnknownCount, nil, "@checks.method_core_unknown", "")
	}
	if scan != nil && scan.At > 0 {
		suffix := ""
		if !scan.UploadsChecked && scan.UploadsCount > 0 {
			suffix = "partial"
		}
		if scan.UploadsExec != "" {
			// Since connector 0.14 each file comes with its judgement: suspicious by its content,
			// of unknown origin, or in the folder of an installed plugin or theme.
			byClass := map[string][]FindingFile{}
			names := map[string][]string{}
			for _, f := range scan.UploadsFiles {
				cls := f.Class
				if cls != "plugin" && cls != "unknown" {
					cls = "suspicious"
				}
				f.Class = cls
				f.Note = uploadNote(f)
				byClass[cls] = append(byClass[cls], f)
				names[cls] = append(names[cls], f.Path)
			}
			count := func(cls string) int {
				if n := scan.UploadsCounts[cls]; n > len(names[cls]) {
					return n
				}
				return len(names[cls])
			}
			method := "@checks.method_uploads"
			files("uploads_php", names["suspicious"], count("suspicious"), byClass["suspicious"], method, suffix)
			files("uploads_php_unknown", names["unknown"], count("unknown"), byClass["unknown"], "@checks.method_uploads_unknown", suffix)
			switch scan.UploadsExec {
			case "no":
				// Files of plugins that cannot run are no finding.
				passed = append(passed, "uploads_php_plugin", "uploads_exec")
			default:
				files("uploads_php_plugin", names["plugin"], count("plugin"), byClass["plugin"], method, suffix)
				if scan.UploadsExec == "yes" {
					add("uploads_exec", "")
					f := &findings[len(findings)-1]
					f.Method = "@checks.method_uploads_exec"
				}
			}
		} else {
			files("uploads_php", scan.UploadsPHP, scan.UploadsCount, scan.UploadsFiles, "@checks.method_uploads_old", suffix)
		}
	}
	// confirmed: the look from outside asked the addresses every WordPress serves. What only an
	// attacker would ask for from outside (copies of wp-config.php, the debug log, the listing
	// of the uploads) the connector looks at from inside, so that no protection system of a
	// hosting provider takes Lighthouse for a scanner.
	confirmed := outside && (probe.Level == ProbeStandard || probe.Level == ProbeFull)
	_, modern := fact("author_pages")
	if v, ok := fact("config_backup"); ok && modern {
		check("config_backup", v, "@checks.found_in_site_dir")
	}
	debugPublic, _ := fact("debug_log_public")
	if _, ok := fact("debug_log_public"); ok {
		check("debug_log_public", debugPublic, "@checks.found_in_site_dir")
	}
	if v, ok := fact("dir_listing"); ok {
		check("dir_listing", v, "")
	}
	if confirmed {
		check("author_enum", probe.AuthorEnum, "")
		detail := ""
		if probe.RestUsers > 0 {
			detail = lang.Ref("checks.accounts_visible", lang.Params{"count": probe.RestUsers})
		}
		check("rest_users", probe.RestUsers > 0, detail)
	} else if modern {
		// Without that look the site says from inside what it knows. That is the setting, not
		// proof that a visitor gets through, so it weighs less.
		if v, ok := fact("rest_user_listing"); ok {
			check("rest_users", v, insideOnly, SevLow)
		}
		if v, ok := fact("author_pages"); ok {
			check("author_enum", v, insideOnly)
		}
	}
	if outside {
		check("headers", len(probe.MissingHeaders) > 0, strings.Join(probe.MissingHeaders, ", "))
		// Plugins and themes with routes open to visitors, while the REST API is for signed-in users only.
		if rest := in.rep.Rest; rest != nil {
			open := map[string]bool{}
			for _, ns := range rest.Open {
				open[ns] = true
			}
			var blocked []string
			for _, o := range rest.Owners {
				if o.Kind == "core" || o.Public == 0 {
					continue
				}
				allowed := false
				for _, ns := range o.Namespaces {
					allowed = allowed || open[ns]
				}
				if !allowed {
					blocked = append(blocked, o.Name)
				}
			}
			check("rest_blocked", rest.OnlySignedIn && len(blocked) > 0, listNames(blocked, len(blocked)))
		}
	}
	evaluateProxy(in, check)
	// XML-RPC: confirmed from outside it weighs more than the bare setting.
	if v, ok := fact("xmlrpc"); ok || confirmed {
		switch {
		case confirmed && probe.XMLRPC && (v || !ok):
			add("xmlrpc", "@checks.reachable_outside")
		case confirmed:
			passed = append(passed, "xmlrpc")
		case v:
			add("xmlrpc", insideOnly, SevLow)
		default:
			passed = append(passed, "xmlrpc")
		}
	}
	if branch, end, known := phpSupportEnd(in.rep.PHPVersion); known {
		when := lang.Date(end)
		switch {
		case in.now.After(end):
			add("php_eol", lang.Ref("checks.php_ended", lang.Params{"branch": branch, "date": when}))
		case end.Sub(in.now) < 90*24*time.Hour:
			add("php_eol_soon", lang.Ref("checks.php_ends", lang.Params{"branch": branch, "date": when}))
		default:
			passed = append(passed, "php_eol")
		}
	}
	if in.wporg != nil {
		var closed, stale []string
		for _, p := range in.plugins {
			// A closed plugin no longer shows up in the update data of a site, so plugins of
			// unknown origin are looked up as well. Plugins from the own repository never are.
			st, ok := in.wporg[p.Slug]
			if !ok || (p.Source != "wporg" && p.Source != "other") {
				continue
			}
			switch {
			case st.Closed:
				name := p.Name
				if st.Reason != "" {
					name = lang.Ref("checks.name_reason", lang.Params{"name": p.Name, "reason": st.Reason})
				}
				closed = append(closed, name)
			case p.Source == "wporg" && st.LastUpdated > 0 && in.now.Sub(time.Unix(st.LastUpdated, 0)) > 2*365*24*time.Hour:
				stale = append(stale, lang.Ref("checks.last_update", lang.Params{"name": p.Name, "date": time.Unix(st.LastUpdated, 0).Format("01/2006")}))
			}
		}
		check("plugin_closed", len(closed) > 0, listNames(closed, 0))
		check("plugin_abandoned", len(stale) > 0, listNames(stale, 0))
	}
	if v, ok := fact("open_registration"); ok {
		role := ""
		if info != nil {
			role = info.DefaultRole
		}
		switch {
		case v && role != "" && role != "subscriber" && role != "customer":
			add("registration_role", lang.Ref("checks.default_role", lang.Params{"role": role}))
		case v:
			add("open_registration", "")
		default:
			passed = append(passed, "open_registration")
		}
	}
	{
		var parts []string
		if in.rep.CoreUpdate != "" {
			parts = append(parts, lang.Ref("jobs.label_core", lang.Params{"version": in.rep.CoreUpdate}))
		}
		n := 0
		for _, p := range in.plugins {
			if p.UpdateVersion != "" {
				n++
			}
		}
		if n == 1 {
			parts = append(parts, lang.Ref("checks.n_plugins", lang.Params{"count": n}))
		} else if n > 1 {
			parts = append(parts, lang.Ref("checks.n_plugins", lang.Params{"count": n}))
		}
		n = 0
		for _, t := range in.themes {
			if t.UpdateVersion != "" {
				n++
			}
		}
		if n == 1 {
			parts = append(parts, lang.Ref("checks.n_themes", lang.Params{"count": n}))
		} else if n > 1 {
			parts = append(parts, lang.Ref("checks.n_themes", lang.Params{"count": n}))
		}
		check("updates_pending", len(parts) > 0, lang.Ref("checks.list", lang.Params{"items": parts}))
	}
	// Updates other code hides from WordPress, and a site that stopped looking for updates.
	if w := in.rep.UpdateWatch; w != nil {
		var hidden []string
		for _, h := range w.Hidden {
			name := reportText(h.Name, 80)
			if h.Kind == "core" {
				name = "WordPress"
			}
			hidden = append(hidden, name+" "+reportText(h.Version, 30))
		}
		detail := ""
		if len(hidden) > 0 {
			detail = listNames(hidden, 0)
			if len(w.By) > 0 {
				var by []string
				for _, b := range w.By {
					by = append(by, reportText(b, 80))
				}
				detail = lang.Ref("checks.hidden_by", lang.Params{"list": detail, "by": listNames(by, 0)})
			}
		}
		check("updates_hidden", len(hidden) > 0, detail)
		stale := w.Age > 3*24*3600
		check("updates_stale", stale, lang.Ref("checks.stale_days", lang.Params{"days": w.Age / 86400}))
	}
	if v, ok := fact("exposed_files"); ok {
		detail := ""
		if info != nil {
			detail = strings.Join(info.ExposedFiles, ", ")
		}
		check("exposed_files", v, detail)
	}
	for _, key := range []string{"default_admin_name", "file_editor", "debug_display", "php_display_errors", "config_writable", "app_passwords", "auto_updates_off"} {
		if v, ok := fact(key); ok {
			check(key, v, "")
		}
	}
	if v, ok := fact("ai_connectors"); ok {
		detail := ""
		if info != nil {
			names := make([]string, 0, len(info.AIConnectors))
			for _, n := range info.AIConnectors {
				names = append(names, reportText(n, 40))
			}
			detail = strings.Join(names, ", ")
		}
		check("ai_connectors", v, detail)
	}
	if v, ok := fact("debug_log"); ok {
		// A log that is readable from outside is reported as the more serious finding only.
		check("debug_log", v && !debugPublic, "")
	}
	if in.site.CertExpiresAt > 0 {
		left := time.Unix(in.site.CertExpiresAt, 0).Sub(in.now)
		check("cert_expiring", left < CertWarnDays*24*time.Hour, lang.Ref("checks.valid_until", lang.Params{"date": lang.Date(time.Unix(in.site.CertExpiresAt, 0))}))
	}
	if info != nil {
		check("many_admins", info.AdminCount > 3, lang.Ref("checks.admin_count", lang.Params{"count": info.AdminCount}))
	}
	if v, ok := fact("stale_accounts"); ok {
		detail := ""
		if info != nil && info.Stale != nil {
			names := make([]string, 0, len(info.Stale.List))
			for _, n := range info.Stale.List {
				names = append(names, reportText(n, 60))
			}
			detail = lang.Ref("checks.stale_accounts_detail", lang.Params{"days": info.Stale.Days, "list": listNames(names, info.Stale.Count)})
		}
		check("stale_accounts", v, detail)
	}
	if v, ok := fact("dropins"); ok {
		var names []string
		var list []FindingFile
		if v && info != nil {
			for _, d := range info.Dropins {
				if len(names) >= 20 {
					break
				}
				path := reportText(d.Path, 80)
				if path == "" {
					continue
				}
				names = append(names, path)
				list = append(list, FindingFile{Path: path, Size: d.Size, Modified: d.Modified, Owner: reportText(d.Owner, 120)})
			}
		}
		files("dropins", names, len(names), list, "@checks.method_dropins", "")
	}
	if v, ok := fact("pingbacks"); ok {
		check("pingbacks", v, "")
	}
	{
		var inactive []string
		for _, p := range in.plugins {
			if !p.Active {
				inactive = append(inactive, p.Name)
			}
		}
		check("inactive_plugins", len(inactive) > 0, listNames(inactive, 0))
		inactive = nil
		for _, t := range in.themes {
			if !t.Active {
				inactive = append(inactive, t.Name)
			}
		}
		// One spare theme is what WordPress itself recommends.
		check("inactive_themes", len(inactive) > 1, listNames(inactive, 0))
	}
	return findings, passed
}
