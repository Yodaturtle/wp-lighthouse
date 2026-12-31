<script>
  import { tr } from '../lib/i18n.js';
  // Every job that runs right now, to open or to end them.
  import { onMount } from 'svelte';
  import { app } from '../lib/app.svelte.js';
  import { fmtAgo, partState } from '../lib/format.js';
  import { cancelJobs } from '../lib/jobs.js';
  import { jobMenu } from '../lib/menus.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import JobBadge from './JobBadge.svelte';

  let { onclose } = $props();
  let picked = $state([]);
  let now = $state(Date.now());
  onMount(() => {
    const t = setInterval(() => (now = Date.now()), 15000);
    return () => clearInterval(t);
  });

  const chosen = $derived(app.running.filter((j) => picked.includes(j.id) && j.can_cancel));
  // What the job is doing: its running part, or else the next one.
  const current = (job) => job.items.find((it) => it.status === 'running') || job.items.find((it) => it.status === 'queued');
  const doing = (job) => {
    const it = current(job);
    if (!it) return '';
    const state = partState(it, now).text;
    return [it.site_name, it.label, it.message || state].filter(Boolean).join(' · ');
  };
  const columns = [
    { key: 'id', label: tr('jobs.number'), num: true, sort: (r) => r.id },
    { key: 'title', label: tr('common.job'), strong: true, wide: true },
    { key: 'created_by', label: tr('common.by') },
    { key: 'created_at', label: tr('common.started'), text: (r) => (now, fmtAgo(r.created_at)), sort: (r) => r.created_at },
    { key: 'result', label: tr('common.status'), custom: true, text: (r) => doing(r) }
  ];
  async function cancelChosen() {
    if (await cancelJobs(chosen)) picked = [];
  }
</script>

<Dialog title={tr('job_dialog.running_title')} size="xl fit" {onclose} flush>
  <DataTable rows={app.running} {columns} menu={(j) => jobMenu(j)} sortKey="id" sortDir={-1} search={app.running.length > 8} empty={tr('live_jobs.nothing_running')} onrow={(r) => (app.job = r.id)} bind:selected={picked} selectable={(r) => r.can_cancel} selectionId="running-bar">
    {#snippet selection()}
      <span data-menu-heading>{tr('common.selection')}</span>
      <button type="button" id="running-cancel" disabled={!chosen.length} onclick={cancelChosen}>{tr('job_dialog.cancel_many')}</button>
    {/snippet}
    {#snippet cell(row)}
      <JobBadge job={row} />
      <div class="hint" style="white-space: normal">{doing(row)}</div>
    {/snippet}
  </DataTable>
  {#snippet footer()}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>
