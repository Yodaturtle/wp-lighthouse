<script>
  import { tr, locale } from '../lib/i18n.js';
  // Roles of a site and their capabilities in two views. Assigning: the roles and the groups of
  // capabilities on the left, the capabilities of the chosen role as switches in columns on the
  // right; changes of a role are collected and saved together after a review that lists what is
  // added and removed. Managing: the roles and capabilities themselves.
  import Loading from './Loading.svelte';
  import Dialog from './Dialog.svelte';
  import RolesManager from './RolesManager.svelte';
  import { onMount } from 'svelte';
  import { manage } from '../lib/actions.js';
  import { confirmAction, fail, toast } from '../lib/app.svelte.js';
  import { capLabel, groupLabel } from '../lib/roles.js';
  import { olderThan } from '../lib/format.js';

  // ondirty tells whether changes of the chosen role are not saved yet.
  let { site, ondirty = null } = $props();

  const READABLE_KEY = 'lh-roles-readable';
  const stored = (key, fallback) => {
    try {
      return localStorage.getItem(key) ?? fallback;
    } catch {
      return fallback;
    }
  };

  let data = $state(null);
  let error = $state('');
  let roleKey = $state('');
  let groupKey = $state('all');
  let query = $state('');
  let onlyAssigned = $state(false);
  let readable = $state(stored(READABLE_KEY, '1') === '1');
  let add = $state(new Set()); // capabilities switched on, not saved yet
  let remove = $state(new Set()); // capabilities switched off, not saved yet
  let review = $state(false);
  let busy = $state(false);
  let view = $state('assign'); // 'assign' or 'manage'
  // Several capabilities go with one command from connector 1.9 on.
  const severalCaps = $derived(!olderThan(site.connector_version, '1.9.0'));

  async function load() {
    error = '';
    try {
      apply(await manage(site.id, 'roles.list'));
    } catch (err) {
      error = err.message;
    }
  }
  onMount(load);

  // Takes a fresh state of the site; the chosen role stays chosen while it exists.
  function apply(next) {
    data = next;
    if (!next.roles.some((r) => r.key === roleKey)) roleKey = next.roles.find((r) => r.key === 'editor')?.key || next.roles[0]?.key || '';
    add = new Set();
    remove = new Set();
  }

  const role = $derived(data?.roles.find((r) => r.key === roleKey) || null);
  const granted = $derived(new Set(role?.caps || []));
  const capInfo = $derived(new Map((data?.caps || []).map((c) => [c.cap, c])));
  const has = (cap) => (granted.has(cap) && !remove.has(cap)) || add.has(cap);
  const dirty = $derived(add.size + remove.size > 0);
  $effect(() => ondirty?.(dirty));
  // The administrators keep every capability they have; Lighthouse works through them.
  const locked = (cap) => !!role?.protected && granted.has(cap);

  function toggle(cap) {
    if (locked(cap)) return;
    const a = new Set(add);
    const r = new Set(remove);
    if (granted.has(cap)) {
      if (r.has(cap)) r.delete(cap);
      else r.add(cap);
    } else if (a.has(cap)) a.delete(cap);
    else a.add(cap);
    add = a;
    remove = r;
  }

  // Groups as a tree: "all" first, then the top groups with their children.
  const allCaps = $derived((data?.caps || []).map((c) => c.cap));
  const tree = $derived.by(() => {
    const groups = data?.groups || [];
    const out = [{ key: 'all', caps: allCaps, depth: 0 }];
    for (const g of groups.filter((x) => !x.parent)) {
      out.push({ ...g, depth: 1 });
      for (const c of groups.filter((x) => x.parent === g.key)) out.push({ ...c, depth: 2 });
    }
    return out;
  });
  const group = $derived(tree.find((g) => g.key === groupKey) || tree[0]);
  const assignedIn = (g) => g.caps.filter(has).length;

  const nameOf = (cap) => (readable ? capLabel(cap) : cap);
  const otherName = (cap) => (readable ? cap : capLabel(cap));
  const shown = $derived.by(() => {
    if (!group) return [];
    const q = query.trim().toLowerCase();
    return [...group.caps]
      .filter((cap) => (!onlyAssigned || has(cap)) && (!q || cap.toLowerCase().includes(q) || capLabel(cap).toLowerCase().includes(q)))
      .sort((a, b) => nameOf(a).localeCompare(nameOf(b), locale, { numeric: true }));
  });
  // The switch above the list sets all shown capabilities at once.
  const shownOn = $derived(shown.filter(has).length);
  function setShown(on) {
    const a = new Set(add);
    const r = new Set(remove);
    for (const cap of shown) {
      if (locked(cap) || has(cap) === on) continue;
      if (granted.has(cap)) {
        if (on) r.delete(cap);
        else r.add(cap);
      } else if (on) a.add(cap);
      else a.delete(cap);
    }
    add = a;
    remove = r;
  }

  function setReadable(on) {
    readable = on;
    try {
      localStorage.setItem(READABLE_KEY, on ? '1' : '0');
    } catch {
      // The choice then lasts for this view only.
    }
  }

  // Resolves to false when changes of the chosen role are to stay.
  const leave = async () => !dirty || (await confirmAction({ title: tr('roles.discard_title'), message: tr('roles.discard_question', { name: role.name }), action: tr('settings_panel.discard'), danger: true }));

  async function chooseView(key) {
    if (key === view || !(await leave())) return;
    view = key;
    add = new Set();
    remove = new Set();
  }

  async function chooseRole(key) {
    if (key === roleKey || !(await leave())) return;
    roleKey = key;
    add = new Set();
    remove = new Set();
  }

  // Runs changing commands one after the other; every answer carries the new state of the site.
  async function run(steps, done = '') {
    busy = true;
    try {
      let res = null;
      for (const [command, args] of steps) {
        res = await manage(site.id, command, args);
        if (res.data) apply(res.data);
      }
      toast((!res?.queued && done) || res?.message || tr('roles.saved'));
      return true;
    } catch (err) {
      fail(err);
      return false;
    } finally {
      busy = false;
    }
  }

  async function save() {
    const ok = await run([['roles.save', { role: roleKey, add: [...add], remove: [...remove] }]]);
    if (ok) review = false;
  }

  const sortedCaps = (set) => [...set].sort((a, b) => a.localeCompare(b));
</script>

{#if data === null && !error}
  <Loading />
{:else if error && !data}
  <div class="empty">{error}</div>
{:else}
  <div class="roles-editor" id="roles-editor">
    <div class="roles-actions" role="toolbar" aria-label={tr('roles.actions')}>
      <div class="chips segmented" role="tablist" aria-label={tr('roles.views')}>
        <button class="chip" class:active={view === 'assign'} role="tab" aria-selected={view === 'assign'} type="button" data-view="assign" onclick={() => chooseView('assign')}>{tr('roles.view_assign')}</button>
        <button class="chip" class:active={view === 'manage'} role="tab" aria-selected={view === 'manage'} type="button" data-view="manage" onclick={() => chooseView('manage')}>{tr('roles.view_manage')}</button>
      </div>
      <span class="roles-gap"></span>
      {#if view === 'assign'}
        <button class="btn" type="button" id="roles-reset" disabled={!dirty || busy} onclick={() => { add = new Set(); remove = new Set(); }}>{tr('settings_panel.reset')}</button>
        <button class="btn primary" type="button" id="roles-review" disabled={!dirty || busy} onclick={() => (review = true)}>{tr('settings_panel.review_changes_v', { v: dirty ? ` (${add.size + remove.size})` : '' })}</button>
      {/if}
    </div>

    {#if view === 'manage'}
      <RolesManager {data} {busy} {run} {severalCaps} />
    {:else}
    <div class="roles-body">
      <aside class="roles-side">
        <div class="roles-head">{tr('roles.roles')}</div>
        <div class="roles-list" role="listbox" aria-label={tr('roles.roles')}>
          {#each data.roles as r (r.key)}
            <button type="button" role="option" class="roles-item" class:active={r.key === roleKey} aria-selected={r.key === roleKey} data-role={r.key} onclick={() => chooseRole(r.key)}>
              <span class="roles-name" title={r.name}>{r.name}{#if r.key === roleKey && dirty} •{/if}</span>
              <span class="roles-key" title={r.key}>{r.key}</span>
              <span class="roles-count" title={tr('roles.users_n', { count: r.users })}>{r.users}</span>
            </button>
          {/each}
        </div>
        <div class="roles-head">{tr('roles.groups')} <span class="muted">({tr('roles.total_assigned')})</span></div>
        <div class="roles-tree" role="listbox" aria-label={tr('roles.groups')}>
          {#each tree as g (g.key)}
            <button type="button" role="option" class="roles-group depth-{g.depth}" class:active={g.key === group.key} aria-selected={g.key === group.key} data-group={g.key} onclick={() => (groupKey = g.key)}>
              <span class="roles-name" title={groupLabel(g)}>{groupLabel(g)}</span>
              <span class="roles-count">{g.caps.length}/{assignedIn(g)}</span>
            </button>
          {/each}
        </div>
      </aside>

      <section class="roles-main">
        <div class="roles-filter">
          <label class="check" title={tr('roles.all_shown')}>
            <input type="checkbox" id="roles-all-shown" aria-label={tr('roles.all_shown')} checked={shown.length > 0 && shownOn === shown.length} indeterminate={shownOn > 0 && shownOn < shown.length} disabled={!shown.length} onchange={(e) => setShown(e.currentTarget.checked)} />
          </label>
          <input class="field search" id="roles-filter" type="search" placeholder={tr('roles.quick_filter')} aria-label={tr('roles.quick_filter')} bind:value={query} />
          <label class="check"><input type="checkbox" id="roles-only-assigned" bind:checked={onlyAssigned} /> {tr('roles.only_assigned')}</label>
          <div class="chips segmented roles-names" role="group" aria-label={tr('roles.names')}>
            <button class="chip" class:active={readable} type="button" data-names="readable" onclick={() => setReadable(true)}>{tr('roles.readable')}</button>
            <button class="chip" class:active={!readable} type="button" data-names="technical" onclick={() => setReadable(false)}>{tr('roles.technical')}</button>
          </div>
          <span class="table-count">{tr('roles.shown_n', { count: shown.length })}</span>
        </div>
        {#if role?.protected}<p class="hint roles-note">{tr('roles.admin_note')}</p>{/if}
        <div class="roles-caps" id="roles-caps">
          {#each shown as cap (cap)}
            {@const info = capInfo.get(cap)}
            <label class="check roles-cap" class:added={add.has(cap)} class:removed={remove.has(cap)} title={otherName(cap)} data-cap={cap}>
              <input type="checkbox" checked={has(cap)} disabled={locked(cap) || busy} onchange={() => toggle(cap)} />
              <span class="roles-cap-name">{nameOf(cap)}</span>
              {#if info?.custom}<span class="badge">{tr('roles.own')}</span>{/if}
            </label>
          {:else}
            <div class="empty">{tr('common.no_matches')}</div>
          {/each}
        </div>
      </section>
    </div>
    {/if}
  </div>
{/if}

{#if review && role}
  <Dialog title={tr('roles.save_title', { name: role.name, site: site.name })} size="m" onclose={() => (review = false)} flush>
    <div class="change-list" id="roles-review-list">
      {#if add.size}
        <div class="change">
          <div class="change-label">{tr('roles.added_n', { count: add.size })}</div>
          <ul class="change-rows">
            {#each sortedCaps(add) as cap (cap)}<li class="added"><span class="kind">+</span> <span class="row-text">{capLabel(cap)}</span> <span class="muted">{cap}</span></li>{/each}
          </ul>
        </div>
      {/if}
      {#if remove.size}
        <div class="change">
          <div class="change-label">{tr('roles.removed_n', { count: remove.size })}</div>
          <ul class="change-rows">
            {#each sortedCaps(remove) as cap (cap)}<li class="removed"><span class="kind">−</span> <span class="row-text">{capLabel(cap)}</span> <span class="muted">{cap}</span></li>{/each}
          </ul>
        </div>
      {/if}
      {#if role.users}<p class="hint">{tr('roles.affects_users', { count: role.users })}</p>{/if}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (review = false)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" id="roles-save" disabled={busy} onclick={save}>{busy ? tr('common.saving') : tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
