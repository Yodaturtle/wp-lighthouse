<script>
  import { tr, locale } from '../lib/i18n.js';
  // The search field of the title bar: sites, plugins and the areas of the application by
  // name, with the matches in a list below the field. Ctrl+K (⌘K) leads into it from anywhere.
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, go, isAdmin, canManageAny, canRepo, securityEnabled } from '../lib/app.svelte.js';
  import { readableUrl } from '../lib/format.js';
  import { stack } from './Dialog.svelte';
  import { settingsIndex, settingsParts } from '../lib/settingsindex.js';

  // onaccount: opens the dialog of the own account.
  let { onaccount = null } = $props();

  let query = $state('');
  let open = $state(false);
  let active = $state(0);
  let input = $state();
  let list = $state();
  let sites = $state([]);
  let plugins = $state([]);
  let themes = $state([]);
  let accounts = $state([]);
  let loadedAt = 0;
  let loading = $state(false);

  const mac = /Mac|iPhone|iPad/.test(navigator.platform || '');
  const shortcut = mac ? '⌘K' : tr('quick_search.shortcut');

  // What can be searched is read when the field is entered, and again after a minute.
  async function load() {
    if (loading || Date.now() - loadedAt < 60000) return;
    loading = true;
    try {
      const [siteRows, installed, repo, users] = await Promise.all([
        get('/api/sites', { quiet: true }).catch(() => []),
        get('/api/plugins', { quiet: true }).catch(() => []),
        canRepo() ? get('/api/repo/plugins', { quiet: true }).catch(() => []) : [],
        isAdmin() ? get('/api/users', { quiet: true }).catch(() => []) : []
      ]);
      // The accounts of this instance; one opens in the settings.
      accounts = users.map((u) => ({ kind: 'account', label: u.display_name || u.username, hint: u.display_name && u.display_name !== u.username ? u.username : '', words: `${u.display_name || ''} ${u.username} ${u.email || ''}`, to: 'settings/users?account=' + u.id }));
      sites = siteRows.map((s) => ({ kind: 'site', label: s.name, hint: [readableUrl(s.url).replace(/^https?:\/\//, ''), s.remote_name].filter(Boolean).join(' · '), words: `${s.name} ${s.url} ${s.group_name || ''}`, to: 'sites/' + s.id }));
      const bySlug = new Map(installed.map((p) => [p.slug, { kind: 'plugin', label: p.name, hint: tr('quick_search.on_sites', { count: p.sites }), words: `${p.name} ${p.slug}`, to: 'plugins/' + encodeURIComponent(p.slug) }]));
      const repoThemes = repo.filter((p) => p.kind === 'theme');
      themes = repoThemes.map((p) => ({ kind: 'theme', label: p.name, hint: p.archived_at ? tr('common.archive_noun') : tr('common.own_repository'), words: `${p.name} ${p.slug}`, to: 'repo/' + p.id }));
      for (const p of repo) {
        if (p.kind !== 'theme' && !bySlug.has(p.slug)) bySlug.set(p.slug, { kind: 'plugin', label: p.name, hint: p.archived_at ? tr('common.archive_noun') : tr('common.own_repository'), words: `${p.name} ${p.slug}`, to: 'repo/' + p.id });
      }
      plugins = [...bySlug.values()];
      loadedAt = Date.now();
    } finally {
      loading = false;
    }
  }

  // The areas of the application, as far as the account may open them.
  const areas = $derived.by(() => {
    const area = (label, to, words = '') => ({ kind: 'area', label, hint: '', words: `${label} ${words}`, to });
    const setting = (label, tab) => ({ kind: 'area', label: tr('quick_search.settings_tab', { tab: label }), hint: '', words: `${tr('common.settings')} ${label}`, to: 'settings/' + tab });
    return [
      area(tr('common.overview'), 'overview'),
      area(tr('common.sites'), 'sites'),
      area(tr('quick_search.plugins_installed'), 'plugins'),
      area(tr('quick_search.plugins_own'), 'repo', 'Repository'),
      area(tr('quick_search.plugins_bundles'), 'bundles'),
      ...(canManageAny() ? [area(tr('quick_search.plugins_store'), 'store')] : []),
      area(tr('comments.title'), 'comments'),
      ...(securityEnabled() ? [area(tr('common.security'), 'security')] : []),
      ...(canManageAny() ? [area(tr('site_backups.title'), 'backups', 'Backup'), area(tr('common.users'), 'users')] : []),
      area(tr('quick_search.activity_history'), 'jobs'),
      ...(isAdmin()
        ? [
            area(tr('quick_search.activity_log'), 'audit'),
            area(tr('common.privacy'), 'privacy', 'DSGVO'),
            ...settingsParts().map((p) => setting(p.path, p.key))
          ]
        : []),
      ...(onaccount ? [{ kind: 'area', label: tr('shell.my_account'), hint: '', words: tr('shell.my_account'), run: onaccount }] : [])
    ];
  });

  // Single settings: the field is looked for on its tab and comes into view there.
  const settingItems = $derived.by(() => {
    if (!isAdmin()) return [];
    const tabName = Object.fromEntries(settingsParts().map((p) => [p.key, p.path]));
    return settingsIndex().map(([tab, label]) => ({ kind: 'setting', label, hint: tabName[tab], words: `${label} ${tabName[tab]}`, to: 'settings/' + tab + '?find=' + encodeURIComponent(label) }));
  });

  // WordPress users are not stored: the people the user list has read in this window can be found
  // by name, and one entry leads into that list with the text as its search.
  const people = $derived(canManageAny() ? app.people.map((p) => ({ kind: 'user', label: p.name || p.email, hint: [p.email, tr('quick_search.on_sites', { count: p.sites })].filter(Boolean).join(' · '), words: `${p.name} ${p.email} ${p.logins.join(' ')}`, to: 'users?q=' + encodeURIComponent(p.email || p.logins[0] || p.name) })) : []);
  const KINDS = { site: tr('common.sites'), plugin: tr('common.plugins'), theme: tr('quick_search.themes'), area: tr('quick_search.areas'), setting: tr('common.settings'), account: tr('quick_search.accounts'), user: tr('common.users') };
  const PER_KIND = 6;

  // Every word of the query has to occur. A match at the start of the name comes first.
  const groups = $derived.by(() => {
    const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    const rank = (item) => {
      const text = item.words.toLowerCase();
      if (!words.every((w) => text.includes(w))) return -1;
      const label = item.label.toLowerCase();
      return label.startsWith(words[0]) ? 0 : label.split(/[\s|·-]+/).some((part) => part.startsWith(words[0])) ? 1 : 2;
    };
    const pick = (items) =>
      items
        .map((item) => ({ item, rank: words.length ? rank(item) : 0 }))
        .filter((m) => m.rank >= 0)
        .sort((a, b) => a.rank - b.rank || a.item.label.localeCompare(b.item.label, locale, { numeric: true, sensitivity: 'base' }))
        .slice(0, PER_KIND)
        .map((m) => m.item);
    // The users come last: what was found by name stays the first choice.
    const userSearch = canManageAny() && query.trim().length > 1 ? [{ kind: 'user', label: tr('quick_search.find_user', { query: query.trim() }), hint: '', words: '', to: 'users?all=1&q=' + encodeURIComponent(query.trim()) }] : [];
    // Without a query the field offers the areas; names are matched once something is typed.
    const out = words.length ? [{ kind: 'site', items: pick(sites) }, { kind: 'plugin', items: pick(plugins) }, { kind: 'theme', items: pick(themes) }, { kind: 'area', items: pick(areas) }, { kind: 'setting', items: pick(settingItems) }, { kind: 'account', items: pick(accounts) }, { kind: 'user', items: [...pick(people), ...userSearch] }] : [{ kind: 'area', items: areas.filter((a) => !a.to?.startsWith('settings/')) }];
    return out.filter((g) => g.items.length);
  });
  const flat = $derived(groups.flatMap((g) => g.items));

  $effect(() => {
    query;
    active = 0;
  });

  const token = {};
  function show() {
    if (open) return;
    open = true;
    load();
    // While the list is open it is the topmost layer: Escape closes it and nothing below.
    stack.push(token);
  }
  function hide() {
    if (!open) return;
    open = false;
    const i = stack.indexOf(token);
    if (i >= 0) stack.splice(i, 1);
  }

  function choose(item) {
    hide();
    query = '';
    input?.blur();
    if (item.run) item.run();
    else go(item.to);
  }

  function onkeydown(e) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      show();
      if (flat.length) active = (active + (e.key === 'ArrowDown' ? 1 : -1) + flat.length) % flat.length;
      list?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (open && flat[active]) choose(flat[active]);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      if (query) query = '';
      else {
        hide();
        input?.blur();
      }
    }
  }

  // The shortcut works wherever no dialog lies above the page.
  function onshortcut(e) {
    if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'k') return;
    if (stack.some((layer) => layer !== token)) return;
    e.preventDefault();
    focus();
  }
  export function focus() {
    input?.focus();
    input?.select();
  }
  onMount(() => {
    window.addEventListener('keydown', onshortcut);
    window.addEventListener('hashchange', hide);
    window.addEventListener('lh-quick-search', focus);
    return () => {
      window.removeEventListener('keydown', onshortcut);
      window.removeEventListener('hashchange', hide);
      window.removeEventListener('lh-quick-search', focus);
      hide();
    };
  });
</script>

<div class="quick" role="search">
  <input
    class="field"
    id="quick-search"
    type="search"
    autocomplete="off"
    spellcheck="false"
    role="combobox"
    aria-expanded={open}
    aria-controls="quick-search-list"
    aria-autocomplete="list"
    aria-activedescendant={open && flat.length ? `quick-option-${active}` : undefined}
    aria-label={tr('quick_search.label')}
    placeholder={tr('quick_search.placeholder')}
    bind:this={input}
    bind:value={query}
    onfocus={show}
    oninput={show}
    onblur={hide}
    {onkeydown}
  />
  {#if !query}<kbd class="quick-key" aria-hidden="true">{shortcut}</kbd>{/if}
  {#if open}
    <!-- Choosing happens on mousedown, before the field loses the focus and the list closes. -->
    <ul class="quick-list" id="quick-search-list" role="listbox" aria-label={tr('quick_search.label')} bind:this={list}>
      {#each groups as g (g.kind)}
        <li class="quick-group" role="presentation">{KINDS[g.kind]}</li>
        {#each g.items as item (item.kind + (item.to || item.label))}
          {@const index = flat.indexOf(item)}
          <!-- svelte-ignore a11y_click_events_have_key_events -->
          <li class="quick-item" class:active={index === active} role="option" id={'quick-option-' + index} aria-selected={index === active} data-index={index} data-kind={item.kind}
            onmousedown={(e) => { e.preventDefault(); choose(item); }} onmousemove={() => (active = index)}>
            <span class="name">{item.label}</span>{#if item.hint}<span class="hint"><bdi>{item.hint}</bdi></span>{/if}
          </li>
        {/each}
      {:else}
        <li class="quick-empty" role="presentation">{loading ? tr('common.loading_short') : tr('common.no_matches')}</li>
      {/each}
    </ul>
  {/if}
</div>
