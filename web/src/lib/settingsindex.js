// The single settings the quick search offers: the tab and the label as it stands on the tab.
// Built from the labels of the settings tabs (outside their dialogs); the label leads to the field.
import { tr } from './i18n.js';

// The tabs of the settings page in their order, each with its parts. The address of a part is
// settings/<part>; a tab with more than one part shows them as tabs of its own.
export function settingsTabs() {
  return [
    { key: 'general', label: tr('settings.tab_general'), parts: [
      { key: 'general', label: tr('common.instance') },
      { key: 'checks', label: tr('settings.part_checks') },
      { key: 'backups', label: tr('settings.part_backups') },
      { key: 'advisories', label: tr('common.advisories') }
    ] },
    { key: 'access', label: tr('settings.tab_access'), parts: [
      { key: 'login', label: tr('settings.tab_oidc') },
      { key: 'users', label: tr('settings.part_accounts') }
    ] },
    { key: 'groups', label: tr('settings.tab_groups'), parts: [{ key: 'groups', label: tr('settings.tab_groups') }] },
    { key: 'notifications', label: tr('settings.tab_notifications'), parts: [
      { key: 'mail', label: tr('settings.tab_mail') },
      { key: 'events', label: tr('settings.part_events') },
      { key: 'rules', label: tr('activity.tab_rules') }
    ] },
    { key: 'connections', label: tr('settings.tab_connections'), parts: [
      { key: 'coupling', label: tr('settings.tab_instances') },
      { key: 'gateways', label: tr('settings.tab_gateways') },
      { key: 'storages', label: tr('storages.title') }
    ] },
    { key: 'data', label: tr('settings.tab_data'), parts: [
      { key: 'retention', label: tr('settings.retention') },
      { key: 'privacy', label: tr('settings.tab_privacy') }
    ] },
    { key: 'system', label: tr('settings.tab_system'), parts: [
      { key: 'system', label: tr('settings.part_status') },
      { key: 'instance', label: tr('settings.part_keys') }
    ] }
  ];
}

// Every part with the name it is found by: the part, and the tab in front when it has several.
export function settingsParts() {
  return settingsTabs().flatMap((t) => t.parts.map((p) => ({ ...p, tab: t.key, path: t.parts.length > 1 ? `${t.label} · ${p.label}` : t.label })));
}

export function settingsIndex() {
  return [
    ['general', tr('common.instance_name')],
    ['general', tr('settings.public_address')],
    ['general', tr('settings.default_language')],
    ['general', tr('settings.stepup_required')],
    ['general', tr('settings.second_factor_required')],
    ['checks', tr('settings.section_reach')],
    ['checks', tr('settings.section_inventory')],
    ['checks', tr('settings.section_security_check')],
    ['checks', tr('settings.probe_addresses')],
    ['checks', tr('settings.interval_minutes')],
    ['checks', tr('settings.inventory_hours')],
    ['checks', tr('settings.job_workers')],
    ['checks', tr('common.external_check')],
    ['checks', tr('settings.security_hour')],
    ['backups', tr('settings.backup_days')],
    ['backups', tr('settings.backup_encrypt_row')],
    ['advisories', tr('common.advisories')],
    ['advisories', tr('settings.fetch_cert')],
    ['advisories', tr('settings.keywords')],
    ['advisories', tr('settings.months_back')],
    ['advisories', tr('settings.wpvuln_lookup')],
    ['general', tr('settings.emergency_stop')],
    ['login', tr('signin_settings.server')],
    ['login', tr('signin_settings.realm')],
    ['login', tr('signin_settings.tenant')],
    ['login', tr('signin_settings.issuer')],
    ['login', tr('settings.client_id')],
    ['login', tr('signin_settings.display_name')],
    ['login', tr('signin_settings.provider_logout')],
    ['login', tr('signin_settings.accounts')],
    ['login', tr('signin_settings.auto_create')],
    ['login', tr('signin_settings.link_by_email')],
    ['login', tr('signin_settings.trust_email')],
    ['login', tr('signin_settings.orphan_delete')],
    ['login', tr('signin_settings.directory')],
    ['login', tr('signin_settings.directory_read')],
    ['login', tr('signin_settings.sync_auto')],
    ['login', tr('signin_settings.sync_minutes')],
    ['login', tr('signin_settings.advanced')],
    ['login', tr('settings.scopes')],
    ['login', tr('signin_settings.tolerance')],
    ['login', tr('signin_settings.session_hours')],
    ['login', tr('signin_settings.claim_paths')],
    ['login', tr('signin_settings.claim_username')],
    ['login', tr('signin_settings.claim_name')],
    ['login', tr('signin_settings.claim_email')],
    ['login', tr('signin_settings.tested')],
    ['login', tr('common.provider_setup')],
    ['login', tr('signin_settings.local_login')],
    ['login', tr('signin_mappings.title')],
    ['mail', tr('mail_settings.sender')],
    ['mail', tr('mail_settings.from')],
    ['mail', tr('mail_settings.from_name')],
    ['mail', tr('mail_settings.set_reply_to')],
    ['mail', tr('mail_settings.reply_to')],
    ['mail', tr('mail_settings.delivery')],
    ['mail', tr('mail_settings.method')],
    ['mail', tr('settings.server')],
    ['mail', tr('settings.port')],
    ['mail', tr('settings.encryption')],
    ['mail', tr('mail_settings.auth_required')],
    ['mail', tr('mail_settings.tenant')],
    ['mail', tr('mail_settings.client_id')],
    ['mail', tr('mail_settings.object_id')],
    ['mail', tr('mail_settings.account_kind')],
    ['mail', tr('mail_settings.transport')],
    ['mail', tr('mail_settings.smtp_server')],
    ['mail', tr('common.provider_setup')],
    ['events', tr('settings.section_events')],
    ['events', tr('settings.recipients')],
    ['events', tr('settings.event_failed_jobs')],
    ['events', tr('settings.event_auto_updates')],
    ['events', tr('settings.event_site_state')],
    ['events', tr('settings.event_findings')],
    ['events', tr('settings.event_comments')],
    ['events', tr('settings.comments_from')],
    ['events', tr('settings.event_site_mails')],
    ['rules', tr('activity.rules_title')],
    ['coupling', tr('settings.remotes')],
    ['coupling', tr('settings.tokens')],
    ['coupling', tr('settings.repo_remotes')],
    ['coupling', tr('settings.repo_tokens')],
    ['retention', tr('settings.retention_days_legend')],
    ['retention', tr('settings.retention_audit_days')],
    ['retention', tr('settings.retention_job_days')],
    ['retention', tr('settings.retention_history_days')],
    ['retention', tr('mail_settings.log_days')],
    ['retention', tr('settings.retention_notification_days')],
    ['retention', tr('settings.retention_activity_days')],
    ['retention', tr('settings.retention_fetched_days')],
    ['retention', tr('settings.retention_backup_days')],
    ['instance', tr('settings.instance_key_and_sites')]
  ];
}
