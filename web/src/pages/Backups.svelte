<script>
  // Every backup Lighthouse holds of the sites the account manages, and every such site with
  // what it has: how many, how large, the newest, whether it may be backed up and on a schedule.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, fail, go, isAdmin, canManageAny } from '../lib/app.svelte.js';
  import { fmtDate, fmtAgo, fmtSize } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import Tiles from '../components/Tiles.svelte';
  import Loading from '../components/Loading.svelte';
  import BackupList from '../components/BackupList.svelte';
  import BackupUpload from '../components/BackupUpload.svelte';
  import BackupSettingsDialog from '../components/BackupSettingsDialog.svelte';
  import RestorePluginInfo from '../components/RestorePluginInfo.svelte';
  import Storages from '../components/Storages.svelte';
  import BackupDefaults from '../components/BackupDefaults.svelte';
  import { scheduleText, keepText } from '../lib/backups.js';

  let data = $state(null);
  let settings = $state(null); // backup settings of the sites
  let uploading = $state(false);
  let restoreInfo = $state(false);
  let editing = $state(null); // settings rows being edited
  let picked = $state([]);
  let storages = $state([]); // storages the backups of the sites may go to
  const tab = $derived(app.route.params[0] === 'settings' ? 'settings' : app.route.params[0] === 'storages' && canManageAny() ? 'storages' : 'list');

  async function load() {
    try {
      data = await get('/api/backups');
    } catch (err) {
      fail(err);
    }
  }
  async function loadSettings() {
    try {
      const res = await get('/api/backup-settings');
      settings = res.sites;
      storages = res.storages || [];
    } catch (err) {
      settings = [];
      fail(err);
    }
  }
  $effect(() => {
    if (tab === 'settings') loadSettings();
  });
  const settingColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group_name', label: tr('common.site_group'), filter: tr('backups.all_groups') },
    { key: 'schedule', label: tr('backups.schedule'), text: scheduleText },
    { key: 'keep', label: tr('backup_settings.keep_short'), text: keepText, sort: (r) => r.keep },
    { key: 'encrypt', label: tr('backup_settings.encryption'), custom: true, text: (r) => (r.encrypt ? tr('backup_settings.encrypted') : tr('backup_settings.plain')), filter: tr('backup_settings.all_encryption') },
    { key: 'storage', label: tr('storages.place'), text: placeText, filter: tr('storages.all_places') }
  ];
  // Where the backups of a site go: its own choice, or that of its group.
  function placeText(r) {
    const name = (id) => storages.find((s) => s.id === id)?.name || tr('storages.unknown');
    if (r.storage === 'local') return tr('storages.local');
    if (r.storage && r.storage !== 'group') return name(r.storage);
    return tr('storages.as_group', { place: r.group_storage ? name(r.group_storage) : tr('storages.local') });
  }
  onMount(() => {
    load();
    window.addEventListener('lh-backups', load);
    return () => window.removeEventListener('lh-backups', load);
  });

  const STALE_DAYS = 8;
  const now = () => Date.now() / 1000;
  const backups = $derived(data?.backups || []);
  const sites = $derived(data?.sites || []);
  const complete = $derived(backups.filter((b) => b.status === 'ok'));
  const total = $derived(data?.stored || 0);
  const allowed = $derived(sites.filter((s) => s.allowed));
  const stale = $derived(allowed.filter((s) => !s.last_at || now() - s.last_at > STALE_DAYS * 86400));
  const failed = $derived(backups.filter((b) => b.status === 'failed').length);
  const tiles = $derived(data ? [
    { key: 'count', num: complete.length, cap: tr('backups.tile_count'), kind: complete.length ? 'ok' : '' },
    { key: 'size', num: fmtSize(total), cap: tr('backups.tile_size') },
    { key: 'stale', num: stale.length, cap: tr('backups.tile_stale', { days: STALE_DAYS }), kind: stale.length ? 'warn' : allowed.length ? 'ok' : '' },
    { key: 'failed', num: failed, cap: tr('backups.tile_failed'), kind: failed ? 'error' : 'ok' }
  ] : []);

  // One row per site with its backups below it; sites that are gone keep their backups under their old name.
  const groups = $derived.by(() => {
    const out = sites.map((s) => ({ key: s.id, id: s.id, name: s.name, group_name: s.group_name, allowed: s.allowed, scheduled: s.scheduled, stored: s.stored, gone: false, backups: [] }));
    const byID = new Map(out.map((g) => [g.id, g]));
    for (const b of backups) {
      let g = byID.get(b.site_id);
      if (!g) {
        g = { key: 'gone:' + b.site_id, id: b.site_id, name: b.site_name, group_name: b.group_name || '', allowed: false, scheduled: false, gone: true, siteless: !b.site_id, backups: [] };
        byID.set(b.site_id, g);
        out.push(g);
      }
      g.backups.push({ ...b, checking: b.id === data?.checking });
    }
    // Only sites that have backups; the tiles above still count the sites without one.
    return out.filter((g) => g.backups.length).map((g) => {
      const done = g.backups.filter((b) => b.status === 'ok');
      return {
        ...g,
        count: done.length,
        size: g.gone ? done.reduce((n, b) => n + (b.format === 2 ? b.new_bytes : b.db_size + b.files_size), 0) : g.stored || 0,
        last_at: done.reduce((t, b) => Math.max(t, b.created_at), 0),
        running: g.backups.filter((b) => b.status === 'running').length,
        failed: g.backups.filter((b) => b.status === 'failed').length
      };
    });
  });
  let expanded = $state([]);

  const stateText = (r) => [r.running ? tr('backups.n_running', { n: r.running }) : '', r.failed ? tr('backups.n_failed', { n: r.failed }) : ''].filter(Boolean).join(', ');
  const columns = [
    { key: 'name', label: tr('common.site'), strong: true, custom: true },
    { key: 'group_name', label: tr('common.site_group'), filter: tr('backups.all_groups') },
    { key: 'count', label: tr('site_backups.many'), num: true, sort: (r) => r.count },
    { key: 'size', label: tr('backups.stored'), num: true, text: (r) => (r.size ? fmtSize(r.size) : '–'), sort: (r) => r.size },
    { key: 'last_at', label: tr('backups.newest'), custom: true, text: (r) => (r.last_at ? fmtAgo(r.last_at) : '–'), sort: (r) => r.last_at },
    { key: 'scheduled', label: tr('backups.schedule'), text: (r) => (r.gone ? '–' : r.scheduled ? tr('common.on') : tr('common.off')) },
    { key: 'allowed', label: tr('backups.right'), custom: true, text: (r) => (r.allowed ? tr('common.yes') : tr('common.no')), filter: tr('backups.all_rights') },
    { key: 'state', label: tr('common.status'), custom: true, text: stateText, sort: (r) => r.failed * 100 + r.running }
  ];
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('site_backups.title')}</h1></div>
</div>

<div class="tabs page-tabs" role="tablist" id="backups-tabs">
  <button class="tab" class:active={tab === 'list'} role="tab" aria-selected={tab === 'list'} type="button" data-tab="list" onclick={() => go('backups')}>{tr('site_backups.title')}</button>
  <button class="tab" class:active={tab === 'settings'} role="tab" aria-selected={tab === 'settings'} type="button" data-tab="settings" onclick={() => go('backups/settings')}>{tr('common.settings')}</button>
  {#if canManageAny()}<button class="tab" class:active={tab === 'storages'} role="tab" aria-selected={tab === 'storages'} type="button" data-tab="storages" onclick={() => go('backups/storages')}>{tr('storages.title')}</button>{/if}
</div>

{#if tab === 'storages'}
  <div class="card" id="backup-storages">
    <Storages back="backups/storages" />
  </div>
{:else if tab === 'settings'}
  {#if isAdmin()}
    <div class="card section-gap" id="backup-defaults-card"><BackupDefaults title={tr('backups.defaults')} /></div>
  {/if}
  <div class="card" id="backup-settings">
    <DataTable rows={settings || []} columns={settingColumns} rowKey={(r) => r.site_id} sortKey="name" persist="backup-settings" loading={settings === null} searchPlaceholder={tr('common.search_site')} empty={tr('backups.no_sites')} bind:selected={picked} onrow={(r) => (editing = [r])}>
      {#snippet tools()}
        <button class="btn" type="button" id="bs-edit-picked" disabled={!picked.length} onclick={() => (editing = (settings || []).filter((r) => picked.includes(r.site_id)))}>{tr('backup_settings.edit_n', { n: picked.length })}</button>
      {/snippet}
      {#snippet cell(row)}
        <span class="badge {row.encrypt ? 'ok' : ''}">{row.encrypt ? tr('backup_settings.encrypted') : tr('backup_settings.plain')}</span>
      {/snippet}
      {#snippet actions(row)}
        <button class="btn small" type="button" data-bs-edit={row.site_id} onclick={() => (editing = [row])}>{tr('common.edit')}</button>
      {/snippet}
    </DataTable>
  </div>
{:else if !data}
  <Loading />
{:else}
  <Tiles items={tiles} />
  <div class="card">
    <DataTable rows={groups} {columns} rowKey={(r) => r.key} sortKey="name" persist="backup-groups" searchPlaceholder={tr('common.search_site')} empty={tr('backups.none')} bind:expanded>
      {#snippet tools()}
        <span class="spacer"></span>
        <button class="btn" type="button" id="backups-restore-plugin" onclick={() => (restoreInfo = true)}>{tr('backups.restore_plugin')}</button>
        {#if isAdmin()}<button class="btn" type="button" id="backups-upload" onclick={() => (uploading = true)}>{tr('site_backups.upload')}</button>{/if}
      {/snippet}
      {#snippet cell(row, col)}
        {#if col.key === 'name'}
          <span class="row" style="flex-wrap: nowrap"><span class="cell-clip strong" title={row.name}>{row.name}</span>{#if row.siteless}<span class="badge">{tr('backups.site_none')}</span>{:else if row.gone}<span class="badge">{tr('backups.site_gone')}</span>{/if}</span>
        {:else if col.key === 'allowed'}
          {#if !row.gone}<span class="badge {row.allowed ? 'ok' : ''}">{row.allowed ? tr('common.yes') : tr('common.no')}</span>{:else}–{/if}
        {:else if col.key === 'state'}
          {#if row.running}<span class="badge info">{tr('backups.n_running', { n: row.running })}</span>{/if}
          {#if row.failed}<span class="badge error">{tr('backups.n_failed', { n: row.failed })}</span>{/if}
          {#if !row.running && !row.failed}<span class="muted">–</span>{/if}
        {:else}
          {@const old = !row.last_at || Date.now() / 1000 - row.last_at > STALE_DAYS * 86400}
          <span class:warn-text={row.allowed && old} title={row.last_at ? fmtDate(row.last_at) : ''}>{row.last_at ? fmtAgo(row.last_at) : '–'}</span>
        {/if}
      {/snippet}
      {#snippet detail(row)}
        <BackupList site={row} backups={row.backups} onchanged={load} />
      {/snippet}
    </DataTable>
  </div>
{/if}

{#if uploading}
  <BackupUpload onclose={() => (uploading = false)} ondone={load} />
{/if}

{#if restoreInfo}
  <RestorePluginInfo onclose={() => (restoreInfo = false)} />
{/if}

{#if editing}
  <BackupSettingsDialog rows={editing} {storages} onclose={() => (editing = null)} onsaved={() => { picked = []; loadSettings(); load(); }} />
{/if}
