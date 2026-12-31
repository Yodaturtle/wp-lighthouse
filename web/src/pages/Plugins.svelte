<script>
  import { tr } from '../lib/i18n.js';
  import PluginTabs from '../components/PluginTabs.svelte';
  // Which plugin runs on which site in which version.
  import { onMount, untrack } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, canRepo, fail, go, takeIn } from '../lib/app.svelte.js';
  import { SOURCE_LABELS } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import DropTarget from '../components/DropTarget.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';
  import PluginDialog from '../components/PluginDialog.svelte';
  import { pluginMenu } from '../lib/menus.js';
  import { chooseUpdates } from '../lib/actions.js';
  import { noZero } from '../lib/format.js';

  let rows = $state([]);
  let selected = $state([]);
  const pickedUpdates = $derived(rows.filter((r) => selected.includes(r.slug) && r.updates > 0));
  let filter = $state(untrack(() => (app.route.query?.filter === 'superseded' ? ['superseded'] : [])));

  async function load() {
    try {
      rows = await get('/api/plugins');
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    window.addEventListener('lh-job-closed', load);
    return () => window.removeEventListener('lh-job-closed', load);
  });

  const param = $derived(app.route.params[0] || '');
  const current = $derived(rows.find((r) => r.slug === param));
  // Plugins that have a successor and are still installed somewhere.
  const superseded = $derived(rows.filter((r) => r.successor));
  const STATES = { updates: (r) => r.updates > 0, mixed: (r) => r.versions.length > 1, superseded: (r) => !!r.successor };
  const shown = $derived(filter.length ? rows.filter((r) => filter.some((f) => STATES[f]?.(r))) : rows);
  $effect(() => {
    if (filter.includes('superseded') && rows.length && !superseded.length) filter = filter.filter((f) => f !== 'superseded');
  });

  const filters = $derived([
    { value: 'updates', label: tr('common.with_updates'), hint: `${rows.filter((r) => r.updates > 0).length}` },
    { value: 'mixed', label: tr('plugins.different_versions'), hint: `${rows.filter((r) => r.versions.length > 1).length}` },
    ...(superseded.length ? [{ value: 'superseded', label: tr('plugins.superseded'), hint: `${superseded.length}` }] : [])
  ]);
  const columns = $derived([
    { key: 'name', label: tr('common.plugin'), strong: true },
    ...(superseded.length ? [{ key: 'successor', label: tr('plugins.successor') }] : []),
    { key: 'source', label: tr('common.source'), text: (r) => SOURCE_LABELS[r.source] || r.source, filter: tr('common.all_sources') },
    { key: 'sites', label: tr('common.sites'), num: true, sort: (r) => r.sites },
    { key: 'active', label: tr('common.active'), num: true, sort: (r) => r.active },
    { key: 'versions', label: tr('plugins.versions'), text: (r) => r.versions.join(', ') },
    { key: 'updates', label: tr('common.updates'), num: true, custom: true, sort: (r) => r.updates, text: (r) => String(r.updates) }
  ]);
  // Every plugin opens the same view, whatever its source. The address names it, so a link leads straight to it.
  const open = (row) => go('plugins/' + encodeURIComponent(row.slug));
</script>

<PluginTabs current="plugins">
</PluginTabs>

<DropTarget enabled={canRepo()} label={tr('intake.drop_here')} ondrop={(files) => takeIn(files)}>
<div class="card">
  <DataTable rows={shown} {columns} persist="plugins" menu={pluginMenu} bind:selected rowKey={(r) => r.slug} sortKey="name" searchPlaceholder={tr('common.search_plugin')} empty={tr('plugins.no_inventory_yet')} onrow={open} count={[tr('common.plugin'), tr('common.plugins')]} total={rows.length}>
    {#snippet selection()}
      <span data-menu-heading>{tr('common.selection')}</span>
      <button class="btn" type="button" id="plugins-update" disabled={!pickedUpdates.length} onclick={() => chooseUpdates([], pickedUpdates.map((r) => r.slug))}>{noZero(tr('plugins.install_updates_n', { n: pickedUpdates.reduce((sum, r) => sum + r.updates, 0) }))}</button>
      <span data-menu-heading>{tr('plugins.all_plugins')}</span>
      <a class="btn" id="plugins-export" href="/api/export/plugins.csv" download>{tr('common.export')}</a>
    {/snippet}
    {#snippet tools()}
      <div class="filter-field" data-filter="state"><FilterSelect items={filters} bind:value={filter} all={tr('plugins.all_states')} /></div>
    {/snippet}
    {#snippet cell(row)}
      {#if row.updates > 0}<span class="badge warn">{row.updates}</span>{:else}<span class="muted">0</span>{/if}
    {/snippet}
  </DataTable>
</div>
</DropTarget>

{#if current}
  {#key current.slug}
    <PluginDialog slug={current.slug} start={app.route.params[1] || ''} routed onclose={() => go('plugins')} onchanged={load} ondeleted={load} />
  {/key}
{/if}
