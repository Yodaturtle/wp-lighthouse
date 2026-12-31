<script>
  import { tr } from '../lib/i18n.js';
  // What happens on the sites right now: running jobs with their parts, then the ones finished
  // in the last minutes. The state comes from app.running and app.recent, which the live
  // stream keeps current.
  import { onMount } from 'svelte';
  import { app } from '../lib/app.svelte.js';
  import { fmtAgo, partState } from '../lib/format.js';
  import { cancelJobs } from '../lib/jobs.js';
  import { contextMenu } from '../lib/menu.svelte.js';

  const jobMenu = (job) => () => ({ title: job.title, items: [{ label: tr('live_jobs.open_job'), run: () => (app.job = job.id) }, job.can_cancel ? { label: tr('job_dialog.cancel'), danger: true, run: () => cancelJobs([job]) } : null] });

  const MAX_PARTS = 5; // parts shown per running job; the dialog has all of them
  const MAX_RECENT = 3;

  // Relative times move on without a reload.
  let now = $state(Date.now());
  onMount(() => {
    const t = setInterval(() => (now = Date.now()), 30000);
    return () => clearInterval(t);
  });
  const ago = (ts) => (now, fmtAgo(ts));

  const ORDER = { running: 0, queued: 1, failed: 2, skipped: 3, cancelled: 3, ok: 4 };
  function parts(job) {
    // The closing inventory is shown only while it is the step being worked on.
    return job.items.filter((it) => !it.closing || it.status === 'running').sort((a, b) => (ORDER[a.status] ?? 9) - (ORDER[b.status] ?? 9));
  }
  function counts(job) {
    const list = job.items.filter((it) => !it.closing);
    const c = { total: list.length, ok: 0, failed: 0, running: 0, queued: 0, dismissed: 0, cancelled: 0 };
    for (const it of list) {
      if (it.status === 'ok') c.ok++;
      else if (it.status === 'dismissed') c.dismissed++;
      else if (it.status === 'cancelled') c.cancelled++;
      else if (it.status === 'failed' || it.status === 'skipped') c.failed++;
      else if (it.status === 'running') c.running++;
      else c.queued++;
    }
    // A job whose parts are done but whose closing inventory still runs is not finished yet.
    c.closing = !c.running && !c.queued && job.items.some((it) => it.closing && (it.status === 'running' || it.status === 'queued'));
    return c;
  }
  const pct = (n, total) => (total ? (100 * n) / total : 0);
  function partStatus(it) {
    if (it.closing) return { text: tr('common.inventory'), kind: 'info' };
    if (it.waiting) return { text: tr('live_jobs.waiting_for_poll'), kind: '' };
    return partState(it, now);
  }

  const running = $derived(app.running);
  const recent = $derived(app.recent.slice(0, MAX_RECENT));
</script>

<div class="card live-jobs" id="ov-live">
  {#if !running.length && !recent.length}
    <div class="live-empty muted">{tr('live_jobs.nothing_running')}</div>
  {/if}
  {#each running as job (job.id)}
    {@const c = counts(job)}
    {@const list = parts(job)}
    <div class="live-job" data-job={job.id} use:contextMenu={jobMenu(job)}>
      <button class="live-head" type="button" title={tr('live_jobs.show_all_parts')} onclick={() => (app.job = job.id)}>
        <span class="live-title">{job.title}</span>
        <span class="muted live-meta">{job.created_by} · {ago(job.created_at)}</span>
        <span class="badge info live-state">{c.closing ? tr('live_jobs.reading_inventory') : c.total > 1 ? tr('live_jobs.running_n_of_total', { v: c.ok + c.failed + c.cancelled, total: c.total }) : tr('common.running')}</span>
      </button>
      <div class="live-bar" aria-hidden="true">
        <span class="ok" style="width: {pct(c.ok, c.total)}%"></span><span class="failed" style="width: {pct(c.failed, c.total)}%"></span><span class="bar-running" style="width: {pct(c.running, c.total)}%"></span>
      </div>
      <div class="live-parts">
        {#each list.slice(0, MAX_PARTS) as it, i (i)}
          <div class="live-part st-{it.closing ? 'running' : it.status}">
            <span class="live-site" title={it.site_name}>{it.site_name}</span>
            <span class="live-label" title={it.label}>{it.label}</span>
            <span class="live-status" title={partStatus(it).text}>{partStatus(it).text}</span>
            <span class="live-msg muted" title={it.message}>{it.message}</span>
          </div>
        {/each}
      </div>
      {#if list.length > MAX_PARTS}
        <button class="live-more" type="button" onclick={() => (app.job = job.id)}>{tr('live_jobs.n_more_show_all', { v: list.length - MAX_PARTS })}</button>
      {/if}
    </div>
  {/each}
  {#each recent as job (job.id)}
    {@const c = counts(job)}
    <div class="live-job done" data-job={job.id} use:contextMenu={jobMenu(job)}>
      <button class="live-head" type="button" title={tr('live_jobs.show_result')} onclick={() => (app.job = job.id)}>
        <span class="live-title">{job.title}</span>
        <span class="muted live-meta">{tr('live_jobs.done_by_ago', { created_by: job.created_by, ago: ago(job.finished_at) })}</span>
        {#if c.failed}
          <span class="badge error live-state">{tr('common.failed_of_total', { failed: c.failed, total: c.total })}</span>
        {:else if c.cancelled}
          <span class="badge warn live-state">{tr('common.cancelled_of_total', { cancelled: c.cancelled, total: c.total })}</span>
        {:else}
          <span class="badge ok live-state">{c.total > 1 ? tr('common.done_of_total', { ok: c.ok, total: c.total, v: c.dismissed ? " " + tr('common.dismissed_n', { dismissed: c.dismissed }) : '' }) : c.dismissed ? tr('common.dismissed') : tr('common.resolved')}</span>
        {/if}
      </button>
      <div class="live-bar" aria-hidden="true">
        <span class="ok" style="width: {pct(c.ok, c.total)}%"></span><span class="failed" style="width: {pct(c.failed, c.total)}%"></span>
      </div>
    </div>
  {/each}
</div>
