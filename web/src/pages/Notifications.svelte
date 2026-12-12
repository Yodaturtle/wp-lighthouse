<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { app, notesSeen, refreshNotes } from '../lib/app.svelte.js';
  import { fmtDate, NOTE_EVENTS, NOTE_LEVELS } from '../lib/format.js';
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import DataTable from '../components/DataTable.svelte';
  import NotificationDialog from '../components/NotificationDialog.svelte';

  // Everything Lighthouse told: problems it found and what the sites report about themselves.
  let detail = $state(null);
  let loaded = $state(false);

  onMount(async () => {
    await refreshNotes();
    loaded = true;
    notesSeen();
  });

  const levels = NOTE_LEVELS;
  const columns = [
    { key: 'ts', label: tr('common.time'), text: (r) => fmtDate(r.ts), sort: (r) => r.id },
    { key: 'level', label: tr('notifications.level'), custom: true, text: (r) => levels[r.level] || r.level, filter: tr('notifications.all_levels') },
    { key: 'event', label: tr('notifications.kind'), text: (r) => NOTE_EVENTS[r.event] || r.event, filter: tr('notifications.all_kinds') },
    { key: 'site_name', label: tr('common.site'), filter: tr('common.all_sites') },
    { key: 'subject', label: tr('notifications.subject'), strong: true, wide: true },
    { key: 'actor', label: tr('common.by') }
  ];
</script>

<ActivityTabs current="notifications" />

<div class="card">
  <DataTable rows={app.notes.items} {columns} persist="notifications" sortKey="ts" sortDir={-1} loading={!loaded} find={app.route.query.site || ''} searchPlaceholder={tr('notifications.search')} empty={tr('notifications.none')} onrow={(r) => (detail = r)} count={[tr('notifications.one'), tr('notifications.title')]}>
    {#snippet cell(row)}
      <span class="badge {row.level === 'info' ? '' : row.level}">{levels[row.level] || row.level}</span>
    {/snippet}
  </DataTable>
</div>

{#if detail}
  <NotificationDialog note={detail} onclose={() => (detail = null)} />
{/if}
