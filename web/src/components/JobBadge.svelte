<script>
  import { tr } from '../lib/i18n.js';
  // How a job of a list stands.
  let { job } = $props();
</script>

{#if job.open > 0}
  <span class="badge info">{tr('common.running_progress', { v: job.ok + job.failed + (job.cancelled || 0), total: job.total })}</span>
{:else if job.failed > 0}
  <span class="badge error">{tr('common.failed_of_total', { failed: job.failed, total: job.total })}</span>
{:else if job.cancelled > 0}
  <span class="badge warn">{tr('common.cancelled_of_total', { cancelled: job.cancelled, total: job.total })}</span>
{:else}
  <span class="badge ok">{tr('common.done_of_total', { ok: job.ok, total: job.total, v: job.dismissed ? ' ' + tr('common.dismissed_n', { dismissed: job.dismissed }) : '' })}</span>
{/if}
