<script>
  import { tr, locale } from '../../lib/i18n.js';
  // Columns per day with the parts of jobs that ended well and those that failed stacked.
  let { days = [] } = $props();
  const max = $derived(Math.max(1, ...days.map((d) => d.ok + d.failed)));
  const date = (d) => new Date(d.day + 'T12:00:00');
  const weekday = (d) => new Intl.DateTimeFormat(locale, { weekday: 'short' }).format(date(d));
  const label = (d) => new Intl.DateTimeFormat(locale, { weekday: 'short', day: '2-digit', month: '2-digit' }).format(date(d));
</script>

<div class="day-bars" role="img" aria-label={tr('charts.jobs_days')}>
  {#each days as d (d.day)}
    <div class="day-col" title={tr('charts.day_tip', { day: label(d), ok: d.ok, failed: d.failed })}>
      <div class="day-stack">
        {#if d.failed}<span class="seg failed" style={`height: ${(d.failed / max) * 100}%`}></span>{/if}
        {#if d.ok}<span class="seg ok" style={`height: ${(d.ok / max) * 100}%`}></span>{/if}
      </div>
      <span class="day-label">{weekday(d)}</span>
    </div>
  {/each}
</div>
<div class="chart-legend">
  <span><i class="dot ok"></i>{tr('charts.done')}</span>
  <span><i class="dot failed"></i>{tr('charts.failed')}</span>
</div>
