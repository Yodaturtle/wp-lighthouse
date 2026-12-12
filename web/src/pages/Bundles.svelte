<script>
  // Bundles: named sets of plugins that go to sites together.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail, toast, canRepo, canManageAny } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import { startJob } from '../lib/actions.js';
  import PluginTabs from '../components/PluginTabs.svelte';
  import DataTable from '../components/DataTable.svelte';
  import BundleDialog from '../components/BundleDialog.svelte';
  import SitePicker from '../components/SitePicker.svelte';

  let bundles = $state(null);
  let sites = $state([]);
  let open = $state(null); // the bundle shown, or {} for a new one
  let pushing = $state(null); // the bundle that goes to sites

  async function load() {
    try {
      [bundles, sites] = await Promise.all([get('/api/bundles'), get('/api/sites').catch(() => [])]);
    } catch (err) {
      fail(err);
      bundles = [];
    }
  }
  onMount(load);

  const columns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'count', label: tr('common.plugins'), num: true, text: (r) => String(r.items.length), sort: (r) => r.items.length },
    { key: 'plugins', label: tr('bundles.contains'), clip: '420px', text: (r) => r.items.map((i) => (i.name || i.slug) + (i.version ? ' ' + i.version : '')).join(', '), sortable: false },
    { key: 'note', label: tr('common.notes'), clip: '260px', text: (r) => r.note || '–' },
    { key: 'changed', label: tr('common.changed'), text: (r) => fmtDate(r.updated_at || r.created_at), sort: (r) => r.updated_at || r.created_at }
  ];

  // Sites that can take plugins from here: paired, with the right for it on both ends.
  const candidates = $derived(
    sites.filter((s) => s.status === 'paired').map((s) => ({
      id: s.id, name: s.remote_id ? `${s.name} (${s.remote_name})` : s.name, group: s.group_name, channel: s.channel, current: '',
      blocked: s.level < 3 ? tr('common.no_permission') : !s.caps.includes('plugins') ? tr('candidates.not_allowed_by_site') : ''
    }))
  );
  const pickerColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group', label: tr('common.group') },
    { key: 'blocked', label: tr('common.note') }
  ];

  async function push(ids, activate) {
    const id = await startJob({ action: 'plugins.install', bundle_id: pushing.id, site_ids: ids, activate }, { open: false });
    if (id) {
      toast(tr('bundles.installing', { name: pushing.name }));
      pushing = null;
    }
  }
  function saved() {
    open = null;
    load();
  }
</script>

<PluginTabs current="bundles" />

<div class="card" id="bundles">
  <DataTable rows={bundles || []} {columns} persist="bundles" sortKey="name" loading={bundles === null} searchPlaceholder={tr('bundles.search')} empty={tr('bundles.none')} onrow={(r) => (open = r)} count={[tr('bundles.one'), tr('bundles.many')]} actions={canManageAny() ? rowActions : null}>
    {#snippet tools()}
      <span class="spacer"></span>
      {#if canRepo()}<button class="btn primary" type="button" id="bundle-new" onclick={() => (open = {})}>{tr('bundles.new')}</button>{/if}
    {/snippet}
  </DataTable>
</div>
{#snippet rowActions(row)}
  <button class="btn small primary" type="button" data-push={row.name} onclick={() => (pushing = row)}>{tr('common.install')}</button>
{/snippet}

{#if open}
  <BundleDialog bundle={open.id ? open : null} onclose={() => (open = null)} onsaved={saved} />
{/if}
{#if pushing}
  <SitePicker title={tr('bundles.install_name', { name: pushing.name })} {candidates} columns={pickerColumns} verb={tr('common.install_lower')} onconfirm={push} onclose={() => (pushing = null)} />
{/if}
