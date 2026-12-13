<script>
  // Menus of a site: classic menus with the locations of the theme, and navigations of block
  // themes. The menus on the left, the entries of the chosen one on the right as a tree.
  import { tr } from '../../lib/i18n.js';
  import { onMount } from 'svelte';
  import { fail, toast, confirmAction } from '../../lib/app.svelte.js';
  import { manage } from '../../lib/actions.js';
  import { flatten, canMove, move, moveTo, canDrop, remove, replace, append, forSite } from '../../lib/menutree.js';
  import DataTable from '../../components/DataTable.svelte';
  import Dialog from '../../components/Dialog.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import Loading from '../../components/Loading.svelte';

  let { site } = $props();

  const canEdit = $derived(site.level >= 3);
  let list = $state(null); // menus, navigations, locations, objects
  let error = $state('');
  let current = $state(null); // the menu as read: kind, id, name, hash, items, locations
  let loadingMenu = $state(false);
  let busy = $state(false);
  // What is being changed: name, entries and the locations of a classic menu.
  let name = $state('');
  let items = $state([]);
  let locs = $state([]);

  const all = $derived(list ? [...list.menus, ...list.navigations] : []);
  const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
  const dirty = $derived(!!current && (name !== current.name || !same(forSite(items), forSite(current.items)) || !same([...locs].sort(), [...(current.locations || [])].sort())));
  const rows = $derived(flatten(items).map((r) => ({ ...r, id: r.path.join('.') })));
  // Entries are dragged onto one another: before, after or below the entry they are dropped on.
  const reorder = $derived(canEdit ? { canDrop: (from, to, place) => canDrop(items, from.path, to.path, place), drop: (from, to, place) => (items = moveTo(items, from.path, to.path, place)) } : null);
  const locationName = (slug) => list?.locations.find((l) => l.slug === slug)?.label || slug;
  const objectOf = (kind, object) => list?.objects.find((o) => o.kind === kind && o.object === object);

  async function loadList(select = null) {
    error = '';
    try {
      list = await manage(site.id, 'menus.list');
      const want = select || (current ? { kind: current.kind, id: current.id } : null) || all[0];
      if (want && all.some((m) => m.kind === want.kind && m.id === want.id)) await openMenu(want, true);
      else if (all[0]) await openMenu(all[0], true);
      else current = null;
    } catch (err) {
      error = err.message;
    }
  }
  onMount(() => loadList());

  async function openMenu(menu, force = false) {
    if (!force && current && current.kind === menu.kind && current.id === menu.id) return;
    if (!force && dirty && !(await confirmAction({ title: tr('settings_panel.discard_changes'), message: tr('site_menus.discard_question', { name: current.name }), action: tr('settings_panel.discard'), danger: true }))) return;
    loadingMenu = true;
    try {
      take(await manage(site.id, 'menus.get', { kind: menu.kind, id: menu.id }));
    } catch (err) {
      fail(err);
    }
    loadingMenu = false;
  }

  function take(menu) {
    current = { ...menu, locations: menu.locations || [] };
    name = menu.name;
    items = menu.items || [];
    locs = [...(menu.locations || [])];
  }

  function reset() {
    take(current);
  }

  async function save() {
    busy = true;
    try {
      const saved = await manage(site.id, 'menus.save', { kind: current.kind, id: current.id, name: name.trim(), items: forSite(items), hash: current.hash });
      if (current.kind === 'classic') {
        // Only the locations that changed; the others stay with the menus they show.
        const changes = {};
        for (const l of list.locations) {
          const had = (current.locations || []).includes(l.slug);
          const has = locs.includes(l.slug);
          if (had !== has) changes[l.slug] = has ? saved.id : 0;
        }
        if (Object.keys(changes).length) await manage(site.id, 'menus.locations', { locations: changes });
      }
      toast(saved.message || tr('common.saved'));
      await loadList({ kind: saved.kind, id: saved.id });
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function removeMenu() {
    const navigation = current.kind === 'navigation';
    const ok = await confirmAction({
      title: tr('site_menus.delete'),
      message: tr(navigation ? 'site_menus.delete_navigation_question' : 'site_menus.delete_question', { name: current.name, site: site.name }),
      action: tr('site_menus.delete'),
      danger: true
    });
    if (!ok) return;
    busy = true;
    try {
      const res = await manage(site.id, 'menus.delete', { kind: current.kind, id: current.id });
      toast(res.message || tr('common.deleted'));
      current = null;
      await loadList();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  // A new menu: a navigation on a block theme, a classic menu otherwise; both can be chosen.
  let creating = $state(null);
  function startCreate() {
    creating = { name: '', kind: list.block_theme ? 'navigation' : 'classic' };
  }
  async function create(e) {
    e.preventDefault();
    if (dirty && !(await confirmAction({ title: tr('settings_panel.discard_changes'), message: tr('site_menus.discard_question', { name: current.name }), action: tr('settings_panel.discard'), danger: true }))) return;
    busy = true;
    try {
      const saved = await manage(site.id, 'menus.save', { kind: creating.kind, id: 0, name: creating.name.trim(), items: [] });
      toast(saved.message || tr('common.saved'));
      creating = null;
      current = null;
      await loadList({ kind: saved.kind, id: saved.id });
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  // One entry in a dialog: a new one, or one of the tree at its place.
  let entry = $state(null); // { path, kind, object, object_id, title, url, blank, picked }
  const KINDS = $derived([...(list?.objects || []).map((o) => ({ value: `${o.kind}:${o.object}`, label: o.one || o.label })), { value: 'custom:', label: tr('site_menus.custom_link') }]);
  let found = $state({}); // id -> result of the last search
  function addEntry() {
    entry = { path: null, kind: 'post_type', object: 'page', object_id: '', title: '', url: '', blank: false, label: '' };
  }
  function editEntry(row) {
    if (row.node.kind === 'block') return;
    const n = row.node;
    entry = { path: row.path, kind: n.kind, object: n.object || '', object_id: n.object_id ? String(n.object_id) : '', title: n.title || '', url: n.url || '', blank: !!n.blank, label: n.label || '' };
  }
  const entryKind = $derived(entry ? `${entry.kind}:${entry.kind === 'custom' ? '' : entry.object}` : '');
  function setKind(value) {
    const [kind, object] = value.split(':');
    entry = { ...entry, kind, object: object || '', object_id: '', url: kind === 'custom' ? entry.url : '' };
  }
  const searchObjects = async (query) => {
    const res = await manage(site.id, 'menus.search', { kind: entry.kind, object: entry.object, query: query || '' });
    found = Object.fromEntries((res.results || []).map((r) => [String(r.id), r]));
    return (res.results || []).map((r) => ({ value: String(r.id), label: r.title, hint: r.url }));
  };
  const entryValid = $derived(!!entry && (entry.kind === 'custom' ? !!entry.title.trim() : !!entry.object_id));
  function keepEntry(e) {
    e.preventDefault();
    const pick = found[entry.object_id];
    const values = {
      kind: entry.kind,
      object: entry.kind === 'custom' ? '' : entry.object,
      object_id: entry.kind === 'custom' ? 0 : Number(entry.object_id),
      title: entry.title.trim(),
      url: entry.kind === 'custom' ? entry.url.trim() : '',
      blank: entry.blank,
      label: entry.title.trim() || pick?.title || entry.label,
      link: entry.kind === 'custom' ? entry.url.trim() : pick?.url || ''
    };
    items = entry.path ? replace(items, entry.path, values) : append(items, { id: 0, key: '', ...values });
    entry = null;
  }

  const kindLabel = (n) => {
    if (n.kind === 'block') return tr('site_menus.block');
    if (n.kind === 'custom') return tr('site_menus.custom_link');
    return objectOf(n.kind, n.object)?.one || n.object;
  };
  const columns = [
    { key: 'label', label: tr('site_menus.entry'), wide: true, sortable: false, custom: true, text: (r) => r.node.label || r.node.title || '' },
    { key: 'kind', label: tr('site_menus.kind'), sortable: false, text: (r) => kindLabel(r.node) },
    { key: 'link', label: tr('site_menus.target'), sortable: false, text: (r) => r.node.link || r.node.block || (r.node.kind === 'custom' ? tr('site_menus.no_link') : '') }
  ];
</script>

{#if error}
  <div class="banner inset"><span>{error}</span><button class="btn small" type="button" onclick={() => loadList()}>{tr('common.retry')}</button></div>
{/if}
{#if list === null && !error}
  <Loading label={tr('common.loading_from_site')} />
{:else if list}
  <div class="settings-layout">
    <nav class="settings-nav" aria-label={tr('site_menus.title')}>
      {#each all as m (m.kind + m.id)}
        <button type="button" data-menu={m.kind + '-' + m.id} class:active={current && current.kind === m.kind && current.id === m.id} onclick={() => openMenu(m)}>
          <span class="name" title={m.name}>{m.name}</span>
          <span class="meta">{m.kind === 'navigation' ? tr('site_menus.navigation_n', { n: m.count }) : tr('site_menus.menu_n', { n: m.count })}{#if m.locations?.length} · {m.locations.map(locationName).join(', ')}{/if}</span>
        </button>
      {/each}
    </nav>
    <div class="settings-main form">
      <div class="settings-head settings-bar">
        <div class="settings-title">
          <h2>{current ? current.name : tr('site_menus.title')}</h2>
          {#if current}<p class="hint">{current.kind === 'navigation' ? tr('site_menus.kind_navigation') : tr('site_menus.kind_classic')}</p>{/if}
        </div>
        {#if canEdit}
          <div class="settings-actions" role="toolbar" aria-label={tr('settings_panel.actions')}>
            <button class="btn" type="button" id="menu-new" disabled={busy} onclick={startCreate}>{tr('site_menus.new')}</button>
            <button class="btn" type="button" id="menu-add" disabled={busy || !current} onclick={addEntry}>{tr('site_menus.add_entry')}</button>
            <button class="btn danger" type="button" id="menu-delete" disabled={busy || !current} onclick={removeMenu}>{tr('site_menus.delete')}</button>
            <button class="btn" type="button" id="menu-reset" disabled={busy || !dirty} onclick={reset}>{tr('settings_panel.reset')}</button>
            <button class="btn primary" type="button" id="menu-save" disabled={busy || !dirty || !name.trim()} onclick={save}>{tr('common.save')}</button>
          </div>
        {/if}
      </div>
      {#if loadingMenu && !current}
        <Loading label={tr('common.loading_from_site')} />
      {:else if !current}
        <div class="empty">{tr('site_menus.none')}</div>
      {:else}
        <div class="form-row">
          <label for="menu-name">{tr('common.name')}</label>
          <input class="field" id="menu-name" maxlength="120" disabled={!canEdit} bind:value={name} />
        </div>
        {#if current.kind === 'classic' && list.locations.length}
          <fieldset class="settings-section">
            <legend>{tr('site_menus.locations')}</legend>
            <div class="choice-grid">
              {#each list.locations as l (l.slug)}
                {@const other = l.menu && l.menu !== current.id ? list.menus.find((m) => m.id === l.menu) : null}
                <label class="check" title={other ? tr('site_menus.location_taken', { name: other.name }) : ''}>
                  <input type="checkbox" data-location={l.slug} disabled={!canEdit} checked={locs.includes(l.slug)} onchange={(e) => (locs = e.currentTarget.checked ? [...locs, l.slug] : locs.filter((x) => x !== l.slug))} />
                  {l.label}{#if other && !locs.includes(l.slug)} <span class="muted">({other.name})</span>{/if}
                </label>
              {/each}
            </div>
          </fieldset>
        {/if}
        <DataTable {rows} {columns} {reorder} search={false} sortKey="" empty={tr('site_menus.no_entries')} onrow={canEdit ? editEntry : null} count={[tr('site_menus.entry'), tr('site_menus.entries')]}>
          {#snippet cell(row, col)}
            <span class="tree-title" style:padding-left="{row.depth * 22}px">{#if row.depth}<span class="tree-mark" aria-hidden="true">└</span>{/if}<span class:muted={row.node.kind === 'block'}>{row.node.label || row.node.title || '–'}</span>{#if row.node.missing} <span class="badge warn">{tr('site_menus.missing')}</span>{/if}{#if row.node.blank} <span class="badge">{tr('site_menus.new_window')}</span>{/if}</span>
          {/snippet}
          {#snippet actions(row)}
            {#if canEdit}
              <button class="btn small" type="button" data-move="up" title={tr('site_menus.move_up')} aria-label={tr('site_menus.move_up')} disabled={!canMove(items, row.path, 'up')} onclick={() => (items = move(items, row.path, 'up'))}>↑</button>
              <button class="btn small" type="button" data-move="down" title={tr('site_menus.move_down')} aria-label={tr('site_menus.move_down')} disabled={!canMove(items, row.path, 'down')} onclick={() => (items = move(items, row.path, 'down'))}>↓</button>
              <button class="btn small" type="button" data-move="out" title={tr('site_menus.move_out')} aria-label={tr('site_menus.move_out')} disabled={!canMove(items, row.path, 'out')} onclick={() => (items = move(items, row.path, 'out'))}>←</button>
              <button class="btn small" type="button" data-move="in" title={tr('site_menus.move_in')} aria-label={tr('site_menus.move_in')} disabled={!canMove(items, row.path, 'in')} onclick={() => (items = move(items, row.path, 'in'))}>→</button>
              <button class="btn small danger" type="button" data-remove title={tr('site_menus.remove_entry')} onclick={() => (items = remove(items, row.path))}>{tr('common.remove')}</button>
            {/if}
          {/snippet}
        </DataTable>
      {/if}
    </div>
  </div>
{/if}

{#if creating}
  <Dialog title={tr('site_menus.new')} size="s" onclose={() => (creating = null)}>
    <form class="form" id="menu-create-form" onsubmit={create}>
      <div class="form-row">
        <label for="menu-create-name">{tr('common.name')}</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input class="field" id="menu-create-name" maxlength="120" required autofocus bind:value={creating.name} />
      </div>
      <div class="form-row">
        <span class="label">{tr('site_menus.kind')}</span>
        <div class="choice-grid">
          <label class="check"><input type="radio" name="menu-kind" value="classic" bind:group={creating.kind} /> {tr('site_menus.kind_classic')}</label>
          <label class="check"><input type="radio" name="menu-kind" value="navigation" bind:group={creating.kind} /> {tr('site_menus.kind_navigation')}</label>
        </div>
      </div>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (creating = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="menu-create-form" disabled={busy || !creating.name.trim()}>{tr('site_menus.create')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if entry}
  <Dialog title={entry.path ? tr('site_menus.edit_entry') : tr('site_menus.add_entry')} size="m" onclose={() => (entry = null)}>
    <form class="form" id="menu-entry-form" onsubmit={keepEntry}>
      <div class="form-row">
        <label for="me-kind">{tr('site_menus.kind')}</label>
        <select class="field" id="me-kind" value={entryKind} onchange={(e) => setKind(e.currentTarget.value)}>
          {#each KINDS as k (k.value)}<option value={k.value}>{k.label}</option>{/each}
        </select>
      </div>
      {#if entry.kind === 'custom'}
        <div class="form-row">
          <label for="me-url">{tr('site_menus.address')}</label>
          <input class="field mono" id="me-url" maxlength="2000" placeholder={tr('site_menus.no_link')} bind:value={entry.url} />
        </div>
      {:else}
        {#key entryKind}
          <div class="form-row">
            <label for="me-object">{objectOf(entry.kind, entry.object)?.one || tr('site_menus.target')}</label>
            <Combobox id="me-object" load={searchObjects} serverSearch bind:value={entry.object_id} known={entry.object_id && entry.label ? [{ value: entry.object_id, label: entry.label }] : []} />
          </div>
        {/key}
      {/if}
      <div class="form-row">
        <label for="me-title">{tr('site_menus.label')}</label>
        <input class="field" id="me-title" maxlength="200" required={entry.kind === 'custom'} placeholder={entry.kind === 'custom' ? '' : found[entry.object_id]?.title || entry.label} bind:value={entry.title} />
      </div>
      <label class="check"><input type="checkbox" id="me-blank" bind:checked={entry.blank} /> {tr('site_menus.open_new_window')}</label>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (entry = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="menu-entry-form" id="me-keep" disabled={!entryValid}>{entry.path ? tr('common.apply') : tr('site_menus.add')}</button>
    {/snippet}
  </Dialog>
{/if}
