<script>
  // Key figures of a page: { num, cap, kind, href } with kind ok, warn, error or empty; with href
  // the tile leads to where the figure comes from.
  let { items = [] } = $props();
</script>

<div class="tiles">
  {#each items as t, i (i)}
    {#if t.href}
      <a class="tile {t.kind || ''}" href={t.href} data-tile={t.key || undefined}><div class="num" title={String(t.num)}>{t.num}</div><div class="cap">{t.cap}</div></a>
    {:else}
      <div class="tile {t.kind || ''}" data-tile={t.key || undefined}><div class="num" title={String(t.num)}>{t.num}</div><div class="cap">{t.cap}</div></div>
    {/if}
  {/each}
</div>
