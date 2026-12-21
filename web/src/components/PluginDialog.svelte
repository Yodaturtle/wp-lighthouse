<script>
  import { tr } from '../lib/i18n.js';
  // The one view of a plugin, whatever its source: where it runs and in which version, with the
  // ways to update, activate, deactivate and uninstall it. A plugin of the repository adds its
  // versions, documents and classification, and is maintained here as well.
  import Loading from './Loading.svelte';
  import { onMount } from 'svelte';
  import { get, post, put, patch, del } from '../lib/api.js';
  import { app, go, fail, toast, confirmAction, canRepo, manyCheck } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize, channelLabel, SOURCE_LABELS, periodSince, periodSinceTitle } from '../lib/format.js';
  import ExtLink from './ExtLink.svelte';
  import PluginSource from './PluginSource.svelte';
  import { startJob, uploadVersions, uploadDocs, deleteRepoPlugin, archiveRepoPlugin, restoreRepoPlugin } from '../lib/actions.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Combobox from './Combobox.svelte';
  import SitePicker from './SitePicker.svelte';
  import DistributePicker from './DistributePicker.svelte';
  import DropTarget from './DropTarget.svelte';
  import MarkdownView from './MarkdownView.svelte';
  import UploadDialog from './UploadDialog.svelte';
  import ReplaceDialog from './ReplaceDialog.svelte';

  // Either the slug (list of installed plugins) or the id in the repository is given.
  // routed: the view is part of the address, so leaving for another page closes it by itself.
  // onchanged: something about the plugin in the repository changed; ondeleted: it is gone.
  let { slug = '', id = 0, start = '', routed = false, onclose, onchanged = null, ondeleted = null } = $props();

  let entry = $state(null); // the plugin across the sites
  let repo = $state(null); // its entry in the repository, if it has one
  let sites = $state([]);
  let categories = $state([]);
  let meta = $state({ category: '', tags: '', notes: '', successor: '' });
  let repoPlugins = $state([]); // the repository, for the choice of a successor
  let replacing = $state(null); // { rows } while the replacement is confirmed
  let loaded = $state(false);
  let tab = $state('installs');
  let updating = $state(false);
  let distributing = $state(null); // version being distributed
  let uploading = $state(false);
  let viewing = $state(null); // { doc, text } of the Markdown document being read
  let picked = $state(null); // selection on the installations tab
  let history = $state([]);
  let versionPicker = $state();
  let docPicker = $state();

  async function load() {
    const rows = await get('/api/plugins');
    let repoId = id || repo?.plugin.id || 0;
    const wanted = slug || repo?.plugin.slug || '';
    if (wanted && !theme) {
      entry = rows.find((r) => r.slug === wanted) || null;
      repoId = repoId || entry?.repo_id || 0;
    }
    if (repoId) {
      // Not everybody may read the repository; the view works without it.
      repo = await get('/api/repo/plugins/' + repoId, { quiet: true }).catch((err) => {
        if (id) throw err;
        return null;
      });
      if (!entry && repo && repo.plugin.kind !== 'theme') entry = rows.find((r) => r.slug === repo.plugin.slug) || null;
    }
    if (!entry && !repo) throw new Error(tr('plugin_quick.plugin_gone'));
    [sites, categories, history, repoPlugins] = await Promise.all([
      get('/api/sites'),
      repo && canRepo() ? get('/api/repo/categories') : [],
      get('/api/plugins/' + encodeURIComponent(entry?.slug || repo.plugin.slug) + '/history'),
      repo && canRepo() ? get('/api/repo/plugins') : []
    ]);
    if (repo && !loaded) meta = { category: repo.plugin.category_name, tags: repo.plugin.tags, notes: repo.plugin.notes, successor: repo.plugin.successor_id ? String(repo.plugin.successor_id) : '' };
    // The connector is managed by Lighthouse itself and is never removed from here.
    const rowsNow = entry?.installs || [];
    if (picked === null && !isTheme() && pluginSlugOf() !== 'lighthouse-connector' && rowsNow.some(manageable)) picked = [];
    if (picked) picked = picked.filter((k) => rowsNow.some((r) => r.site_id === k));
    if (distributing) distributing = repo?.versions.find((v) => v.id === distributing.id) || null;
  }
  const pluginSlugOf = () => repo?.plugin.slug || entry?.slug || '';
  // A theme of the repository: its installations come from the repository, there is no successor.
  const isTheme = () => repo?.plugin.kind === 'theme';

  async function reload() {
    try {
      await load();
    } catch (err) {
      fail(err);
    }
  }

  onMount(() => {
    load()
      .then(() => {
        loaded = true;
        if (tabList.some((t) => t.key === start)) tab = start;
      })
      .catch((err) => {
        fail(err);
        onclose?.();
      });
    window.addEventListener('lh-job-closed', reload);
    return () => window.removeEventListener('lh-job-closed', reload);
  });

  const name = $derived(repo?.plugin.name || entry?.name || (theme ? tr('common.theme') : tr('common.plugin')));
  const pluginSlug = $derived(repo?.plugin.slug || entry?.slug || '');
  const source = $derived(
    repo ? (repo.plugin.remote_id ? tr('plugin_quick.repository_of_remote', { remote_name: repo.plugin.remote_name }) : repo.plugin.received_from ? tr('plugin_quick.received_from', { received_from: repo.plugin.received_from }) : tr('common.own_repository')) : SOURCE_LABELS[entry?.source] || entry?.source || ''
  );
  // A plugin from WordPress.org has its page in the directory there; any other the page it names for itself.
  const directoryPage = $derived(!repo && entry?.source === 'wporg' && pluginSlug ? 'https://wordpress.org/plugins/' + encodeURIComponent(pluginSlug) + '/' : '');
  const ownPage = $derived(!directoryPage && /^https?:\/\//.test(entry?.uri || '') ? entry.uri : '');
  const own = $derived(!!repo && !repo.plugin.remote_id); // maintained in this repository
  const theme = $derived(repo?.plugin.kind === 'theme');
  const installs = $derived(theme ? repo.installs || [] : entry?.installs || []);
  // Parts of running jobs that work on this plugin, by site: installing, updating, removing.
  const busyBySite = $derived.by(() => {
    const file = installs[0]?.file || '';
    const out = new Map();
    for (const j of app.running) {
      for (const it of j.items) {
        if ((it.status === 'queued' || it.status === 'running') && it.target && (it.target === pluginSlug || it.target === file)) out.set(it.site_id, { ...it, job: j.id });
      }
    }
    return out;
  });
  const updatable = $derived(installs.filter((i) => i.update_version && !i.update_ignored && i.level >= 2 && !busyBySite.has(i.site_id)));
  // An archived plugin is kept, not handed out: no distribution, no release, no new version.
  const archived = $derived(!!repo?.plugin.archived_at);
  const newest = $derived(archived ? null : repo?.versions?.[0] || null);

  const tabList = $derived([
    { key: 'installs', label: tr('common.installs_n', { installs: installs.length }) },
    { key: 'history', label: tr('plugin_history.tab') },
    ...(repo ? [{ key: 'versions', label: tr('plugin_quick.versions_n', { versions: repo.versions.length }) }, { key: 'docs', label: tr('common.documents_n', { v: repo.docs?.length ?? 0 }) }] : []),
    ...(repo && canRepo() ? [{ key: 'meta', label: tr('plugin_page.classification') }] : [])
  ]);

  // ---- history: which version ran where from when to when ---------------------------
  // The start of a period is the time the files were written where the site reports it, and
  // otherwise the inventory that first showed the version.
  const sinceOf = (p) => (p ? p.files_at || (p.baseline ? 0 : p.seen_at) : 0);
  const sinceLabel = periodSince;
  const sinceTitle = periodSinceTitle;
  const openPeriod = $derived(new Map(history.filter((p) => !p.ended_at).map((p) => [p.site_id, p])));
  const historyColumns = [
    { key: 'site_name', label: tr('common.site'), strong: true, filter: tr('plugin_history.all_sites') },
    { key: 'version', label: tr('common.version') },
    { key: 'from', label: tr('plugin_history.from'), custom: true, text: sinceLabel, sort: (r) => r.files_at || r.seen_at },
    { key: 'to', label: tr('plugin_history.to'), custom: true, text: (r) => (r.ended_at ? fmtDate(r.ended_at) : tr('plugin_history.installed')), sort: (r) => r.ended_at || Number.MAX_SAFE_INTEGER }
  ];

  // ---- installations --------------------------------------------------------------
  const siteById = $derived(new Map(sites.map((s) => [s.id, s])));
  // Sites a running job is installing the plugin on appear right away, marked as such.
  const installRows = $derived([
    ...installs,
    ...[...busyBySite.values()]
      .filter((it) => !installs.some((i) => i.site_id === it.site_id))
      .map((it) => ({ site_id: it.site_id, site_name: it.site_name, group_name: siteById.get(it.site_id)?.group_name || '', version: '', active: false, pending: true }))
  ]);
  const busyLabel = (it) => (it.status === 'running' ? tr('common.running_short') : tr('site_page.scheduled'));
  const installColumns = $derived([
    { key: 'site_name', label: tr('common.site'), strong: true },
    { key: 'group_name', label: tr('common.group') },
    { key: 'channel', label: tr('common.channel'), text: (r) => (siteById.has(r.site_id) ? channelLabel(siteById.get(r.site_id).channel) : '') },
    { key: 'version', label: tr('common.version'), filter: { all: tr('common.all_versions'), desc: true } },
    { key: 'since', label: tr('plugin_history.since'), custom: true, text: (r) => fmtDate(sinceOf(openPeriod.get(r.site_id))), sort: (r) => sinceOf(openPeriod.get(r.site_id)) },
    { key: 'update_version', label: tr('common.update_available_short'), custom: true, filter: { all: tr('common.with_and_without_update'), values: (r) => (r.update_version ? tr('common.update_available') : tr('common.current')) } },
    { key: 'active', label: tr('common.status'), custom: true, text: (r) => (r.active ? tr('common.active') : tr('common.inactive')), filter: tr('common.all_statuses') }
  ]);
  // Only sites on which plugins may be managed can be selected.
  function manageable(row) {
    if (row.pending || busyBySite.has(row.site_id)) return false;
    const s = siteById.get(row.site_id);
    return !!s && s.level >= 3 && s.status === 'paired' && (s.caps || []).includes('plugins');
  }
  const pickedRows = $derived(picked ? installs.filter((r) => picked.includes(r.site_id) && manageable(r)) : []);
  const pickedActive = $derived(pickedRows.filter((r) => r.active));
  const pickedInactive = $derived(pickedRows.filter((r) => !r.active));
  const where = (rows) => (rows.length === 1 ? rows[0].site_name : tr('plugin_page.n_sites', { n: rows.length }));

  async function bulkPlugin(action, rows, question) {
    if (question && !(await confirmAction(question))) return;
    const jobId = await startJob({ action, site_ids: rows.map((r) => r.site_id), slug: pluginSlug });
    if (jobId) picked = [];
  }
  const activateSelected = () => bulkPlugin('plugin.activate', pickedInactive);
  const deactivateSelected = () =>
    bulkPlugin('plugin.deactivate', pickedActive, { title: tr('plugin_page.deactivate_title'), message: tr('plugin_page.deactivate_question', { name, where: where(pickedActive) }), action: tr('site_page.deactivate') });
  // ---- successor ------------------------------------------------------------------
  // A plugin of the own repository can name the plugin that takes its place. On the sites the
  // successor is then put in its place by a job.
  const successor = $derived(repo?.plugin.successor_id ? { id: repo.plugin.successor_id, name: repo.plugin.successor_name, slug: repo.plugin.successor_slug } : null);
  const replaces = $derived(repo?.plugin.replaces || []);
  const successorItems = $derived(
    repoPlugins.filter((p) => p.id !== repo?.plugin.id && !p.archived_at && p.slug !== 'lighthouse-connector').map((p) => ({ value: String(p.id), label: p.name, hint: p.slug }))
  );
  const mayHaveSuccessor = $derived(own && !theme && pluginSlug !== 'lighthouse-connector');

  const uninstallSelected = () =>
    bulkPlugin('plugin.delete', pickedRows, { title: tr('plugin_page.uninstall_title'), message: tr('plugin_page.uninstall_question', { name, where: where(pickedRows) }), action: tr('plugin_page.uninstall'), danger: true, check: manyCheck(pickedRows.length) });

  const pickerColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group', label: tr('common.group') },
    { key: 'current', label: tr('common.version') },
    { key: 'update', label: tr('common.update_available_short') },
    { key: 'blocked', label: tr('common.note') }
  ];
  const candidates = $derived(
    installs.map((i) => ({
      id: i.site_id, name: i.site_name, group: i.group_name, current: i.version + (i.active ? '' : ' ' + tr('plugin_quick.inactive_suffix')), update: i.update_version || '–',
      blocked: !i.update_version ? tr('plugin_quick.no_update') : i.level < 2 ? tr('common.no_permission') : ''
    }))
  );
  const updateOne = (row) => (theme ? startJob({ action: 'theme.update', site_ids: [row.site_id], theme: pluginSlug }) : startJob({ action: 'plugin.update', site_ids: [row.site_id], file: row.file }));
  async function update(targets) {
    // The plugin file is the same on every site that runs this plugin.
    const jobId = await startJob(theme ? { action: 'theme.update', site_ids: targets, theme: pluginSlug } : { action: 'plugin.update', site_ids: targets, file: installs[0].file });
    if (jobId) updating = false;
  }

  // ---- versions --------------------------------------------------------------------
  // The name of each version is shown when the plugin was renamed at some point.
  const renamed = $derived(new Set((repo?.versions || []).map((v) => v.name).filter(Boolean)).size > 1);
  const versionColumns = $derived([
    { key: 'version', label: tr('common.version'), strong: true, sortable: false },
    ...(renamed ? [{ key: 'name', label: tr('common.name'), sortable: false }] : []),
    { key: 'stage', label: tr('common.channel'), custom: true, sortable: false },
    { key: 'size', label: tr('common.size'), text: (r) => fmtSize(r.size), sortable: false },
    { key: 'uploaded_at', label: tr('common.uploaded'), text: (r) => `${fmtDate(r.uploaded_at)} · ${r.uploaded_by}`, sortable: false },
    { key: 'changelog', label: tr('common.changes'), wide: true, sortable: false }
  ]);

  async function changed() {
    await reload();
    onchanged?.();
  }

  async function release(v) {
    const ok = await confirmAction({ title: tr('plugin_page.release_version'), message: tr('plugin_page.release_version_question', { version: v.version }), action: tr('common.release') });
    if (!ok) return;
    try {
      await post(`/api/repo/versions/${v.id}/release`);
      toast(tr('plugin_page.version_released'));
      await changed();
    } catch (err) {
      fail(err);
    }
  }

  async function withdraw(v) {
    const ok = await confirmAction({ title: tr('plugin_page.withdraw_release'), message: tr('plugin_page.withdraw_release_question', { version: v.version }), action: tr('plugin_page.withdraw_release') });
    if (!ok) return;
    try {
      await post(`/api/repo/versions/${v.id}/withdraw`);
      toast(tr('plugin_page.release_withdrawn'));
      await changed();
    } catch (err) {
      fail(err);
    }
  }

  async function removeVersion(v) {
    const ok = await confirmAction({ title: tr('plugin_page.delete_version'), message: tr('plugin_page.delete_version_question', { version: v.version }), action: tr('common.delete'), danger: true });
    if (!ok) return;
    try {
      await del(`/api/repo/versions/${v.id}`);
      await changed();
    } catch (err) {
      fail(err);
    }
  }

  // ---- documents -------------------------------------------------------------------
  const docColumns = [
    { key: 'filename', label: tr('common.document'), strong: true, wide: true },
    { key: 'size', label: tr('common.size'), text: (r) => fmtSize(r.size), sort: (r) => r.size, num: true },
    { key: 'uploaded_at', label: tr('common.uploaded'), text: (r) => `${fmtDate(r.uploaded_at)} · ${r.uploaded_by}`, sort: (r) => r.uploaded_at }
  ];
  const docURL = (d) => `/api/repo/docs/${d.id}/download`;
  const isMarkdown = (d) => /\.(md|markdown)$/i.test(d.filename);

  async function openDoc(d) {
    if (!isMarkdown(d)) {
      window.location.href = docURL(d);
      return;
    }
    try {
      const res = await fetch(docURL(d), { credentials: 'same-origin' });
      if (!res.ok) throw new Error(tr('plugin_page.document_load_failed'));
      viewing = { doc: d, text: await res.text() };
    } catch (err) {
      fail(err);
    }
  }

  async function removeDoc(d) {
    const ok = await confirmAction({ title: tr('plugin_page.delete_document'), message: tr('plugin_page.delete_document_question', { filename: d.filename }), action: tr('common.delete'), danger: true });
    if (!ok) return;
    try {
      await del(`/api/repo/docs/${d.id}`);
      await changed();
    } catch (err) {
      fail(err);
    }
  }

  // Files dropped on the view or chosen in a tab: documents on the tab of the documents,
  // otherwise new versions. Versions of a plugin from a coupled repository are maintained there.
  const dropKind = $derived(!repo || !canRepo() || tab === 'meta' ? '' : tab === 'docs' ? 'docs' : own && !archived ? 'versions' : '');
  // New versions first go to the dialog, which asks what happens after the upload.
  let chosenFiles = $state(null);
  async function upload(kind, files, mode = null) {
    if (!files?.length) return;
    if (kind === 'versions' && mode === null) {
      chosenFiles = [...files];
      return;
    }
    chosenFiles = null;
    uploading = true;
    const ok = kind === 'docs' ? await uploadDocs(repo.plugin.id, files) : await uploadVersions(repo.plugin.slug, files, false, mode);
    if (ok) {
      await changed();
      if (kind === 'versions') tab = 'versions';
    }
    uploading = false;
  }

  // ---- classification ---------------------------------------------------------------
  async function saveMeta(e) {
    e.preventDefault();
    try {
      await patch(`/api/repo/plugins/${repo.plugin.id}`, { category: meta.category, tags: meta.tags, notes: meta.notes });
      const wanted = Number(meta.successor) || 0;
      if (mayHaveSuccessor && wanted !== (repo.plugin.successor_id || 0)) await put(`/api/repo/plugins/${repo.plugin.id}/successor`, { successor_id: wanted });
      toast(tr('common.saved'));
      await changed();
    } catch (err) {
      fail(err);
    }
  }

  const leave = (target) => {
    if (!routed) onclose?.();
    go(target);
  };

  const deletable = $derived(own && canRepo() && repo.plugin.slug !== 'lighthouse-connector');
  async function remove() {
    if (await deleteRepoPlugin(repo.plugin, installs.length)) {
      ondeleted?.();
      onclose?.();
    }
  }
  // Only what is installed nowhere goes into the archive.
  const archivable = $derived(deletable && !archived);
  async function archive() {
    if (await archiveRepoPlugin(repo.plugin)) await changed();
  }
  async function restore() {
    if (await restoreRepoPlugin(repo.plugin)) await changed();
  }
</script>

<Dialog title={loaded ? `${name} · ${pluginSlug}` : theme ? tr('common.theme') : tr('common.plugin')} size="xl" {onclose} flush>
    {#snippet tabs()}
      <div class="tabs" role="tablist">
        {#each tabList as t (t.key)}
          <button class="tab" class:active={tab === t.key} role="tab" aria-selected={tab === t.key} data-tab={t.key} type="button" onclick={() => (tab = t.key)}>{t.label}</button>
        {/each}
      </div>
    {/snippet}
    <DropTarget fill enabled={!!dropKind && !uploading} label={dropKind === 'docs' ? tr('common.drop_to_add_documents') : tr('common.drop_to_upload_version')} ondrop={(files) => upload(dropKind, files)}>
    {#if !loaded}
      <Loading />
    {:else if tab === 'installs'}
      <div data-pristine id="plugin-installs">
        <DataTable rows={installRows} columns={installColumns} rowKey={(r) => r.site_id} bind:selected={picked} selectable={manageable} sortKey="site_name" searchPlaceholder={tr('common.search_site')} empty={tr('common.not_installed_anywhere')} onrow={(r) => leave('sites/' + r.site_id + (theme ? '/themes' : '/plugins'))} selectionId="installs-select-bar">
          {#snippet selection()}
            <button class="btn" type="button" disabled={!pickedInactive.length} onclick={activateSelected}>{tr('common.activate')}</button>
            <button class="btn" type="button" disabled={!pickedActive.length} onclick={deactivateSelected}>{tr('site_page.deactivate')}</button>
            {#if successor}<button class="btn" type="button" id="installs-replace" disabled={!pickedRows.length} onclick={() => (replacing = { rows: pickedRows })}>{tr('plugin_page.replace')}</button>{/if}
            <button class="btn danger" type="button" id="installs-uninstall" disabled={!pickedRows.length} onclick={uninstallSelected}>{tr('plugin_page.uninstall')}</button>
          {/snippet}
          {#snippet actions(row)}
            {#if busyBySite.has(row.site_id)}
              <button class="btn small" type="button" data-show-job onclick={() => (app.job = busyBySite.get(row.site_id).job)}>{tr('plugin_page.show_job')}</button>
            {:else if row.update_version && row.level >= 2}<button class="btn small primary" type="button" onclick={() => updateOne(row)}>{tr('common.update')}</button>{/if}
            {#if theme && !row.active && manageable(row)}<button class="btn small" type="button" data-theme-activate onclick={() => startJob({ action: 'theme.activate', site_ids: [row.site_id], theme: pluginSlug })}>{tr('common.activate')}</button>{/if}
            {#if picked !== null && manageable(row)}
              {#if row.active}
                <button class="btn small" type="button" onclick={() => bulkPlugin('plugin.deactivate', [row], { title: tr('plugin_page.deactivate_title'), message: tr('plugin_page.deactivate_question', { name, where: where([row]) }), action: tr('site_page.deactivate') })}>{tr('site_page.deactivate')}</button>
              {:else}
                <button class="btn small" type="button" onclick={() => bulkPlugin('plugin.activate', [row])}>{tr('common.activate')}</button>
              {/if}
              {#if successor}<button class="btn small" type="button" data-replace onclick={() => (replacing = { rows: [row] })}>{tr('plugin_page.replace')}</button>{/if}
              <button class="btn small danger" type="button" onclick={() => bulkPlugin('plugin.delete', [row], { title: tr('plugin_page.uninstall_title'), message: tr('plugin_page.uninstall_question', { name, where: where([row]) }), action: tr('plugin_page.uninstall'), danger: true })}>{tr('plugin_page.uninstall')}</button>
            {/if}
          {/snippet}
          {#snippet cell(row, col)}
            {#if col.key === 'update_version'}
              {#if busyBySite.has(row.site_id)}<span class="badge busy" data-busy title={busyBySite.get(row.site_id).label}>{busyLabel(busyBySite.get(row.site_id))}</span>{:else if row.update_ignored}<span class="badge">{tr('ignore_update.badge', { version: row.update_version })}</span>{:else if row.update_version}<span class="badge warn">{row.update_version}</span>{:else}<span class="muted">–</span>{/if}
            {:else if col.key === 'since'}
              {#if openPeriod.get(row.site_id)}<span title={sinceTitle(openPeriod.get(row.site_id))}>{sinceLabel(openPeriod.get(row.site_id))}</span>{:else}<span class="muted">–</span>{/if}
            {:else if row.pending}
              <span class="muted">{tr('plugin_page.being_installed')}</span>
            {:else}
              <span class="badge {row.active ? 'ok' : ''}">{row.active ? tr('common.active') : tr('common.inactive')}</span>
            {/if}
          {/snippet}
        </DataTable>
      </div>
    {:else if tab === 'history'}
      <div data-pristine id="plugin-history">
        <DataTable rows={history} columns={historyColumns} rowKey={(r) => r.site_id + '|' + r.version + '|' + r.seen_at} sortKey="from" sortDir={-1} searchPlaceholder={tr('common.search_site')} empty={tr('plugin_history.empty')}>
          {#snippet cell(row, col)}
            {#if col.key === 'from'}
              <span title={sinceTitle(row)}>{sinceLabel(row)}</span>
            {:else if row.ended_at}
              <span>{fmtDate(row.ended_at)}</span> <span class="muted">{tr('plugin_history.ended_' + row.ended)}</span>
            {:else}
              <span class="badge ok">{tr('plugin_history.installed')}</span>
            {/if}
          {/snippet}
        </DataTable>
      </div>
    {:else if tab === 'versions'}
      <div data-pristine id="plugin-versions">
        <DataTable rows={repo.versions} columns={versionColumns} search={false} empty={tr('common.no_versions')} tools={own && canRepo() && !archived ? versionTools : null}>
          {#snippet cell(row)}
            <span class="badge {row.stage === 'stable' ? 'ok' : 'warn'}">{row.stage === 'stable' ? tr('common.stable') : tr('common.test')}</span>{#if row.withdrawn_at}<span class="muted" data-withdrawn title={tr('plugin_page.withdrawn_by_at', { by: row.withdrawn_by, at: fmtDate(row.withdrawn_at) })}> · {tr('plugin_page.withdrawn')}</span>{/if}
          {/snippet}
          {#snippet actions(row)}
            {#if !archived}<button class="btn small primary" type="button" onclick={() => (distributing = row)}>{tr('plugin_page.distribute')}</button>{/if}
            {#if canRepo()}
              {#if row.stage !== 'stable' && own && !archived}<button class="btn small" type="button" onclick={() => release(row)}>{tr('common.release')}</button>{/if}
              {#if row.stage === 'stable' && own}<button class="btn small" type="button" data-withdraw onclick={() => withdraw(row)}>{tr('plugin_page.withdraw_release')}</button>{/if}
              <a class="btn small" href={`/api/repo/versions/${row.id}/download`}>{tr('common.download')}</a>
              {#if own}<button class="btn small danger" type="button" onclick={() => removeVersion(row)}>{tr('common.delete')}</button>{/if}
            {/if}
          {/snippet}
        </DataTable>
      </div>
    {:else if tab === 'docs'}
      <div data-pristine id="plugin-docs">
        <DataTable rows={repo.docs || []} columns={docColumns} sortKey="uploaded_at" sortDir={-1} searchPlaceholder={tr('plugin_page.search_document')} empty={tr('common.no_documents_yet')} onrow={openDoc} tools={canRepo() ? docTools : null}>
          {#snippet actions(row)}
            {#if isMarkdown(row)}<button class="btn small" type="button" onclick={() => openDoc(row)}>{tr('plugin_page.show')}</button>{/if}
            <a class="btn small" href={docURL(row)}>{tr('common.download')}</a>
            {#if canRepo()}<button class="btn small danger" type="button" onclick={() => removeDoc(row)}>{tr('common.delete')}</button>{/if}
          {/snippet}
        </DataTable>
      </div>
    {:else}
      <div class="pad-block">
      <form class="form" id="plugin-meta" onsubmit={saveMeta}>
        <div class="form-grid">
          <div class="form-row">
            <label for="pm-cat">{tr('common.category')}</label>
            <Combobox id="pm-cat" items={categories.map((c) => ({ value: c.name, label: c.name }))} bind:value={meta.category} allowCustom placeholder={tr('plugin_page.no_category')} />
          </div>
          <div class="form-row">
            <label for="pm-tags">{tr('plugin_page.tags')}</label>
            <input class="field" id="pm-tags" bind:value={meta.tags} />
          </div>
        </div>
        <div class="form-row">
          <label for="pm-notes">{tr('common.notes')}</label>
          <textarea class="field" id="pm-notes" rows="3" bind:value={meta.notes}></textarea>
        </div>
        {#if mayHaveSuccessor}
          <div class="form-grid">
            <div class="form-row">
              <label for="pm-successor">{tr('plugin_page.replaced_by')}</label>
              <Combobox id="pm-successor" items={successorItems} bind:value={meta.successor} placeholder={tr('plugin_page.no_successor')} />
            </div>
          </div>
        {/if}
        <dl class="facts">
          <dt>{tr('common.description')}</dt>
          <dd>{repo.plugin.description || '–'}</dd>
          <dt>{tr('common.author')}</dt>
          <dd>{repo.plugin.author || '–'}</dd>
          {#if replaces.length}
            <dt>{tr('plugin_page.replaces')}</dt>
            <dd id="plugin-replaces">{#each replaces as r, i (r.id)}{i ? ', ' : ''}<button class="link" type="button" onclick={() => leave('repo/' + r.id)}>{r.name}</button>{/each}</dd>
          {/if}
        </dl>
        <div class="row">
          <button class="btn primary" type="submit">{tr('common.save')}</button>
        </div>
      </form>
      {#if own && (repo.source || canRepo())}
        <PluginSource pluginId={repo.plugin.id} source={repo.source || null} editable={canRepo() && !archived} onchanged={changed} />
      {/if}
      </div>
    {/if}
    </DropTarget>
    {#snippet footer()}
      {#if loaded}<span class="muted" style="margin-right: auto"><span class="quick-source">{tr('plugin_quick.source_v', { source })}</span>{#if directoryPage}<span id="plugin-directory" style="margin-left: 10px"><ExtLink href={directoryPage} text={tr('plugin_quick.plugin_page')} /></span>{:else if ownPage}<span id="plugin-page" style="margin-left: 10px"><ExtLink href={ownPage} text={tr('plugin_quick.own_page')} /></span>{/if}{#if archived}<span class="badge" id="plugin-archived" title={tr('plugin_page.archived_by_at', { by: repo.plugin.archived_by, at: fmtDate(repo.plugin.archived_at) })} style="margin-left: 8px">{tr('common.archive_noun')}</span>{/if}{#if successor}<button class="badge warn as-button" type="button" id="plugin-successor" title={tr('plugin_page.open_successor')} style="margin-left: 8px" onclick={() => leave('repo/' + successor.id)}>{tr('plugin_page.replaced_by_name', { name: successor.name })}</button>{/if}{#if uploading}<span> {tr('plugin_quick.uploading_suffix')}</span>{/if}</span>{/if}
      {#if deletable}<button class="btn danger" type="button" id="plugin-delete" onclick={remove}>{tr('common.delete')}</button>{/if}
      {#if archivable}<button class="btn" type="button" id="plugin-archive" disabled={installs.length > 0} title={installs.length > 0 ? tr('plugin_page.archive_blocked', { count: installs.length }) : ''} onclick={archive}>{tr('common.archive')}</button>{/if}
      {#if archived && canRepo()}<button class="btn" type="button" id="plugin-restore" onclick={restore}>{tr('plugin_page.restore')}</button>{/if}
      <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.close')}</button>
      {#if updatable.length}<button class="btn" class:primary={!newest} type="button" id="plugin-update" onclick={() => (updating = true)}>{tr('plugin_quick.update_n', { updatable: updatable.length })}</button>{/if}
      {#if newest}<button class="btn primary" type="button" id="plugin-distribute" onclick={() => (distributing = newest)}>{tr('plugin_page.distribute_version', { version: newest.version })}</button>{/if}
    {/snippet}
  </Dialog>

<!-- The pickers lie above the view, which stays open below them and below the job they start. -->
{#if distributing}
  <DistributePicker plugin={repo.plugin} version={distributing} installs={repo.installs || []} {sites} onclose={() => (distributing = null)} ondone={() => (distributing = null)} onreleased={changed} />
{:else if updating}
  <SitePicker title={tr('plugin_quick.update_name', { name })} {candidates} verb={tr('plugin_quick.update_lower')} columns={pickerColumns} activateOption={false}
    preselect={candidates.filter((c) => !c.blocked).map((c) => c.id)} onconfirm={update} onclose={() => (updating = false)} />
{/if}

{#if replacing}
  <ReplaceDialog {name} slug={pluginSlug} successor={successor?.name || ''} rows={replacing.rows} onclose={() => (replacing = null)} ondone={() => { replacing = null; picked = []; }} />
{/if}

{#snippet versionTools()}
  <span class="spacer"></span>
  <button class="btn" type="button" id="version-upload" disabled={uploading} onclick={() => versionPicker.click()}>{tr('plugin_page.upload_version')}</button>
  <input bind:this={versionPicker} type="file" accept=".zip" hidden onchange={(e) => { upload('versions', e.target.files); e.target.value = ''; }} />
{/snippet}

{#snippet docTools()}
  <span class="spacer"></span>
  <button class="btn" type="button" id="doc-upload" disabled={uploading} onclick={() => docPicker.click()}>{tr('plugin_page.add_documents')}</button>
  <input bind:this={docPicker} type="file" multiple hidden onchange={(e) => { upload('docs', e.target.files); e.target.value = ''; }} />
{/snippet}

{#if chosenFiles}
  <UploadDialog files={chosenFiles} onconfirm={(zips, mode) => upload('versions', zips, mode)} onclose={() => (chosenFiles = null)} />
{/if}

{#if viewing}
  <Dialog title={viewing.doc.filename} size="l fit" onclose={() => (viewing = null)}>
    <MarkdownView source={viewing.text} />
    {#snippet footer()}
      <a class="btn" href={docURL(viewing.doc)}>{tr('common.download')}</a>
      <button class="btn primary" type="button" onclick={() => (viewing = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}
