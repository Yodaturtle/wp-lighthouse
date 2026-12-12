<script>
  import { tr } from '../lib/i18n.js';
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, fail, go } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import JobDialog from './JobDialog.svelte';
  import { jobMenu } from '../lib/menus.js';

  let jobs = $state([]);

  async function load() {
    try {
      jobs = await get('/api/jobs');
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    const timer = setInterval(() => !app.live && jobs.some((j) => j.open > 0) && load(), 3000);
    window.addEventListener('lh-jobs', load);
    return () => {
      clearInterval(timer);
      window.removeEventListener('lh-jobs', load);
    };
  });

  const param = $derived(app.route.params[0] || '');
  const columns = [
    { key: 'id', label: tr('jobs.number'), num: true, sort: (r) => r.id },
    { key: 'title', label: tr('common.job'), strong: true, wide: true },
    { key: 'created_by', label: tr('common.by'), filter: tr('common.all_users') },
    { key: 'created_at', label: tr('common.started'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at },
    { key: 'result', label: tr('common.result'), custom: true, text: (r) => (r.open > 0 ? tr('jobs.running') : r.failed > 0 ? tr('jobs.failed') : tr('jobs.done')), filter: { all: tr('common.all_results'), label: (v) => v[0].toUpperCase() + v.slice(1) } }
  ];
</script>

<ActivityTabs current="jobs" />

<div class="card">
  <DataTable rows={jobs} {columns} persist="jobs" menu={(j) => jobMenu(j, load)} sortKey="id" sortDir={-1} searchPlaceholder={tr('jobs.search_job')} empty={tr('common.no_jobs_yet')} onrow={(r) => go('jobs/' + r.id)}>
    {#snippet cell(row)}
      {#if row.open > 0}
        <span class="badge info">{tr('common.running_progress', { v: row.ok + row.failed, total: row.total })}</span>
      {:else if row.failed > 0}
        <span class="badge error">{tr('common.failed_of_total', { failed: row.failed, total: row.total })}</span>
      {:else}
        <span class="badge ok">{tr('common.done_of_total', { ok: row.ok, total: row.total, v: row.dismissed ? " " + tr('common.dismissed_n', { dismissed: row.dismissed }) : '' })}</span>
      {/if}
    {/snippet}
  </DataTable>
</div>

{#if param}
  {#key param}
    <JobDialog id={param} onclose={() => { go('jobs'); load(); }} />
  {/key}
{/if}
