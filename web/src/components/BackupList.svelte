<script>
  // The backups of one site inside the list of all backups: newest first, with deleting the chosen ones.
  import { tr } from '../lib/i18n.js';
  import { del } from '../lib/api.js';
  import { go, fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize } from '../lib/format.js';
  import { downloadBackup, needsDialog } from '../lib/backups.js';
  import DataTable from './DataTable.svelte';
  import BackupDownload from './BackupDownload.svelte';
  import BackupRestore from './BackupRestore.svelte';

  let { site, backups = [], onchanged = null } = $props();

  let picked = $state([]);
  let busy = $state(false);
  let downloading = $state(null);
  let restoring = $state(null);

  async function download(row) {
    if (needsDialog(row)) {
      downloading = row;
      return;
    }
    try {
      await downloadBackup(row, 'all');
    } catch (err) {
      fail(err);
    }
  }

  const STATE = { ok: tr('site_backups.state_ok'), running: tr('site_backups.state_running'), failed: tr('site_backups.state_failed') };
  const STATE_KIND = { ok: 'ok', running: 'info', failed: 'error' };
  const columns = [
    { key: 'created_at', label: tr('backups.created'), strong: true, text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at },
    { key: 'size', label: tr('backups.size'), num: true, text: (r) => fmtSize(r.db_size + r.files_size), sort: (r) => r.db_size + r.files_size },
    { key: 'db_size', label: tr('site_backups.database'), num: true, text: (r) => fmtSize(r.db_size), sort: (r) => r.db_size },
    { key: 'files_size', label: tr('site_backups.files'), num: true, text: (r) => fmtSize(r.files_size), sort: (r) => r.files_size },
    { key: 'origin', label: tr('backups.origin'), text: (r) => (r.origin === 'upload' ? tr('site_backups.uploaded') : tr('shell.product')) },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => STATE[r.status] || r.status },
    { key: 'created_by', label: tr('common.by') }
  ];

  async function remove() {
    const list = backups.filter((b) => picked.includes(b.id) && b.status !== 'running');
    if (!list.length) return;
    if (!(await confirmAction({ title: tr('backups.delete_title'), message: tr('backups.delete_question', { n: list.length }), action: tr('common.delete'), danger: true }))) return;
    busy = true;
    try {
      for (const b of list) await del(`/api/backups/${b.id}`);
      toast(tr('backups.deleted', { n: list.length }));
      picked = [];
    } catch (err) {
      fail(err);
    }
    busy = false;
    onchanged?.();
  }
</script>

<DataTable rows={backups} {columns} rowKey={(r) => r.id} sortKey="created_at" sortDir={-1} search={false} empty={tr('backups.none')} bind:selected={picked} selectable={(r) => r.status !== 'running'} selectionId={`backups-bar-${site.key}`} onrow={site.gone ? null : () => go(`sites/${encodeURIComponent(site.id)}/backups`)}>
  {#snippet selection()}
    <button class="btn danger" type="button" data-backups-delete disabled={busy || !picked.length} onclick={remove}>{tr('backups.delete_n', { n: picked.length })}</button>
    {#if !site.gone}<button class="btn" type="button" data-backups-site onclick={() => go(`sites/${encodeURIComponent(site.id)}/backups`)}>{tr('backups.to_site')}</button>{/if}
  {/snippet}
  {#snippet cell(row, col)}
    <span class="badge {STATE_KIND[row.status] || ''}">{STATE[row.status] || row.status}</span>{#if row.encrypted} <span class="badge" data-encrypted>{tr('backup_settings.encrypted')}</span>{/if}
  {/snippet}
  {#snippet actions(row)}
    {#if row.status === 'ok' && row.db_size && row.files_size}
      <button class="btn small" type="button" data-list-download={row.id} onclick={() => download(row)}>{tr('site_backups.download')}</button>
      {#if row.site_prefix}<button class="btn small" type="button" data-list-restore={row.id} onclick={() => (restoring = row)}>{tr('site_backups.restore')}</button>{/if}
    {/if}
  {/snippet}
</DataTable>

{#if downloading}
  <BackupDownload backup={downloading} onclose={() => (downloading = null)} />
{/if}

{#if restoring}
  <BackupRestore backup={restoring} onclose={() => (restoring = null)} />
{/if}
