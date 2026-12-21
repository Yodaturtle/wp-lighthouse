<script>
  import { tr, locale } from '../lib/i18n.js';
  import ExtLink from '../components/ExtLink.svelte';
  import { onMount, untrack } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { app, fail, go, toast, isAdmin, busyItems, confirmAction, securityEnabled } from '../lib/app.svelte.js';
  import { fmtAgo, channelLabel, siteStatus, CHANNELS, readableUrl, noZero } from '../lib/format.js';
  import Dialog from '../components/Dialog.svelte';
  import { startJob, chooseUpdates } from '../lib/actions.js';
  import DataTable from '../components/DataTable.svelte';
  import Combobox from '../components/Combobox.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';
  import SitePage from './SitePage.svelte';
  import SiteForm from './SiteForm.svelte';
  import BulkModules from '../components/BulkModules.svelte';
  import BulkSettings from '../components/BulkSettings.svelte';
  import PluginPicker from '../components/PluginPicker.svelte';
  import BundleChooser from '../components/BundleChooser.svelte';
  import { siteMenu } from '../lib/menus.js';

  let sites = $state([]);
  let groups = $state([]);
  let selected = $state([]);
  let groupFilter = $state([]);
  // '' all, 'own' the own sites, 'r<id>' the sites of one coupled instance.
  let originFilter = $state([]);
  // The tiles of the overview lead here with a filter already set.
  let statusFilter = $state(untrack(() => (['updates', 'core', 'problems', 'backup'].includes(app.route.query?.filter) ? [app.route.query.filter] : [])));

  async function load() {
    try {
      [sites, groups] = await Promise.all([get('/api/sites'), get('/api/groups')]);
    } catch (err) {
      fail(err);
    }
  }
  // A site changed elsewhere (a report, a sync): the list follows without asking.
  const follow = () => get('/api/sites', { quiet: true }).then((list) => (sites = list)).catch(() => {});
  onMount(() => {
    window.addEventListener('lh-job-closed', load);
    window.addEventListener('lh-sites', follow);
    return () => {
      window.removeEventListener('lh-job-closed', load);
      window.removeEventListener('lh-sites', follow);
    };
  });

  const param = $derived(app.route.params[0] || '');
  // Back from a site page the list shows what was changed there.
  $effect(() => {
    const list = !param || param === 'new';
    untrack(() => {
      if (list || !groups.length) load();
    });
  });

  let bulk = $state(null); // { group_id, channel }
  const picked = $derived(sites.filter((s) => selected.includes(s.id)));
  const bulkTargets = $derived(picked.filter((s) => !s.remote_id));
  const reachable = $derived(picked.filter((s) => s.status === 'paired'));
  const updatable = $derived(reachable.filter((s) => s.level >= 2 && s.update_count > 0));
  const coreTargets = $derived(reachable.filter((s) => s.level >= 3 && s.core_update));
  const manageable = $derived(reachable.filter((s) => s.level >= 3));
  // Settings of plugins need the manage level and the capability the site grants itself.
  const configurable = $derived(manageable.filter((s) => s.caps?.includes('settings')));
  const installable = $derived(manageable.filter((s) => s.caps?.includes('plugins')));
  let installing = $state(null);
  // The sites a bundle is chosen for.
  let bundling = $state(null);
  async function installBundle(bundle, activate) {
    const id = await startJob({ action: 'plugins.install', bundle_id: bundle.id, site_ids: bundling.map((s) => s.id), activate }, { open: false });
    if (id) {
      toast(tr('bundles.installing', { name: bundle.name }));
      bundling = null;
      selected = [];
    }
  }
  async function installPlugins(choices, activate) {
    const id = await startJob({ action: 'plugins.install', site_ids: installing.map((s) => s.id), plugins: choices.map((c) => ({ source: c.source, slug: c.slug })), activate });
    if (id) {
      installing = null;
      selected = [];
    }
  }
  const SWITCH_ITEMS = [
    { value: 'on', label: tr('common.on') },
    { value: 'off', label: tr('common.off') }
  ];
  let bulkSettings = $state(null);
  let bulkProtection = $state(null);
  let bulkModules = $state(null);
  async function saveBulk() {
    try {
      const res = await post('/api/sites/bulk', { site_ids: bulkTargets.map((s) => s.id), group_id: bulk.group_id || 0, channel: bulk.channel || '', security: bulk.security || '', vulnerabilities: bulk.vulnerabilities || '' });
      toast(res.changed === 1 ? tr('sites.one_site_changed') : tr('sites.n_sites_changed', { changed: res.changed }));
      bulk = null;
      selected = [];
      await load();
    } catch (err) {
      fail(err);
    }
  }
  const rows = $derived(
    sites.filter((s) => {
      if (groupFilter.length && !groupFilter.includes(s.group_id)) return false;
      if (originFilter.length && !originFilter.includes(s.remote_id ? 'r' + s.remote_id : 'own')) return false;
      return !statusFilter.length || statusFilter.some((f) => matchesStatus[f]?.(s));
    })
  );
  const groupItems = $derived(groups.map((g) => ({ value: g.id, label: g.name, hint: `${g.site_count}` })));
  // The coupled instances the sites come from; the field appears once there is one.
  const originItems = $derived.by(() => {
    const remote = new Map();
    for (const s of sites) if (s.remote_id) remote.set(s.remote_id, { name: s.remote_name, n: (remote.get(s.remote_id)?.n || 0) + 1 });
    if (!remote.size) return [];
    const own = sites.filter((s) => !s.remote_id).length;
    return [
      { value: 'own', label: tr('sites.own_sites'), hint: `${own}` },
      ...[...remote].sort((a, b) => a[1].name.localeCompare(b[1].name, locale)).map(([id, r]) => ({ value: 'r' + id, label: r.name, hint: `${r.n}` }))
    ];
  });

  const columns = [
    { key: 'name', label: tr('common.name'), strong: true, custom: true },
    { key: 'url', label: tr('common.address'), custom: true, text: (r) => readableUrl(r.url).replace(/^https?:\/\//, '') },
    { key: 'group_name', label: tr('common.group') },
    { key: 'channel', label: tr('common.channel'), text: (r) => channelLabel(r.channel) },
    { key: 'wp_version', label: 'WordPress', custom: true, filter: { all: tr('sites.all_wordpress_versions'), desc: true, none: tr('common.not_specified') } },
    { key: 'php_version', label: 'PHP', filter: { all: tr('sites.all_php_versions'), desc: true, values: (r) => (r.php_version || '').split('.').slice(0, 2).join('.'), label: (v) => `PHP ${v}` } },
    { key: 'update_count', label: tr('common.updates'), num: true, sort: (r) => r.update_count },
    ...(securityEnabled() ? [{ key: 'security_findings', label: tr('common.security'), custom: true, num: true, text: (r) => (!r.security_active ? tr('common.off') : r.security_findings < 0 ? '' : String(r.security_findings)), sort: (r) => (r.security_active ? r.security_findings : -2) }] : []),
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => siteStatus(r).text },
    { key: 'last_seen_at', label: tr('common.last_contact'), text: (r) => fmtAgo(r.last_seen_at), sort: (r) => r.last_seen_at }
  ];

  // The states a site can be filtered by, with how many sites are in each.
  const matchesStatus = {
    updates: (s) => s.update_count > 0,
    core: (s) => !!s.core_update,
    problems: (s) => siteStatus(s).kind !== 'ok',
    backup: (s) => s.backup_stale
  };
  const statusItems = $derived([
    { value: 'updates', label: tr('common.with_updates') },
    { value: 'core', label: tr('sites.wordpress_update') },
    { value: 'problems', label: tr('sites.problems') },
    { value: 'backup', label: tr('sites.without_backup') }
  ].map((i) => ({ ...i, hint: `${sites.filter(matchesStatus[i.value]).length}` })));

  const names = (list) => (list.length === 1 ? list[0].name : tr('sites.list_n_sites', { list: list.length }));

  // Starts one job for several sites. It runs in the background; the list refreshes when it ends.
  async function run(action, targets, message, ask = null) {
    if (ask && !(await confirmAction(ask))) return;
    const id = await startJob({ action, site_ids: targets.map((s) => s.id) }, { open: false });
    if (id) {
      selected = [];
      toast(message);
    }
  }
  // One scan for everything: inventory with the available updates, the files on the site, the look from outside.
  const scan = (targets) => run('security.check', targets, targets.length === 1 ? tr('sites.scanning_site') : tr('sites.scanning_n_sites', { targets: targets.length }));
  // The updates of the chosen sites are listed first; installing starts from that list.
  const updateSelected = () => chooseUpdates(updatable.map((s) => s.id));
  const updateCore = () =>
    run('core.update', coreTargets, tr('sites.updating_wordpress_background'), {
      title: tr('common.update_wordpress'),
      message: tr('sites.update_wordpress_question', { names: names(coreTargets) }),
      action: tr('common.update')
    });
  const cleanup = () =>
    run('plugins.cleanup', manageable, tr('sites.deleting_inactive_background'), {
      title: tr('sites.delete_inactive_plugins'),
      message: tr('sites.delete_inactive_question', { names: names(manageable) }),
      action: tr('common.delete'),
      danger: true
    });
  const checkable = $derived(rows.filter((s) => s.status === 'paired'));
</script>

{#if param && param !== 'new'}
  {#key param}
    <SitePage id={param} {groups} />
  {/key}
{:else}
<div class="page-head">
  <h1>{tr('common.sites')}</h1>
  <div class="page-actions">
    {#if isAdmin()}
      <button class="btn primary" type="button" onclick={() => go('sites/new')}>{tr('common.add_site')}</button>
    {/if}
  </div>
</div>

<div class="card">
  <DataTable {rows} {columns} persist="sites" menu={siteMenu} bind:selected selectable={(r) => r.status === 'paired' || (isAdmin() && !r.remote_id)} sortKey="name" empty={tr('common.no_sites_yet')} onrow={(r) => go('sites/' + r.id)} count={[tr('common.site'), tr('common.sites')]} total={sites.length}>
    {#snippet selection()}
      <span data-menu-heading>{tr('common.selection')}</span>
      <button class="btn" type="button" disabled={!reachable.length} title={tr('common.rescan_hint')} onclick={() => scan(reachable)}>{tr('sites.scan')}</button>
      <button class="btn" type="button" disabled={!updatable.length} onclick={updateSelected}>{noZero(tr('sites.install_updates_n', { updatable: updatable.length }))}</button>
      <button class="btn" type="button" id="sites-install" disabled={!installable.length} onclick={() => (installing = installable)}>{tr('sites.install_plugins')}</button>
      <button class="btn" type="button" id="sites-bundle" disabled={!installable.length} onclick={() => (bundling = installable)}>{tr('sites.install_bundle')}</button>
      <button class="btn" type="button" disabled={!coreTargets.length} onclick={updateCore}>{noZero(tr('sites.update_wordpress_n', { coreTargets: coreTargets.length }))}</button>
      <button class="btn" type="button" id="sites-protection" disabled={!configurable.length} onclick={() => (bulkProtection = configurable)}>{tr('site_security.protection')}</button>
      {#if isAdmin()}<button class="btn" type="button" id="sites-modules" disabled={!bulkTargets.length} onclick={() => (bulkModules = bulkTargets)}>{tr('common.modules')}</button>{/if}
      <button class="btn" type="button" disabled={configurable.length < 2} onclick={() => (bulkSettings = configurable)}>{tr('sites.plugin_settings')}</button>
      {#if isAdmin()}<button class="btn" type="button" disabled={!bulkTargets.length} onclick={() => (bulk = { group_id: '', channel: '', security: '', vulnerabilities: '' })}>{tr('sites.group_and_channel')}</button>{/if}
      <button class="btn danger" type="button" disabled={!manageable.length} onclick={cleanup}>{tr('sites.delete_inactive_plugins')}</button>
      <span data-menu-heading>{tr('common.all_sites')}</span>
      <button class="btn" type="button" id="sites-scan-all" disabled={!checkable.length} title={tr('sites.scan_all_hint')} onclick={() => scan(checkable)}>{tr('common.scan_all')}</button>
      <a class="btn" id="sites-export" href="/api/export/sites.csv" download>{tr('common.export')}</a>
    {/snippet}
    {#snippet tools()}
      <div class="filter-field"><FilterSelect items={groupItems} bind:value={groupFilter} all={tr('sites.all_groups')} /></div>
      {#if originItems.length}
        <div class="filter-field" id="sites-origin"><FilterSelect items={originItems} bind:value={originFilter} all={tr('sites.all_instances')} /></div>
      {/if}
      <div class="filter-field" id="sites-status" data-filter="sitestate"><FilterSelect items={statusItems} bind:value={statusFilter} all={tr('sites.all_states')} /></div>
    {/snippet}
    {#snippet cell(row, col)}
      {#if col.key === 'name'}
        <span class="row" style="flex-wrap: nowrap"><span class="cell-clip strong" title={row.name}>{row.name}</span>{#if row.remote_id}<span class="origin-tag" title={tr('common.coupled_instance')}>{row.remote_name}</span>{/if}</span>
      {:else if col.key === 'url'}
        <ExtLink href={row.url} text={readableUrl(row.url).replace(/^https?:\/\//, '')} />
      {:else if col.key === 'wp_version'}
        {row.wp_version || '–'}{#if row.core_update}&nbsp;<span class="badge warn" title={tr('common.update_available')}>{row.core_update}</span>{/if}
      {:else if col.key === 'security_findings'}
        {#if !row.security_active}<span class="badge" data-security-off>{tr('common.off')}</span>{:else if row.security_findings < 0}<span class="muted">–</span>{:else}<span class="badge {row.security_findings === 0 ? 'ok' : 'warn'}" title={tr('sites.findings')}>{row.security_findings}</span>{/if}
      {:else if busyItems(row.id).length}
        <span class="badge busy" title={busyItems(row.id).map((i) => i.label).join(', ')}>{tr('common.running_short')}</span>
      {:else}
        <span class="badge {siteStatus(row).kind}" title={row.last_error || (row.http_state === 'down' ? row.http_error : '')}>{siteStatus(row).text}</span>
      {/if}
    {/snippet}
  </DataTable>
</div>


{#if bulk}
  <Dialog title={bulkTargets.length === 1 ? tr('sites.edit_one_site') : tr('sites.edit_n_sites', { bulkTargets: bulkTargets.length })} size="m" onclose={() => (bulk = null)}>
    <div class="form">
      <div class="form-grid">
        <div class="form-row">
          <label for="bk-group">{tr('common.site_group')}</label>
          <Combobox id="bk-group" items={groups.map((g) => ({ value: g.id, label: g.name }))} bind:value={bulk.group_id} placeholder={tr('sites.unchanged')} />
        </div>
        <div class="form-row">
          <label for="bk-channel">{tr('common.channel')}</label>
          <Combobox id="bk-channel" items={CHANNELS} bind:value={bulk.channel} placeholder={tr('sites.unchanged')} />
        </div>
        {#if securityEnabled()}
          <div class="form-row">
            <label for="bk-security">{tr('site_security.check')}</label>
            <Combobox id="bk-security" items={SWITCH_ITEMS} bind:value={bulk.security} placeholder={tr('sites.unchanged')} />
          </div>
          <div class="form-row">
            <label for="bk-vulns">{tr('site_security.vulns')}</label>
            <Combobox id="bk-vulns" items={SWITCH_ITEMS} bind:value={bulk.vulnerabilities} placeholder={tr('sites.unchanged')} />
          </div>
        {/if}
      </div>
      {#if selected.length > bulkTargets.length}<p class="hint">{tr('sites.remote_sites_unchanged')}</p>{/if}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (bulk = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" disabled={!bulk.group_id && !bulk.channel && !bulk.security && !bulk.vulnerabilities} onclick={saveBulk}>{tr('common.apply')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if bulkSettings}
  <BulkSettings sites={bulkSettings} onclose={() => (bulkSettings = null)} />
{/if}

{#if bulkModules}
  <BulkModules sites={bulkModules} onclose={() => (bulkModules = null)} />
{/if}

{#if bulkProtection}
  <BulkSettings sites={bulkProtection} protection onclose={() => (bulkProtection = null)} />
{/if}

{#if bundling}
  <BundleChooser sites={bundling} onconfirm={installBundle} onclose={() => (bundling = null)} />
{/if}
{#if installing}
  <PluginPicker sites={installing} onconfirm={installPlugins} onclose={() => (installing = null)} />
{/if}

{#if param === 'new'}
  <SiteForm {groups} onclose={() => go('sites')} onsaved={load} />
{/if}
{/if}
