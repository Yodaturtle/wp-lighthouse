<script>
  // One line of a settings list: the name (and an optional note) on the left, the control on the right.
  // type "bool" keeps a single checkbox small on the right; stack puts the control below the name.
  let { id = undefined, label, hint = '', type = '', stack = false, field = undefined, children } = $props();
</script>

<div class="setting" class:stack data-type={type || undefined} data-field={field || id}>
  <div class="setting-text">
    {#if id}<label for={id}>{label}</label>{:else}<span class="label">{label}</span>{/if}
    {#if hint}<span class="hint">{hint}</span>{/if}
  </div>
  <div class="setting-control">{@render children?.()}</div>
</div>
