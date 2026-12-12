<script>
  // A ring of parts with a legend: [{ label, value, kind, href }]; the total stands in the middle.
  let { parts = [], center = '' } = $props();
  const total = $derived(parts.reduce((n, p) => n + p.value, 0));
  const R = 40;
  const C = 2 * Math.PI * R;
  const arcs = $derived.by(() => {
    let offset = 0;
    return parts.filter((p) => p.value > 0).map((p) => {
      const len = (p.value / total) * C;
      const arc = { ...p, dash: `${len} ${C - len}`, offset: -offset };
      offset += len;
      return arc;
    });
  });
</script>

<div class="donut">
  <svg viewBox="0 0 100 100" role="img" aria-label={parts.map((p) => `${p.label}: ${p.value}`).join(', ')}>
    <circle class="donut-track" cx="50" cy="50" r={R} />
    {#each arcs as a (a.label)}
      <circle class="donut-arc {a.kind}" cx="50" cy="50" r={R} stroke-dasharray={a.dash} stroke-dashoffset={a.offset} transform="rotate(-90 50 50)"><title>{a.label}: {a.value}</title></circle>
    {/each}
    <text x="50" y="49" class="donut-num">{total}</text>
    <text x="50" y="62" class="donut-cap">{center}</text>
  </svg>
  <ul class="donut-legend">
    {#each parts as p (p.label)}
      <li>
        {#if p.href}<a href={p.href}><i class="dot {p.kind}"></i>{p.label}<b>{p.value}</b></a>{:else}<span><i class="dot {p.kind}"></i>{p.label}<b>{p.value}</b></span>{/if}
      </li>
    {/each}
  </ul>
</div>
