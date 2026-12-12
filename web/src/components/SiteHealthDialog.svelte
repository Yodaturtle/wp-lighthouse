<script>
  import { tr } from '../lib/i18n.js';
  import { fmtDate } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';

  // What a site found when it ran the checks of Site Health on itself. All of it is text of the site.
  let { health, name, onclose } = $props();

  const results = { critical: tr('site_health.critical'), recommended: tr('site_health.recommended'), good: tr('site_health.good') };
  const kinds = { critical: 'error', recommended: 'warn', good: 'ok' };
  const rank = { critical: 0, recommended: 1, good: 2 };
  const columns = [
    { key: 'status', label: tr('common.result'), custom: true, text: (r) => results[r.status], sort: (r) => rank[r.status], filter: tr('site_health.all_results') },
    { key: 'badge', label: tr('site_health.area'), filter: tr('site_health.all_areas') },
    { key: 'label', label: tr('site_health.check'), strong: true },
    { key: 'text', label: tr('common.description'), wide: true, custom: true }
  ];
</script>

<Dialog title={tr('site_health.dialog_title', { name })} size="l" {onclose} flush guard={false}>
  <div id="site-health-list">
    <DataTable rows={health.tests} {columns} rowKey={(r) => r.id} sortKey="status" searchPlaceholder={tr('site_health.search')} empty={tr('site_health.none')} count={[tr('site_health.check'), tr('site_health.checks')]}>
      {#snippet cell(row, col)}
        {#if col.key === 'status'}
          <span class="badge {kinds[row.status]}">{results[row.status]}</span>
        {:else}
          <span class="health-text">{row.text}</span>
        {/if}
      {/snippet}
    </DataTable>
  </div>
  {#snippet footer()}
    <span class="muted">{tr('site_health.checked_at', { date: fmtDate(health.at) })}</span>
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>
