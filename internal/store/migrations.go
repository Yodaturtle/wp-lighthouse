package store

// migrations are the steps of the schema, applied in order and exactly once. A released step is
// never changed; what has to be different later gets a step of its own.
var migrations = []string{`
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);

CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('local','oidc')),
  subject TEXT NOT NULL DEFAULT '',
  username TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  password_hash TEXT NOT NULL DEFAULT '',
  totp_secret TEXT NOT NULL DEFAULT '',
  disabled INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  last_login_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (kind, subject, username)
);

CREATE TABLE sessions (
  id_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  csrf TEXT NOT NULL,
  grants TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  stepup_at INTEGER NOT NULL DEFAULT 0,
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT ''
);

CREATE TABLE oidc_states (
  state TEXT PRIMARY KEY,
  nonce TEXT NOT NULL,
  verifier TEXT NOT NULL,
  purpose TEXT NOT NULL,
  session_hash TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL
);

CREATE TABLE site_groups (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);

CREATE TABLE role_mappings (
  id INTEGER PRIMARY KEY,
  claim_value TEXT NOT NULL,
  right_name TEXT NOT NULL CHECK (right_name IN ('read','update','manage','login','repository','sysadmin')),
  group_id INTEGER REFERENCES site_groups(id) ON DELETE CASCADE
);

CREATE TABLE sites (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  endpoint TEXT NOT NULL DEFAULT '',
  group_id INTEGER NOT NULL REFERENCES site_groups(id),
  channel TEXT NOT NULL DEFAULT 'stable' CHECK (channel IN ('test','stable')),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','unconfirmed','paired','disconnected')),
  mode TEXT NOT NULL DEFAULT 'push' CHECK (mode IN ('push','pull')),
  site_key TEXT NOT NULL DEFAULT '',
  pairing_code_hash TEXT NOT NULL DEFAULT '',
  pairing_expires_at INTEGER NOT NULL DEFAULT 0,
  requested_caps TEXT NOT NULL DEFAULT '[]',
  hide_tech_user INTEGER NOT NULL DEFAULT 0,
  caps TEXT NOT NULL DEFAULT '[]',
  wp_version TEXT NOT NULL DEFAULT '',
  php_version TEXT NOT NULL DEFAULT '',
  connector_version TEXT NOT NULL DEFAULT '',
  report TEXT NOT NULL DEFAULT '',
  report_at INTEGER NOT NULL DEFAULT 0,
  last_seen_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  last_error_at INTEGER NOT NULL DEFAULT 0,
  notes TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT ''
);

CREATE TABLE site_plugins (
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  file TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  version TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 0,
  update_version TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (site_id, file)
);
CREATE INDEX idx_site_plugins_slug ON site_plugins(slug);

CREATE TABLE site_themes (
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  version TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 0,
  update_version TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (site_id, slug)
);

CREATE TABLE seen_nonces (
  site_id TEXT NOT NULL,
  nonce TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (site_id, nonce)
);

CREATE TABLE categories (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE
);

CREATE TABLE plugins (
  id INTEGER PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  author TEXT NOT NULL DEFAULT '',
  category_id INTEGER REFERENCES categories(id) ON DELETE SET NULL,
  tags TEXT NOT NULL DEFAULT '',
  notes TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE TABLE plugin_versions (
  id INTEGER PRIMARY KEY,
  plugin_id INTEGER NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  version TEXT NOT NULL,
  filename TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  size INTEGER NOT NULL,
  signature TEXT NOT NULL,
  requires_wp TEXT NOT NULL DEFAULT '',
  requires_php TEXT NOT NULL DEFAULT '',
  changelog TEXT NOT NULL DEFAULT '',
  stage TEXT NOT NULL DEFAULT 'test' CHECK (stage IN ('test','stable')),
  uploaded_by TEXT NOT NULL DEFAULT '',
  uploaded_at INTEGER NOT NULL,
  released_by TEXT NOT NULL DEFAULT '',
  released_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (plugin_id, version)
);

CREATE TABLE download_tokens (
  token_hash TEXT PRIMARY KEY,
  site_id TEXT NOT NULL,
  version_id INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  uses INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE jobs (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE job_items (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  site_id TEXT NOT NULL,
  site_name TEXT NOT NULL,
  command TEXT NOT NULL,
  args TEXT NOT NULL DEFAULT '{}',
  label TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','ok','failed','skipped')),
  message TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_job_items_job ON job_items(job_id);
CREATE INDEX idx_job_items_status ON job_items(status);

CREATE TABLE audit_log (
  id INTEGER PRIMARY KEY,
  ts INTEGER NOT NULL,
  actor TEXT NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_audit_ts ON audit_log(ts);
`, `
ALTER TABLE sites ADD COLUMN core_update TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN translation_updates INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN security_findings INTEGER NOT NULL DEFAULT -1;
`, `
ALTER TABLE site_groups ADD COLUMN auto_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE site_groups ADD COLUMN auto_weekday INTEGER NOT NULL DEFAULT -1;
ALTER TABLE site_groups ADD COLUMN auto_hour INTEGER NOT NULL DEFAULT 3;
ALTER TABLE site_groups ADD COLUMN auto_last_run INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN http_state TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN http_status INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN http_error TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN http_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN http_fails INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN http_since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN http_checked_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN cert_expires_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN cert_warned_for INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN notified INTEGER NOT NULL DEFAULT 0;
`, `
CREATE TABLE access_tokens (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  token_hash TEXT NOT NULL UNIQUE,
  level INTEGER NOT NULL DEFAULT 1,
  login INTEGER NOT NULL DEFAULT 0,
  group_ids TEXT NOT NULL DEFAULT '[]',
  expires_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  last_used_at INTEGER NOT NULL DEFAULT 0,
  last_used_ip TEXT NOT NULL DEFAULT ''
);
CREATE TABLE remote_instances (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  url TEXT NOT NULL,
  token TEXT NOT NULL,
  group_id INTEGER NOT NULL REFERENCES site_groups(id),
  remote_instance_id TEXT NOT NULL DEFAULT '',
  remote_name TEXT NOT NULL DEFAULT '',
  remote_version TEXT NOT NULL DEFAULT '',
  synced_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
ALTER TABLE sites ADD COLUMN remote_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN remote_site_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN remote_level INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN remote_login INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_sites_remote ON sites(remote_id);
`, `
ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0;
`, `
ALTER TABLE role_mappings ADD COLUMN kc_type TEXT NOT NULL DEFAULT '';
ALTER TABLE role_mappings ADD COLUMN kc_id TEXT NOT NULL DEFAULT '';
ALTER TABLE role_mappings ADD COLUMN kc_missing INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN oidc_sid TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_sessions_sid ON sessions(oidc_sid);
`, `
ALTER TABLE sites ADD COLUMN last_poll_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN site_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE job_items ADD COLUMN nonce TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN packages INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote_instances ADD COLUMN packages INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN id_token TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE plugin_versions ADD COLUMN name TEXT NOT NULL DEFAULT '';
CREATE TABLE plugin_docs (
  id INTEGER PRIMARY KEY,
  plugin_id INTEGER NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  filename TEXT NOT NULL,
  stored TEXT NOT NULL,
  size INTEGER NOT NULL,
  uploaded_by TEXT NOT NULL,
  uploaded_at INTEGER NOT NULL
);
CREATE INDEX idx_plugin_docs ON plugin_docs(plugin_id);
`, `
CREATE TABLE site_security (
  site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
  findings TEXT NOT NULL DEFAULT '[]',
  passed INTEGER NOT NULL DEFAULT 0,
  probe TEXT NOT NULL DEFAULT '',
  probe_at INTEGER NOT NULL DEFAULT 0,
  scan_at INTEGER NOT NULL DEFAULT 0,
  evaluated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE site_findings (
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  first_seen INTEGER NOT NULL,
  accepted_at INTEGER NOT NULL DEFAULT 0,
  accepted_by TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (site_id, key)
);
CREATE TABLE wporg_status (
  slug TEXT PRIMARY KEY,
  last_updated INTEGER NOT NULL DEFAULT 0,
  closed INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  checked_at INTEGER NOT NULL
);
`, `
ALTER TABLE site_findings ADD COLUMN decision TEXT NOT NULL DEFAULT '';
UPDATE site_findings SET decision='accepted' WHERE accepted_at>0;
ALTER TABLE site_security ADD COLUMN passed_list TEXT NOT NULL DEFAULT '[]';
ALTER TABLE site_security ADD COLUMN covered TEXT NOT NULL DEFAULT '[]';
CREATE TABLE advisories (
  name TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  severity TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  published INTEGER NOT NULL,
  released INTEGER NOT NULL DEFAULT 0,
  summary TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL DEFAULT '',
  cves TEXT NOT NULL DEFAULT '[]',
  products TEXT NOT NULL DEFAULT '[]',
  first_seen INTEGER NOT NULL
);
CREATE INDEX idx_advisories_published ON advisories(published);
`, `
ALTER TABLE sites ADD COLUMN probe_mode TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE access_tokens ADD COLUMN sites INTEGER NOT NULL DEFAULT 1;
ALTER TABLE access_tokens ADD COLUMN repo INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote_instances ADD COLUMN use_sites INTEGER NOT NULL DEFAULT 1;
ALTER TABLE remote_instances ADD COLUMN use_repo INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote_instances ADD COLUMN grant_sites INTEGER NOT NULL DEFAULT 1;
ALTER TABLE remote_instances ADD COLUMN grant_repo INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote_instances ADD COLUMN repo_note TEXT NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN remote_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugin_versions ADD COLUMN remote_version_id INTEGER NOT NULL DEFAULT 0;
`, `
ALTER TABLE remote_instances ADD COLUMN push_mode INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote_instances ADD COLUMN push_note TEXT NOT NULL DEFAULT '';
CREATE TABLE remote_push_plugins (
  remote_id INTEGER NOT NULL,
  plugin_id INTEGER NOT NULL,
  PRIMARY KEY (remote_id, plugin_id)
);
CREATE TABLE remote_pushed (
  remote_id INTEGER NOT NULL,
  version_id INTEGER NOT NULL,
  stage TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (remote_id, version_id)
);
`, `
ALTER TABLE users ADD COLUMN webauthn_handle TEXT NOT NULL DEFAULT '';
CREATE TABLE passkeys (
  id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  credential_id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  credential TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX passkeys_user ON passkeys(user_id);
CREATE TABLE backup_codes (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL,
  used_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, code_hash)
);
CREATE TABLE webauthn_ceremonies (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  user_id INTEGER NOT NULL DEFAULT 0,
  data TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
`, `
CREATE TABLE site_plugin_grants (
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  slug TEXT NOT NULL,
  granted_at INTEGER NOT NULL,
  granted_by TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (site_id, slug)
);
INSERT OR IGNORE INTO site_plugin_grants(site_id, slug, granted_at, granted_by)
  SELECT sp.site_id, sp.slug, CAST(strftime('%s','now') AS INTEGER), 'Bestand' FROM site_plugins sp JOIN plugins p ON p.slug=sp.slug;
`, `
ALTER TABLE site_findings ADD COLUMN basis TEXT NOT NULL DEFAULT '';
CREATE TABLE scan_exceptions (
  id INTEGER PRIMARY KEY,
  site_id TEXT NOT NULL DEFAULT '',
  key TEXT NOT NULL,
  path TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE (site_id, key, path)
);
CREATE TABLE access_tokens_new (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  level INTEGER NOT NULL DEFAULT 1,
  login INTEGER NOT NULL DEFAULT 0,
  group_ids TEXT NOT NULL DEFAULT '[]',
  expires_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  last_used_at INTEGER NOT NULL DEFAULT 0,
  last_used_ip TEXT NOT NULL DEFAULT '',
  packages INTEGER NOT NULL DEFAULT 0,
  sites INTEGER NOT NULL DEFAULT 1,
  repo INTEGER NOT NULL DEFAULT 0
);
INSERT INTO access_tokens_new(id, name, token_hash, level, login, group_ids, expires_at, created_at, created_by, last_used_at, last_used_ip, packages, sites, repo)
  SELECT id, name, token_hash, level, login, group_ids, expires_at, created_at, created_by, last_used_at, last_used_ip, packages, sites, repo FROM access_tokens;
DROP TABLE access_tokens;
ALTER TABLE access_tokens_new RENAME TO access_tokens;
CREATE TABLE remote_instances_new (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  token TEXT NOT NULL,
  group_id INTEGER NOT NULL REFERENCES site_groups(id),
  remote_instance_id TEXT NOT NULL DEFAULT '',
  remote_name TEXT NOT NULL DEFAULT '',
  remote_version TEXT NOT NULL DEFAULT '',
  synced_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  packages INTEGER NOT NULL DEFAULT 0,
  use_sites INTEGER NOT NULL DEFAULT 1,
  use_repo INTEGER NOT NULL DEFAULT 0,
  grant_sites INTEGER NOT NULL DEFAULT 1,
  grant_repo INTEGER NOT NULL DEFAULT 0,
  repo_note TEXT NOT NULL DEFAULT '',
  push_mode INTEGER NOT NULL DEFAULT 0,
  push_note TEXT NOT NULL DEFAULT ''
);
INSERT INTO remote_instances_new(id, name, url, token, group_id, remote_instance_id, remote_name, remote_version, synced_at, last_error, created_at, packages, use_sites, use_repo, grant_sites, grant_repo, repo_note, push_mode, push_note)
  SELECT id, name, url, token, group_id, remote_instance_id, remote_name, remote_version, synced_at, last_error, created_at, packages, use_sites, use_repo, grant_sites, grant_repo, repo_note, push_mode, push_note FROM remote_instances;
DROP TABLE remote_instances;
ALTER TABLE remote_instances_new RENAME TO remote_instances;
`, `
CREATE TABLE user_prefs (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  data TEXT NOT NULL DEFAULT '{}'
);
`, `
ALTER TABLE users ADD COLUMN rights TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE plugin_vulns (
  slug TEXT NOT NULL,
  id TEXT NOT NULL,
  data TEXT NOT NULL,
  PRIMARY KEY (slug, id)
);
CREATE TABLE plugin_vuln_checks (
  slug TEXT PRIMARY KEY,
  checked_at INTEGER NOT NULL DEFAULT 0,
  failed INTEGER NOT NULL DEFAULT 0
);
`, `
ALTER TABLE sites ADD COLUMN backup_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN backup_by TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN backup_tools INTEGER NOT NULL DEFAULT -1;
`, `
CREATE TABLE job_items_new (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  site_id TEXT NOT NULL,
  site_name TEXT NOT NULL,
  command TEXT NOT NULL,
  args TEXT NOT NULL DEFAULT '{}',
  label TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','ok','failed','skipped','dismissed')),
  message TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  nonce TEXT NOT NULL DEFAULT ''
);
INSERT INTO job_items_new(id, job_id, site_id, site_name, command, args, label, status, message, started_at, finished_at, nonce)
  SELECT id, job_id, site_id, site_name, command, args, label, status, message, started_at, finished_at, nonce FROM job_items;
DROP TABLE job_items;
ALTER TABLE job_items_new RENAME TO job_items;
CREATE INDEX idx_job_items_job ON job_items(job_id);
CREATE INDEX idx_job_items_status ON job_items(status);
`, `
ALTER TABLE scan_exceptions ADD COLUMN note TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE plugins ADD COLUMN received_from TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE sites ADD COLUMN site_uid TEXT NOT NULL DEFAULT '';
ALTER TABLE remote_instances ADD COLUMN skipped TEXT NOT NULL DEFAULT '';
CREATE TABLE foreign_ignores (
  site_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  key TEXT NOT NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (site_id, kind, key)
);
`, `
CREATE TABLE mail_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  trigger TEXT NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT '',
  from_addr TEXT NOT NULL DEFAULT '',
  from_name TEXT NOT NULL DEFAULT '',
  to_addr TEXT NOT NULL DEFAULT '',
  cc_addr TEXT NOT NULL DEFAULT '',
  bcc_addr TEXT NOT NULL DEFAULT '',
  reply_to TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL DEFAULT '',
  method TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  response TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT ''
);
CREATE INDEX mail_log_created ON mail_log(created_at);
CREATE TABLE mail_queue (
  log_id INTEGER PRIMARY KEY REFERENCES mail_log(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  next_at INTEGER NOT NULL
);
`, `
DROP TABLE sessions;
CREATE TABLE sessions (
  token TEXT PRIMARY KEY,
  data BLOB NOT NULL,
  expiry INTEGER NOT NULL,
  ref TEXT NOT NULL DEFAULT '',
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider_sid TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE INDEX idx_sessions_sid ON sessions(provider_sid);
CREATE INDEX idx_sessions_expiry ON sessions(expiry);
`, `
CREATE TABLE identity_providers (
  id INTEGER PRIMARY KEY,
  profile TEXT NOT NULL DEFAULT 'generic',
  created_at INTEGER NOT NULL
);
INSERT INTO identity_providers(id, profile, created_at)
  SELECT 1, CASE WHEN (SELECT value FROM settings WHERE key='oidc_keycloak')='1' THEN 'keycloak' ELSE 'generic' END, CAST(strftime('%s','now') AS INTEGER);
CREATE TABLE account_links (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  provider_id INTEGER NOT NULL REFERENCES identity_providers(id),
  subject TEXT NOT NULL,
  linked_at INTEGER NOT NULL,
  orphaned_at INTEGER NOT NULL DEFAULT 0,
  orphan_reason TEXT NOT NULL DEFAULT '',
  grants TEXT NOT NULL DEFAULT '',
  UNIQUE (provider_id, subject)
);
UPDATE OR IGNORE users SET subject=substr(subject, instr(subject, '|') + 1) WHERE kind='oidc' AND instr(subject, '|') > 0;
INSERT OR IGNORE INTO account_links(user_id, provider_id, subject, linked_at)
  SELECT id, 1, subject, created_at FROM users WHERE kind='oidc' AND subject<>'';
ALTER TABLE role_mappings ADD COLUMN provider_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE role_mappings ADD COLUMN include_children INTEGER NOT NULL DEFAULT 1;
ALTER TABLE role_mappings ADD COLUMN source TEXT NOT NULL DEFAULT 'manual';
UPDATE role_mappings SET kc_type='client-role' WHERE kc_type='role';
UPDATE role_mappings SET source='directory' WHERE kc_id<>'';
`, `
ALTER TABLE site_plugins ADD COLUMN modified_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN inventory_hours INTEGER NOT NULL DEFAULT -1;
CREATE TABLE site_plugin_history (
  id INTEGER PRIMARY KEY,
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  file TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  version TEXT NOT NULL,
  seen_at INTEGER NOT NULL,
  after_at INTEGER NOT NULL DEFAULT 0,
  files_at INTEGER NOT NULL DEFAULT 0,
  baseline INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0,
  ended TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_site_plugin_history_site ON site_plugin_history(site_id, file);
CREATE INDEX idx_site_plugin_history_slug ON site_plugin_history(slug);
INSERT INTO site_plugin_history(site_id, file, slug, name, version, seen_at, baseline)
  SELECT site_id, file, slug, name, version, CAST(strftime('%s','now') AS INTEGER), 1 FROM site_plugins;
`, `
ALTER TABLE plugins ADD COLUMN archived_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugins ADD COLUMN archived_by TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE plugins ADD COLUMN successor_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugins ADD COLUMN successor_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugins ADD COLUMN successor_by TEXT NOT NULL DEFAULT '';
ALTER TABLE plugin_versions ADD COLUMN withdrawn_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugin_versions ADD COLUMN withdrawn_by TEXT NOT NULL DEFAULT '';
CREATE TABLE site_finding_history (
  id INTEGER PRIMARY KEY,
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  title TEXT NOT NULL,
  severity TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL DEFAULT '',
  published INTEGER NOT NULL DEFAULT 0,
  first_seen INTEGER NOT NULL,
  ended_at INTEGER NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  decision TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_site_finding_history_site ON site_finding_history(site_id, ended_at);
CREATE TABLE site_version_history (
  id INTEGER PRIMARY KEY,
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  slug TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  version TEXT NOT NULL,
  seen_at INTEGER NOT NULL,
  after_at INTEGER NOT NULL DEFAULT 0,
  baseline INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0,
  ended TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_site_version_history_site ON site_version_history(site_id, kind, slug);
INSERT INTO site_version_history(site_id, kind, name, version, seen_at, baseline)
  SELECT id, 'wordpress', 'WordPress', wp_version, CAST(strftime('%s','now') AS INTEGER), 1 FROM sites WHERE wp_version<>'';
INSERT INTO site_version_history(site_id, kind, name, version, seen_at, baseline)
  SELECT id, 'php', 'PHP', php_version, CAST(strftime('%s','now') AS INTEGER), 1 FROM sites WHERE php_version<>'';
INSERT INTO site_version_history(site_id, kind, slug, name, version, seen_at, baseline)
  SELECT site_id, 'theme', slug, name, version, CAST(strftime('%s','now') AS INTEGER), 1 FROM site_themes;
`, `
ALTER TABLE plugins ADD COLUMN kind TEXT NOT NULL DEFAULT 'plugin';
ALTER TABLE site_themes ADD COLUMN source TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE site_recovery (
  site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
  secret TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  used_at INTEGER NOT NULL DEFAULT 0,
  used_by TEXT NOT NULL DEFAULT ''
);
`, `
UPDATE sites SET probe_mode='standard' WHERE probe_mode='full';
UPDATE settings SET value='standard' WHERE key='security_probe_mode' AND value='full';
`, `
CREATE TABLE gateways (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  secret TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  checked_at INTEGER NOT NULL DEFAULT 0,
  check_error TEXT NOT NULL DEFAULT '',
  version TEXT NOT NULL DEFAULT ''
);
ALTER TABLE sites ADD COLUMN route TEXT NOT NULL DEFAULT '';
`, `
CREATE TABLE site_privacy (
  site_id TEXT NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  slug TEXT NOT NULL,
  title TEXT NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  hash TEXT NOT NULL,
  fetched_at INTEGER NOT NULL,
  changed_at INTEGER NOT NULL,
  PRIMARY KEY (site_id, slug)
);
CREATE TABLE site_privacy_fetch (
  site_id TEXT PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
  tried_at INTEGER NOT NULL,
  ok_at INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT ''
);
`, `
ALTER TABLE site_privacy ADD COLUMN structure TEXT NOT NULL DEFAULT '';
ALTER TABLE site_privacy ADD COLUMN problems TEXT NOT NULL DEFAULT '';
`, `
-- Releases per site and plugin are gone since every site receives what the repository publishes.
DROP TABLE IF EXISTS site_plugin_grants;
`, `
-- Bundles: named sets of plugins that go to a site together.
CREATE TABLE bundles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  note TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT ''
);
CREATE TABLE bundle_items (
  bundle_id INTEGER NOT NULL REFERENCES bundles(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  source TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  version TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (bundle_id, source, slug)
);
-- The address a plugin of the repository is fetched from, with what the server said about the
-- file at the last look, so a later look can tell whether it changed without loading it.
CREATE TABLE plugin_sources (
  plugin_id INTEGER PRIMARY KEY REFERENCES plugins(id) ON DELETE CASCADE,
  url TEXT NOT NULL,
  auto INTEGER NOT NULL DEFAULT 0,
  limit_mb INTEGER NOT NULL DEFAULT 50,
  etag TEXT NOT NULL DEFAULT '',
  modified TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  checked_at INTEGER NOT NULL DEFAULT 0,
  fetched_at INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT ''
);
`, `
-- The page a plugin names for itself, as its site reports it.
ALTER TABLE site_plugins ADD COLUMN uri TEXT NOT NULL DEFAULT '';
`, `
-- A site whose pairing package went out inside a connector archive is confirmed by Lighthouse
-- itself once it answers at its address.
ALTER TABLE sites ADD COLUMN pair_auto INTEGER NOT NULL DEFAULT 0;
`, `
-- What Lighthouse tells its users under the bell: problems it found and what sites report.
-- ref tells apart the events of one site, so a report that comes twice is noted once.
CREATE TABLE notifications (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts INTEGER NOT NULL,
  event TEXT NOT NULL,
  level TEXT NOT NULL DEFAULT 'info',
  site_id TEXT NOT NULL DEFAULT '',
  site_name TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT ''
);
CREATE INDEX notifications_ts ON notifications(ts);
CREATE UNIQUE INDEX notifications_ref ON notifications(site_id, ref) WHERE ref <> '';
-- Up to which notification an account has seen them.
CREATE TABLE notification_seen (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  seen_id INTEGER NOT NULL DEFAULT 0
);
`, `
-- A word the front page of a site has to show; without it the site counts as disturbed.
ALTER TABLE sites ADD COLUMN probe_keyword TEXT NOT NULL DEFAULT '';
`, `
-- Updates that are not to be installed along with the others: of one plugin or theme, on one
-- site or on all (site_id empty), one version or every version (version empty).
CREATE TABLE update_ignores (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  site_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  slug TEXT NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX update_ignores_key ON update_ignores(site_id, kind, slug, version);
`, `
-- Archives Lighthouse fetched from a site (the folder of a plugin or theme), kept for download.
CREATE TABLE fetched_files (
  item_id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL,
  site_id TEXT NOT NULL,
  site_name TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  size INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  file TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX fetched_files_job ON fetched_files(job_id);
`, `
-- Backups of sites kept by this instance: two archives in a folder of their own, the database
-- as SQL and the files of the WordPress folder.
CREATE TABLE backups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  site_id TEXT NOT NULL,
  site_name TEXT NOT NULL DEFAULT '',
  site_url TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'running',
  folder TEXT NOT NULL,
  db_size INTEGER NOT NULL DEFAULT 0,
  db_sha256 TEXT NOT NULL DEFAULT '',
  tables INTEGER NOT NULL DEFAULT 0,
  row_count INTEGER NOT NULL DEFAULT 0,
  files_size INTEGER NOT NULL DEFAULT 0,
  files_sha256 TEXT NOT NULL DEFAULT '',
  files INTEGER NOT NULL DEFAULT 0,
  left_out INTEGER NOT NULL DEFAULT 0,
  notes TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX backups_site ON backups(site_id, created_at);
`, `
-- Backups of the sites of a group on a schedule: on or off, the day (-1: every day) and hour,
-- when it last ran, and how many backups of a site are kept (0: as long as their period).
ALTER TABLE site_groups ADD COLUMN backup_on INTEGER NOT NULL DEFAULT 0;
ALTER TABLE site_groups ADD COLUMN backup_weekday INTEGER NOT NULL DEFAULT -1;
ALTER TABLE site_groups ADD COLUMN backup_hour INTEGER NOT NULL DEFAULT 2;
ALTER TABLE site_groups ADD COLUMN backup_last_run INTEGER NOT NULL DEFAULT 0;
ALTER TABLE site_groups ADD COLUMN backup_keep INTEGER NOT NULL DEFAULT 0;
`, `
-- Facts of the backed-up site that a restore onto another site needs: its table prefix, home
-- address, WordPress folder and version.
ALTER TABLE backups ADD COLUMN site_prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN site_home TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN site_root TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN site_wp TEXT NOT NULL DEFAULT '';
`, `
-- Where a backup comes from: empty for one this instance made, "upload" for one uploaded here.
ALTER TABLE backups ADD COLUMN origin TEXT NOT NULL DEFAULT '';
`, `
-- Groups and sites an account has hidden for itself: kind "group" (ref: group id) or "site" (ref: site id).
CREATE TABLE hidden_items (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  ref TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, kind, ref)
);
-- Further recipients of the notifications about the sites of a group.
ALTER TABLE site_groups ADD COLUMN notify_to TEXT NOT NULL DEFAULT '';
-- The group a notification without a site is about, when it is about exactly one.
ALTER TABLE notifications ADD COLUMN group_ref INTEGER NOT NULL DEFAULT 0;
`, `
-- Backup settings of a site: its schedule (the one of its group, none or its own), how many
-- backups to keep (0: as its group says), and whether its backups are encrypted with its password.
CREATE TABLE site_backup_settings (
	site_id TEXT PRIMARY KEY,
	schedule TEXT NOT NULL DEFAULT 'group',
	weekday INTEGER NOT NULL DEFAULT -1,
	hour INTEGER NOT NULL DEFAULT 3,
	keep INTEGER NOT NULL DEFAULT 0,
	encrypt INTEGER NOT NULL DEFAULT 0,
	secret TEXT NOT NULL DEFAULT '',
	last_run INTEGER NOT NULL DEFAULT 0
);
-- An encrypted backup lies as one file; secret is its password, sealed with the key of the instance.
ALTER TABLE backups ADD COLUMN encrypted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN secret TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN bundle_size INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN bundle_sha256 TEXT NOT NULL DEFAULT '';
`, `
-- The language a person chose for the interface; empty: the language of the instance.
ALTER TABLE users ADD COLUMN language TEXT NOT NULL DEFAULT '';
`, `
-- Backups of format 2 lie as objects named by the hash of their content, in a pool shared by the
-- backups of one site, and as a manifest per backup. new_bytes is the room a backup added when
-- it was made, sent_bytes what the site handed over for it.
ALTER TABLE backups ADD COLUMN format INTEGER NOT NULL DEFAULT 1;
ALTER TABLE backups ADD COLUMN pool TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN new_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN sent_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN damaged INTEGER NOT NULL DEFAULT 0;
ALTER TABLE backups ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0;
-- The objects of a pool: size of the content, room it takes, and whether it is sealed.
CREATE TABLE backup_objects (
	pool TEXT NOT NULL,
	sealed INTEGER NOT NULL,
	hash TEXT NOT NULL,
	size INTEGER NOT NULL,
	stored INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (pool, sealed, hash)
) WITHOUT ROWID;
-- The key that seals the objects of a pool, sealed with the key of the instance.
CREATE TABLE backup_keys (
	pool TEXT PRIMARY KEY,
	secret TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
`, `
-- Storages outside this instance for backups: central ones (group_id 0) and ones of a site group.
-- config holds the settings without secrets, secret the secrets, sealed with the key of the instance.
-- repository: the central storage that keeps a copy of the plugin repository.
CREATE TABLE storages (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	group_id INTEGER NOT NULL DEFAULT 0,
	config TEXT NOT NULL,
	secret TEXT NOT NULL DEFAULT '',
	repository INTEGER NOT NULL DEFAULT 0,
	checked_at INTEGER NOT NULL DEFAULT 0,
	check_error TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
-- A pool whose objects lie on a storage, and the folder there.
CREATE TABLE backup_pools (
	pool TEXT PRIMARY KEY,
	storage_id TEXT NOT NULL,
	remote TEXT NOT NULL
);
-- remote: the object was handed over to the storage of its pool.
ALTER TABLE backup_objects ADD COLUMN remote INTEGER NOT NULL DEFAULT 0;
-- Where a backup lies: here (''), waiting for its transfer ('pending') or on its storage ('remote').
ALTER TABLE backups ADD COLUMN place TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN place_error TEXT NOT NULL DEFAULT '';
-- The storage the backups of a group go to ('': this instance), and of a site ('group': as its group, 'local').
ALTER TABLE site_groups ADD COLUMN backup_storage TEXT NOT NULL DEFAULT '';
ALTER TABLE site_backup_settings ADD COLUMN storage TEXT NOT NULL DEFAULT 'group';
`, `
-- What people did on a site, as its connector noted it (connector 1.5.0). seq is the number of the
-- entry on the site; changes reported by older connectors have seq 0 and their ref.
CREATE TABLE site_activity (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	site_id TEXT NOT NULL,
	site_name TEXT NOT NULL DEFAULT '',
	seq INTEGER NOT NULL DEFAULT 0,
	ref TEXT NOT NULL DEFAULT '',
	ts INTEGER NOT NULL,
	kind TEXT NOT NULL,
	cat TEXT NOT NULL,
	actor TEXT NOT NULL DEFAULT '',
	via TEXT NOT NULL DEFAULT '',
	object_type TEXT NOT NULL DEFAULT '',
	object_id INTEGER NOT NULL DEFAULT 0,
	object TEXT NOT NULL DEFAULT '',
	data TEXT NOT NULL DEFAULT '{}',
	diff INTEGER NOT NULL DEFAULT 0,
	fetched_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX site_activity_entry ON site_activity(site_id, seq, ref);
CREATE INDEX site_activity_site_ts ON site_activity(site_id, ts);
CREATE INDEX site_activity_ts ON site_activity(ts);
-- How far the activity of a site was fetched, and what the site last said it has.
CREATE TABLE site_activity_state (
	site_id TEXT PRIMARY KEY,
	seq INTEGER NOT NULL DEFAULT 0,
	head INTEGER NOT NULL DEFAULT 0,
	fetched_at INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT ''
);
-- Rules that turn activity into notifications: which sites, areas and accounts, how and to whom.
CREATE TABLE activity_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	scope TEXT NOT NULL DEFAULT 'all',
	groups TEXT NOT NULL DEFAULT '[]',
	sites TEXT NOT NULL DEFAULT '[]',
	cats TEXT NOT NULL DEFAULT '[]',
	users_mode TEXT NOT NULL DEFAULT '',
	users TEXT NOT NULL DEFAULT '[]',
	skip_lighthouse INTEGER NOT NULL DEFAULT 1,
	delivery TEXT NOT NULL DEFAULT 'now',
	hour INTEGER NOT NULL DEFAULT 7,
	recipients TEXT NOT NULL DEFAULT '',
	digest_from INTEGER NOT NULL DEFAULT 0,
	digest_at INTEGER NOT NULL DEFAULT 0,
	created_by TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
`, `
-- The group a rule belongs to (0: central); its managers maintain it, and it covers only its sites.
ALTER TABLE activity_rules ADD COLUMN group_id INTEGER NOT NULL DEFAULT 0;
-- How far the daily summary of a rule covered a site of a coupled instance.
CREATE TABLE activity_rule_remote (
	rule_id INTEGER NOT NULL,
	site_id TEXT NOT NULL,
	seq INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (rule_id, site_id)
);
`, `
-- What a gateway said about its list of allowed targets at the last check ('': not known, 'old':
-- a version that relays to every host, a JSON list otherwise), and the state last notified.
ALTER TABLE gateways ADD COLUMN allow TEXT NOT NULL DEFAULT '';
ALTER TABLE gateways ADD COLUMN allow_note TEXT NOT NULL DEFAULT '';
-- An entry taken over from a coupled instance keeps whether it was dealt with there.
ALTER TABLE site_finding_history ADD COLUMN fixed INTEGER NOT NULL DEFAULT 0;
`, `
-- Whether the security check and the matching against vulnerability reports run for a site
-- group and for a site; switched off at any level, they are off for the site.
ALTER TABLE site_groups ADD COLUMN security_on INTEGER NOT NULL DEFAULT 1;
ALTER TABLE site_groups ADD COLUMN vulns_on INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sites ADD COLUMN security_on INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sites ADD COLUMN vulns_on INTEGER NOT NULL DEFAULT 1;
`, `
-- A local account that may sign in without a second factor although one is required: the way
-- in that is kept for an emergency.
ALTER TABLE users ADD COLUMN factor_exempt INTEGER NOT NULL DEFAULT 0;
`, `
-- A part of a job can be cancelled.
CREATE TABLE job_items_new (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  site_id TEXT NOT NULL,
  site_name TEXT NOT NULL,
  command TEXT NOT NULL,
  args TEXT NOT NULL DEFAULT '{}',
  label TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','ok','failed','skipped','dismissed','cancelled')),
  message TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  nonce TEXT NOT NULL DEFAULT ''
);
INSERT INTO job_items_new(id, job_id, site_id, site_name, command, args, label, status, message, started_at, finished_at, nonce)
  SELECT id, job_id, site_id, site_name, command, args, label, status, message, started_at, finished_at, nonce FROM job_items;
DROP TABLE job_items;
ALTER TABLE job_items_new RENAME TO job_items;
CREATE INDEX idx_job_items_job ON job_items(job_id);
CREATE INDEX idx_job_items_status ON job_items(status);
`, `
-- Allowed targets of a gateway besides the hosts of its sites, one per line.
ALTER TABLE gateways ADD COLUMN extra TEXT NOT NULL DEFAULT '';
`, `
-- The comments of a site in numbers, as its connector reports them; empty: not reported.
ALTER TABLE sites ADD COLUMN comments TEXT NOT NULL DEFAULT '';
`}
