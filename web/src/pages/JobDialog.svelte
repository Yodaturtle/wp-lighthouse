<script>
  import { tr } from '../lib/i18n.js';
  import Loading from '../components/Loading.svelte';
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { app, fail, toast } from '../lib/app.svelte.js';
  import { fmtDate, JOB_STATUS } from '../lib/format.js';
  import Dialog from '../components/Dialog.svelte';
  import DataTable from '../components/DataTable.svelte';
  import { jobPartMenu } from '../lib/menus.js';

  let { id, onclose } = $props();
  let job = $state(null);
  let timer;
  // Archives the parts of the job fetched from their sites, by part.
  let files = $state({});
  async function loadFiles() {
    try {
      files = Object.fromEntries((await get(`/api/jobs/${id}/files`, { quiet: true })).map((f) => [f.item_id, f]));
    } catch {
      files = {};
    }
  }

  async function load() {
    try {
      job = await get('/api/jobs/' + id);
      if (job.open === 0) clearInterval(timer);
      if (job.items.some((it) => it.command === 'code.pack' && it.status === 'ok' && !files[it.id])) loadFiles();
    } catch (err) {
      clearInterval(timer);
      fail(err);
      onclose?.();
    }
  }
  // With the live stream the dialog follows every change; without it, it asks at intervals.
  const tick = () => !app.live && load();
  const changed = () => job?.open !== 0 && load();
  onMount(() => {
    load();
    timer = setInterval(tick, 1500);
    window.addEventListener('lh-jobs', changed);
    return () => {
      clearInterval(timer);
      window.removeEventListener('lh-jobs', changed);
    };
  });

  const columns = [
    { key: 'site_name', label: tr('common.site'), strong: true },
    { key: 'label', label: tr('common.action') },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => JOB_STATUS[r.status]?.text || r.status },
    { key: 'message', label: tr('common.message'), custom: true }
  ];

  async function dismiss() {
    try {
      const res = await post(`/api/jobs/${id}/dismiss`);
      toast(tr('job_dialog.parts_dismissed', { dismissed: res.dismissed }));
      load();
    } catch (err) {
      fail(err);
    }
  }

  async function retry() {
    try {
      const res = await post(`/api/jobs/${id}/retry`);
      toast(tr('job_dialog.parts_requeued', { requeued: res.requeued }));
      clearInterval(timer);
      timer = setInterval(tick, 1500);
      job.open = 1;
      load();
    } catch (err) {
      fail(err);
    }
  }
</script>

<Dialog title={job ? tr('job_dialog.title', { id: job.id, title: job.title }) : tr('common.job')} size="xl fit" {onclose} flush>
  {#if job}
    <DataTable rows={job.items} {columns} menu={jobPartMenu} search={job.items.length > 8} searchPlaceholder={tr('common.search_site')}>
      {#snippet tools()}
        <span class="muted">{tr('job_dialog.started_by', { fmtDate: fmtDate(job.created_at, true), created_by: job.created_by })}</span>
      {/snippet}
      {#snippet cell(row, col)}
        {#if col.key === 'status'}
          <span class="badge {JOB_STATUS[row.status]?.kind}">{JOB_STATUS[row.status]?.text || row.status}</span>
        {:else}
          <span style="white-space: normal">{row.message || '–'}</span>
          {#if files[row.id]}<a class="btn small" data-fetched={row.id} href={'/api/job-items/' + row.id + '/file'} download={files[row.id].name}>{tr('common.download')}</a>{/if}
        {/if}
      {/snippet}
    </DataTable>
  {:else}
    <Loading />
  {/if}
  {#snippet footer()}
    {#if job?.failed > 0 && job.open === 0}
      <button class="btn" type="button" id="job-dismiss" title={tr('job_dialog.dismiss_hint')} onclick={dismiss}>{tr('job_dialog.dismiss_failed')}</button>
      <!-- A failed step of a sequence is not repeated on its own; the job is started again instead. -->
      {#if job.items.some((it) => it.status === 'failed' && !it.chained)}<button class="btn" type="button" id="job-retry" onclick={retry}>{tr('job_dialog.retry_failed')}</button>{/if}
    {/if}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>
