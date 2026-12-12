<script>
  import { tr } from '../lib/i18n.js';
  import { onDestroy } from 'svelte';
  import { matchChoices, words } from '../lib/settings.js';
  import { placeFor, placeStyle, follow } from '../lib/float.js';

  // Input with a dropdown that narrows down while typing. With allowCustom the typed text itself is a valid value.
  // Choices may carry a hint (second line, searched too), a tag, a depth and a group (tree without a search),
  // a title (hover) and a state (name_only, orphaned).
  // load: choices fetched when the list opens (async query => items); with serverSearch again for every
  // search of two characters or more. known: entries for values that are not among the loaded choices.
  let {
    items = [],
    value = $bindable(''),
    placeholder = '',
    allowCustom = false,
    onchange = null,
    id = undefined,
    disabled = false,
    load = null,
    serverSearch = false,
    known = []
  } = $props();

  let text = $state('');
  let root = $state(null);
  let place = $state('');
  let open = $state(false);
  let active = $state(0);
  let dirty = $state(false);
  let loaded = $state(null); // choices from load
  let found = $state(null); // choices from a search on the server
  let loading = $state(false);
  let loadError = $state('');

  const pool = $derived(load ? loaded || [] : items);
  const entryOf = (v) => pool.find((i) => i.value === v) || known.find((i) => i.value === v) || (found || []).find((i) => i.value === v);
  const labelOf = (v) => entryOf(v)?.label ?? (allowCustom && v ? String(v) : v && load ? String(v) : '');
  const current = $derived(value ? entryOf(value) : null);

  $effect(() => {
    // Follow outside changes of the value while the user is not typing.
    const label = labelOf(value);
    if (!dirty) text = label;
  });

  const query = $derived(dirty ? text.trim() : '');
  const matches = $derived.by(() => {
    if (serverSearch && found && words(query).join('').length >= 2) return found;
    return query ? matchChoices(pool, query) : pool;
  });
  const tree = $derived(!query);
  // A value that no longer exists stays where it is, but is not chosen anew.
  const choosable = (item) => item.state !== 'orphaned' || item.value === value;

  async function fetchChoices(q = '') {
    loading = true;
    loadError = '';
    try {
      const res = await load(q);
      if (q) found = res;
      else loaded = res;
    } catch (err) {
      loadError = err?.message || tr('combobox.load_failed');
      if (!q) loaded = null;
    }
    loading = false;
  }

  function show() {
    open = true;
    if (load && loaded === null && !loading) fetchChoices('');
  }

  function choose(item) {
    if (!choosable(item)) return;
    value = item.value;
    text = item.label;
    dirty = false;
    open = false;
    onchange?.(item.value, item);
  }

  let searchTimer;
  function oninput() {
    dirty = true;
    show();
    active = 0;
    if (allowCustom) {
      value = text.trim();
      onchange?.(value);
    }
    if (load && serverSearch) {
      clearTimeout(searchTimer);
      const q = text.trim();
      if (words(q).join('').length < 2) {
        found = null;
        return;
      }
      searchTimer = setTimeout(() => fetchChoices(q), 300);
    }
  }

  function onkeydown(e) {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      show();
      active = Math.min(active + 1, matches.length - 1);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      active = Math.max(active - 1, 0);
    } else if (e.key === 'Enter' && open && matches[active]) {
      e.preventDefault();
      choose(matches[active]);
    } else if (e.key === 'Escape' && open) {
      e.stopPropagation();
      open = false;
    }
  }

  // The list is laid out against the window, so a dialog or card that scrolls does not cut it off.
  function position() {
    if (root) place = placeStyle(placeFor(root, { minHeight: 200, maxHeight: 300, maxWidth: 560 }));
  }
  $effect(() => {
    if (!open) return;
    position();
    return follow(position);
  });

  let blurTimer;
  // The owner may be gone before the delayed blur runs (a dialog closing); then nothing must be read any more.
  onDestroy(() => {
    clearTimeout(blurTimer);
    clearTimeout(searchTimer);
  });

  function onblur() {
    // Delay so a click on an entry is handled first.
    blurTimer = setTimeout(() => {
      open = false;
      if (!allowCustom) {
        if (dirty && text.trim() === '') {
          value = '';
          onchange?.('');
        }
        dirty = false;
        found = null;
        text = labelOf(value);
      } else {
        dirty = false;
      }
    }, 150);
  }
</script>

<div class="combo" class:state-name_only={current?.state === 'name_only'} class:state-orphaned={current?.state === 'orphaned'} bind:this={root} title={current?.title || undefined}>
  {#if current?.tag}<span class="badge tag combo-tag tag-{current.tag_style || 'grey'}">{current.tag}</span>{/if}
  <input
    class="field"
    class:with-tag={!!current?.tag}
    {id}
    {placeholder}
    {disabled}
    role="combobox"
    aria-expanded={open}
    aria-controls={id ? id + '-list' : undefined}
    aria-autocomplete="list"
    autocomplete="off"
    bind:value={text}
    {oninput}
    {onkeydown}
    {onblur}
    onfocus={show}
    onclick={show}
  />
  {#if current?.state === 'name_only'}<span class="combo-state">{tr('common.name_only')}</span>{:else if current?.state === 'orphaned'}<span class="combo-state">{tr('common.orphaned')}</span>{/if}
  {#if open && !disabled}
    <ul class="combo-list" style={place} id={id ? id + '-list' : undefined} role="listbox">
      {#each matches as item, i (item.value)}
        {#if tree && item.group && item.group !== matches[i - 1]?.group}
          <li class="group" role="presentation">{item.group}</li>
        {/if}
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <li
          role="option"
          aria-selected={item.value === value}
          aria-disabled={!choosable(item)}
          class:active={i === active}
          class:orphaned={item.state === 'orphaned'}
          class:name-only={item.state === 'name_only'}
          style={tree && item.depth ? `padding-left: ${10 + item.depth * 14}px` : undefined}
          title={item.title || undefined}
          onmousedown={(e) => e.preventDefault()}
          onclick={() => choose(item)}
          onmouseenter={() => (active = i)}
        >
          {#if item.tag}<span class="badge tag tag-{item.tag_style || 'grey'}">{item.tag}</span>{/if}<span class="name" title={item.display ? item.label : undefined}>{item.display ?? item.label}</span>{#if item.state === 'name_only'}<span class="badge">{tr('common.name_only')}</span>{:else if item.state === 'orphaned'}<span class="badge error">{tr('common.orphaned')}</span>{/if}{#if item.hint}<span class="hint lead-cut"><bdi>{item.hint}</bdi></span>{/if}
        </li>
      {:else}
        <li class="none">{loading ? tr('common.loading') : loadError ? loadError : allowCustom && text.trim() ? tr('combobox.use_value', { trim: text.trim() }) : tr('common.no_matches')}</li>
      {/each}
      {#if loading && matches.length}<li class="none">{tr('common.loading')}</li>{/if}
    </ul>
  {/if}
</div>
