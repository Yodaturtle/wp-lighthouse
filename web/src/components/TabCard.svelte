<script>
  // Card with tabs for the details of a page. The current tab is part of the address.
  let { tabs = [], current, onselect, children } = $props();
</script>

<div class="card">
  <div class="dialog-tabs">
    <div class="tabs" role="tablist">
      {#each tabs as t (t.key)}
        <button class="tab" class:active={current === t.key} role="tab" aria-selected={current === t.key} type="button" onclick={() => onselect(t.key)}>{t.label}</button>
      {/each}
    </div>
  </div>
  {@render children?.()}
</div>
