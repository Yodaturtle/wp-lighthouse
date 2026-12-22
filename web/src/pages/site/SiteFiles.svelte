<script>
  // The files of the WordPress folder of a site: look, download, upload, delete, edit text.
  import { untrack } from 'svelte';
  import { tr, txt } from '../../lib/i18n.js';
  import { get, post, put, del, ApiError } from '../../lib/api.js';
  import { fail, toast, confirmAction } from '../../lib/app.svelte.js';
  import { fmtDate, fmtSize, noZero } from '../../lib/format.js';
  import Dialog from '../../components/Dialog.svelte';
  import DataTable from '../../components/DataTable.svelte';
  import FileIcon, { fileKind } from '../../components/FileIcon.svelte';

  let { site } = $props();
  // Only another site starts the view over, not a reloaded copy of the same one.
  const siteId = $derived(site.id);
  const base = $derived('/api/sites/' + encodeURIComponent(siteId) + '/files');

  let path = $state('');
  let listing = $state(null);
  let picked = $state([]);
  let busy = $state('');
  // While another folder is read, the grey layer lies over the list.
  let reading = $state(false);
  let editor = $state(null); // { path, text, original, sha256 }
  let folder = $state(null); // { name }
  let fileInput = $state();

  const EDITABLE = /\.(php|js|mjs|css|scss|txt|html?|json|xml|md|ini|conf|yml|yaml|log|sql|svg|csv|twig|pot?|sh|htaccess|env|lock|tpl|inc)$|^\.htaccess$|^\.user\.ini$|^(readme|license)$/i;
  const MAX_TEXT = 1024 * 1024;
  const editable = (r) => !r.dir && r.size <= MAX_TEXT && EDITABLE.test(r.name);
  const join = (name) => (path ? path + '/' + name : name);
  const crumbs = $derived(path ? path.split('/').map((name, i, all) => ({ name, path: all.slice(0, i + 1).join('/') })) : []);
  const types = { dir: tr('site_files.folder'), file: tr('site_files.file'), link: tr('site_files.link') };

  async function load(to = path) {
    reading = true;
    try {
      listing = await get(base + '?path=' + encodeURIComponent(to));
      path = to;
      picked = [];
    } catch (err) {
      fail(err);
      if (!listing) listing = { entries: [], writable: false };
    } finally {
      reading = false;
    }
  }
  const parent = $derived(path.split('/').slice(0, -1).join('/'));
  $effect(() => {
    siteId;
    untrack(() => {
      listing = null;
      load('');
    });
  });

  const rows = $derived((listing?.entries || []).map((e) => ({ ...e, id: e.name })));
  const pickedRows = $derived(rows.filter((r) => picked.includes(r.id)));
  const deletable = $derived(pickedRows.filter((r) => !r.guarded));

  const columns = [
    { key: 'name', label: tr('common.name'), strong: true, custom: true, sort: (r) => (r.dir ? '0' : '1') + r.name.toLowerCase() },
    { key: 'type', label: tr('site_files.kind'), text: (r) => types[r.type] || r.type, filter: tr('site_files.all_kinds') },
    { key: 'size', label: tr('site_files.size'), text: (r) => (r.dir ? '' : fmtSize(r.size)), sort: (r) => r.size },
    { key: 'mtime', label: tr('site_files.changed'), text: (r) => (r.mtime ? fmtDate(r.mtime) : ''), sort: (r) => r.mtime },
    { key: 'perms', label: tr('common.rights') }
  ];

  function open(row) {
    if (row.dir) load(join(row.name));
    else if (editable(row)) edit(row);
    else download(row);
  }

  async function download(row) {
    try {
      const { ticket } = await post(base + '/ticket', { path: join(row.name) });
      const a = document.createElement('a');
      a.href = base + '/download?ticket=' + encodeURIComponent(ticket);
      a.download = row.name;
      document.body.append(a);
      a.click();
      a.remove();
    } catch (err) {
      fail(err);
    }
  }

  async function edit(row) {
    busy = tr('site_files.reading');
    try {
      const f = await get(base + '/text?path=' + encodeURIComponent(join(row.name)));
      editor = { path: f.path, text: f.text, original: f.text, sha256: f.sha256, saving: false };
    } catch (err) {
      fail(err);
    } finally {
      busy = '';
    }
  }

  async function save() {
    editor.saving = true;
    try {
      const f = await put(base + '/text', { path: editor.path, text: editor.text, sha256: editor.sha256 });
      editor = { path: f.path, text: f.text, original: f.text, sha256: f.sha256, saving: false };
      toast(tr('site_files.saved'));
      load();
    } catch (err) {
      editor.saving = false;
      fail(err);
    }
  }

  async function remove(list) {
    const folders = list.filter((r) => r.dir && r.type !== 'link').length;
    const question = {
      title: tr('site_files.delete_title'),
      message: list.length > 1 ? tr('site_files.delete_many_question', { n: list.length, site: site.name }) : folders ? tr('site_files.delete_folder_question', { name: list[0].name, site: site.name }) : tr('site_files.delete_file_question', { name: list[0].name, site: site.name }),
      action: tr('common.delete'),
      danger: true
    };
    if (!(await confirmAction(question))) return;
    busy = tr('site_files.deleting');
    try {
      for (const r of list) await del(base + '?path=' + encodeURIComponent(join(r.name)) + (r.dir && r.type !== 'link' ? '&recursive=1' : ''));
      toast(tr('site_files.deleted'));
    } catch (err) {
      fail(err);
    }
    await load();
  }

  async function upload(e) {
    const files = [...(e.target.files || [])];
    e.target.value = '';
    if (!files.length) return;
    try {
      // The sign-in is confirmed first, so no file is turned away halfway.
      await post(base + '/confirm');
      let done = 0;
      for (const file of files) {
        let overwrite = false;
        const there = rows.find((r) => r.name === file.name);
        if (there) {
          if (there.dir || !(await confirmAction({ title: tr('site_files.replace_title'), message: tr('site_files.replace_question', { name: file.name }), action: tr('site_files.replace'), danger: true }))) continue;
          overwrite = true;
        }
        busy = tr('site_files.uploading', { name: file.name, i: ++done, n: files.length });
        const res = await fetch(base + '/content?path=' + encodeURIComponent(join(file.name)) + (overwrite ? '&overwrite=1' : ''), { method: 'PUT', body: file, credentials: 'same-origin', headers: { 'Content-Type': 'application/octet-stream' } });
        if (!res.ok) {
          const err = (await res.json().catch(() => null))?.error;
          throw new ApiError(res.status, err?.code || 'ERROR', err?.key ? txt('@' + err.key + (err.params ? ' ' + JSON.stringify(err.params) : '')) : err?.message || tr('site_files.upload_failed', { name: file.name }));
        }
      }
      if (done) toast(tr('site_files.uploaded', { n: done }));
    } catch (err) {
      fail(err);
    }
    busy = '';
    await load();
  }

  async function createFolder(e) {
    e.preventDefault();
    try {
      await post(base + '/folder', { path: join(folder.name.trim()) });
      folder = null;
      load();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#snippet selection()}
  <button class="btn" type="button" id="sf-download" disabled={pickedRows.length !== 1 || pickedRows[0].dir} onclick={() => download(pickedRows[0])}>{tr('common.download')}</button>
  <button class="btn danger" type="button" id="sf-delete" disabled={!deletable.length} onclick={() => remove(deletable)}>{noZero(tr('site_files.delete_n', { n: deletable.length }))}</button>
{/snippet}

<div id="site-files">
  <DataTable {rows} {columns} sortKey="name" loading={listing === null} working={reading && listing !== null ? tr('site_files.reading') : false} searchPlaceholder={tr('site_files.search')} empty={tr('site_files.empty')} onrow={open} bind:selected={picked} {selection} selectionId="sf-files-bar" count={[tr('site_files.entry'), tr('site_files.entries')]}>
    {#snippet tools()}
      <nav class="crumbs" id="sf-crumbs" aria-label={tr('site_files.path')}>
        <button class="crumb" type="button" disabled={!path} onclick={() => load('')}>WordPress</button>
        {#each crumbs as c, i (c.path)}
          <span class="muted" aria-hidden="true">/</span>
          <button class="crumb" type="button" disabled={i === crumbs.length - 1} title={c.name} onclick={() => load(c.path)}>{c.name}</button>
        {/each}
      </nav>
      {#if busy}<span class="badge busy" id="sf-busy">{busy}</span>{/if}
      <span class="spacer"></span>
      <button class="btn" type="button" id="sf-folder" disabled={!listing?.writable} onclick={() => (folder = { name: '' })}>{tr('site_files.new_folder')}</button>
      <button class="btn primary" type="button" id="sf-upload" disabled={!listing?.writable || !!busy} onclick={() => fileInput.click()}>{tr('site_files.upload')}</button>
      <input type="file" multiple hidden bind:this={fileInput} onchange={upload} data-pristine />
    {/snippet}
    {#snippet cell(row)}
      <span class="file-name"><FileIcon kind={fileKind(row)} /><span class="cell-clip strong" title={row.name}>{row.name}</span></span>
    {/snippet}
    {#snippet leading(span)}
      {#if path}
        <tr class="clickable up-row" data-row="up" title={tr('site_files.up')} onclick={() => !reading && load(parent)}>
          <td class="sel"></td>
          <td colspan={span - 1}><span class="file-name"><FileIcon kind="up" /><span>..</span></span></td>
        </tr>
      {/if}
    {/snippet}
    {#snippet actions(row)}
      {#if editable(row)}<button class="btn small" type="button" data-edit={row.name} onclick={() => edit(row)}>{tr('common.edit')}</button>{/if}
      {#if !row.dir}<button class="btn small" type="button" data-download={row.name} onclick={() => download(row)}>{tr('common.download')}</button>{/if}
      {#if !row.guarded}<button class="btn small danger" type="button" data-delete={row.name} onclick={() => remove([row])}>{tr('common.delete')}</button>{/if}
    {/snippet}
  </DataTable>
  {#if listing?.truncated}<p class="hint" id="sf-truncated">{tr('site_files.truncated')}</p>{/if}
</div>

{#if editor}
  <Dialog title={editor.path} size="xl" onclose={() => (editor = null)}>
    <textarea class="field mono file-editor" id="sf-editor" spellcheck="false" autocomplete="off" autocapitalize="off" wrap="off" bind:value={editor.text}></textarea>
    {#snippet footer()}
      <span class="muted">{fmtSize(new Blob([editor.text]).size)}</span>
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (editor = null)}>{tr('common.close')}</button>
      <button class="btn primary" type="button" id="sf-save" disabled={editor.saving || editor.text === editor.original} onclick={save}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if folder}
  <Dialog title={tr('site_files.new_folder')} size="s" onclose={() => (folder = null)}>
    <form class="form" id="sf-folder-form" onsubmit={createFolder}>
      <div class="form-row">
        <label for="sf-folder-name">{tr('common.name')}</label>
        <input class="field" id="sf-folder-name" required maxlength="255" autocomplete="off" bind:value={folder.name} />
      </div>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (folder = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="sf-folder-form">{tr('site_files.create')}</button>
    {/snippet}
  </Dialog>
{/if}
