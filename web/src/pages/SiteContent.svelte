<script>
  import { tr, locale } from '../lib/i18n.js';
  import { onMount, untrack } from 'svelte';
  import { app, fail, toast, confirmAction, go } from '../lib/app.svelte.js';
  import { manage, backend, preview, canEmbed } from '../lib/actions.js';
  import { fmtSiteTime, CONTENT_STATUS, siteLink, noZero } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import Dialog from '../components/Dialog.svelte';
  import Combobox from '../components/Combobox.svelte';
  import Loading from '../components/Loading.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';

  // Pages and posts of a site, read live from the site.
  let { site } = $props();

  const TYPES = [
    { key: 'page', label: tr('site_content.pages'), one: tr('site_content.page'), create: tr('site_content.new_page') },
    { key: 'post', label: tr('site_content.posts'), one: tr('site_content.post'), create: tr('site_content.new_post') }
  ];
  const STATUS_ITEMS = [
    { value: 'publish', label: tr('common.published') },
    { value: 'draft', label: tr('common.draft') },
    { value: 'pending', label: tr('common.pending') },
    { value: 'private', label: tr('common.private') }
  ];

  let type = $state('page');
  let status = $state('');
  let search = $state('');
  let items = $state([]);
  let total = $state(0);
  let pages = $state(0);
  let page = $state(1);
  let counts = $state({});
  let loading = $state(true);
  let error = $state('');
  let edit = $state(null); // entry in the editor
  let editBusy = $state(false);
  let editTab = $state('content');
  let tree = $state(false); // the list shows the hierarchy of the pages
  let clipped = $state(false); // the site has more pages than a hierarchy is loaded for
  let seq = 0;
  let timer;
  // Entries chosen for an action on several at once.
  let selected = $state(untrack(() => (site.level >= 3 ? [] : null)));
  let bulkBusy = $state(false);

  const canEdit = $derived(site.level >= 3);
  const kind = $derived(TYPES.find((t) => t.key === type));
  const filters = $derived([
    { value: 'publish', label: tr('site_content.published'), hint: `${counts.publish ?? 0}` },
    { value: 'draft', label: tr('site_content.drafts'), hint: `${counts.draft ?? 0}` },
    { value: 'trash', label: tr('site_content.trash'), hint: `${counts.trash ?? 0}` }
  ]);

  async function load(more = false) {
    const mine = ++seq;
    loading = true;
    try {
      // Pages come as a whole, in their order, so the list can show the hierarchy.
      const res = await manage(site.id, 'content.list', { type, status, search: search.trim(), page: more ? page + 1 : 1, per_page: 50, tree: type === 'page' });
      if (mine !== seq) return;
      tree = !!res.tree;
      clipped = !!res.more;
      items = tree ? arrange(res.items) : more ? [...items, ...res.items] : res.items.map((r) => ({ ...r, depth: 0 }));
      page = more ? page + 1 : 1;
      total = res.total;
      pages = res.pages;
      counts = res.counts || {};
      error = '';
    } catch (err) {
      if (mine !== seq) return;
      error = err.message;
      if (!more) items = [];
    }
    if (mine === seq) loading = false;
  }
  // Orders pages as WordPress does: children below their parent, siblings by order and title.
  // An entry whose parent is not part of the list (another status) starts at the top level.
  function arrange(list) {
    const ids = new Set(list.map((r) => r.id));
    const children = new Map();
    for (const r of list) {
      const parent = r.parent && ids.has(r.parent) && r.parent !== r.id ? r.parent : 0;
      if (!children.has(parent)) children.set(parent, []);
      children.get(parent).push(r);
    }
    const out = [];
    const seen = new Set();
    const walk = (parent, depth) => {
      const rows = (children.get(parent) || []).slice().sort((a, b) => (a.order || 0) - (b.order || 0) || (a.title || '').localeCompare(b.title || '', locale));
      for (const r of rows) {
        if (seen.has(r.id)) continue;
        seen.add(r.id);
        out.push({ ...r, depth });
        walk(r.id, depth + 1);
      }
    };
    walk(0, 0);
    // Whatever a loop in the data kept out is still listed.
    for (const r of list) if (!seen.has(r.id)) out.push({ ...r, depth: 0 });
    return out;
  }

  onMount(() => {
    load().then(() => {
      // Opened from elsewhere, for example from the usage of a media file.
      const wanted = Number(app.route.query.open);
      if (wanted) {
        open({ id: wanted, title: '' });
        go(`sites/${site.id}/content`);
      }
    });
    // After a visit to the backend the list may be out of date.
    const again = () => load();
    window.addEventListener('lh-frame-closed', again);
    return () => window.removeEventListener('lh-frame-closed', again);
  });

  const pick = (fn) => {
    fn();
    if (selected) selected = [];
    load();
  };
  function onsearch() {
    clearTimeout(timer);
    timer = setTimeout(() => load(), 350);
  }

  // In a hierarchy the order is the structure; sorting by a column would tear it apart.
  const columns = $derived([
    { key: 'title', label: tr('common.title'), strong: true, wide: true, custom: true, sortable: !tree, text: (r) => r.title || tr('site_content.untitled') },
    { key: 'status', label: tr('common.status'), custom: true, sortable: !tree, text: (r) => CONTENT_STATUS[r.status]?.text || r.status },
    { key: 'author', label: tr('common.author'), sortable: !tree },
    { key: 'modified', label: tr('common.changed'), sortable: !tree, text: (r) => fmtSiteTime(r.modified), sort: (r) => r.modified }
  ]);

  // The dialog opens at once and shows that the entry is being fetched from the site.
  async function open(row) {
    const mine = { id: row.id, type: row.type || type, title: row.title || '', loading: true };
    edit = mine;
    editTab = 'content';
    try {
      const res = await manage(site.id, 'content.get', { id: row.id });
      if (edit !== mine && edit?.id !== row.id) return;
      edit = { ...res.item, media: res.item.media || [], base: res.item.modified_gmt };
    } catch (err) {
      if (edit?.id === row.id) edit = null;
      fail(err);
      load();
    }
  }

  function create() {
    editTab = 'content';
    edit = { id: 0, type, title: '', content: '', excerpt: '', slug: '', status: 'draft', link: '', blocks: false, base: '', media: [] };
  }

  async function save(e) {
    e.preventDefault();
    editBusy = true;
    try {
      const args = { id: edit.id, type: edit.type, title: edit.title, content: edit.content, status: edit.status, base_modified: edit.base };
      if (edit.id) args.slug = edit.slug;
      if (edit.type === 'post') args.excerpt = edit.excerpt;
      const res = await manage(site.id, 'content.save', args);
      toast(res.message || tr('common.saved'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    editBusy = false;
  }

  async function act(command, row, ask) {
    if (ask && !(await confirmAction(ask))) return;
    try {
      const res = await manage(site.id, command, { id: row.id });
      toast(res.message || tr('common.resolved_done'));
      if (edit?.id === row.id) edit = null;
      load();
    } catch (err) {
      fail(err);
    }
  }
  const chosen = $derived(selected ? items.filter((r) => selected.includes(r.id)) : []);
  const inTrash = $derived(chosen.filter((r) => r.status === 'trash'));
  const outside = $derived(chosen.filter((r) => r.status !== 'trash'));
  const name = (n) => (n === 1 ? kind.one : kind.label);

  // Runs one command per entry, one after the other, and says what did not work.
  async function bulk(command, rows, args = {}, ask = null) {
    if (!rows.length || (ask && !(await confirmAction(ask)))) return;
    bulkBusy = true;
    const failed = [];
    for (const row of rows) {
      try {
        await manage(site.id, command, { id: row.id, ...args });
      } catch (err) {
        failed.push(`${row.title || tr('site_content.untitled')}: ${err.message}`);
        if (err.code === 'STEPUP_CANCELLED' || err.code === 'UNAUTHENTICATED') break;
      }
    }
    bulkBusy = false;
    const done = rows.length - failed.length;
    if (failed.length) toast(tr('site_content.done_of_rows', { done, rows: rows.length, join: failed.slice(0, 3).join(' · '), v: failed.length > 3 ? ' …' : '' }), 'error');
    else toast(tr('site_content.done_kind', { done, name: name(done) }));
    if (selected) selected = [];
    load();
  }
  const bulkTrash = () => bulk('content.trash', outside);
  const bulkRestore = () => bulk('content.restore', inTrash);
  const bulkDelete = () =>
    bulk('content.delete', inTrash, {}, { title: tr('site_content.delete_permanently'), message: tr('site_content.delete_permanently_n_question', { inTrash: inTrash.length, name: name(inTrash.length), name2: site.name }), action: tr('common.delete'), danger: true });
  const bulkSetStatus = (to) => bulk('content.save', outside.filter((r) => r.status !== to), { status: to });

  const trash = (row) => act('content.trash', row);
  const restore = (row) => act('content.restore', row);
  const remove = (row) => act('content.delete', row, { title: tr('site_content.delete_permanently'), message: tr('site_content.delete_permanently_question', { v: row.title || tr('site_content.untitled'), name: site.name }), action: tr('common.delete'), danger: true });
</script>

{#if error}
  <div class="banner inset"><span>{error}</span><button class="btn small" type="button" onclick={() => load()}>{tr('common.retry')}</button></div>
{/if}
<!-- The trash offers restoring and deleting; every other view the status and the way into the trash. -->
{#snippet selectionTools()}
  {#if status === 'trash'}
    <button class="btn" type="button" disabled={bulkBusy || !inTrash.length} onclick={bulkRestore}>{noZero(tr('site_content.restore_n', { inTrash: inTrash.length }))}</button>
    <button class="btn danger" type="button" disabled={bulkBusy || !inTrash.length} onclick={bulkDelete}>{noZero(tr('site_content.delete_permanently_n', { inTrash: inTrash.length }))}</button>
  {:else}
    <button class="btn danger" type="button" disabled={bulkBusy || !outside.length} onclick={bulkTrash}>{noZero(tr('site_content.move_to_trash_n', { outside: outside.length }))}</button>
    <span data-menu-heading>{tr('site_content.set_status')}</span>
    {#each STATUS_ITEMS as s (s.value)}
      <button class="btn" type="button" data-status={s.value} disabled={bulkBusy || !outside.some((r) => r.status !== s.value)} onclick={() => bulkSetStatus(s.value)}>{s.label}</button>
    {/each}
  {/if}
{/snippet}
<DataTable rows={items} {columns} search={false} sortKey="" empty={tr('site_content.no_items_of_kind', { label: kind.label })} loading={loading && tr('common.loading_from_site')} onrow={open} bind:selected selectable={() => canEdit} selection={canEdit ? selectionTools : null} selectionId="ct-bulk" selectionNote={chosen.length && items.length < total ? ' ' + tr('site_content.loaded_of_total', { items: items.length, total }) : ''}>
  {#snippet tools()}
    <div class="chips segmented" role="tablist" aria-label={tr('site_content.content_type')}>
      {#each TYPES as t (t.key)}
        <button class="chip" class:active={type === t.key} type="button" onclick={() => pick(() => { type = t.key; status = ''; })}>{t.label}</button>
      {/each}
    </div>
    <span class="tool-sep"></span>
    <div class="filter-field" data-filter="status"><FilterSelect items={filters} multiple={false} value={status} onchange={(v) => pick(() => (status = v || ''))} all={tr('site_content.all_states')} /></div>
    <span class="spacer"></span>
    <input class="field search" type="search" placeholder={tr('site_content.search_kind', { label: kind.label })} aria-label={tr('site_content.search_kind', { label: kind.label })} bind:value={search} oninput={onsearch} />
    {#if canEdit}<button class="btn primary" type="button" onclick={create}>{kind.create}</button>{/if}
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'title'}
      <span class="tree-title" style:padding-left="{(row.depth || 0) * 22}px">{#if row.depth}<span class="tree-mark" aria-hidden="true">└</span>{/if}<span>{row.title || tr('site_content.untitled')}</span></span>
    {:else}
      <span class="badge {CONTENT_STATUS[row.status]?.cls || ''}">{CONTENT_STATUS[row.status]?.text || row.status}</span>
    {/if}
  {/snippet}
  {#snippet actions(row)}
    {#if row.status === 'trash'}
      {#if canEdit}
        <button class="btn small" type="button" onclick={() => restore(row)}>{tr('site_content.restore')}</button>
        <button class="btn small danger" type="button" onclick={() => remove(row)}>{tr('site_content.delete_permanently')}</button>
      {/if}
    {:else}
      {#if canEmbed(site)}
        <button class="btn small" type="button" data-editor={row.id} onclick={() => backend(site, `post.php?post=${row.id}&action=edit`, tr('site_content.editor'))}>{tr('site_content.editor')}</button>
        <button class="btn small" type="button" onclick={() => preview(site, row.id)}>{tr('common.preview')}</button>
      {:else if siteLink(row.link, site.url)}
        <a class="btn small" href={siteLink(row.link, site.url)} target="_blank" rel="noopener noreferrer">{tr('common.view')}</a>
      {/if}
      {#if canEdit}<button class="btn small" type="button" onclick={() => trash(row)}>{tr('common.trash')}</button>{/if}
    {/if}
  {/snippet}
</DataTable>

{#if items.length}
  <div class="list-foot">
    <span class="muted">{#if loading}<Loading inline label={tr('common.loading_from_site')} />{:else}{tr('common.items_of_total', { items: items.length, total, v: clipped ? " " + tr('site_content.tree_first_1000') : '' })}{/if}</span>
    {#if !tree && page < pages}<button class="btn small" type="button" disabled={loading} onclick={() => load(true)}>{tr('common.load_more')}</button>{/if}
  </div>
{/if}

{#if edit}
  {@const one = TYPES.find((t) => t.key === edit.type)?.one || 'Inhalt'}
  <Dialog title={edit.loading ? edit.title || one : edit.id ? tr('site_content.edit_kind', { one }) : tr('site_content.create_kind', { one })} size="xl" onclose={() => (edit = null)}>
    {#snippet tabs()}
      {#if !edit.loading && edit.id}
        <div class="tabs" role="tablist">
          <button class="tab" class:active={editTab === 'content'} role="tab" aria-selected={editTab === 'content'} type="button" onclick={() => (editTab = 'content')}>{tr('site_content.content')}</button>
          <button class="tab" class:active={editTab === 'media'} role="tab" aria-selected={editTab === 'media'} type="button" onclick={() => (editTab = 'media')}>{tr('site_content.media_n', { media: edit.media.length })}</button>
        </div>
      {/if}
    {/snippet}
    {#if edit.loading}
      <Loading label={tr('common.loading_from_site')} />
    {:else if editTab === 'media'}
      {#if edit.media.length}
        <div class="media-grid">
          {#each edit.media as m (m.id)}
            <button class="media-tile" type="button" title={m.filename} onclick={() => go(`sites/${site.id}/media?open=${m.id}`)}>
              <span class="media-thumb">
                {#if m.thumb}<img src={m.thumb} alt="" loading="lazy" />{:else}<span class="media-kind">{(m.mime || '').split('/').pop().toUpperCase().slice(0, 5) || tr('common.file_upper')}</span>{/if}
              </span>
              <span class="media-name">{m.title || m.filename}</span>
              <span class="media-role">{m.role === 'featured' ? tr('site_content.featured_image') : tr('site_content.in_content')}</span>
            </button>
          {/each}
        </div>
      {:else}
        <div class="empty">{tr('site_content.no_media_used')}</div>
      {/if}
    {:else}
      <form class="form" id="content-form" onsubmit={save}>
        <div class="form-grid">
          <div class="form-row">
            <label for="ct-title">{tr('common.title')}</label>
            <input class="field" id="ct-title" required disabled={!canEdit} bind:value={edit.title} />
          </div>
          <div class="form-row">
            <label for="ct-status">{tr('common.status')}</label>
            {#if edit.status === 'trash' || edit.status === 'future'}
              <input class="field" id="ct-status" disabled value={CONTENT_STATUS[edit.status].text} />
            {:else}
              <Combobox id="ct-status" items={STATUS_ITEMS} disabled={!canEdit} bind:value={edit.status} />
            {/if}
          </div>
        </div>
        {#if edit.id}
          <div class="form-row">
            <label for="ct-slug">{tr('site_content.slug_address')}</label>
            <input class="field mono" id="ct-slug" disabled={!canEdit} bind:value={edit.slug} />
          </div>
        {/if}
        <div class="form-row">
          <label for="ct-content">{tr('site_content.content')}</label>
          <textarea class="field mono content-area" id="ct-content" rows="16" spellcheck="false" disabled={!canEdit} bind:value={edit.content}></textarea>
          {#if edit.blocks}<span class="hint">{tr('site_content.block_content_hint')}</span>{/if}
        </div>
        {#if edit.type === 'post'}
          <div class="form-row">
            <label for="ct-excerpt">{tr('site_content.excerpt')}</label>
            <textarea class="field" id="ct-excerpt" rows="3" disabled={!canEdit} bind:value={edit.excerpt}></textarea>
          </div>
        {/if}
        {#if edit.id}<p class="hint">{tr('site_content.last_changed', { fmtSiteTime: fmtSiteTime(edit.modified), v: edit.author ? ` · ${edit.author}` : '' })}</p>{/if}
      </form>
    {/if}
    {#snippet footer()}
      {#if !edit.loading}
        {#if edit.id && site.can_login}
          <button class="btn" type="button" onclick={() => backend(site, `post.php?post=${edit.id}&action=edit`, tr('site_content.editor'))}>{canEmbed(site) ? tr('site_content.open_in_editor') : tr('site_content.edit_in_backend')}</button>
        {/if}
        {#if edit.id && edit.status !== 'trash'}
          {#if canEmbed(site)}
            <button class="btn" type="button" onclick={() => preview(site, edit.id)}>{tr('common.preview')}</button>
          {:else if siteLink(edit.link, site.url)}
            <a class="btn" href={siteLink(edit.link, site.url)} target="_blank" rel="noopener noreferrer">{tr('common.view')}</a>
          {/if}
        {/if}
      {/if}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (edit = null)}>{canEdit && !edit.loading ? tr('common.cancel') : tr('common.close')}</button>
      {#if canEdit && !edit.loading && edit.status !== 'trash' && editTab === 'content'}
        <button class="btn primary" type="submit" form="content-form" disabled={editBusy}>{edit.id ? tr('common.save') : tr('common.create')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}
