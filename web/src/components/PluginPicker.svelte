<script>
  import { tr } from '../lib/i18n.js';
  // Chooses plugins to install on one or several sites: from the own repository or from
  // WordPress.org. Several plugins can be chosen; they go out as one job. Used by the view of a
  // site and by the list of sites.
  import Loading from './Loading.svelte';
  import { onMount, untrack } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtCount } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';

  // sites: the target sites; installed: the plugins of a single site, when known already.
  // collect: no sites at all; the dialog only hands back what was chosen (for a bundle), and
  // has: the slugs that are chosen already.
  let { sites = [], installed = null, collect = false, has = [], title = '', onconfirm, onclose } = $props();

  const own = $derived(sites.filter((s) => !s.remote_id));
  let tab = $state('repo');
  let repoPlugins = $state(null);
  let matrix = $state(null); // slug -> Set of site ids that run it
  let query = $state('');
  let result = $state(null);
  let loading = $state(false);
  let chosen = $state({}); // key -> row
  let activate = $state(false);
  let busy = $state(false);
  let debounce;

  const single = $derived(sites.length === 1 ? sites[0] : null);
  const canAdd = (s) => s.level >= 3 && s.caps?.includes('plugins');
  const canUpdate = (s) => s.level >= 2 && s.caps?.includes('updates');

  onMount(async () => {
    if (!own.length && !collect) tab = 'wporg';
    try {
      const [repo, rows] = await Promise.all([
        own.length || collect ? get('/api/repo/plugins') : Promise.resolve([]),
        installed || collect ? Promise.resolve(null) : get('/api/plugins')
      ]);
      repoPlugins = repo.filter((p) => p.kind !== 'theme' && !(collect && p.archived_at));
      const m = {};
      if (installed) {
        for (const p of installed) m[p.slug] = { ids: new Set([single.id]), version: p.version };
      } else {
        for (const r of rows || []) m[r.slug] = { ids: new Set(r.installs.map((i) => i.site_id)), version: '' };
      }
      matrix = m;
    } catch (err) {
      fail(err);
      repoPlugins = [];
      matrix = {};
    }
    search();
  });

  async function search() {
    loading = true;
    try {
      result = await get(`/api/store/search?q=${encodeURIComponent(query)}&page=1`);
    } catch (err) {
      fail(err);
    }
    loading = false;
  }
  function oninput() {
    clearTimeout(debounce);
    debounce = setTimeout(search, 350);
  }

  // How many of the target sites run a plugin already.
  const present = (slug) => sites.filter((s) => matrix?.[slug]?.ids.has(s.id)).length;
  const presentText = (slug) => {
    const n = present(slug);
    if (!n) return '';
    if (single) return matrix[slug].version || tr('common.installed');
    return tr('plugin_picker.on_n_of_m', { n, m: sites.length });
  };

  // The version a site gets follows its channel; sites of several channels show both.
  const versionFor = (p) => {
    const channels = new Set(own.map((s) => s.channel));
    const stable = p.latest_stable || '';
    const test = p.latest_version || '';
    if (channels.size === 1) return channels.has('stable') ? stable : test;
    return stable === test ? stable : [stable && tr('plugin_picker.version_stable', { version: stable }), test && tr('plugin_picker.version_test', { version: test })].filter(Boolean).join(' · ');
  };
  const repoRows = $derived(
    (repoPlugins || []).map((p) => {
      if (collect) return { key: 'repo:' + p.slug, source: 'repo', slug: p.slug, name: p.name, version: p.latest_version || '–', current: '', blocked: has.includes(p.slug) ? tr('bundles.in_bundle') : '', note: '' };
      const version = versionFor(p);
      // Sites that could take it: the version of their channel exists, and the right fits.
      const takers = own.filter((s) => {
        const v = s.channel === 'stable' ? p.latest_stable : p.latest_version;
        if (!v) return false;
        const has = matrix?.[p.slug]?.ids.has(s.id);
        return has ? canUpdate(s) : canAdd(s);
      });
      let blocked = '';
      if (!version) blocked = tr('plugin_picker.stable_no_version');
      else if (!takers.length) blocked = tr('plugin_picker.not_allowed');
      const same = !!single && !!version && matrix?.[p.slug]?.version === version;
      return { key: 'repo:' + p.slug, source: 'repo', slug: p.slug, name: p.name, version: version || '–', current: presentText(p.slug), blocked, same, note: same && !blocked ? tr('plugin_picker.reinstall') : '' };
    })
  );
  const storeRows = $derived(
    (result?.plugins || []).map((p) => {
      if (collect) return { key: 'wporg:' + p.slug, source: 'wporg', slug: p.slug, name: p.name, author: p.author, installs: p.active_installs, version: p.version, current: '', blocked: has.includes(p.slug) ? tr('bundles.in_bundle') : '' };
      const n = present(p.slug);
      const all = n === sites.length;
      return {
        key: 'wporg:' + p.slug, source: 'wporg', slug: p.slug, name: p.name, author: p.author, installs: p.active_installs, version: p.version,
        current: presentText(p.slug), blocked: all ? tr('common.already_installed') : sites.some(canAdd) ? '' : tr('plugin_picker.not_allowed')
      };
    })
  );

  // Without sites there is nothing installed to show.
  const installedColumn = untrack(() => collect) ? [] : [{ key: 'current', label: tr('common.installed'), text: (r) => r.current || '–' }];
  const repoColumns = [
    { key: 'pick', label: '', custom: true, sortable: false },
    { key: 'name', label: tr('common.plugin'), strong: true },
    { key: 'version', label: tr('common.version') },
    ...installedColumn,
    { key: 'blocked', label: tr('common.note'), text: (r) => r.blocked || r.note || '' }
  ];
  const storeColumns = [
    { key: 'pick', label: '', custom: true, sortable: false },
    { key: 'name', label: tr('common.plugin'), strong: true },
    { key: 'author', label: tr('common.author') },
    { key: 'installs', label: tr('common.active_installs'), num: true, text: (r) => fmtCount(r.installs), sort: (r) => r.installs },
    ...installedColumn,
    { key: 'blocked', label: tr('common.note') }
  ];

  const toggle = (row) => {
    if (row.blocked) return;
    const next = { ...chosen };
    if (next[row.key]) delete next[row.key];
    else next[row.key] = row;
    chosen = next;
  };
  const picks = $derived(Object.values(chosen));
  const summary = $derived(picks.length === 1 ? picks[0].name + (picks[0].source === 'repo' ? ' ' + picks[0].version : '') : picks.length ? tr('plugin_picker.n_chosen', { count: picks.length }) : tr('plugin_picker.no_plugin_chosen'));

  async function confirm() {
    busy = true;
    try {
      await onconfirm(picks, activate);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title={title || (single ? tr('plugin_picker.install_on_site', { name: single.name }) : tr('plugin_picker.install_on_sites', { count: sites.length }))} size="xl" {onclose} flush guard={false}>
  {#snippet tabs()}
    <div class="tabs" role="tablist">
      {#if own.length || collect}
        <button class="tab" class:active={tab === 'repo'} role="tab" aria-selected={tab === 'repo'} type="button" onclick={() => (tab = 'repo')}>{tr('common.own')}</button>
      {/if}
      <button class="tab" class:active={tab === 'wporg'} role="tab" aria-selected={tab === 'wporg'} type="button" onclick={() => (tab = 'wporg')}>WordPress.org</button>
    </div>
  {/snippet}

  {#if tab === 'repo'}
    {#if repoPlugins === null || matrix === null}
      <Loading />
    {:else}
      <DataTable rows={repoRows} columns={repoColumns} rowKey={(r) => r.key} sortKey="name" searchPlaceholder={tr('common.search_plugin')} empty={tr('common.repository_empty')} onrow={toggle}>
        {#snippet cell(row)}
          <input type="checkbox" aria-label={row.name} checked={!!chosen[row.key]} disabled={!!row.blocked} onclick={(e) => { e.stopPropagation(); toggle(row); }} />
        {/snippet}
      </DataTable>
    {/if}
  {:else}
    <DataTable rows={storeRows} columns={storeColumns} rowKey={(r) => r.key} search={false} empty={tr('common.no_matches')} {loading} onrow={toggle}>
      {#snippet tools()}
        <input class="field search" type="search" placeholder={tr('common.search_wporg')} aria-label={tr('common.search_wporg')} bind:value={query} {oninput} />
      {/snippet}
      {#snippet cell(row)}
        <input type="checkbox" aria-label={row.name} checked={!!chosen[row.key]} disabled={!!row.blocked} onclick={(e) => { e.stopPropagation(); toggle(row); }} />
      {/snippet}
    </DataTable>
  {/if}

  {#snippet footer()}
    <span class="muted cell-clip" style="margin-right: auto" id="picker-summary" title={picks.map((p) => p.name).join(', ')}>{summary}</span>
    {#if !collect}<label class="check"><input type="checkbox" bind:checked={activate} /> {tr('common.activate_after_install')}</label>{/if}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="picker-install" disabled={!picks.length || busy} onclick={confirm}>{collect ? tr('common.apply') : tr('common.install')}</button>
  {/snippet}
</Dialog>
