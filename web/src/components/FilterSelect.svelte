<script>
  import { tr } from '../lib/i18n.js';
  import { matchChoices } from '../lib/settings.js';
  import { placeFor, placeStyle, follow } from '../lib/float.js';

  // Filter above a list: a choice of its values, several at once unless multiple is off.
  // Nothing chosen means all. The first entry clears the filter; with many values a search field
  // narrows the list. value is a list of values, or a single value when multiple is off.
  let { items = [], multiple = true, value = $bindable(multiple ? [] : ''), all = '', onchange = null, id = undefined, disabled = false } = $props();

  let open = $state(false);
  let root = $state(null);
  let list = $state(null);
  let place = $state('');
  let query = $state('');
  let active = $state(0);

  const chosen = $derived(multiple ? (Array.isArray(value) ? value : value ? [value] : []) : value ? [String(value)] : []);
  const labelOf = (v) => items.find((i) => i.value === v)?.label ?? v;
  const summary = $derived(!chosen.length ? all : chosen.length === 1 ? labelOf(chosen[0]) : tr('filter_select.n_chosen', { first: labelOf(chosen[0]), more: chosen.length - 1 }));
  const full = $derived(chosen.map(labelOf).join(', '));
  const searchable = $derived(items.length > 8);
  const matches = $derived(query.trim() ? matchChoices(items, query.trim()) : items);
  // Entry 0 clears the filter, the values follow.
  const count = $derived(matches.length + 1);

  function set(next) {
    value = next;
    onchange?.(next);
  }
  function clear() {
    set(multiple ? [] : '');
    if (!multiple) close();
  }
  function toggle(v) {
    if (!multiple) {
      set(chosen[0] === v ? '' : v);
      close();
      return;
    }
    set(chosen.includes(v) ? chosen.filter((x) => x !== v) : [...chosen, v]);
  }
  function pick(i) {
    if (i === 0) clear();
    else if (matches[i - 1]) toggle(matches[i - 1].value);
  }
  function close() {
    open = false;
    query = '';
  }
  function show() {
    if (disabled) return;
    open = true;
    active = 0;
  }

  function onkeydown(e) {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (!open) show();
      else active = Math.min(active + 1, count - 1);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      active = Math.max(active - 1, 0);
    } else if ((e.key === 'Enter' || (e.key === ' ' && e.target.tagName !== 'INPUT')) && open) {
      e.preventDefault();
      pick(active);
    } else if (e.key === 'Escape' && open) {
      e.stopPropagation();
      close();
    }
  }

  // Laid out against the window like the other dropdowns, so a scrolling card does not cut it off.
  function position() {
    if (root) place = placeStyle(placeFor(root, { minHeight: 220, maxHeight: 340, maxWidth: 420 }));
  }
  $effect(() => {
    if (!open) return;
    position();
    const outside = (e) => {
      if (root?.contains(e.target) || list?.contains(e.target)) return;
      close();
    };
    const stop = follow(position, list);
    window.addEventListener('mousedown', outside, true);
    return () => {
      stop();
      window.removeEventListener('mousedown', outside, true);
    };
  });
</script>

<div class="filter-select" class:chosen={chosen.length > 0} bind:this={root}>
  <button type="button" class="field filter-trigger" {id} {disabled} aria-haspopup="listbox" aria-expanded={open} title={chosen.length > 1 ? full : undefined} onclick={() => (open ? close() : show())} {onkeydown}>
    <span class="filter-text">{summary}</span>
    <span class="filter-caret" aria-hidden="true"></span>
  </button>
  {#if open}
    <div class="combo-list filter-list" style={place} bind:this={list}>
      {#if searchable}
        <!-- svelte-ignore a11y_autofocus -->
        <input class="field filter-search" type="search" autofocus placeholder={tr('filter_select.search')} aria-label={tr('filter_select.search')} bind:value={query} oninput={() => (active = 0)} {onkeydown} />
      {/if}
      <ul role="listbox" aria-multiselectable={multiple}>
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <li role="option" aria-selected={!chosen.length} class="filter-clear" class:active={active === 0} data-clear onmousedown={(e) => e.preventDefault()} onclick={() => pick(0)} onmouseenter={() => (active = 0)}>
          {#if chosen.length}<span class="filter-x" aria-hidden="true">×</span>{:else}<span class="filter-box" class:on={true} class:radio={!multiple} aria-hidden="true"></span>{/if}<span class="name">{chosen.length ? tr('filter_select.clear') : all}</span>
        </li>
        {#each matches as item, i (item.value)}
          <!-- svelte-ignore a11y_click_events_have_key_events -->
          <li role="option" aria-selected={chosen.includes(item.value)} class:active={active === i + 1} data-value={item.value} title={item.title || undefined} onmousedown={(e) => e.preventDefault()} onclick={() => pick(i + 1)} onmouseenter={() => (active = i + 1)}>
            <span class="filter-box" class:on={chosen.includes(item.value)} class:radio={!multiple} aria-hidden="true"></span><span class="name">{item.label}</span>{#if item.hint}<span class="hint">{item.hint}</span>{/if}
          </li>
        {:else}
          <li class="none">{tr('common.no_matches')}</li>
        {/each}
      </ul>
    </div>
  {/if}
</div>
