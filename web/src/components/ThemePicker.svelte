<script>
  import { tr } from '../lib/i18n.js';
  // Chooses one theme to install on a site: from the own repository or from WordPress.org.
  import Loading from './Loading.svelte';
  import { onMount, untrack } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtCount, olderThan } from '../lib/format.js';
  import { THEMES_REPO_CONNECTOR } from '../lib/candidates.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';

  let { site, installed = [], onconfirm, onclose } = $props();

  let tab = $state(untrack(() => site.remote_id) ? 'wporg' : 'repo');
  let repoThemes = $state(null);
  let query = $state('');
  let themes = $state([]);
  let loading = $state(false);
  let choice = $state(null); // { source, slug, name, version }
  let activate = $state(false);
  let busy = $state(false);
  let debounce;

  const bySlug = $derived(new Map(installed.map((t) => [t.slug, t])));
  const canAdd = $derived(site.level >= 3 && site.caps.includes('plugins'));
  const canUpdate = $derived(site.level >= 2 && site.caps.includes('updates'));
  const connectorTooOld = $derived(olderThan(site.connector_version, THEMES_REPO_CONNECTOR));

  async function search() {
    loading = true;
    try {
      themes = (await get(`/api/store/themes?q=${encodeURIComponent(query)}`)).themes;
    } catch (err) {
      fail(err);
    }
    loading = false;
  }
  function oninput() {
    clearTimeout(debounce);
    debounce = setTimeout(search, 350);
  }
  onMount(async () => {
    if (!site.remote_id) {
      try {
        repoThemes = (await get('/api/repo/plugins')).filter((p) => p.kind === 'theme' && !p.archived_at);
        // Without own themes the dialog opens on WordPress.org.
        if (!repoThemes.length) tab = 'wporg';
      } catch (err) {
        fail(err);
        repoThemes = [];
        tab = 'wporg';
      }
    }
    search();
  });

  // The version a site gets follows its channel.
  const repoRows = $derived(
    (repoThemes || []).map((p) => {
      const version = site.channel === 'stable' ? p.latest_stable : p.latest_version;
      const inst = bySlug.get(p.slug);
      let blocked = '';
      if (connectorTooOld) blocked = tr('candidates.connector_too_old', { version: THEMES_REPO_CONNECTOR });
      else if (!version) blocked = tr('plugin_picker.stable_no_version');
      else if (inst ? !canUpdate : !canAdd) blocked = tr('plugin_picker.not_allowed');
      const same = !!version && inst?.version === version;
      return { key: 'repo:' + p.slug, source: 'repo', slug: p.slug, name: p.name, version: version || '–', current: inst?.version || '', blocked, same, note: same && !blocked ? tr('plugin_picker.reinstall') : '' };
    })
  );
  const storeRows = $derived(themes.map((t) => ({ ...t, key: 'wporg:' + t.slug, source: 'wporg', blocked: bySlug.has(t.slug) ? tr('common.already_installed') : '' })));
  const repoColumns = [
    { key: 'pick', label: '', custom: true, sortable: false },
    { key: 'name', label: tr('common.theme'), strong: true },
    { key: 'version', label: tr('common.version') },
    { key: 'current', label: tr('common.installed') },
    { key: 'blocked', label: tr('common.note'), text: (r) => r.blocked || r.note || '' }
  ];
  const storeColumns = [
    { key: 'pick', label: '', custom: true, sortable: false },
    { key: 'name', label: tr('common.theme'), strong: true },
    { key: 'version', label: tr('common.version') },
    { key: 'author', label: tr('common.author') },
    { key: 'active_installs', label: tr('common.active_installs'), num: true, text: (r) => fmtCount(r.active_installs), sort: (r) => r.active_installs },
    { key: 'blocked', label: tr('common.note') }
  ];
  const pick = (row) => {
    if (!row.blocked) choice = row;
  };

  async function confirm() {
    busy = true;
    // A theme of the repository is only installed; it is switched on in the list of themes.
    await onconfirm(choice, choice.source === 'repo' ? false : activate);
    busy = false;
  }
</script>

<Dialog title={tr('theme_picker.install_on_site', { name: site.name })} size="xl" {onclose} flush>
  {#snippet tabs()}
    <div class="tabs" role="tablist">
      {#if !site.remote_id}
        <button class="tab" class:active={tab === 'repo'} role="tab" aria-selected={tab === 'repo'} data-tab="repo" type="button" onclick={() => (tab = 'repo')}>{tr('common.own')}</button>
      {/if}
      <button class="tab" class:active={tab === 'wporg'} role="tab" aria-selected={tab === 'wporg'} data-tab="wporg" type="button" onclick={() => (tab = 'wporg')}>WordPress.org</button>
    </div>
  {/snippet}
  <div id="theme-picker">
    {#if tab === 'repo'}
      {#if repoThemes === null}
        <Loading />
      {:else}
        <DataTable rows={repoRows} columns={repoColumns} rowKey={(r) => r.key} sortKey="name" searchPlaceholder={tr('site_page.search_theme')} empty={tr('theme_picker.repository_empty')} onrow={pick}>
          {#snippet cell(row)}
            <input type="radio" name="pick-theme" aria-label={row.name} checked={choice?.key === row.key} disabled={!!row.blocked} onclick={(e) => { e.stopPropagation(); pick(row); }} />
          {/snippet}
        </DataTable>
      {/if}
    {:else}
      <DataTable rows={storeRows} columns={storeColumns} rowKey={(r) => r.key} search={false} empty={tr('common.no_matches')} {loading} onrow={pick}>
        {#snippet tools()}
          <input class="field search" id="theme-search" type="search" placeholder={tr('common.search_wporg')} aria-label={tr('common.search_wporg')} bind:value={query} {oninput} />
        {/snippet}
        {#snippet cell(row)}
          <input type="radio" name="pick-theme" aria-label={row.name} checked={choice?.key === row.key} disabled={!!row.blocked} onclick={(e) => { e.stopPropagation(); pick(row); }} />
        {/snippet}
      </DataTable>
    {/if}
  </div>
  {#snippet footer()}
    <span class="muted" style="margin-right: auto">{choice ? `${choice.name} ${choice.version}` : tr('theme_picker.no_theme_chosen')}</span>
    {#if choice?.source !== 'repo'}<label class="check"><input type="checkbox" id="theme-activate" bind:checked={activate} /> {tr('common.activate_after_install')}</label>{/if}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="theme-install-confirm" disabled={!choice || busy} onclick={confirm}>{tr('common.install')}</button>
  {/snippet}
</Dialog>
