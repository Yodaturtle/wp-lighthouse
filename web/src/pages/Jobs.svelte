<script>
  import { tr } from '../lib/i18n.js';
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, fail, go } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import JobBadge from '../components/JobBadge.svelte';
  import { cancelJobs } from '../lib/jobs.js';
  import JobDialog from './JobDialog.svelte';
  import { jobMenu } from '../lib/menus.js';

  let jobs = $state([]);
  let picked = $state([]);
  // Jobs that still run and may be ended.
  const cancellable = $derived(new Set(app.running.filter((j) => j.can_cancel).map((j) => j.id)));
  const chosen = $derived(jobs.filter((j) => picked.includes(j.id) && cancellable.has(j.id)));
  async function cancelChosen() {
    if (!(await cancelJobs(chosen))) return;
    picked = [];
    load();
  }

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
    { key: 'result', label: tr('common.result'), custom: true, text: (r) => (r.open > 0 ? tr('jobs.running') : r.failed > 0 ? tr('jobs.failed') : r.cancelled > 0 ? tr('jobs.cancelled') : tr('jobs.done')), filter: { all: tr('common.all_results'), label: (v) => v[0].toUpperCase() + v.slice(1) } }
  ];
</script>

<ActivityTabs current="jobs" />

<div class="card">
  <DataTable rows={jobs} {columns} persist="jobs" menu={(j) => jobMenu(j, load)} sortKey="id" sortDir={-1} searchPlaceholder={tr('jobs.search_job')} empty={tr('common.no_jobs_yet')} onrow={(r) => go('jobs/' + r.id)} bind:selected={picked} selectable={(r) => cancellable.has(r.id)} selectionId="jobs-bar">
    {#snippet selection()}
      <span data-menu-heading>{tr('common.selection')}</span>
      <button type="button" id="jobs-cancel" disabled={!chosen.length} onclick={cancelChosen}>{tr('job_dialog.cancel_many')}</button>
    {/snippet}
    {#snippet cell(row)}
      <JobBadge job={row} />
    {/snippet}
  </DataTable>
</div>

{#if param}
  {#key param}
    <JobDialog id={param} onclose={() => { go('jobs'); load(); }} />
  {/key}
{/if}
