<script>
  // The plugins of a site.
  import { tr } from '../../lib/i18n.js';
  import { go, toast, confirmAction, manyCheck } from '../../lib/app.svelte.js';
  import { SOURCE_LABELS, noZero, olderThan } from '../../lib/format.js';
  import { backend, restoreUpdate, startJob } from '../../lib/actions.js';
  import IgnoreUpdateDialog from '../../components/IgnoreUpdateDialog.svelte';
  import Dialog from '../../components/Dialog.svelte';
  import DataTable from '../../components/DataTable.svelte';
  import { pluginMenu, openRowMenu } from '../../lib/menus.js';
  import PluginPicker from '../../components/PluginPicker.svelte';
  import ReplaceDialog from '../../components/ReplaceDialog.svelte';

  let { data, job, rowBusy, site, report, canUpdate, canManage, busyLabel, find = '' } = $props();

  let picking = $state(false);
  // The folder of a plugin can be fetched as an archive from a site that is called directly.
  const canPack = $derived(canManage && site.mode !== 'pull' && (site.caps || []).includes('plugins') && !olderThan(site.connector_version, '0.43.0'));
  let ignoring = $state(null); // plugin whose update is to be ignored
  // What a row offers beyond its buttons: in its menu, which the button "…" opens as well.
  function moreOf(row) {
    return [
      row.update_version && canManage && row.slug && !row.update_ignored ? { label: tr('ignore_update.menu'), run: () => (ignoring = row) } : null,
      row.update_ignored && canManage ? { label: tr('ignore_update.restore_menu'), run: () => restoreUpdate(site, 'plugin', row) } : null,
      canPack ? { label: tr('site_page.fetch_zip_title'), run: () => startJob({ action: 'code.pack', site_ids: [site.id], file: row.file }) } : null
    ].filter(Boolean);
  }
  let pagesOf = $state(null); // plugin whose backend pages are listed
  // Backend pages of the plugins, as the connector saw them in the menu (connector 0.16).
  const pluginPages = $derived.by(() => {
    const out = {};
    for (const p of Array.isArray(report.admin_menu) ? report.admin_menu : []) (out[p.plugin] ||= []).push(p);
    return out;
  });
  const canOpen = $derived(!!site?.can_login && site?.status === 'paired');
  function openPages(row) {
    const pages = pluginPages[row.slug] || [];
    if (pages.length === 1) backend(site, pages[0].to, row.name);
    else pagesOf = row;
  }
  const pageColumns = [
    { key: 'title', label: tr('site_content.page'), strong: true },
    { key: 'parent', label: tr('site_page.in_menu_under'), text: (r) => r.parent || '–' }
  ];
  // Plugins of the own repository that another plugin replaces, with the successor.
  const successorOf = (row) => (data?.repository?.[row.slug]?.successor_id ? data.repository[row.slug] : null);
  const superseded = $derived((data?.plugins || []).filter(successorOf));
  let replacing = $state(null); // the plugin row being replaced
  const pluginColumns = $derived([
    { key: 'name', label: tr('common.plugin'), strong: true },
    { key: 'version', label: tr('common.version') },
    ...(superseded.length ? [{ key: 'successor', label: tr('repo.replaced_by'), custom: true, text: (r) => successorOf(r)?.successor_name || '' }] : []),
    { key: 'update_version', label: tr('common.update_available_short'), custom: true, filter: { all: tr('common.with_and_without_update'), values: (r) => (r.update_version ? tr('common.update_available') : tr('common.current')) } },
    { key: 'source', label: tr('common.source'), text: (r) => SOURCE_LABELS[r.source] || r.source, filter: tr('common.all_sources') },
    { key: 'active', label: tr('common.status'), custom: true, text: (r) => (r.active ? tr('common.active') : tr('common.inactive')), sort: (r) => (r.active ? 0 : 1), filter: tr('common.all_statuses') }
  ]);
  async function installPlugin(choices, activate) {
    const body = { action: 'plugins.install', site_ids: [site.id], plugins: choices.map((c) => ({ source: c.source, slug: c.slug })), activate, reinstall: choices.some((c) => c.same) };
    if (await job(body)) {
      picking = false;
      toast(tr('site_page.install_running_background'));
    }
  }
  async function pluginJob(action, plugin, question) {
    if (question && !(await confirmAction(question))) return;
    await job({ action, site_ids: [site.id], file: plugin.file });
  }
  // Several plugins at once, each action as one job.
  let pickedPlugins = $state([]);
  const pickedRows = $derived((data?.plugins || []).filter((p) => pickedPlugins.includes(p.file) && !rowBusy(p.file) && !rowBusy(p.slug)));
  const pickedOwn = $derived(pickedRows.filter((p) => p.slug !== 'lighthouse-connector'));
  const pickedUpdates = $derived(pickedRows.filter((p) => p.update_version && !p.update_ignored));
  const pickedActive = $derived(pickedOwn.filter((p) => p.active));
  const pickedInactive = $derived(pickedOwn.filter((p) => !p.active));
  async function updatePicked() {
    if (await job({ action: 'update.all', site_ids: [site.id], only: pickedUpdates.map((p) => `${site.id}|plugin|${p.file}`) })) pickedPlugins = [];
  }
  async function pluginJobs(action, rows, question) {
    if (question && !(await confirmAction(question))) return;
    if (await job({ action, site_ids: [site.id], files: rows.map((p) => p.file) })) pickedPlugins = [];
  }
</script>

{#snippet pluginSelection()}
  {#if canUpdate}<button class="btn" type="button" id="sp-plugins-update" disabled={!pickedUpdates.length} onclick={updatePicked}>{noZero(tr('site_page.update_n', { n: pickedUpdates.length }))}</button>{/if}
  {#if canManage}
    <button class="btn" type="button" id="sp-plugins-activate" disabled={!pickedInactive.length} onclick={() => pluginJobs('plugin.activate', pickedInactive)}>{noZero(tr('site_page.activate_n', { n: pickedInactive.length }))}</button>
    <button class="btn" type="button" id="sp-plugins-deactivate" disabled={!pickedActive.length} onclick={() => pluginJobs('plugin.deactivate', pickedActive)}>{noZero(tr('site_page.deactivate_n', { n: pickedActive.length }))}</button>
    <button class="btn danger" type="button" id="sp-plugins-delete" disabled={!pickedOwn.length} onclick={() => pluginJobs('plugin.delete', pickedOwn, { title: tr('site_page.delete_plugins'), message: tr('site_page.delete_plugins_question', { n: pickedOwn.length, names: pickedOwn.map((p) => p.name).join(', '), site: site.name }), action: tr('common.delete'), danger: true, check: manyCheck(pickedOwn.length) })}>{noZero(tr('site_page.delete_n', { n: pickedOwn.length }))}</button>
  {/if}
{/snippet}
<DataTable rows={data.plugins} {find} columns={pluginColumns} menu={(r) => pluginMenu(r, true, canManage && successorOf(r) ? () => (replacing = r) : null, moreOf(r))} rowKey={(r) => r.file} sortKey="name" searchPlaceholder={tr('common.search_plugin')} empty={tr('site_page.no_inventory')} bind:selected={pickedPlugins} selectable={() => canManage || canUpdate} selection={canManage || canUpdate ? pluginSelection : null} selectionId="sp-plugins-bar">
  {#snippet tools()}
    {#if canOpen && 'admin_menu_at' in report && !report.admin_menu_at}
      <span class="muted" id="pages-pending">{tr('site_page.plugin_pages_after_first_open')}</span>
    {/if}
    {#if site.status === 'paired' && (canManage || canUpdate)}
      <span class="spacer"></span>
      <button class="btn primary" type="button" onclick={() => (picking = true)}>{tr('site_page.install_plugin')}</button>
    {/if}
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'update_version'}
      {#if row.update_ignored}<span class="badge" data-ignored={row.slug}>{tr('ignore_update.badge', { version: row.update_version })}</span>{:else if row.update_version}<span class="badge warn">{row.update_version}</span>{:else}<span class="muted">–</span>{/if}
    {:else if col.key === 'successor'}
      {#if successorOf(row)}<button class="badge warn as-button" type="button" data-successor={row.slug} title={tr('plugin_page.open_successor')} onclick={(e) => { e.stopPropagation(); go('repo/' + successorOf(row).successor_id); }}>{successorOf(row).successor_name}</button>{:else}<span class="muted">–</span>{/if}
    {:else if rowBusy(row.file) || rowBusy(row.slug)}
      <span class="badge busy">{busyLabel(rowBusy(row.file) || rowBusy(row.slug))}</span>
    {:else}
      <span class="badge {row.active ? 'ok' : ''}">{row.active ? tr('common.active') : tr('common.inactive')}</span>
    {/if}
  {/snippet}
  {#snippet actions(row)}
    {#if rowBusy(row.file) || rowBusy(row.slug)}
      <span class="muted">{(rowBusy(row.file) || rowBusy(row.slug)).label}</span>
    {:else}
    {#if canOpen && row.active && pluginPages[row.slug]?.length}
      <button class="btn small" type="button" data-open={row.slug} title={pluginPages[row.slug].map((p) => p.title).join(' · ')} onclick={() => openPages(row)}>{pluginPages[row.slug].length === 1 ? tr('common.open') : tr('site_page.open_n', { n: pluginPages[row.slug].length })}</button>
    {/if}
    {#if row.update_version && canUpdate}
      <button class="btn small" class:primary={!row.update_ignored} type="button" onclick={() => pluginJob('plugin.update', row)}>{tr('common.update')}</button>
    {/if}

    {#if canManage && successorOf(row)}
      <button class="btn small" type="button" data-replace={row.slug} onclick={() => (replacing = row)}>{tr('plugin_page.replace')}</button>
    {/if}
    {#if canManage && row.slug !== 'lighthouse-connector'}
      {#if row.active}
        <button class="btn small" type="button" onclick={() => pluginJob('plugin.deactivate', row)}>{tr('site_page.deactivate')}</button>
      {:else}
        <button class="btn small" type="button" onclick={() => pluginJob('plugin.activate', row)}>{tr('common.activate')}</button>
      {/if}
      <button class="btn small danger" type="button" onclick={() => pluginJob('plugin.delete', row, { title: tr('common.delete_plugin'), message: tr('site_page.delete_theme_question', { name: row.name, name2: site.name }), action: tr('common.delete'), danger: true })}>{tr('common.delete')}</button>
    {/if}
    {#if moreOf(row).length}<button class="btn small" type="button" data-more={row.slug} aria-label={tr('common.more_actions')} title={tr('common.more_actions')} onclick={openRowMenu}>…</button>{/if}
    {/if}
  {/snippet}
</DataTable>

{#if pagesOf}
  <Dialog title={pagesOf.name} size="m fit" onclose={() => (pagesOf = null)} flush>
    <DataTable rows={pluginPages[pagesOf.slug] || []} columns={pageColumns} rowKey={(r) => r.to} sortKey="" search={(pluginPages[pagesOf.slug] || []).length > 12} searchPlaceholder={tr('common.search_site')} onrow={(r) => { const name = pagesOf.name; pagesOf = null; backend(site, r.to, `${name} · ${r.title}`); }} />
  </Dialog>
{/if}

{#if ignoring}
  <IgnoreUpdateDialog {site} kind="plugin" row={ignoring} onclose={() => (ignoring = null)} />
{/if}

{#if replacing}
  <ReplaceDialog name={replacing.name} slug={replacing.slug} successor={successorOf(replacing)?.successor_name || ''} rows={[{ site_id: site.id, site_name: site.name }]} onclose={() => (replacing = null)} />
{/if}

{#if picking}
  <PluginPicker sites={[site]} installed={data.plugins} onconfirm={installPlugin} onclose={() => (picking = false)} />
{/if}
