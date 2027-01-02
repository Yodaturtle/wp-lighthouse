<script>
  import { tr } from '../lib/i18n.js';
  import Loading from '../components/Loading.svelte';
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { app, fail, toast } from '../lib/app.svelte.js';
  import { fmtDate, partState } from '../lib/format.js';
  import { cancelJobs, cancelPart } from '../lib/jobs.js';
  import Dialog from '../components/Dialog.svelte';
  import DataTable from '../components/DataTable.svelte';
  import { jobPartMenu } from '../lib/menus.js';

  let { id, onclose } = $props();
  let job = $state(null);
  let timer;
  // The time a site still has to report back runs on without a reload.
  let now = $state(Date.now());
  // Archives the parts of the job fetched from their sites, by part.
  let files = $state({});
  async function loadFiles() {
    try {
      files = Object.fromEntries((await get(`/api/jobs/${id}/files`, { quiet: true })).map((f) => [f.item_id, f]));
    } catch {
      files = {};
    }
  }

  // Answers can overtake one another; only that of the newest request counts.
  let asked = 0;
  async function load() {
    const mine = ++asked;
    lastAsked = Date.now();
    try {
      const fresh = await get('/api/jobs/' + id);
      if (mine !== asked) return;
      job = fresh;
      if (job.open === 0) clearInterval(timer);
      if (job.items.some((it) => it.command === 'code.pack' && it.status === 'ok' && !files[it.id])) loadFiles();
    } catch (err) {
      if (mine !== asked) return;
      // A short interruption while the job runs does not close the dialog.
      if (job && !(err.status >= 400 && err.status < 500)) return;
      clearInterval(timer);
      fail(err);
      onclose?.();
    }
  }
  // With the live stream the dialog follows every change and looks now and then on its own, in
  // case an announcement got lost; without the stream it asks at short intervals.
  let lastAsked = 0;
  const tick = () => Date.now() - lastAsked >= (app.live ? 5000 : 1400) && load();
  const changed = () => job?.open !== 0 && load();
  onMount(() => {
    load();
    timer = setInterval(tick, 1500);
    const clock = setInterval(() => (now = Date.now()), 15000);
    window.addEventListener('lh-jobs', changed);
    return () => {
      clearInterval(timer);
      clearInterval(clock);
      window.removeEventListener('lh-jobs', changed);
    };
  });

  const columns = [
    { key: 'site_name', label: tr('common.site'), strong: true },
    { key: 'label', label: tr('common.action') },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => partState(r, now).text },
    { key: 'message', label: tr('common.message'), custom: true }
  ];

  const openPart = (it) => it.status === 'queued' || it.status === 'running';
  const openParts = $derived((job?.items || []).filter((it) => openPart(it) && it.command !== 'final.report'));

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

{#snippet partActions(row)}
  {#if openPart(row) && row.command !== 'final.report'}<button class="btn small" type="button" data-cancel-part={row.id} onclick={async () => (await cancelPart(job.id, row)) && load()}>{tr('common.cancel')}</button>{/if}
{/snippet}

<Dialog title={job ? tr('job_dialog.title', { id: job.id, title: job.title }) : tr('common.job')} size="xl fit" {onclose} flush>
  {#if job}
    <DataTable rows={job.items} {columns} menu={jobPartMenu} search={job.items.length > 8} searchPlaceholder={tr('common.search_site')} actions={job.can_cancel && openParts.length > 1 ? partActions : null}>
      {#snippet tools()}
        <span class="muted">{tr('job_dialog.started_by', { fmtDate: fmtDate(job.created_at, true), created_by: job.created_by })}</span>
      {/snippet}
      {#snippet cell(row, col)}
        {#if col.key === 'status'}
          {@const state = partState(row, now)}
          <span class="badge {state.kind}">{state.text}</span>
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
    {#if job?.can_cancel}<button class="btn danger" type="button" id="job-cancel" onclick={async () => (await cancelJobs([job])) && load()}>{tr('job_dialog.cancel')}</button>{/if}
    {#if (job?.failed > 0 || job?.cancelled > 0) && job.open === 0}
      {#if job.failed > 0}<button class="btn" type="button" id="job-dismiss" title={tr('job_dialog.dismiss_hint')} onclick={dismiss}>{tr('job_dialog.dismiss_failed')}</button>{/if}
      <!-- A failed step of a sequence is not repeated on its own; the job is started again instead. -->
      {#if job.items.some((it) => (it.status === 'failed' || it.status === 'cancelled') && !it.chained)}<button class="btn" type="button" id="job-retry" onclick={retry}>{tr('job_dialog.retry_failed')}</button>{/if}
    {/if}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>
