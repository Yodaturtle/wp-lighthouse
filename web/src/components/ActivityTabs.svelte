<script>
  import { tr } from '../lib/i18n.js';
  // Header of the activity area: what Lighthouse did on the sites (the history) and who changed
  // what in Lighthouse (the log) share one menu entry.
  import { isAdmin } from '../lib/app.svelte.js';

  let { current, actions = null } = $props();

  const tabs = $derived([{ name: 'jobs', label: tr('common.history') }, { name: 'notifications', label: tr('notifications.title') }, ...(isAdmin() ? [{ name: 'audit', label: tr('common.log') }] : [])]);
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('common.activity')}</h1><div class="sub">{current === 'audit' ? tr('activity_tabs.audit_hint') : current === 'notifications' ? tr('activity_tabs.notifications_hint') : tr('activity_tabs.jobs_hint')}</div></div>
  {#if actions}<div class="page-actions">{@render actions()}</div>{/if}
</div>
{#if tabs.length > 1}
  <div class="tabs page-tabs" role="tablist">
    {#each tabs as t (t.name)}
      <a class="tab" class:active={current === t.name} role="tab" aria-selected={current === t.name} href={'#/' + t.name}>{t.label}</a>
    {/each}
  </div>
{/if}
