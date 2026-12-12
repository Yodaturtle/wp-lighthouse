<script>
  import { tr } from '../lib/i18n.js';
  import PluginTabs from '../components/PluginTabs.svelte';
  import { onMount } from 'svelte';
  import { api, get, post } from '../lib/api.js';
  import { app, fail, go, toast, canRepo } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import DropTarget from '../components/DropTarget.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';
  import Dialog from '../components/Dialog.svelte';
  import PluginDialog from '../components/PluginDialog.svelte';
  import UploadDialog from '../components/UploadDialog.svelte';
  import { followUp, UPLOAD_ONLY } from '../lib/upload.js';
  import { repoPluginMenu } from '../lib/menus.js';

  let plugins = $state([]);
  let categories = $state([]);
  let category = $state([]);
  let over = $state(false);
  let uploading = $state(false);
  let results = $state(null);
  let chosen = $state(null); // files waiting for the choice of what happens after the upload
  let mode = UPLOAD_ONLY; // what happens after the upload, also for files replaced afterwards
  let pending = $state(new Map()); // file name -> File, kept for "replace"
  let picker = $state();

  async function load() {
    try {
      [plugins, categories] = await Promise.all([get('/api/repo/plugins'), get('/api/repo/categories')]);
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
  // The archive keeps what is no longer in use; it has a view of its own.
  let shelf = $state('active');
  const archivedCount = $derived(plugins.filter((p) => p.archived_at).length);
  const rows = $derived(plugins.filter((p) => !!p.archived_at === (shelf === 'archive') && (!category.length || category.includes(p.category_id))));
  const categoryItems = $derived(categories.map((c) => ({ value: c.id, label: c.name })));

  const kindLabel = (r) => (r.kind === 'theme' ? tr('common.theme') : tr('common.plugin'));
  const columns = $derived([
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'slug', label: tr('repo.slug') },
    ...(plugins.some((p) => p.kind === 'theme') ? [{ key: 'kind', label: tr('common.kind'), text: kindLabel, filter: tr('repo.all_kinds') }] : []),
    { key: 'remote_name', label: tr('common.source'), text: (r) => (r.remote_id ? r.remote_name : r.received_from ? tr('repo.received_from', { received_from: r.received_from }) : tr('common.own_repository')), filter: tr('common.all_sources') },
    { key: 'category_name', label: tr('common.category') },
    ...(rows.some((r) => r.successor_id) ? [{ key: 'successor_name', label: tr('repo.replaced_by') }] : []),
    { key: 'latest_version', label: tr('common.latest_version') },
    { key: 'latest_stable', label: tr('common.stable'), filter: { all: tr('repo.all_releases'), values: (r) => (r.latest_stable ? tr('repo.released_stable') : tr('repo.test_only')), } },
    ...(shelf === 'archive'
      ? [{ key: 'archived_at', label: tr('repo.archived_at'), text: (r) => fmtDate(r.archived_at), sort: (r) => r.archived_at }]
      : [{ key: 'install_count', label: tr('common.installs'), num: true, sort: (r) => r.install_count }]),
    { key: 'last_upload_at', label: tr('repo.latest_version'), text: (r) => fmtDate(r.last_upload_at), sort: (r) => r.last_upload_at }
  ]);

  // Files dropped or picked first go to the dialog, which asks what happens after the upload.
  function offer(files) {
    if (![...(files || [])].some((f) => f.name.toLowerCase().endsWith('.zip'))) {
      fail({ message: tr('repo.choose_zip') });
      return;
    }
    chosen = [...files];
  }

  async function upload(files, replace = false, then = mode) {
    mode = then;
    chosen = null;
    const zips = [...files].filter((f) => f.name.toLowerCase().endsWith('.zip'));
    if (!zips.length) {
      fail({ message: tr('repo.choose_zip') });
      return;
    }
    uploading = true;
    const body = new FormData();
    for (const f of zips) {
      body.append('files', f, f.name);
      pending.set(f.name, f);
    }
    try {
      const res = await api('POST', '/api/repo/upload' + (replace ? '?replace=1' : ''), body);
      results = replace && results ? results.map((r) => res.results.find((n) => n.file === r.file) || r) : res.results;
      // One plugin after the other, so a confirmation of the sign-in is asked for only once.
      for (const r of res.results) {
        if (!r.ok || mode === UPLOAD_ONLY) continue;
        const after = await followUp(r, mode);
        results = results.map((x) => (x.file === r.file ? { ...x, after: after.text, job: after.job } : x));
      }
      await load();
    } catch (err) {
      fail(err);
    }
    uploading = false;
  }

  function ondrop(e) {
    e.preventDefault();
    over = false;
    if (canRepo() && e.dataTransfer?.files?.length) offer(e.dataTransfer.files);
  }

  function replaceFile(name) {
    const file = pending.get(name);
    if (file) upload([file], true);
  }

  // A single new package opens its view, the next step being to hand it out; once a job hands it
  // out already, the view would only offer the same again, so the list stays.
  function closeResults() {
    const single = results.length === 1 && results[0].ok && !results[0].job ? results[0] : null;
    results = null;
    pending = new Map();
    if (single) go('repo/' + single.plugin_id);
  }

  // A package can also come from an address: Lighthouse loads it and keeps the address at the plugin.
  let fromAddress = $state(null);
  async function addFromAddress(e) {
    e.preventDefault();
    fromAddress.busy = true;
    try {
      const res = await post('/api/repo/sources', { url: fromAddress.url });
      if (res.ok) {
        toast(res.message || tr('sources.added', { name: res.name, version: res.version }));
        fromAddress = null;
        await load();
        go('repo/' + res.plugin_id + '/meta');
        return;
      }
      toast(res.message || tr('sources.not_added'), 'error');
    } catch (err) {
      fail(err);
    }
    if (fromAddress) fromAddress.busy = false;
  }
</script>

<PluginTabs current="repo" />

{#if canRepo()}
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class="drop"
    class:over
    role="button"
    tabindex="0"
    ondragover={(e) => { e.preventDefault(); over = true; }}
    ondragleave={() => (over = false)}
    {ondrop}
    onclick={() => picker.click()}
    onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && picker.click()}
  >
    {#if uploading}
      {tr('common.uploading')}
    {:else}
      <strong>{tr('repo.drop_package_zip')}</strong> {tr('common.or_click')}
    {/if}
    <input bind:this={picker} type="file" accept=".zip" multiple hidden onchange={(e) => { offer(e.target.files); e.target.value = ''; }} />
  </div>
{/if}

<DropTarget enabled={canRepo() && !uploading} label={tr('repo.drop_to_upload_packages')} ondrop={offer}>
<div class="card">
  <DataTable {rows} {columns} persist="repo" menu={(p) => repoPluginMenu(p, load)} sortKey="name" searchPlaceholder={tr('repo.search_package')} empty={shelf === 'archive' ? tr('repo.archive_empty') : tr('common.repository_empty')} onrow={(r) => go('repo/' + r.id)} count={plugins.some((p) => p.kind === 'theme') ? [tr('repo.package'), tr('repo.packages')] : [tr('common.plugin'), tr('common.plugins')]}>
    {#snippet tools()}
      {#if canRepo()}<button class="btn" type="button" id="repo-from-address" onclick={() => (fromAddress = { url: '', busy: false })}>{tr('sources.add')}</button>{/if}
      <div class="filter-field"><FilterSelect items={categoryItems} bind:value={category} all={tr('repo.all_categories')} /></div>
      <div class="chips segmented" role="group" aria-label={tr('repo.shelf')} id="repo-shelf">
        <button class="chip" class:active={shelf === 'active'} type="button" data-shelf="active" onclick={() => (shelf = 'active')}>{tr('repo.in_use')}</button>
        <button class="chip" class:active={shelf === 'archive'} type="button" data-shelf="archive" onclick={() => (shelf = 'archive')}>{tr('repo.archive_n', { count: archivedCount })}</button>
      </div>
    {/snippet}
  </DataTable>
</div>
</DropTarget>

<!-- The plugin is part of the address: repo/<id> opens its view, repo/<id>/<tab> on that tab. -->
{#if /^\d+$/.test(param)}
  {#key param}
    <PluginDialog id={Number(param)} start={app.route.params[1] || ''} routed onclose={() => go('repo')} onchanged={load} ondeleted={load} />
  {/key}
{/if}

{#if fromAddress}
  <Dialog title={tr('sources.add')} size="m" onclose={() => (fromAddress = null)}>
    <form class="form" id="source-add" onsubmit={addFromAddress}>
      <div class="form-row">
        <label for="sa-url">{tr('sources.address')}</label>
        <input class="field" id="sa-url" type="url" required placeholder="https://" bind:value={fromAddress.url} />
      </div>
      <p class="hint" id="sa-notice">{tr('sources.kept_notice')}</p>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (fromAddress = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="source-add" id="sa-add" disabled={fromAddress.busy}>{fromAddress.busy ? tr('sources.loading') : tr('sources.load')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if chosen}
  <UploadDialog files={chosen} onconfirm={(zips, then) => upload(zips, false, then)} onclose={() => (chosen = null)} />
{/if}

{#if results}
  <Dialog title={tr('repo.upload')} size="l fit" onclose={closeResults} flush>
    <table class="data upload-results">
      <colgroup><col style="width: 30%" /><col style="width: 22%" /><col style="width: 10%" /><col /><col style="width: 1%" /></colgroup>
      <thead><tr><th>{tr('common.file')}</th><th>{tr('common.name')}</th><th>{tr('common.version')}</th><th>{tr('common.result')}</th><th></th></tr></thead>
      <tbody>
        {#each results as r (r.file)}
          <tr>
            <td><span class="cell-clip" title={r.file}>{r.file}</span></td>
            <td>{r.name || '–'}{#if r.kind === 'theme'} <span class="badge">{tr('common.theme')}</span>{/if}</td>
            <td>{r.version || '–'}</td>
            <td><span class="badge {r.ok ? 'ok' : r.conflict ? 'warn' : 'error'}">{r.ok ? (r.new_plugin ? (r.kind === 'theme' ? tr('repo.new_theme') : tr('repo.new_plugin')) : tr('repo.accepted')) : r.conflict ? tr('repo.conflict') : tr('repo.rejected')}</span><div class="hint">{r.message}</div>{#each r.notes || [] as note}<div class="hint" data-note>{note}</div>{/each}{#if r.after}<div class="hint" data-after>{r.after}</div>{/if}</td>
            <td class="actions">{#if r.job}<button class="btn small" type="button" data-show-job onclick={() => { const job = r.job; closeResults(); app.job = job; }}>{tr('plugin_page.show_job')}</button>{/if}{#if r.conflict}<button class="btn small" type="button" disabled={uploading} onclick={() => replaceFile(r.file)}>{tr('common.replace')}</button>{/if}</td>
          </tr>
        {/each}
      </tbody>
    </table>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={closeResults}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}
