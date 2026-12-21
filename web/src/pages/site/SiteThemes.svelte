<script>
  // The themes of a site.
  import { tr } from '../../lib/i18n.js';
  import { toast, confirmAction, manyCheck } from '../../lib/app.svelte.js';
  import { SOURCE_LABELS, noZero, olderThan } from '../../lib/format.js';
  import DataTable from '../../components/DataTable.svelte';
  import ThemePicker from '../../components/ThemePicker.svelte';
  import IgnoreUpdateDialog from '../../components/IgnoreUpdateDialog.svelte';
  import { restoreUpdate, startJob } from '../../lib/actions.js';
  import { openRowMenu } from '../../lib/menus.js';

  let { data, job, rowBusy, site, canUpdate, canManage, busyLabel, find = '' } = $props();

  let pickingTheme = $state(false);
  const canPack = $derived(canManage && site.mode !== 'pull' && (site.caps || []).includes('plugins') && !olderThan(site.connector_version, '0.43.0'));
  let ignoring = $state(null); // theme whose update is to be ignored
  // What a row offers beyond its buttons: in its menu, which the button "…" opens as well.
  function moreOf(row) {
    return [
      row.update_version && canManage && !row.update_ignored ? { label: tr('ignore_update.menu'), run: () => (ignoring = row) } : null,
      row.update_ignored && canManage ? { label: tr('ignore_update.restore_menu'), run: () => restoreUpdate(site, 'theme', row) } : null,
      canPack ? { label: tr('site_page.fetch_zip_title'), run: () => startJob({ action: 'code.pack', site_ids: [site.id], theme: row.slug }) } : null
    ].filter(Boolean);
  }
  const themeMenu = (row) => ({ title: row.name, items: moreOf(row) });
  const themeColumns = [
    { key: 'name', label: tr('common.theme'), strong: true },
    { key: 'version', label: tr('common.version') },
    { key: 'source', label: tr('common.source'), text: (r) => SOURCE_LABELS[r.source] || '–', filter: tr('common.all_sources') },
    { key: 'update_version', label: tr('common.update_available_short'), custom: true },
    { key: 'active', label: tr('common.status'), custom: true, text: (r) => (r.active ? tr('common.active') : tr('common.inactive')) }
  ];
  // Themes are managed with the right for plugins, by a connector that knows the commands.
  const canThemes = $derived(canManage && (!!site.remote_id || !olderThan(site.connector_version, '0.29.0')));
  async function installTheme(choice, activate) {
    if (activate && !(await confirmAction({ title: tr('site_page.activate_theme'), message: tr('site_page.activate_theme_question', { name: choice.name, name2: site.name }), action: tr('common.activate') }))) return;
    const body = choice.source === 'repo'
      ? { action: 'repo.install', site_ids: [site.id], slug: choice.slug, reinstall: !!choice.same }
      : { action: 'theme.install', site_ids: [site.id], theme: choice.slug, activate };
    if (await job(body)) {
      pickingTheme = false;
      toast(tr('site_page.install_running_background'));
    }
  }
  async function themeJob(action, theme, question) {
    if (!(await confirmAction(question))) return;
    await job({ action, site_ids: [site.id], theme: theme.slug });
  }
  // Several themes at once: updating the chosen ones, deleting the inactive ones among them.
  let pickedThemes = $state([]);
  const pickedRows = $derived((data?.themes || []).filter((t) => pickedThemes.includes(t.slug) && !rowBusy(t.slug)));
  const pickedUpdates = $derived(pickedRows.filter((t) => t.update_version && !t.update_ignored));
  const pickedInactive = $derived(pickedRows.filter((t) => !t.active));
  async function updatePicked() {
    if (await job({ action: 'update.all', site_ids: [site.id], only: pickedUpdates.map((t) => `${site.id}|theme|${t.slug}`) })) pickedThemes = [];
  }
  async function deletePicked() {
    const rows = pickedInactive;
    if (!(await confirmAction({ title: tr('site_page.delete_themes'), message: tr('site_page.delete_themes_question', { n: rows.length, names: rows.map((t) => t.name).join(', '), site: site.name }), action: tr('common.delete'), danger: true, check: manyCheck(rows.length) }))) return;
    if (await job({ action: 'theme.delete', site_ids: [site.id], themes: rows.map((t) => t.slug) })) pickedThemes = [];
  }
</script>

{#snippet themeSelection()}
  {#if canUpdate}<button class="btn" type="button" id="sp-themes-update" disabled={!pickedUpdates.length} onclick={updatePicked}>{noZero(tr('site_page.update_n', { n: pickedUpdates.length }))}</button>{/if}
  {#if canThemes}<button class="btn danger" type="button" id="sp-themes-delete" disabled={!pickedInactive.length} onclick={deletePicked}>{noZero(tr('site_page.delete_n', { n: pickedInactive.length }))}</button>{/if}
{/snippet}
<DataTable rows={data.themes} {find} columns={themeColumns} rowKey={(r) => r.slug} menu={themeMenu} sortKey="name" searchPlaceholder={tr('site_page.search_theme')} empty={tr('site_page.no_inventory')} bind:selected={pickedThemes} selectable={() => canThemes || canUpdate} selection={canThemes || canUpdate ? themeSelection : null} selectionId="sp-themes-bar">
  {#snippet tools()}
    {#if canThemes}
      <span class="spacer"></span>
      <button class="btn primary" type="button" id="theme-install" onclick={() => (pickingTheme = true)}>{tr('site_page.install_theme')}</button>
    {/if}
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'update_version'}
      {#if row.update_ignored}<span class="badge" data-ignored={row.slug}>{tr('ignore_update.badge', { version: row.update_version })}</span>{:else if row.update_version}<span class="badge warn">{row.update_version}</span>{:else}<span class="muted">–</span>{/if}
    {:else}
      <span class="badge {row.active ? 'ok' : ''}">{row.active ? tr('common.active') : tr('common.inactive')}</span>
    {/if}
  {/snippet}
  {#snippet actions(row)}
    {#if rowBusy(row.slug)}
      <span class="badge busy">{busyLabel(rowBusy(row.slug))}</span>
    {:else}
      {#if row.update_version && canUpdate}<button class="btn small" class:primary={!row.update_ignored} type="button" onclick={() => job({ action: 'theme.update', site_ids: [site.id], theme: row.slug })}>{tr('common.update')}</button>{/if}
      {#if canThemes && !row.active}
        <button class="btn small" type="button" data-theme-activate={row.slug} onclick={() => themeJob('theme.activate', row, { title: tr('site_page.activate_theme'), message: tr('site_page.activate_theme_question', { name: row.name, name2: site.name }), action: tr('common.activate') })}>{tr('common.activate')}</button>
        <button class="btn small danger" type="button" data-theme-delete={row.slug} onclick={() => themeJob('theme.delete', row, { title: tr('site_page.delete_theme'), message: tr('site_page.delete_theme_question', { name: row.name, name2: site.name }), action: tr('common.delete'), danger: true })}>{tr('common.delete')}</button>
      {/if}
      {#if moreOf(row).length}<button class="btn small" type="button" data-more={row.slug} aria-label={tr('common.more_actions')} title={tr('common.more_actions')} onclick={openRowMenu}>…</button>{/if}
    {/if}
  {/snippet}
</DataTable>

{#if ignoring}
  <IgnoreUpdateDialog {site} kind="theme" row={ignoring} onclose={() => (ignoring = null)} />
{/if}

{#if pickingTheme}
  <ThemePicker {site} installed={data.themes} onconfirm={installTheme} onclose={() => (pickingTheme = false)} />
{/if}
