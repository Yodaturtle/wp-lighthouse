<script>
  import { tr } from '../lib/i18n.js';
  // Files dropped on the menu, on a list of plugins or on the documents of a plugin. Packages go
  // to the repository, documents to a plugin: the one whose document they follow by name, or the
  // one chosen here. Everything is decided in one window before anything is uploaded.
  import { onMount } from 'svelte';
  import { api, get, post } from '../lib/api.js';
  import { app, fail, go } from '../lib/app.svelte.js';
  import { fmtSize } from '../lib/format.js';
  import { followUp, rememberedMode, rememberMode, uploadModes, UPLOAD_ONLY } from '../lib/upload.js';
  import Combobox from './Combobox.svelte';
  import Dialog from './Dialog.svelte';
  import Loading from './Loading.svelte';
  import SplitButton from './SplitButton.svelte';

  // pluginId: all documents belong to this plugin. onclose(changed) ends the upload.
  let { files = [], pluginId = 0, onclose } = $props();

  const isZip = (f) => /\.zip$/i.test(f.name);
  let zips = $state([]); // { file, off }
  let docs = $state([]); // { file, plugin, matches, replaces, accepted, off }
  let plugins = $state([]);
  let mode = $state(rememberedMode());
  let step = $state('loading'); // loading, choose, busy, done
  let results = $state([]);
  let changed = false;

  onMount(async () => {
    // Within the documents of a plugin a ZIP file is a document like any other.
    const list = [...files];
    const packages = pluginId ? [] : list.filter(isZip);
    const others = list.filter((f) => !packages.includes(f));
    try {
      const [repo, found] = await Promise.all([
        others.length ? get('/api/repo/plugins') : [],
        others.length ? post('/api/repo/docs/match', { names: others.map((f) => f.name), plugin_id: pluginId }) : { files: [] }
      ]);
      plugins = repo.filter((p) => !p.archived_at);
      zips = packages.map((file) => ({ file, off: false }));
      docs = others.map((file, i) => {
        const p = found.files[i];
        return { file, accepted: p.accepted, matches: p.matches, plugin: p.plugin_id ? String(p.plugin_id) : '', replaces: p.replaces ? String(p.replaces) : '', off: false };
      });
      // Documents that replace nothing go straight to the plugin they were dropped on.
      if (pluginId && docs.every((d) => d.accepted && !d.matches.length)) return void run();
      step = 'choose';
    } catch (err) {
      fail(err);
      onclose?.(false);
    }
  });

  const pluginItems = $derived([
    ...zips.filter((z) => !z.off).map((z) => ({ value: 'zip:' + z.file.name, label: tr('intake.from_zip', { file: z.file.name }) })),
    ...plugins.map((p) => ({ value: String(p.id), label: p.name, hint: p.slug }))
  ]);
  const matchesOf = (d) => d.matches.filter((m) => String(m.plugin_id) === d.plugin);
  const handling = (d) => [...matchesOf(d).map((m) => ({ value: String(m.doc_id), label: tr('intake.replaces', { name: m.filename }) })), { value: '', label: tr('intake.adds') }];
  function assign(d, plugin) {
    d.plugin = plugin;
    // The newest document of the pattern is the one a new edition replaces.
    d.replaces = plugin && matchesOf(d).length ? String(matchesOf(d)[0].doc_id) : '';
  }
  const known = (d) => pluginItems.some((i) => i.value === d.plugin);
  const wantedDocs = $derived(docs.filter((d) => d.accepted && !d.off));
  const open = $derived(wantedDocs.filter((d) => !known(d)));
  const wantedZips = $derived(zips.filter((z) => !z.off));
  const ready = $derived(!open.length && wantedDocs.length + wantedZips.length > 0);
  let forRest = $state('');
  function assignRest(plugin) {
    if (!plugin) return;
    for (const d of open) assign(d, plugin);
    forRest = '';
  }

  async function sendZips(list, replace, then) {
    const body = new FormData();
    for (const f of list) body.append('files', f, f.name);
    const res = await api('POST', '/api/repo/upload' + (replace ? '?replace=1' : ''), body);
    results = replace ? results.map((r) => res.results.find((n) => n.file === r.file && !r.doc) || r) : [...results, ...res.results];
    changed ||= res.results.some((r) => r.ok);
    // One plugin after the other, so a confirmation of the sign-in is asked for only once.
    for (const r of res.results) {
      if (!r.ok || then === UPLOAD_ONLY) continue;
      const after = await followUp(r, then);
      results = results.map((x) => (x.file === r.file && !x.doc ? { ...x, after: after.text, job: after.job } : x));
    }
  }

  async function sendDoc(d) {
    let plugin = d.plugin;
    if (plugin.startsWith('zip:')) {
      const pack = results.find((r) => !r.doc && r.file === plugin.slice(4));
      plugin = pack?.plugin_id ? String(pack.plugin_id) : '';
    }
    const row = { doc: true, file: d.file.name, name: plugins.find((p) => String(p.id) === plugin)?.name || results.find((r) => String(r.plugin_id) === plugin)?.name || '' };
    if (!plugin) {
      results = [...results, { ...row, ok: false, message: tr('intake.zip_failed') }];
      return;
    }
    const body = new FormData();
    body.append('files', d.file, d.file.name);
    try {
      const res = await api('POST', `/api/repo/plugins/${plugin}/docs${d.replaces ? '?replace=' + d.replaces : ''}`, body);
      results = [...results, { ...row, ok: res.results[0].ok, message: res.results[0].message, plugin_id: Number(plugin) }];
      changed ||= res.results[0].ok;
    } catch (err) {
      results = [...results, { ...row, ok: false, message: err.message }];
    }
  }

  async function run() {
    step = 'busy';
    if (wantedZips.length) rememberMode(mode);
    try {
      if (wantedZips.length) await sendZips(wantedZips.map((z) => z.file), false, mode);
      for (const d of wantedDocs) await sendDoc(d);
    } catch (err) {
      fail(err);
    }
    if (!results.length) return onclose?.(false);
    window.dispatchEvent(new CustomEvent('lh-job-closed')); // the lists show what came in
    step = 'done';
  }

  async function replaceVersion(name) {
    const entry = zips.find((z) => z.file.name === name);
    if (!entry) return;
    step = 'busy';
    try {
      await sendZips([entry.file], true, mode);
      window.dispatchEvent(new CustomEvent('lh-job-closed'));
    } catch (err) {
      fail(err);
    }
    step = 'done';
  }

  // On the page of the repository a single new package opens its view, the next step being to
  // hand it out; anywhere else the page stays as it is.
  function finish() {
    const single = step === 'done' && app.route.name === 'repo' && results.length === 1 && results[0].ok && !results[0].doc && !results[0].job ? results[0] : null;
    onclose?.(changed);
    if (single) go('repo/' + single.plugin_id);
  }
</script>

<Dialog title={tr('intake.title')} size={step === 'done' ? 'l fit' : docs.length ? 'l fit' : 'm'} onclose={finish} guard={false} flush={step === 'done'}>
  {#if step === 'loading' || step === 'busy'}
    <Loading label={step === 'busy' ? tr('common.uploading') : undefined} />
  {:else if step === 'choose'}
    <div class="form" id="intake">
      {#if zips.length}
        <table class="data" id="intake-packages">
          <thead><tr><th>{tr('intake.packages')}</th><th class="num">{tr('common.size')}</th><th></th></tr></thead>
          <tbody>
            {#each zips as z (z.file.name)}
              <tr class:muted={z.off}><td><span class="cell-clip wide" title={z.file.name}>{z.file.name}</span></td><td class="num">{fmtSize(z.file.size)}</td>
                <td class="actions">{#if zips.length + docs.length > 1}<button class="btn small" type="button" onclick={() => (z.off = !z.off)}>{z.off ? tr('intake.take_in') : tr('intake.leave_out')}</button>{/if}</td></tr>
            {/each}
          </tbody>
        </table>
      {/if}
      {#if docs.length}
        {#if open.length > 1}
          <div class="form-row" id="intake-rest"><label for="intake-rest-plugin">{tr('intake.assign_rest')}</label><Combobox id="intake-rest-plugin" items={pluginItems} bind:value={forRest} onchange={assignRest} placeholder={tr('intake.choose_plugin')} /></div>
        {/if}
        <table class="data intake-docs" id="intake-docs">
          <thead><tr><th>{tr('common.document')}</th><th>{tr('common.plugin')}</th><th>{tr('intake.handling')}</th><th></th></tr></thead>
          <tbody>
            {#each docs as d, i (i)}
              <tr class:muted={d.off || !d.accepted} data-doc={d.file.name}>
                <td><span class="cell-clip wide" title={d.file.name}>{d.file.name}</span></td>
                {#if !d.accepted}
                  <td colspan="3">{tr('intake.refused')}</td>
                {:else}
                  <td>{#if pluginId}{plugins.find((p) => p.id === pluginId)?.name || ''}{:else}<Combobox id={'intake-plugin-' + i} items={pluginItems} value={d.plugin} disabled={d.off} onchange={(v) => assign(d, v)} placeholder={tr('intake.choose_plugin')} />{/if}</td>
                  <td>{#if matchesOf(d).length}<Combobox id={'intake-handling-' + i} items={handling(d)} bind:value={d.replaces} disabled={d.off} />{:else}{tr('intake.adds')}{/if}</td>
                  <td class="actions">{#if zips.length + docs.length > 1}<button class="btn small" type="button" onclick={() => (d.off = !d.off)}>{d.off ? tr('intake.take_in') : tr('intake.leave_out')}</button>{/if}</td>
                {/if}
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
      {#if !wantedDocs.length && !wantedZips.length}<p class="hint">{tr('intake.nothing')}</p>{/if}
    </div>
  {:else}
    <table class="data upload-results">
      <colgroup><col style="width: 30%" /><col style="width: 22%" /><col style="width: 10%" /><col /><col style="width: 1%" /></colgroup>
      <thead><tr><th>{tr('common.file')}</th><th>{tr('common.name')}</th><th>{tr('common.version')}</th><th>{tr('common.result')}</th><th></th></tr></thead>
      <tbody>
        {#each results as r, i (i)}
          <tr>
            <td><span class="cell-clip" title={r.file}>{r.file}</span></td>
            <td>{r.name || '–'}{#if r.kind === 'theme'}{' '}<span class="badge">{tr('common.theme')}</span>{:else if r.doc}{' '}<span class="badge">{tr('common.document')}</span>{/if}</td>
            <td>{r.version || '–'}</td>
            <td><span class="badge {r.ok ? 'ok' : r.conflict ? 'warn' : 'error'}">{r.ok ? (r.new_plugin ? (r.kind === 'theme' ? tr('repo.new_theme') : tr('repo.new_plugin')) : tr('repo.accepted')) : r.conflict ? tr('repo.conflict') : tr('repo.rejected')}</span><div class="hint">{r.message}</div>{#each r.notes || [] as note}<div class="hint" data-note>{note}</div>{/each}{#if r.after}<div class="hint" data-after>{r.after}</div>{/if}</td>
            <td class="actions">{#if r.job}<button class="btn small" type="button" data-show-job onclick={() => { const job = r.job; finish(); app.job = job; }}>{tr('plugin_page.show_job')}</button>{/if}{#if r.conflict}<button class="btn small" type="button" onclick={() => replaceVersion(r.file)}>{tr('common.replace')}</button>{/if}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
  {#snippet footer()}
    {#if step === 'choose'}
      {#if open.length}<span class="hint" id="intake-open">{tr('intake.unassigned', { count: open.length })}</span><span class="spacer"></span>{/if}
      <button class="btn" type="button" onclick={finish}>{tr('common.cancel')}</button>
      {#if zips.length}
        <SplitButton id="upload-confirm" items={uploadModes()} bind:value={mode} disabled={!ready} onclick={run} />
      {:else}
        <button class="btn primary" type="button" id="intake-upload" disabled={!ready} onclick={run}>{tr('intake.upload')}</button>
      {/if}
    {:else}
      <button class="btn primary" type="button" disabled={step !== 'done'} onclick={finish}>{tr('common.close')}</button>
    {/if}
  {/snippet}
</Dialog>
