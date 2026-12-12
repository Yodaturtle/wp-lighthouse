<script module>
  import { tr, locale } from '../lib/i18n.js';
  // Search, sort and filters of a table with a name stay while the window is open, so a
  // list looks the same when one comes back to it.
  const remembered = new Map();
</script>

<script>
  import { untrack } from 'svelte';
  import Loading from './Loading.svelte';
  import FilterSelect from './FilterSelect.svelte';
  import ActionMenu from './ActionMenu.svelte';
  import { contextMenu } from '../lib/menu.svelte.js';

  // Sortable, searchable table. Rows are clickable as a whole; the action column is excluded.
  // A column with `filter` gets a choice of its values above the table. filter is the text for
  // "all" (all values) or { all, values: (row) => value or list of values, none, desc, label }.
  let {
    rows = [],
    columns = [],
    rowKey = (r) => r.id,
    onrow = null,
    // Rows that can be dragged onto one another: { canDrop(from, to, place), drop(from, to, place) }
    // with the rows and place 'before', 'after' or (with nest) 'inside'.
    reorder = null,
    search = true,
    searchPlaceholder = tr('data_table.search'),
    selected = $bindable(null),
    selectable = () => true,
    empty = tr('common.no_entries'),
    // Rows that open below themselves: the snippet renders what a row holds, expanded the keys of the open rows.
    detail = null,
    expanded = $bindable([]),
    // The empty list is good news: it gets a green tick.
    emptyOk = false,
    // While the rows are being fetched: true, or the text to show next to the indicator.
    loading = false,
    // While rows that are already shown are being replaced: a grey layer with an hourglass lies over the table.
    working = false,
    // Rows above the sorted rows that neither sort, search nor selection touches: a snippet that gets the number of columns.
    leading = null,
    sortKey = '',
    sortDir = 1,
    cell = null,
    actions = null,
    tools = null,
    // Names the rows for the count at the end of the tools row: ['Plugin', 'Plugins'].
    count = null,
    // With count: the number of rows before the page's own filters, for "12 of 75".
    total = null,
    // Name under which search, sort and filters are remembered.
    persist = '',
    // A search text the table starts with.
    find = '',
    // Entries of the context menu of a row, besides what the row shows anyway: (row) => items.
    menu = null,
    // The actions of the list, as buttons: for the chosen rows and, under a heading of their own,
    // for the whole list. They stand above the table as the entries of one "Actions" button and
    // stay greyed out until they can be used; the count and "clear selection" come with it.
    selection = null,
    selectionId = undefined,
    // Text after the count, e.g. that only a part of the list is loaded.
    selectionNote = ''
  } = $props();

  const kept = untrack(() => (persist ? remembered.get(persist) : null));
  let query = $state(untrack(() => find) || kept?.query || '');
  let sort = $state(kept?.sort || untrack(() => ({ key: sortKey, dir: sortDir })));
  // Column key -> chosen values; nothing chosen shows all. A single value from before is kept as a list.
  let chosen = $state(Object.fromEntries(Object.entries(kept?.chosen || {}).map(([k, v]) => [k, Array.isArray(v) ? v : v ? [v] : []])));

  $effect(() => {
    if (persist) remembered.set(persist, { query, sort: { ...sort }, chosen: Object.fromEntries(Object.entries(chosen).map(([k, v]) => [k, [...v]])) });
  });

  const textOf = (row, col) => {
    const v = col.text ? col.text(row) : row[col.key];
    return v === null || v === undefined ? '' : String(v);
  };

  const specOf = (col) => (typeof col.filter === 'string' ? { all: col.filter } : col.filter);
  const valuesOf = (row, col) => {
    const spec = specOf(col);
    const v = spec.values ? spec.values(row) : textOf(row, col);
    return (Array.isArray(v) ? v : [v]).map((x) => (x === null || x === undefined ? '' : String(x)));
  };
  // Every filter offers the values that occur, the empty one last under its own name.
  const filterCols = $derived(
    columns.filter((c) => c.filter).map((col) => {
      const spec = specOf(col);
      const seen = new Set();
      for (const r of rows) for (const v of valuesOf(r, col)) seen.add(v);
      const values = [...seen].filter((v) => v !== '').sort((a, b) => a.localeCompare(b, locale, { numeric: true, sensitivity: 'base' }) * (spec.desc ? -1 : 1));
      const items = values.map((v) => ({ value: v, label: spec.label ? spec.label(v) : v }));
      if (seen.has('')) items.push({ value: '\u0000', label: spec.none || tr('common.not_specified') });
      return { col, items, all: spec.all };
    })
  );
  const activeFilters = $derived(filterCols.filter((f) => chosen[f.col.key]?.length));

  const filtered = $derived.by(() => {
    const q = query.trim().toLowerCase();
    let list = rows;
    for (const { col } of activeFilters) {
      const want = chosen[col.key].map((v) => (v === '\u0000' ? '' : v));
      list = list.filter((r) => valuesOf(r, col).some((v) => want.includes(v)));
    }
    if (q) list = list.filter((r) => columns.some((c) => textOf(r, c).toLowerCase().includes(q)));
    const col = columns.find((c) => c.key === sort.key);
    if (!col) return list;
    const val = (r) => (col.sort ? col.sort(r) : textOf(r, col));
    return [...list].sort((a, b) => {
      const x = val(a);
      const y = val(b);
      const cmp = typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), locale, { numeric: true, sensitivity: 'base' });
      return cmp * sort.dir;
    });
  });

  function toggleSort(col) {
    if (col.sortable === false) return;
    sort = sort.key === col.key ? { key: col.key, dir: -sort.dir } : { key: col.key, dir: 1 };
  }

  const selectableRows = $derived(filtered.filter((r) => selectable(r)));
  const allSelected = $derived(selected !== null && selectableRows.length > 0 && selectableRows.every((r) => selected.includes(rowKey(r))));

  function toggleAll() {
    selected = allSelected ? [] : selectableRows.map(rowKey);
    anchor = null;
  }

  // The row a range starts from: a click with Shift sets every selectable row between it and
  // the clicked one to the new state of the clicked row.
  let anchor = null;

  function pick(row, range) {
    const k = rowKey(row);
    const on = !selected.includes(k);
    const from = range && anchor !== null ? filtered.findIndex((r) => rowKey(r) === anchor) : -1;
    const to = filtered.indexOf(row);
    const keys = from < 0 ? [k] : filtered.slice(Math.min(from, to), Math.max(from, to) + 1).filter((r) => selectable(r)).map(rowKey);
    selected = on ? [...selected, ...keys.filter((x) => !selected.includes(x))] : selected.filter((x) => !keys.includes(x));
    anchor = k;
  }

  // Dragging a row onto another: its upper quarter puts it before, its lower quarter after,
  // the middle (where nesting is possible) inside.
  let dragged = $state(null);
  let dropAt = $state(null); // { key, place }
  const isOpen = (row) => expanded.includes(rowKey(row));
  function toggleOpen(row) {
    const k = rowKey(row);
    expanded = expanded.includes(k) ? expanded.filter((x) => x !== k) : [...expanded, k];
  }
  const span = $derived((selected !== null ? 1 : 0) + (detail ? 1 : 0) + columns.length + (actions ? 1 : 0));
  function dropsAt(row, place) {
    return !!dropAt && dropAt.key === rowKey(row) && dropAt.place === place;
  }
  function placeOf(e, row) {
    const box = e.currentTarget.getBoundingClientRect();
    const y = (e.clientY - box.top) / box.height;
    const options = y < 0.3 ? ['before', 'inside', 'after'] : y > 0.7 ? ['after', 'inside', 'before'] : ['inside', y < 0.5 ? 'before' : 'after'];
    return options.find((place) => reorder.canDrop(dragged, row, place)) || null;
  }
  function dragOver(e, row) {
    if (!reorder || !dragged || dragged === row) return;
    const place = placeOf(e, row);
    if (!place) {
      dropAt = null;
      return;
    }
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    dropAt = { key: rowKey(row), place };
  }
  function dropOn(e, row) {
    e.preventDefault();
    const place = dropAt && dropAt.key === rowKey(row) ? dropAt.place : null;
    if (place && dragged) reorder.drop(dragged, row, place);
    dragged = null;
    dropAt = null;
  }

  // Without an action of its own, a click anywhere in a selectable row ticks it.
  const pickRow = (row) => selected !== null && !onrow && selectable(row);
  function rowClick(e, row) {
    if (onrow) onrow(row);
    else if (detail) toggleOpen(row);
    else if (pickRow(row)) pick(row, e.shiftKey);
  }
</script>

{#if search || tools || count || filterCols.length}
  <div class="table-tools">
    {#if search}
      <input class="field search" type="search" placeholder={searchPlaceholder} aria-label={searchPlaceholder} bind:value={query} />
    {/if}
    {#each filterCols as f (f.col.key)}
      <div class="filter-field" data-filter={f.col.key}><FilterSelect items={f.items} all={f.all} value={chosen[f.col.key] || []} onchange={(v) => (chosen = { ...chosen, [f.col.key]: v })} /></div>
    {/each}
    {#if activeFilters.length > 1}
      <button class="btn small" type="button" onclick={() => (chosen = {})}>{tr('data_table.reset_filters')}</button>
    {/if}
    {#if tools}{@render tools()}{/if}
    {#if count}
      {@const all = total ?? rows.length}
      <span class="table-count" data-count={filtered.length}>{filtered.length === all ? `${all} ${all === 1 ? count[0] : count[1]}` : tr('data_table.n_of_total', { shown: filtered.length, total: all, noun: all === 1 ? count[0] : count[1] })}</span>
    {/if}
  </div>
{/if}
{#if selection && selected !== null}
  <div class="select-bar" role="toolbar" aria-label={tr('common.selection')} id={selectionId}>
    <ActionMenu>{@render selection()}</ActionMenu>
    <span class="count" class:none={!selected.length}>{tr('common.n_selected', { picked: selected.length })}{selectionNote}</span>
    <button class="btn quiet" type="button" data-clear-selection disabled={!selected.length} onclick={() => (selected = [])}>{tr('common.clear_selection')}</button>
  </div>
{/if}
<div class="table-wrap" class:working={!!working} aria-busy={working ? 'true' : undefined}>
  <table class="data">
    <thead>
      <tr>
        {#if selected !== null}
          <th class="sel"><input type="checkbox" aria-label={tr('data_table.select_all')} checked={allSelected} onchange={toggleAll} /></th>
        {/if}
        {#if detail}<th class="expander"></th>{/if}
        {#each columns as col (col.key)}
          <th class:num={col.num} class:sortable={col.sortable !== false} onclick={() => toggleSort(col)} aria-sort={sort.key === col.key ? (sort.dir > 0 ? 'ascending' : 'descending') : 'none'}>
            {col.label}<span class="arrow">{sort.key === col.key ? (sort.dir > 0 ? '▲' : '▼') : ''}</span>
          </th>
        {/each}
        {#if actions}<th></th>{/if}
      </tr>
    </thead>
    <tbody>
      {#if leading}{@render leading(span)}{/if}
      {#each filtered as row (rowKey(row))}
        <tr
          class:clickable={!!onrow || !!detail || pickRow(row)}
          class:open={!!detail && isOpen(row)}
          aria-expanded={detail ? isOpen(row) : undefined}
          class:draggable={!!reorder}
          class:dragging={dragged === row}
          class:drop-before={dropsAt(row, 'before')}
          class:drop-after={dropsAt(row, 'after')}
          class:drop-inside={dropsAt(row, 'inside')}
          data-row={onrow ? 'open' : pickRow(row) ? 'pick' : undefined}
          draggable={reorder ? 'true' : undefined}
          ondragstart={reorder ? (e) => { dragged = row; e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', String(rowKey(row))); } : undefined}
          ondragend={reorder ? () => { dragged = null; dropAt = null; } : undefined}
          ondragover={reorder ? (e) => dragOver(e, row) : undefined}
          ondrop={reorder ? (e) => dropOn(e, row) : undefined}
          use:contextMenu={menu ? () => menu(row) : null}
          onclick={(e) => rowClick(e, row)}
          onmousedown={(e) => e.shiftKey && selected !== null && e.preventDefault()}
        >
          {#if selected !== null}
            <td class="sel" onclick={(e) => e.stopPropagation()}>
              {#if selectable(row)}
                <input type="checkbox" aria-label={tr('common.choose')} checked={selected.includes(rowKey(row))} onclick={(e) => pick(row, e.shiftKey)} />
              {/if}
            </td>
          {/if}
          {#if detail}
            <td class="expander"><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M6 4l4 4-4 4" /></svg></td>
          {/if}
          {#each columns as col (col.key)}
            <td class:num={col.num} class:lead={col.strong} data-label={col.label || undefined}>
              {#if cell && col.custom}
                {@render cell(row, col)}
              {:else}
                <span class="cell-clip" class:wide={col.wide} class:strong={col.strong} style:max-width={col.clip} title={textOf(row, col)}>{textOf(row, col) || '–'}</span>
              {/if}
            </td>
          {/each}
          {#if actions}
            <td class="actions" onclick={(e) => e.stopPropagation()}>{@render actions(row)}</td>
          {/if}
        </tr>
        {#if detail && isOpen(row)}
          <tr class="detail-row"><td colspan={span}>{@render detail(row)}</td></tr>
        {/if}
      {/each}
    </tbody>
  </table>
  {#if filtered.length === 0}
    {#if loading && rows.length === 0}
      <Loading label={loading === true ? tr('common.loading_short') : loading} />
    {:else}
      {#if emptyOk && rows.length === 0}
        <div class="empty all-clear"><svg viewBox="0 0 20 20" aria-hidden="true"><path d="M4.5 10.5l3.5 3.5 7.5-8" /></svg>{empty}</div>
      {:else}
        <div class="empty">{rows.length === 0 ? empty : tr('common.no_matches')}</div>
      {/if}
    {/if}
  {/if}
  {#if working}
    <div class="table-working" role="status" aria-label={working === true ? tr('common.loading_short') : working}>
      <svg class="hourglass" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 2.5h12M6 21.5h12M7.5 2.5c0 5 4.5 6 4.5 9.5S7.5 16.5 7.5 21.5M16.5 2.5c0 5-4.5 6-4.5 9.5s4.5 4.5 4.5 9.5" /><path class="sand" d="M9.5 19.5h5L12 16z" /></svg>
    </div>
  {/if}
</div>
