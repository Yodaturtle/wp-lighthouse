package privacy

// NotPersonal marks a column that describes things, not people.
const NotPersonal = "-"

// columns classifies every column of the database: the category of the report it belongs to,
// or NotPersonal. A test compares this map with the schema, so a new column cannot be added
// without deciding where it belongs.
var columns = map[string]map[string]string{
	"access_tokens": {
		"id": NotPersonal, "name": Coupling, "token_hash": NotPersonal, "level": NotPersonal, "login": NotPersonal, "group_ids": NotPersonal,
		"expires_at": NotPersonal, "created_at": Coupling, "created_by": Coupling, "last_used_at": Coupling, "last_used_ip": Coupling,
		"packages": NotPersonal, "sites": NotPersonal, "repo": NotPersonal,
	},
	"advisories": {
		"name": NotPersonal, "title": NotPersonal, "severity": NotPersonal, "status": NotPersonal, "published": NotPersonal, "released": NotPersonal,
		"summary": NotPersonal, "url": NotPersonal, "cves": NotPersonal, "products": NotPersonal, "first_seen": NotPersonal,
	},
	"audit_log": {
		"id": NotPersonal, "ts": Audit, "actor": Audit, "ip": Audit, "action": Audit, "target": Audit, "detail": Audit,
	},
	"backup_codes": {"user_id": Credentials, "code_hash": Credentials, "used_at": Credentials},
	"bundle_items": {
		"bundle_id": NotPersonal, "position": NotPersonal, "source": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "version": NotPersonal,
	},
	"bundles": {
		"id": NotPersonal, "name": NotPersonal, "note": NotPersonal, "created_at": Repository, "created_by": Repository,
		"updated_at": Repository, "updated_by": Repository,
	},
	"categories": {"id": NotPersonal, "name": NotPersonal},
	"download_tokens": {
		"token_hash": NotPersonal, "site_id": NotPersonal, "version_id": NotPersonal, "expires_at": NotPersonal, "uses": NotPersonal,
	},
	"foreign_ignores": {"site_id": NotPersonal, "kind": NotPersonal, "key": NotPersonal, "at": NotPersonal},
	"job_items": {
		"id": NotPersonal, "job_id": NotPersonal, "site_id": NotPersonal, "site_name": NotPersonal, "command": Jobs, "args": Jobs, "label": Jobs,
		"status": NotPersonal, "message": Jobs, "started_at": Jobs, "finished_at": Jobs, "nonce": NotPersonal,
	},
	"jobs": {
		"id": NotPersonal, "kind": NotPersonal, "title": Jobs, "created_by": Jobs, "created_at": Jobs, "finished_at": Jobs, "notified": NotPersonal,
	},
	"mail_log": {
		"id": NotPersonal, "created_at": Mail, "updated_at": Mail, "trigger": Mail, "actor": Mail, "ref": Mail, "from_addr": Mail, "from_name": Mail,
		"to_addr": Mail, "cc_addr": Mail, "bcc_addr": Mail, "reply_to": Mail, "subject": Mail, "message_id": Mail, "method": NotPersonal,
		"mode": NotPersonal, "status": NotPersonal, "attempts": NotPersonal, "response": Mail, "attachments": Mail,
	},
	"mail_queue": {"log_id": NotPersonal, "body": Mail, "next_at": NotPersonal},
	"oidc_states": {
		"state": Sessions, "nonce": Sessions, "verifier": Sessions, "purpose": NotPersonal, "session_hash": Sessions, "expires_at": NotPersonal,
	},
	"passkeys": {
		"id": NotPersonal, "user_id": Credentials, "credential_id": Credentials, "name": Credentials, "credential": Credentials,
		"created_at": Credentials, "last_used_at": Credentials,
	},
	"plugin_docs": {
		"id": NotPersonal, "plugin_id": NotPersonal, "filename": Repository, "stored": NotPersonal, "size": NotPersonal,
		"uploaded_by": Repository, "uploaded_at": Repository,
	},
	"plugin_sources": {
		"plugin_id": NotPersonal, "url": NotPersonal, "auto": NotPersonal, "limit_mb": NotPersonal, "etag": NotPersonal, "modified": NotPersonal,
		"size": NotPersonal, "sha256": NotPersonal, "checked_at": NotPersonal, "fetched_at": NotPersonal, "state": NotPersonal, "message": NotPersonal,
		"created_at": Repository, "created_by": Repository,
	},
	"plugin_versions": {
		"id": NotPersonal, "plugin_id": NotPersonal, "version": NotPersonal, "filename": NotPersonal, "sha256": NotPersonal, "size": NotPersonal,
		"signature": NotPersonal, "requires_wp": NotPersonal, "requires_php": NotPersonal, "changelog": NotPersonal, "stage": NotPersonal,
		"uploaded_by": Repository, "uploaded_at": Repository, "released_by": Repository, "released_at": Repository, "name": NotPersonal,
		"remote_version_id": NotPersonal, "withdrawn_at": Repository, "withdrawn_by": Repository,
	},
	"plugin_vuln_checks": {"slug": NotPersonal, "checked_at": NotPersonal, "failed": NotPersonal},
	"plugin_vulns":       {"slug": NotPersonal, "id": NotPersonal, "data": NotPersonal},
	"plugins": {
		"id": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "description": NotPersonal, "author": Repository, "category_id": NotPersonal,
		"tags": NotPersonal, "notes": Repository, "created_at": NotPersonal, "remote_id": NotPersonal, "received_from": NotPersonal,
		"archived_at": NotPersonal, "archived_by": Repository,
		"successor_id": NotPersonal, "successor_at": NotPersonal, "successor_by": Repository, "kind": NotPersonal,
	},
	"remote_instances": {
		"id": NotPersonal, "name": NotPersonal, "url": NotPersonal, "token": NotPersonal, "group_id": NotPersonal, "remote_instance_id": NotPersonal,
		"remote_name": NotPersonal, "remote_version": NotPersonal, "synced_at": NotPersonal, "last_error": NotPersonal, "created_at": NotPersonal,
		"packages": NotPersonal, "use_sites": NotPersonal, "use_repo": NotPersonal, "grant_sites": NotPersonal, "grant_repo": NotPersonal,
		"repo_note": NotPersonal, "push_mode": NotPersonal, "push_note": NotPersonal, "skipped": NotPersonal,
	},
	"remote_push_plugins": {"remote_id": NotPersonal, "plugin_id": NotPersonal},
	"remote_pushed":       {"remote_id": NotPersonal, "version_id": NotPersonal, "stage": NotPersonal, "error": NotPersonal, "at": NotPersonal},
	"role_mappings": {
		"id": NotPersonal, "claim_value": NotPersonal, "right_name": NotPersonal, "group_id": NotPersonal, "kc_type": NotPersonal,
		"kc_id": NotPersonal, "kc_missing": NotPersonal, "provider_id": NotPersonal, "include_children": NotPersonal, "source": NotPersonal,
	},
	"identity_providers": {"id": NotPersonal, "profile": NotPersonal, "created_at": NotPersonal},
	"account_links": {
		"user_id": Accounts, "provider_id": Accounts, "subject": Accounts, "linked_at": Accounts, "orphaned_at": Accounts,
		"orphan_reason": Accounts, "grants": Accounts,
	},
	"scan_exceptions": {
		"id": NotPersonal, "site_id": NotPersonal, "key": NotPersonal, "path": NotPersonal, "created_by": Sites, "created_at": Sites, "note": Sites,
	},
	"schema_migrations": {"version": NotPersonal, "applied_at": NotPersonal},
	"seen_nonces":       {"site_id": NotPersonal, "nonce": NotPersonal, "expires_at": NotPersonal},
	"sessions": {
		"token": Sessions, "data": Sessions, "expiry": Sessions, "ref": Sessions, "user_id": Sessions, "provider_sid": Sessions,
		"created_at": Sessions, "ip": Sessions, "user_agent": Sessions,
	},
	"settings": {"key": NotPersonal, "value": Configuration},
	"site_findings": {
		"site_id": NotPersonal, "key": NotPersonal, "first_seen": NotPersonal, "accepted_at": Sites, "accepted_by": Sites, "note": Sites,
		"decision": NotPersonal, "basis": NotPersonal,
	},
	"site_plugin_history": {
		"id": NotPersonal, "site_id": NotPersonal, "file": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "version": NotPersonal,
		"seen_at": NotPersonal, "after_at": NotPersonal, "files_at": NotPersonal, "baseline": NotPersonal, "ended_at": NotPersonal, "ended": NotPersonal,
	},
	"site_finding_history": {
		"id": NotPersonal, "site_id": NotPersonal, "key": NotPersonal, "title": NotPersonal, "severity": NotPersonal, "source": NotPersonal,
		"ref": NotPersonal, "detail": NotPersonal, "url": NotPersonal, "published": NotPersonal, "first_seen": NotPersonal, "ended_at": NotPersonal,
		"reason": NotPersonal, "decision": NotPersonal, "fixed": NotPersonal,
	},
	"site_version_history": {
		"id": NotPersonal, "site_id": NotPersonal, "kind": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "version": NotPersonal,
		"seen_at": NotPersonal, "after_at": NotPersonal, "baseline": NotPersonal, "ended_at": NotPersonal, "ended": NotPersonal,
	},
	"gateways": {
		"id": NotPersonal, "name": NotPersonal, "url": NotPersonal, "secret": NotPersonal, "created_at": Sites, "created_by": Sites,
		"checked_at": NotPersonal, "check_error": NotPersonal, "version": NotPersonal, "allow": NotPersonal, "allow_note": NotPersonal, "extra": NotPersonal,
	},
	"site_privacy": {
		"site_id": NotPersonal, "slug": NotPersonal, "title": NotPersonal, "version": NotPersonal, "content": NotPersonal, "hash": NotPersonal,
		"fetched_at": NotPersonal, "changed_at": NotPersonal, "structure": NotPersonal, "problems": NotPersonal,
	},
	"site_privacy_fetch": {
		"site_id": NotPersonal, "tried_at": NotPersonal, "ok_at": NotPersonal, "error": NotPersonal,
	},
	"site_recovery": {
		"site_id": NotPersonal, "secret": NotPersonal, "fingerprint": NotPersonal, "created_at": Sites, "created_by": Sites,
		"used_at": Sites, "used_by": Sites,
	},
	"site_groups": {
		"id": NotPersonal, "name": NotPersonal, "created_at": NotPersonal, "auto_scope": NotPersonal, "backup_on": NotPersonal, "backup_weekday": NotPersonal, "backup_hour": NotPersonal, "backup_last_run": NotPersonal, "backup_keep": NotPersonal, "auto_weekday": NotPersonal,
		"auto_hour": NotPersonal, "auto_last_run": NotPersonal, "notify_to": Configuration, "backup_storage": NotPersonal, "security_on": NotPersonal, "vulns_on": NotPersonal,
	},
	"site_plugins": {
		"site_id": NotPersonal, "file": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "version": NotPersonal, "active": NotPersonal,
		"update_version": NotPersonal, "source": NotPersonal, "modified_at": NotPersonal, "uri": NotPersonal,
	},
	"site_security": {
		"site_id": NotPersonal, "findings": NotPersonal, "passed": NotPersonal, "probe": NotPersonal, "probe_at": NotPersonal, "scan_at": NotPersonal,
		"evaluated_at": NotPersonal, "passed_list": NotPersonal, "covered": NotPersonal,
	},
	"site_themes": {
		"site_id": NotPersonal, "slug": NotPersonal, "name": NotPersonal, "version": NotPersonal, "active": NotPersonal, "update_version": NotPersonal, "source": NotPersonal,
	},
	"sites": {
		"pair_auto": NotPersonal,
		"route":     NotPersonal,
		"id":        NotPersonal, "name": NotPersonal, "url": NotPersonal, "endpoint": NotPersonal, "group_id": NotPersonal, "channel": NotPersonal,
		"status": NotPersonal, "mode": NotPersonal, "site_key": NotPersonal, "pairing_code_hash": NotPersonal, "pairing_expires_at": NotPersonal,
		"requested_caps": NotPersonal, "hide_tech_user": NotPersonal, "caps": NotPersonal, "wp_version": NotPersonal, "php_version": NotPersonal,
		"connector_version": NotPersonal, "report": Sites, "report_at": NotPersonal, "last_seen_at": NotPersonal, "last_error": NotPersonal,
		"last_error_at": NotPersonal, "notes": Sites, "created_at": Sites, "created_by": Sites, "core_update": NotPersonal,
		"translation_updates": NotPersonal, "security_findings": NotPersonal, "http_state": NotPersonal, "http_status": NotPersonal,
		"http_error": NotPersonal, "http_ms": NotPersonal, "http_fails": NotPersonal, "http_since": NotPersonal, "http_checked_at": NotPersonal,
		"cert_expires_at": NotPersonal, "cert_warned_for": NotPersonal, "remote_id": NotPersonal, "remote_site_id": NotPersonal,
		"remote_level": NotPersonal, "remote_login": NotPersonal, "last_poll_at": NotPersonal, "site_mode": NotPersonal, "probe_mode": NotPersonal,
		"backup_at": NotPersonal, "backup_by": NotPersonal, "backup_tools": NotPersonal, "site_uid": NotPersonal, "inventory_hours": NotPersonal, "probe_keyword": NotPersonal, "security_on": NotPersonal, "vulns_on": NotPersonal, "comments": NotPersonal,
	},
	"update_ignores": {
		"id": NotPersonal, "site_id": NotPersonal, "kind": NotPersonal, "slug": NotPersonal, "version": NotPersonal, "note": Sites, "created_by": Sites, "created_at": NotPersonal,
	},
	"backups": {
		"id": NotPersonal, "site_id": NotPersonal, "site_name": NotPersonal, "site_url": NotPersonal, "status": NotPersonal, "folder": Backups,
		"db_size": NotPersonal, "db_sha256": NotPersonal, "tables": NotPersonal, "row_count": NotPersonal, "files_size": NotPersonal, "files_sha256": NotPersonal,
		"files": NotPersonal, "left_out": NotPersonal, "notes": Backups, "created_by": Backups, "created_at": Backups, "finished_at": NotPersonal,
		"site_prefix": NotPersonal, "site_home": NotPersonal, "site_root": NotPersonal, "site_wp": NotPersonal, "origin": NotPersonal,
		"encrypted": NotPersonal, "secret": NotPersonal, "bundle_size": NotPersonal, "bundle_sha256": NotPersonal,
		"format": NotPersonal, "pool": NotPersonal, "new_bytes": NotPersonal, "sent_bytes": NotPersonal, "damaged": NotPersonal, "checked_at": NotPersonal,
		"place": NotPersonal, "place_error": NotPersonal,
	},
	"backup_objects": {
		"pool": NotPersonal, "sealed": NotPersonal, "hash": NotPersonal, "size": NotPersonal, "stored": NotPersonal, "created_at": NotPersonal,
		"remote": NotPersonal,
	},
	"backup_pools": {"pool": NotPersonal, "storage_id": NotPersonal, "remote": NotPersonal},
	"storages": {
		"id": NotPersonal, "name": NotPersonal, "kind": NotPersonal, "group_id": NotPersonal, "config": Configuration, "secret": Configuration,
		"repository": NotPersonal, "checked_at": NotPersonal, "check_error": NotPersonal, "created_by": Configuration, "created_at": Configuration,
	},
	"backup_keys": {"pool": NotPersonal, "secret": NotPersonal, "created_at": NotPersonal},
	"site_backup_settings": {
		"site_id": NotPersonal, "schedule": NotPersonal, "weekday": NotPersonal, "hour": NotPersonal, "keep": NotPersonal, "encrypt": NotPersonal,
		"secret": NotPersonal, "last_run": NotPersonal, "storage": NotPersonal,
	},
	"fetched_files": {
		"item_id": NotPersonal, "job_id": NotPersonal, "site_id": NotPersonal, "site_name": NotPersonal, "name": Fetched, "size": NotPersonal, "sha256": NotPersonal,
		"file": Fetched, "created_by": Fetched, "created_at": Fetched,
	},
	"notification_seen": {"user_id": Accounts, "seen_id": Accounts},
	"site_activity": {
		"id": NotPersonal, "site_id": NotPersonal, "site_name": Activity, "seq": NotPersonal, "ref": NotPersonal, "ts": Activity, "kind": Activity,
		"cat": Activity, "actor": Activity, "via": Activity, "object_type": Activity, "object_id": Activity, "object": Activity, "data": Activity,
		"diff": NotPersonal, "fetched_at": Activity,
	},
	"site_activity_state": {"site_id": NotPersonal, "seq": NotPersonal, "head": NotPersonal, "fetched_at": NotPersonal, "error": NotPersonal},
	"activity_rules": {
		"id": NotPersonal, "name": Configuration, "enabled": Configuration, "scope": Configuration, "groups": Configuration, "sites": Configuration,
		"cats": Configuration, "users_mode": Configuration, "users": Activity, "skip_lighthouse": Configuration, "delivery": Configuration,
		"hour": Configuration, "recipients": Configuration, "digest_from": NotPersonal, "digest_at": NotPersonal, "created_by": Configuration, "created_at": Configuration,
		"group_id": Configuration,
	},
	"activity_rule_remote": {"rule_id": NotPersonal, "site_id": NotPersonal, "seq": NotPersonal},
	"notifications": {
		"id": NotPersonal, "ts": Notifications, "event": Notifications, "level": Notifications, "site_id": Notifications, "site_name": Notifications,
		"subject": Notifications, "body": Notifications, "actor": Notifications, "ref": NotPersonal, "group_ref": NotPersonal,
	},
	"hidden_items": {"user_id": Accounts, "kind": Accounts, "ref": Accounts, "created_at": Accounts},
	"user_prefs":   {"user_id": Accounts, "data": Accounts},
	"users": {
		"id": Accounts, "kind": Accounts, "subject": Accounts, "username": Accounts, "display_name": Accounts, "email": Accounts,
		"password_hash": Credentials, "totp_secret": Credentials, "disabled": Accounts, "created_at": Accounts, "last_login_at": Accounts,
		"totp_enabled": Credentials, "totp_last_step": Credentials, "webauthn_handle": Credentials, "rights": Accounts, "language": Accounts,
		"factor_exempt": Accounts,
	},
	"webauthn_ceremonies": {"id": NotPersonal, "kind": NotPersonal, "user_id": Credentials, "data": Credentials, "expires_at": NotPersonal},
	"wporg_status":        {"slug": NotPersonal, "last_updated": NotPersonal, "closed": NotPersonal, "reason": NotPersonal, "checked_at": NotPersonal},
}

// Unclassified returns the columns of the given schema that the map above does not know and
// the entries of the map the schema no longer has, as "table.column".
func Unclassified(schema map[string][]string) (missing, stale []string) {
	for table, cols := range schema {
		for _, col := range cols {
			if _, ok := columns[table][col]; !ok {
				missing = append(missing, table+"."+col)
			}
		}
	}
	for table, cols := range columns {
		have := map[string]bool{}
		for _, col := range schema[table] {
			have[col] = true
		}
		for col := range cols {
			if !have[col] {
				stale = append(stale, table+"."+col)
			}
		}
	}
	return missing, stale
}

// ColumnCategories lists the categories the column map points to.
func ColumnCategories() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, cols := range columns {
		for _, category := range cols {
			if category != NotPersonal && !seen[category] {
				seen[category] = true
				out = append(out, category)
			}
		}
	}
	return out
}
