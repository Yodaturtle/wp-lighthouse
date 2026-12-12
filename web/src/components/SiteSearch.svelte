<script>
  // Search over one site: what can be done with it, its plugins and themes, and every setting its
  // plugins share. The settings are read from the site when the field is first used.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { settingsIndex, fold, score } from '../lib/siteIndex.js';

  // functions: [{ key, label, where, keywords }]; extensions: [{ slug, name, kind }]
  let { site, functions = [], extensions = [], withSettings = false, onpick } = $props();

  let query = $state('');
  let open = $state(false);
  let active = $state(0);
  let settings = $state(null);
  let reading = $state(false);
  let input = $state(null);

  function prefetch() {
    if (!withSettings || settings || reading) return;
    reading = true;
    settingsIndex(site.id)
      .then((list) => (settings = list))
      .catch(() => (settings = []))
      .finally(() => (reading = false));
  }

  const words = $derived(fold(query).split(/\s+/).filter(Boolean));
  const kinds = { function: tr('site_search.kind_function'), setting: tr('site_search.kind_setting'), plugin: tr('common.plugin'), theme: tr('common.theme') };
  const results = $derived.by(() => {
    if (!words.length) return [];
    const out = [];
    for (const f of functions) {
      const s = score(words, f.label, `${f.where} ${f.keywords || ''}`);
      if (s) out.push({ kind: 'function', s: s + 1, label: f.label, where: f.where, entry: f });
    }
    for (const x of extensions) {
      const s = score(words, x.name, x.slug);
      if (s) out.push({ kind: x.kind, s, label: x.name, where: kinds[x.kind], entry: x });
    }
    for (const f of settings || []) {
      const s = score(words, f.label, [f.pluginTitle, f.tabLabel, f.section, f.help].join(' '));
      if (s) out.push({ kind: 'setting', s, label: f.label, where: [f.pluginTitle, f.tabLabel, f.section].filter(Boolean).join(' › '), entry: f });
    }
    return out.sort((a, b) => b.s - a.s || a.label.localeCompare(b.label)).slice(0, 14);
  });

  function pick(r) {
    query = '';
    open = false;
    input?.blur();
    onpick?.(r.kind, r.entry);
  }
  function key(e) {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      active = Math.min(active + 1, results.length - 1);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      active = Math.max(active - 1, 0);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (results[active]) pick(results[active]);
    } else if (e.key === 'Escape') {
      if (query) query = '';
      else input?.blur();
      open = false;
    }
  }

  // "/" leads into the field from anywhere on the page, as long as nothing else takes typing.
  onMount(() => {
    const slash = (e) => {
      if (e.key !== '/' || e.ctrlKey || e.metaKey || e.altKey) return;
      const t = e.target;
      if (t instanceof HTMLElement && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))) return;
      if (document.querySelector('.dialog')) return;
      e.preventDefault();
      input?.focus();
    };
    window.addEventListener('keydown', slash);
    return () => window.removeEventListener('keydown', slash);
  });
</script>

<div class="site-search">
  <input
    class="field"
    type="search"
    id="site-search"
    autocomplete="off"
    role="combobox"
    aria-expanded={open && words.length > 0}
    aria-controls="site-search-list"
    aria-label={tr('site_search.label')}
    placeholder={tr('site_search.placeholder')}
    bind:this={input}
    bind:value={query}
    onfocus={() => {
      open = true;
      prefetch();
    }}
    oninput={() => {
      open = true;
      active = 0;
      prefetch();
    }}
    onkeydown={key}
    onblur={() => setTimeout(() => (open = false), 150)}
  />
  {#if open && words.length}
    <div class="site-search-list" id="site-search-list" role="listbox">
      {#each results as r, i (r.kind + r.label + r.where + i)}
        <button type="button" class="site-search-item" class:active={i === active} role="option" aria-selected={i === active} data-kind={r.kind} onmousedown={(e) => { e.preventDefault(); pick(r); }} onmouseenter={() => (active = i)}>
          <span class="ss-text">
            <span class="ss-label">{r.label}</span>
            {#if r.where}<span class="ss-where">{r.where}</span>{/if}
          </span>
          <span class="ss-kind">{kinds[r.kind]}</span>
        </button>
      {/each}
      {#if reading}<div class="ss-note" id="site-search-reading">{tr('site_search.reading')}</div>{/if}
      {#if !results.length && !reading}<div class="ss-note">{tr('site_search.none')}</div>{/if}
    </div>
  {/if}
</div>
