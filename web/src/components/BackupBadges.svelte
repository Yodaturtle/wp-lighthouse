<script>
  // The state of a backup as badges: complete, running or failed; encrypted; damaged or being checked.
  import { tr } from '../lib/i18n.js';

  let { row } = $props();
  const states = { ok: tr('site_backups.state_ok'), running: tr('site_backups.state_running'), failed: tr('site_backups.state_failed') };
  const kinds = { ok: 'ok', running: 'busy', failed: 'error' };
</script>

{#if row.damaged}
  <span class="badge error" data-damaged>{tr('site_backups.damaged')}</span>
{:else}
  <span class="badge {kinds[row.status] || ''}">{states[row.status] || row.status}</span>
{/if}
{#if row.checking} <span class="badge busy" data-checking>{tr('site_backups.checking')}</span>{/if}
{#if row.encrypted} <span class="badge" data-encrypted>{tr('backup_settings.encrypted')}</span>{/if}
