<script>
  import { tr } from '../lib/i18n.js';
  // Header of the plugin area: installed plugins, own repository and WordPress.org share one menu entry.
  import { canManageAny } from '../lib/app.svelte.js';

  let { current, actions = null } = $props();

  const tabs = $derived([
    { name: 'plugins', label: tr('common.installed') },
    { name: 'repo', label: tr('common.own') },
    { name: 'bundles', label: tr('bundles.title') },
    ...(canManageAny() ? [{ name: 'store', label: 'WordPress.org' }] : [])
  ]);
</script>

<div class="page-head">
  <h1>{tr('common.plugins')}</h1>
  {#if actions}<div class="page-actions">{@render actions()}</div>{/if}
</div>
<div class="tabs page-tabs" role="tablist">
  {#each tabs as t (t.name)}
    <a class="tab" class:active={current === t.name} role="tab" aria-selected={current === t.name} href={'#/' + t.name}>{t.label}</a>
  {/each}
</div>
