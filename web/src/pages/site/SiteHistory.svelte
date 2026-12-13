<script>
  // What was done on a site, which versions its plugins had, its notifications and its log.
  import { tr } from '../../lib/i18n.js';
  import { app } from '../../lib/app.svelte.js';
  import { fmtDate, JOB_STATUS, NOTE_EVENTS, NOTE_LEVELS, periodSince, periodSinceTitle } from '../../lib/format.js';
  import DataTable from '../../components/DataTable.svelte';
  import { jobPartMenu } from '../../lib/menus.js';
  import { get } from '../../lib/api.js';
  import NotificationDialog from '../../components/NotificationDialog.svelte';
  import ActivityList from '../../components/ActivityList.svelte';

  let { data, historyView = $bindable() } = $props();

  // The notifications of the site are fetched when their view is opened, and again when new ones arrive.
  let notes = $state(null);
  let note = $state(null);
  async function loadNotes() {
    try {
      notes = (await get('/api/notifications?site=' + encodeURIComponent(data.site.id), { quiet: true })).items;
    } catch {
      notes = [];
    }
  }
  $effect(() => {
    if (historyView !== 'notes') return;
    loadNotes();
    window.addEventListener('lh-notes', loadNotes);
    return () => window.removeEventListener('lh-notes', loadNotes);
  });
  const noteLevels = NOTE_LEVELS;
  const noteColumns = [
    { key: 'ts', label: tr('common.time'), text: (r) => fmtDate(r.ts), sort: (r) => r.id },
    { key: 'level', label: tr('notifications.level'), custom: true, text: (r) => noteLevels[r.level] || r.level, filter: tr('notifications.all_levels') },
    { key: 'event', label: tr('notifications.kind'), text: (r) => NOTE_EVENTS[r.event] || r.event, filter: tr('notifications.all_kinds') },
    { key: 'subject', label: tr('notifications.subject'), strong: true, wide: true },
    { key: 'actor', label: tr('common.by') }
  ];

  const historyColumns = [
    { key: 'created_at', label: tr('common.time'), text: (r) => fmtDate(r.created_at, true), sort: (r) => r.created_at },
    { key: 'job_title', label: tr('common.job'), strong: true },
    { key: 'label', label: tr('site_page.part') },
    { key: 'status', label: tr('common.result'), custom: true, text: (r) => JOB_STATUS[r.status]?.text || r.status, filter: tr('common.all_results') },
    { key: 'message', label: tr('common.message'), wide: true },
    { key: 'created_by', label: tr('common.by'), filter: tr('common.all_users') }
  ];
  const logColumns = [
    { key: 'ts', label: tr('common.time'), text: (r) => fmtDate(r.ts, true), sort: (r) => r.ts },
    { key: 'actor', label: tr('common.users'), filter: tr('common.all_users') },
    { key: 'detail', label: tr('common.job'), wide: true }
  ];
  const VERSION_KINDS = { wordpress: 'WordPress', php: 'PHP', theme: tr('common.theme'), plugin: tr('common.plugin') };
  const kindRank = { wordpress: 0, php: 1, theme: 2, plugin: 3 };
  const versionRows = $derived((data?.versions || []).map((p) => ({ ...p, id: `${p.kind}|${p.slug}|${p.version}|${p.seen_at}` })));
  const versionColumns = [
    { key: 'kind', label: tr('site_page.component'), text: (r) => VERSION_KINDS[r.kind] || r.kind, sort: (r) => kindRank[r.kind] ?? 9, filter: tr('site_page.all_components') },
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'version', label: tr('common.version') },
    { key: 'from', label: tr('plugin_history.from'), custom: true, text: periodSince, sort: (r) => r.files_at || r.seen_at },
    { key: 'to', label: tr('plugin_history.to'), custom: true, text: (r) => (r.ended_at ? fmtDate(r.ended_at) : tr('site_page.version_current')), sort: (r) => r.ended_at || Number.MAX_SAFE_INTEGER }
  ];
</script>

{#if historyView === 'activity'}
  <ActivityList site={data.site} />
{:else if historyView === 'notes'}
  <div id="site-notes">
    <DataTable rows={notes || []} columns={noteColumns} sortKey="ts" sortDir={-1} loading={notes === null} searchPlaceholder={tr('notifications.search')} empty={tr('notifications.none')} onrow={(r) => (note = r)}>
      {#snippet cell(row)}
        <span class="badge {row.level === 'info' ? '' : row.level}">{noteLevels[row.level] || row.level}</span>
      {/snippet}
    </DataTable>
  </div>
  {#if note}
    <NotificationDialog {note} onclose={() => (note = null)} />
  {/if}
{:else if historyView === 'log' || !data.history}
  <div id="site-log">
    <DataTable rows={data.log} columns={logColumns} sortKey="ts" sortDir={-1} searchPlaceholder={tr('common.search_log')} empty={tr('site_page.no_entries_yet')} />
  </div>
{:else if historyView === 'versions'}
  <div id="site-versions">
    <DataTable rows={versionRows} columns={versionColumns} sortKey="from" sortDir={-1} searchPlaceholder={tr('site_page.search_versions')} empty={tr('plugin_history.empty')}>
      {#snippet cell(row, col)}
        {#if col.key === 'from'}
          <span title={periodSinceTitle(row)}>{periodSince(row)}</span>
        {:else if row.ended_at}
          <span>{fmtDate(row.ended_at)}</span> <span class="muted">{tr('plugin_history.ended_' + row.ended)}</span>
        {:else}
          <span class="badge ok">{tr('site_page.version_current')}</span>
        {/if}
      {/snippet}
    </DataTable>
  </div>
{:else}
  <DataTable rows={data.history} columns={historyColumns} rowKey={(r) => r.job_id + '-' + r.label} menu={(r) => jobPartMenu(r)} sortKey="created_at" sortDir={-1} searchPlaceholder={tr('site_page.search_history')} empty={tr('site_page.no_jobs_for_site')} onrow={(r) => (app.job = r.job_id)}>
    {#snippet cell(row)}
      <span class="badge {JOB_STATUS[row.status]?.kind || ''}">{JOB_STATUS[row.status]?.text || row.status}</span>
    {/snippet}
  </DataTable>
{/if}
