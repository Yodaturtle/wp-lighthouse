<script>
  import { tr } from '../lib/i18n.js';
  // Header of the activity area: what Lighthouse did on the sites (the history) and who changed
  // what in Lighthouse (the log) share one menu entry.
  import { isAdmin, canManageAny } from '../lib/app.svelte.js';

  let { current, actions = null } = $props();

  const tabs = $derived([
    { name: 'jobs', label: tr('site_page.history_jobs') },
    ...(canManageAny() ? [{ name: 'site-activity', label: tr('activity.tab_sites') }, { name: 'activity-rules', label: tr('activity.tab_rules') }] : []),
    { name: 'notifications', label: tr('notifications.title') },
    ...(isAdmin() ? [{ name: 'audit', label: tr('common.log') }] : [])
  ]);
  const HINTS = { audit: 'activity_tabs.audit_hint', notifications: 'activity_tabs.notifications_hint', 'site-activity': 'activity_tabs.sites_hint', 'activity-rules': 'activity_tabs.rules_hint' };
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('common.activity')}</h1><div class="sub">{tr(HINTS[current] || 'activity_tabs.jobs_hint')}</div></div>
  {#if actions}<div class="page-actions">{@render actions()}</div>{/if}
</div>
{#if tabs.length > 1}
  <div class="tabs page-tabs" role="tablist">
    {#each tabs as t (t.name)}
      <a class="tab" class:active={current === t.name} role="tab" aria-selected={current === t.name} href={'#/' + t.name}>{t.label}</a>
    {/each}
  </div>
{/if}
