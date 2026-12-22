<script>
  // The backups of a site kept by this instance: start one, download its archives, delete it.
  import { untrack } from 'svelte';
  import { tr } from '../../lib/i18n.js';
  import { get, del } from '../../lib/api.js';
  import { fail, toast, confirmAction } from '../../lib/app.svelte.js';
  import { fmtDate, fmtSize } from '../../lib/format.js';
  import { startJob } from '../../lib/actions.js';
  import Dialog from '../../components/Dialog.svelte';
  import DataTable from '../../components/DataTable.svelte';
  import BackupRestore from '../../components/BackupRestore.svelte';
  import BackupUpload from '../../components/BackupUpload.svelte';
  import BackupDownload from '../../components/BackupDownload.svelte';
  import BackupSettingsDialog from '../../components/BackupSettingsDialog.svelte';
  import RestorePluginInfo from '../../components/RestorePluginInfo.svelte';
  import BackupBadges from '../../components/BackupBadges.svelte';
  import { checkBackup, checkable } from '../../lib/backups.js';

  let { site } = $props();
  // Only another site starts the view over, not a reloaded copy of the same one.
  const siteId = $derived(site.id);
  let backups = $state(null);
  let notes = $state(null); // backup whose notes are shown
  let uploading = $state(false);
  let restoring = $state(null); // backup chosen for restoring
  let downloading = $state(null); // backup chosen for downloading
  let restoreInfo = $state(false);
  let settingsRow = $state(null); // backup settings of the site, while editing them

  async function load() {
    try {
      backups = await get('/api/sites/' + encodeURIComponent(site.id) + '/backups', { quiet: true });
    } catch (err) {
      backups = [];
      fail(err);
    }
  }
  $effect(() => {
    siteId;
    untrack(() => {
      backups = null;
      load();
      window.addEventListener('lh-jobs', load);
      window.addEventListener('lh-backups', load);
    });
    return () => {
      window.removeEventListener('lh-jobs', load);
      window.removeEventListener('lh-backups', load);
    };
  });

  const states = { ok: tr('site_backups.state_ok'), running: tr('site_backups.state_running'), failed: tr('site_backups.state_failed') };
  const columns = [
    { key: 'created_at', label: tr('common.time'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at, strong: true },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => states[r.status] || r.status },
    { key: 'db_size', label: tr('site_backups.database'), text: (r) => (r.db_size ? tr('site_backups.database_info', { size: fmtSize(r.db_size), tables: r.tables }) : ''), sort: (r) => r.db_size },
    { key: 'files_size', label: tr('site_backups.files'), text: (r) => (r.files_size ? tr('site_backups.files_info', { size: fmtSize(r.files_size), files: r.files }) : ''), sort: (r) => r.files_size },
    { key: 'new_bytes', label: tr('site_backups.new'), num: true, text: (r) => (r.format === 2 && r.status === 'ok' ? fmtSize(r.new_bytes) : '–'), sort: (r) => r.new_bytes },
    { key: 'site_name', label: tr('site_backups.source'), text: (r) => (r.origin === 'upload' ? r.site_name + ' · ' + tr('site_backups.uploaded') : r.site_name) },
    { key: 'created_by', label: tr('common.by') }
  ];

  async function openSettings() {
    try {
      const all = await get('/api/backup-settings');
      settingsRow = all.sites.find((r) => r.site_id === site.id) || null;
    } catch (err) {
      fail(err);
    }
  }

  async function check(row) {
    try {
      await checkBackup(row);
      toast(tr('site_backups.check_started'));
      notes = null;
      load();
    } catch (err) {
      fail(err);
    }
  }

  async function remove(row) {
    if (!(await confirmAction({ title: tr('site_backups.delete_title'), message: tr('site_backups.delete_question', { date: fmtDate(row.created_at), site: site.name }), action: tr('common.delete'), danger: true }))) return;
    try {
      await del('/api/backups/' + row.id);
      toast(tr('site_backups.deleted'));
      load();
    } catch (err) {
      fail(err);
    }
  }
</script>

<div id="site-backups">
  <DataTable rows={backups || []} {columns} sortKey="created_at" sortDir={-1} loading={backups === null} search={false} empty={tr('site_backups.none')} onrow={(r) => (notes = r)} count={[tr('site_backups.one'), tr('site_backups.many')]}>
    {#snippet tools()}
      <span class="spacer"></span>
      <button class="btn" type="button" id="sb-restore-plugin" onclick={() => (restoreInfo = true)}>{tr('backups.restore_plugin')}</button>
      <button class="btn" type="button" id="sb-settings" onclick={openSettings}>{tr('backup_settings.button')}</button>
      <button class="btn" type="button" id="sb-upload" onclick={() => (uploading = true)}>{tr('site_backups.upload')}</button>
      <button class="btn primary" type="button" id="sb-start" disabled={(backups || []).some((b) => b.status === 'running')} onclick={() => startJob({ action: 'backup.create', site_ids: [site.id] })}>{tr('site_backups.start')}</button>
    {/snippet}
    {#snippet cell(row)}
      <BackupBadges {row} />
    {/snippet}
    {#snippet actions(row)}
      {#if row.status === 'ok' && !row.damaged}
        {#if row.db_size || row.files_size}<button class="btn small" type="button" data-backup-download={row.id} onclick={() => (downloading = row)}>{tr('site_backups.download_choose')}</button>{/if}
        {#if row.db_size && row.files_size && row.site_prefix}<button class="btn small" type="button" data-backup-restore={row.id} onclick={() => (restoring = row)}>{tr('site_backups.restore')}</button>{/if}
      {/if}
      {#if row.status !== 'running' || row.origin === 'upload'}<button class="btn small danger" type="button" data-backup-delete={row.id} onclick={() => remove(row)}>{tr('common.delete')}</button>{/if}
    {/snippet}
  </DataTable>
</div>

{#if restoring}
  <BackupRestore backup={restoring} onclose={() => (restoring = null)} />
{/if}

{#if uploading}
  <BackupUpload {site} onclose={() => (uploading = false)} ondone={load} />
{/if}

{#if downloading}
  <BackupDownload backup={downloading} onclose={() => (downloading = null)} />
{/if}

{#if restoreInfo}
  <RestorePluginInfo onclose={() => (restoreInfo = false)} />
{/if}

{#if settingsRow}
  <BackupSettingsDialog rows={[settingsRow]} onclose={() => (settingsRow = null)} />
{/if}

{#if notes}
  <Dialog title={tr('site_backups.detail_title', { date: fmtDate(notes.created_at) })} size="m" onclose={() => (notes = null)} guard={false}>
    <div class="form" id="sb-detail">
      <dl class="facts">
        <dt>{tr('common.status')}</dt>
        <dd><BackupBadges row={notes} /></dd>
        {#if notes.db_size}
          <dt>{tr('site_backups.database')}</dt>
          <dd>{tr('site_backups.database_info', { size: fmtSize(notes.db_size), tables: notes.tables })}<br /><span class="mono muted" title={notes.format === 2 ? tr('site_backups.digest') : ''}>SHA-256 {notes.db_sha256}</span></dd>
        {/if}
        {#if notes.files_size}
          <dt>{tr('site_backups.files')}</dt>
          <dd>{tr('site_backups.files_info', { size: fmtSize(notes.files_size), files: notes.files })}<br /><span class="mono muted" title={notes.format === 2 ? tr('site_backups.digest') : ''}>SHA-256 {notes.files_sha256}</span></dd>
        {/if}
        {#if notes.format === 2 && notes.status === 'ok'}
          {#if notes.origin !== 'upload'}
            <dt>{tr('site_backups.sent')}</dt>
            <dd id="sb-detail-sent">{fmtSize(notes.sent_bytes)}</dd>
          {/if}
          <dt>{tr('site_backups.new')}</dt>
          <dd id="sb-detail-new">{fmtSize(notes.new_bytes)}</dd>
          <dt>{tr('site_backups.checked')}</dt>
          <dd id="sb-detail-checked">{notes.checked_at ? fmtDate(notes.checked_at) : tr('site_backups.never_checked')}</dd>
        {/if}
        {#if notes.left_out}
          <dt>{tr('site_backups.left_out')}</dt>
          <dd>{notes.left_out}</dd>
        {/if}
      </dl>
      {#if notes.notes}<pre class="note-body">{notes.notes}</pre>{/if}
    </div>
    {#snippet footer()}
      {#if notes.status === 'ok' && notes.format === 2}<button class="btn" type="button" id="sb-detail-check" disabled={!checkable(notes)} onclick={() => check(notes)}>{tr('site_backups.check')}</button>{/if}
      <button class="btn primary" type="button" onclick={() => (notes = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}
