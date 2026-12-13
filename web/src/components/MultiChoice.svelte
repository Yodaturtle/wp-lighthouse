<script>
  import { tr } from '../lib/i18n.js';
  // Several choices out of a long list: the chosen ones as entries to remove, a search field to add more.
  import Combobox from './Combobox.svelte';

  let { id, value = [], items = [], load = null, serverSearch = false, known = [], placeholder = tr('common.add_more'), allowCustom = false, onchange } = $props();

  let picked = $state(''); // the search field empties itself after every choice
  let entries = $state([]); // choices seen while searching, for names of new values

  const entryOf = (v) => known.find((x) => x.value === v) || entries.find((x) => x.value === v) || items.find((x) => x.value === v) || { value: v, label: v };

  function add(v, item) {
    if (!v || value.includes(v)) {
      picked = '';
      return;
    }
    if (item) entries = [...entries.filter((x) => x.value !== v), item];
    onchange?.([...value, v], item);
    picked = '';
  }
  const remove = (v) => onchange?.(value.filter((x) => x !== v));

  // With allowCustom, Enter takes over what was typed when no entry of the list was chosen.
  function custom(e) {
    if (!allowCustom || e.key !== 'Enter' || e.defaultPrevented || e.target?.tagName !== 'INPUT') return;
    const typed = e.target.value.trim();
    if (!typed) return;
    e.preventDefault();
    add(typed);
    e.target.value = '';
    e.target.dispatchEvent(new Event('input', { bubbles: true }));
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="multi-choice" onkeydown={custom}>
  {#if value.length}
    <ul class="choice-chips">
      {#each value as v (v)}
        {@const e = entryOf(v)}
        <li class:orphaned={e.state === 'orphaned'} class:name-only={e.state === 'name_only'} title={e.title || e.hint || undefined}>
          {#if e.tag}<span class="badge tag tag-{e.tag_style || 'grey'}">{e.tag}</span>{/if}
          <span class="name">{e.label}</span>
          {#if e.state === 'name_only'}<span class="muted">{tr('common.name_only')}</span>{:else if e.state === 'orphaned'}<span class="muted">{tr('common.orphaned')}</span>{/if}
          <button type="button" class="chip-remove" aria-label={tr('multi_choice.remove_label', { label: e.label })} onclick={() => remove(v)}>×</button>
        </li>
      {/each}
    </ul>
  {/if}
  <Combobox {id} {items} {load} {serverSearch} known={[...known, ...entries]} bind:value={picked} {placeholder} onchange={add} />
</div>
