<script>
  import { tr } from '../lib/i18n.js';
  // A list of rows with fixed columns (settings interface 2.2, type "rows"). The order may matter
  // ("the first matching row applies"); with sortable the rows can be moved.
  import Combobox from './Combobox.svelte';

  // known: entries for values of columns loaded on demand, by column key.
  // readonly shows the rows as a plain table: no editing, adding, moving or removing.
  let { id, field, value = [], known = {}, loadOptions = null, onchange = null, onseen = null, readonly = false } = $props();

  const rows = $derived(Array.isArray(value) ? value : []);
  const blank = () => Object.fromEntries(field.columns.map((c) => [c.key, c.type === 'bool' ? false : '']));
  const full = $derived(rows.length >= (field.max_rows || 200));

  const entryOf = (column, v) => (known[column.key] || []).find((x) => x.value === v) || (column.options || []).find((x) => x.value === v);
  // A cell shows while another cell of its row has a value, or the choice in it carries a tag.
  function shown(column, row) {
    const rule = column.show_if;
    if (!rule) return true;
    const other = row[rule.column];
    if (rule.tags) {
      const c = field.columns.find((x) => x.key === rule.column);
      const tag = c ? entryOf(c, other)?.tag : undefined;
      return tag !== undefined && rule.tags.includes(tag);
    }
    return (rule.values || []).includes(typeof other === 'boolean' ? (other ? '1' : '0') : String(other ?? ''));
  }
  // Hidden cells are saved empty.
  const settle = (row) => Object.fromEntries(field.columns.map((c) => [c.key, shown(c, row) ? row[c.key] : c.type === 'bool' ? false : '']));

  const update = (next) => onchange?.(next.map(settle));
  const setCell = (i, key, v) => update(rows.map((r, j) => (j === i ? { ...r, [key]: v } : r)));
  const add = () => update([...rows, blank()]);
  const remove = (i) => update(rows.filter((_, j) => j !== i));
  function move(i, by) {
    const next = [...rows];
    const [row] = next.splice(i, 1);
    next.splice(i + by, 0, row);
    update(next);
  }
  const inputType = { email: 'email', url: 'url' };
  const load = (column) => (column.options_load === 'lazy' && loadOptions ? (q) => loadOptions(column, q) : null);
</script>

<div class="rows-field" {id}>
  <table class="rows-table">
    <thead>
      <tr>
        {#each field.columns as c (c.key)}<th>{c.label}{c.required ? ' *' : ''}</th>{/each}
        {#if !readonly}<th class="rows-actions"><span class="sr-only">{tr('rows_field.actions')}</span></th>{/if}
      </tr>
    </thead>
    <tbody>
      {#each rows as row, i (i)}
        <tr>
          {#each field.columns as c (c.key)}
            {@const cid = `${id}-${i}-${c.key}`}
            <td data-label={c.label}>
              {#if !shown(c, row)}
                <span class="muted">–</span>
              {:else if readonly}
                {@const v = row[c.key]}
                {#if c.type === 'bool'}{v ? tr('common.yes') : tr('common.no')}{:else if c.type === 'select'}{entryOf(c, v)?.label ?? (v === '' || v == null ? '–' : String(v))}{:else}{v === '' || v == null ? '–' : String(v)}{/if}
              {:else if c.type === 'bool'}
                <label class="check"><input type="checkbox" id={cid} checked={!!row[c.key]} onchange={(e) => setCell(i, c.key, e.currentTarget.checked)} /> <span class="rows-bool-label">{c.label}</span></label>
              {:else if c.type === 'select'}
                <Combobox
                  id={cid}
                  items={c.options || []}
                  load={load(c)}
                  serverSearch={c.search === 'server'}
                  known={known[c.key] || []}
                  value={row[c.key] ?? ''}
                  placeholder={c.placeholder || tr('common.choose')}
                  onchange={(v, item) => {
                    if (item) onseen?.(c, item);
                    setCell(i, c.key, v);
                  }}
                />
              {:else if c.type === 'number'}
                <input class="field" id={cid} type="number" step={c.step ?? 'any'} min={c.min} max={c.max} value={row[c.key] ?? ''} oninput={(e) => setCell(i, c.key, e.currentTarget.value === '' ? '' : Number(e.currentTarget.value))} />
              {:else}
                <input class="field" id={cid} type={inputType[c.type] || 'text'} maxlength={c.maxlength} placeholder={c.placeholder || ''} value={row[c.key] ?? ''} oninput={(e) => setCell(i, c.key, e.currentTarget.value)} />
              {/if}
            </td>
          {/each}
          {#if !readonly}
          <td class="rows-actions">
            {#if field.sortable}
              <button class="btn small" type="button" title={tr('common.move_up')} aria-label={tr('common.move_up')} disabled={i === 0} onclick={() => move(i, -1)}>↑</button>
              <button class="btn small" type="button" title={tr('common.move_down')} aria-label={tr('common.move_down')} disabled={i === rows.length - 1} onclick={() => move(i, 1)}>↓</button>
            {/if}
            <button class="btn small danger" type="button" onclick={() => remove(i)}>{tr('common.remove')}</button>
          </td>
          {/if}
        </tr>
      {:else}
        <tr><td class="muted rows-empty" colspan={field.columns.length + (readonly ? 0 : 1)}>{tr('common.no_entries')}</td></tr>
      {/each}
    </tbody>
  </table>
  {#if !readonly}<button class="btn small rows-add" type="button" disabled={full} onclick={add}>+ {field.add_label || tr('common.row')}</button>{/if}
</div>
