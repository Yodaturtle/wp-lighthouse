<script>
  import { tr, locale } from '../../lib/i18n.js';
  // Columns per day with the parts stacked: by default the parts of jobs that ended well and those
  // that failed. series names the values of a day, bottom first: [{ key, kind, label }]; tip gives
  // the text shown over a day from its date and its values.
  let {
    days = [],
    label = tr('charts.jobs_days'),
    series = [
      { key: 'ok', kind: 'ok', label: tr('charts.done') },
      { key: 'failed', kind: 'failed', label: tr('charts.failed') }
    ],
    tip = (day, d) => tr('charts.day_tip', { day, ok: d.ok, failed: d.failed })
  } = $props();
  const sum = (d) => series.reduce((n, s) => n + (d[s.key] || 0), 0);
  const max = $derived(Math.max(1, ...days.map(sum)));
  const date = (d) => new Date(d.day + 'T12:00:00');
  const weekday = (d) => new Intl.DateTimeFormat(locale, { weekday: 'short' }).format(date(d));
  const dayText = (d) => new Intl.DateTimeFormat(locale, { weekday: 'short', day: '2-digit', month: '2-digit' }).format(date(d));
  // Drawn from the top: the last series lies on top of the column.
  const top = $derived([...series].reverse());
</script>

<div class="day-bars" role="img" aria-label={label}>
  {#each days as d (d.day)}
    <div class="day-col" title={tip(dayText(d), d)}>
      <div class="day-stack">
        {#each top as s (s.key)}
          {#if d[s.key]}<span class="seg {s.kind}" style={`height: ${(d[s.key] / max) * 100}%`}></span>{/if}
        {/each}
      </div>
      <span class="day-label">{weekday(d)}</span>
    </div>
  {/each}
</div>
<div class="chart-legend">
  {#each series as s (s.key)}<span><i class="dot {s.kind}"></i>{s.label}</span>{/each}
</div>
