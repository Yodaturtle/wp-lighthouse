<script>
  // Horizontal bars, largest first as given: [{ label, value, href }]. The value is shown with format.
  let { items = [], format = (v) => String(v), kind = '' } = $props();
  const max = $derived(Math.max(1, ...items.map((i) => i.value)));
</script>

<div class="bar-list">
  {#each items as it, i (it.label + i)}
    {#if it.href}
      <a class="bar-row" href={it.href} title={`${it.label}: ${format(it.value)}`}>
        <span class="bar-label">{it.label}</span>
        <span class="bar-track"><span class="bar-fill {kind}" style={`width: ${Math.max(2, (it.value / max) * 100)}%`}></span></span>
        <span class="bar-value">{format(it.value)}</span>
      </a>
    {:else}
      <div class="bar-row" title={`${it.label}: ${format(it.value)}`}>
        <span class="bar-label">{it.label}</span>
        <span class="bar-track"><span class="bar-fill {kind}" style={`width: ${Math.max(2, (it.value / max) * 100)}%`}></span></span>
        <span class="bar-value">{format(it.value)}</span>
      </div>
    {/if}
  {/each}
</div>
