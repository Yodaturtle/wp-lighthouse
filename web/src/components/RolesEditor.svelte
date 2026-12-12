<script>
  import { tr, locale } from '../lib/i18n.js';
  // Roles of a site and their capabilities: the roles and the groups of capabilities on the left,
  // the capabilities of the chosen role as switches in columns on the right. Changes of a role are
  // collected and saved together after a review that lists what is added and removed.
  import Loading from './Loading.svelte';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';
  import { onMount } from 'svelte';
  import { manage } from '../lib/actions.js';
  import { confirmAction, fail, toast } from '../lib/app.svelte.js';
  import { capLabel, groupLabel } from '../lib/roles.js';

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
  let dialog = $state(null); // { kind: 'create' | 'rename' | 'delete' | 'cap_add' | 'cap_remove', ... }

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

  async function chooseRole(key) {
    if (key === roleKey) return;
    if (dirty && !(await confirmAction({ title: tr('roles.discard_title'), message: tr('roles.discard_question', { name: role.name }), action: tr('settings_panel.discard'), danger: true }))) return;
    roleKey = key;
    add = new Set();
    remove = new Set();
  }

  // Runs a changing command; the answer carries the new state of the site.
  async function run(command, args, after = null) {
    busy = true;
    try {
      const res = await manage(site.id, command, args);
      if (res.data) apply(res.data);
      after?.(res);
      toast(res.message || tr('roles.saved'));
      return true;
    } catch (err) {
      fail(err);
      return false;
    } finally {
      busy = false;
    }
  }

  async function save() {
    const ok = await run('roles.save', { role: roleKey, add: [...add], remove: [...remove] });
    if (ok) review = false;
  }

  const sortedCaps = (set) => [...set].sort((a, b) => a.localeCompare(b));
  const roleItems = $derived((data?.roles || []).map((r) => ({ value: r.key, label: r.name, hint: r.key })));
  const removable = $derived((data?.caps || []).filter((c) => c.removable).map((c) => ({ value: c.cap, label: c.cap, hint: c.custom ? tr('roles.created_here') : '' })));
  const deleteBlocked = $derived(!role ? '' : role.protected ? tr('roles.admin_not_deletable') : role.default ? tr('roles.default_not_deletable') : '');

  // A key for a new role from its name, like WordPress forms one.
  const keyFrom = (name) =>
    name
      .toLowerCase()
      .normalize('NFD')
      .replace(/[̀-ͯ]/g, '')
      .replace(/ß/g, 'ss')
      .replace(/[^a-z0-9_-]+/g, '_')
      .replace(/^_+|_+$/g, '')
      .slice(0, 40);

  function openCreate(copy) {
    dialog = { kind: 'create', name: copy && role ? tr('roles.copy_name', { name: role.name }) : '', key: '', keyTouched: false, from: copy ? roleKey : '' };
  }
  async function submitDialog(e) {
    e?.preventDefault();
    const d = dialog;
    let ok = false;
    if (d.kind === 'create') {
      const key = d.key || keyFrom(d.name);
      ok = await run('roles.create', { key, name: d.name.trim(), copy_from: d.from }, () => (roleKey = key));
    } else if (d.kind === 'rename') {
      ok = await run('roles.save', { role: roleKey, name: d.name.trim(), add: [], remove: [] });
    } else if (d.kind === 'delete') {
      ok = await run('roles.delete', { role: roleKey, replacement: d.replacement });
    } else if (d.kind === 'cap_add') {
      ok = await run('roles.cap_add', { cap: d.cap.trim() }, () => {
        groupKey = 'all';
        query = d.cap.trim();
      });
    } else if (d.kind === 'cap_remove') {
      ok = await run('roles.cap_remove', { cap: d.cap }, () => {
        if (query.trim() === d.cap) query = '';
      });
    }
    if (ok) dialog = null;
  }
  const capInUse = (cap) => (data?.roles || []).filter((r) => r.caps.includes(cap)).map((r) => r.name);
</script>

{#if data === null && !error}
  <Loading />
{:else if error && !data}
  <div class="empty">{error}</div>
{:else}
  <div class="roles-editor" id="roles-editor">
    <div class="roles-actions" role="toolbar" aria-label={tr('roles.actions')}>
      <button class="btn" type="button" id="roles-new" disabled={busy} onclick={() => openCreate(false)}>{tr('roles.new_role')}</button>
      <button class="btn" type="button" id="roles-copy" disabled={busy || !role} onclick={() => openCreate(true)}>{tr('roles.copy')}</button>
      <button class="btn" type="button" id="roles-rename" disabled={busy || !role} onclick={() => (dialog = { kind: 'rename', name: role.name })}>{tr('roles.rename')}</button>
      <button class="btn danger" type="button" id="roles-delete" disabled={busy || !role || !!deleteBlocked} title={deleteBlocked} onclick={() => (dialog = { kind: 'delete', replacement: '' })}>{tr('common.delete')}</button>
      <span class="roles-gap"></span>
      <button class="btn" type="button" id="roles-cap-add" disabled={busy} onclick={() => (dialog = { kind: 'cap_add', cap: '' })}>{tr('roles.own_cap')}</button>
      <button class="btn" type="button" id="roles-cap-remove" disabled={busy || !removable.length} onclick={() => (dialog = { kind: 'cap_remove', cap: '' })}>{tr('roles.remove_cap')}</button>
      <span class="roles-sep" aria-hidden="true"></span>
      <button class="btn" type="button" id="roles-reset" disabled={!dirty || busy} onclick={() => { add = new Set(); remove = new Set(); }}>{tr('settings_panel.reset')}</button>
      <button class="btn primary" type="button" id="roles-review" disabled={!dirty || busy} onclick={() => (review = true)}>{tr('settings_panel.review_changes_v', { v: dirty ? ` (${add.size + remove.size})` : '' })}</button>
    </div>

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

{#if dialog}
  <Dialog title={{ create: dialog.from ? tr('roles.copy_title', { name: role?.name || '' }) : tr('roles.new_role'), rename: tr('roles.rename_title', { name: role?.name || '' }), delete: tr('roles.delete_title', { name: role?.name || '' }), cap_add: tr('roles.own_cap'), cap_remove: tr('roles.remove_cap') }[dialog.kind]} size="s" onclose={() => (dialog = null)}>
    <form class="form" id="roles-dialog" onsubmit={submitDialog}>
      {#if dialog.kind === 'create'}
        <div class="form-row">
          <label for="rd-name">{tr('roles.display_name')}</label>
          <input class="field" id="rd-name" required maxlength="80" autocomplete="off" bind:value={dialog.name} oninput={() => { if (!dialog.keyTouched) dialog.key = keyFrom(dialog.name); }} />
        </div>
        <div class="form-row">
          <label for="rd-key">{tr('roles.key')}</label>
          <input class="field mono" id="rd-key" required maxlength="40" pattern="[a-z0-9_\-]+" autocomplete="off" bind:value={dialog.key} oninput={() => (dialog.keyTouched = true)} />
        </div>
        <div class="form-row">
          <label for="rd-from">{tr('roles.caps_from')}</label>
          <Combobox id="rd-from" items={[{ value: '', label: tr('roles.no_caps') }, ...roleItems]} bind:value={dialog.from} />
        </div>
      {:else if dialog.kind === 'rename'}
        <div class="form-row">
          <label for="rd-name">{tr('roles.display_name')}</label>
          <input class="field" id="rd-name" required maxlength="80" autocomplete="off" bind:value={dialog.name} />
        </div>
        <p class="hint">{tr('roles.key_stays', { key: roleKey })}</p>
      {:else if dialog.kind === 'delete'}
        <p>{role.users ? tr('roles.delete_with_users', { name: role.name, count: role.users }) : tr('roles.delete_question', { name: role.name })}</p>
        {#if role.users}
          <div class="form-row">
            <label for="rd-replacement">{tr('roles.replacement')}</label>
            <Combobox id="rd-replacement" items={roleItems.filter((r) => r.value !== roleKey)} bind:value={dialog.replacement} placeholder={tr('common.choose')} />
          </div>
        {/if}
      {:else if dialog.kind === 'cap_add'}
        <div class="form-row">
          <label for="rd-cap">{tr('roles.cap_name')}</label>
          <input class="field mono" id="rd-cap" required minlength="2" maxlength="60" pattern="[a-z0-9_\-]+" autocomplete="off" bind:value={dialog.cap} />
          <span class="hint">{tr('roles.cap_add_hint')}</span>
        </div>
      {:else if dialog.kind === 'cap_remove'}
        <div class="form-row">
          <label for="rd-cap">{tr('roles.cap')}</label>
          <Combobox id="rd-cap" items={removable} bind:value={dialog.cap} placeholder={tr('common.choose')} />
          {#if dialog.cap}<span class="hint">{capInUse(dialog.cap).length ? tr('roles.cap_in_roles', { roles: capInUse(dialog.cap).join(', ') }) : tr('roles.cap_in_no_role')}</span>{/if}
        </div>
      {/if}
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (dialog = null)}>{tr('common.cancel')}</button>
      {#if dialog.kind === 'delete' || dialog.kind === 'cap_remove'}
        <button class="btn danger" type="submit" form="roles-dialog" id="rd-confirm" disabled={busy || (dialog.kind === 'delete' && role.users > 0 && !dialog.replacement) || (dialog.kind === 'cap_remove' && !dialog.cap)}>{dialog.kind === 'delete' ? tr('common.delete') : tr('common.remove')}</button>
      {:else}
        <button class="btn primary" type="submit" form="roles-dialog" id="rd-confirm" disabled={busy}>{dialog.kind === 'rename' ? tr('roles.rename') : dialog.kind === 'cap_add' ? tr('roles.create_cap') : tr('roles.create_role')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}
