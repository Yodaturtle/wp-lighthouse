<script>
  // How long the instance keeps what it stores.
  import { tr } from '../../lib/i18n.js';
  import { put } from '../../lib/api.js';
  import RetentionField from '../../components/RetentionField.svelte';

  let { retention = $bindable(), save } = $props();

  const saveRetention = (e) => (e.preventDefault(), save(() => put('/api/settings/retention', retention)));
</script>

<form class="settings-main form retention-form" id="retention-form" onsubmit={saveRetention}>
  <div class="settings-head settings-bar">
    <div class="settings-title"><h2>{tr('settings.retention')}</h2></div>
    <div class="settings-actions"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
  </div>
  <fieldset class="settings-section">
    <legend>{tr('settings.retention_days_legend')}</legend>
    <div class="setting-list">
      <RetentionField row id="r-audit" label={tr('settings.retention_audit_days')} bind:value={retention.audit_days} fallback={365} />
      <RetentionField row id="r-jobs" label={tr('settings.retention_job_days')} bind:value={retention.job_days} fallback={180} />
      <RetentionField row id="r-history" label={tr('settings.retention_history_days')} bind:value={retention.history_days} fallback={730} />
      <RetentionField row id="r-mail" label={tr('mail_settings.log_days')} bind:value={retention.mail_log_days} fallback={90} />
      <RetentionField row id="r-notes" label={tr('settings.retention_notification_days')} bind:value={retention.notification_days} fallback={90} />
      <RetentionField row id="r-activity" label={tr('settings.retention_activity_days')} bind:value={retention.activity_days} fallback={365} />
      <RetentionField row id="r-fetched" label={tr('settings.retention_fetched_days')} bind:value={retention.fetched_days} fallback={7} />
      <RetentionField row id="r-backups" label={tr('settings.retention_backup_days')} bind:value={retention.backup_days} fallback={30} />
    </div>
  </fieldset>
</form>
