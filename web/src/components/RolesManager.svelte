<script>
  // The roles and capabilities of a site themselves: create, copy, rename and delete roles,
  // create capabilities and remove them, one or many at once.
  import { tr } from '../lib/i18n.js';
  import { untrack } from 'svelte';
  import { manyCheck } from '../lib/app.svelte.js';
  import { noZero } from '../lib/format.js';
  import { capLabel, groupLabel } from '../lib/roles.js';
  import Combobox from './Combobox.svelte';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';

  // run(steps, done) sends changes one after the other and resolves to true when all went through.
  let { data, busy = false, run, severalCaps = false } = $props();

  let pickedRoles = $state([]);
  let pickedCaps = $state([]);
  let dialog = $state(null); // { kind: 'create' | 'rename' | 'delete' | 'cap_add' | 'cap_remove', ... }

  // What is gone from the site does not stay chosen.
  $effect(() => {
    const roles = new Set(data.roles.map((r) => r.key));
    const caps = new Set(data.caps.map((c) => c.cap));
    untrack(() => {
      if (pickedRoles.some((k) => !roles.has(k))) pickedRoles = pickedRoles.filter((k) => roles.has(k));
      if (pickedCaps.some((c) => !caps.has(c))) pickedCaps = pickedCaps.filter((c) => caps.has(c));
    });
  });

  const roleRows = $derived(data.roles.map((r) => ({ ...r, id: r.key })));
  const chosen = $derived(data.roles.filter((r) => pickedRoles.includes(r.key)));
  const deletable = (r) => !r.protected && !r.default;
  const toDelete = $derived(chosen.filter(deletable));
  const deleteHint = $derived(chosen.some((r) => r.protected) ? tr('roles.admin_not_deletable') : chosen.some((r) => r.default) ? tr('roles.default_not_deletable') : '');
  const roleColumns = [
    { key: 'name', label: tr('roles.display_name'), strong: true, custom: true },
    { key: 'key', label: tr('roles.key') },
    { key: 'users', label: tr('roles.col_users'), num: true, sort: (r) => r.users },
    { key: 'caps', label: tr('roles.caps_count'), num: true, text: (r) => r.caps.length, sort: (r) => r.caps.length }
  ];

  // Every capability with the groups it stands in and the roles that have it.
  const capRows = $derived.by(() => {
    const groups = new Map();
    for (const g of data.groups.filter((x) => x.parent)) {
      for (const cap of g.caps) groups.set(cap, [...(groups.get(cap) || []), groupLabel(g)]);
    }
    const holders = new Map();
    for (const r of data.roles) for (const cap of r.caps) holders.set(cap, [...(holders.get(cap) || []), r.name]);
    return data.caps.map((c) => ({ ...c, id: c.cap, label: capLabel(c.cap), groups: groups.get(c.cap) || [], roles: holders.get(c.cap) || [] }));
  });
  const capColumns = [
    { key: 'label', label: tr('roles.readable'), strong: true, custom: true },
    { key: 'cap', label: tr('roles.col_technical') },
    { key: 'groups', label: tr('roles.col_group'), text: (r) => r.groups.join(', '), filter: { all: tr('roles.all_groups'), values: (r) => r.groups } },
    { key: 'roles', label: tr('roles.col_roles'), text: (r) => r.roles.join(', '), filter: { all: tr('roles.all_roles'), values: (r) => (r.roles.length ? r.roles : ['']), none: tr('roles.in_no_role') } }
  ];

  // A key for a new role from its name, like WordPress forms one.
  const keyFrom = (name) =>
    name
      .toLowerCase()
      .normalize('NFD')
      .replace(/[\u0300-\u036f]/g, '')
      .replace(/ß/g, 'ss')
      .replace(/[^a-z0-9_-]+/g, '_')
      .replace(/^_+|_+$/g, '')
      .slice(0, 40);

  const roleItems = $derived(data.roles.map((r) => ({ value: r.key, label: r.name, hint: r.key })));
  function openCreate(from = null) {
    dialog = { kind: 'create', name: from ? tr('roles.copy_name', { name: from.name }) : '', key: from ? keyFrom(tr('roles.copy_name', { name: from.name })) : '', keyTouched: false, from: from?.key || '' };
  }
  const openRename = (role) => (dialog = { kind: 'rename', role, name: role.name });
  const openDelete = () => (dialog = { kind: 'delete', roles: toDelete, replacement: '', check: '' });
  const openRemove = () => (dialog = { kind: 'cap_remove', caps: [...pickedCaps].sort((a, b) => a.localeCompare(b)), check: false });

  const withUsers = $derived(dialog?.kind === 'delete' && dialog.roles.some((r) => r.users > 0));
  const affected = $derived(dialog?.kind === 'cap_remove' ? data.roles.map((r) => ({ name: r.name, count: dialog.caps.filter((c) => r.caps.includes(c)).length })).filter((r) => r.count) : []);
  const many = $derived(dialog?.kind === 'cap_remove' ? manyCheck(dialog.caps.length) : '');

  async function submit(e) {
    e?.preventDefault();
    const d = dialog;
    let steps = [];
    let done = '';
    if (d.kind === 'create') steps = [['roles.create', { key: d.key || keyFrom(d.name), name: d.name.trim(), copy_from: d.from }]];
    else if (d.kind === 'rename') steps = [['roles.save', { role: d.role.key, name: d.name.trim(), add: [], remove: [] }]];
    else if (d.kind === 'delete') {
      steps = d.roles.map((r) => ['roles.delete', { role: r.key, replacement: r.users ? d.replacement : '' }]);
      done = tr('roles.deleted_n', { count: d.roles.length });
    } else if (d.kind === 'cap_add') steps = [['roles.cap_add', { cap: d.cap.trim() }]];
    else {
      steps = severalCaps ? [['roles.cap_remove', { caps: d.caps }]] : d.caps.map((cap) => ['roles.cap_remove', { cap }]);
      done = tr('roles.removed_done', { count: d.caps.length });
    }
    if (await run(steps, done)) dialog = null;
  }
  const title = $derived(
    !dialog
      ? ''
      : dialog.kind === 'create'
        ? dialog.from
          ? tr('roles.copy_title', { name: data.roles.find((r) => r.key === dialog.from)?.name || '' })
          : tr('roles.new_role')
        : dialog.kind === 'rename'
          ? tr('roles.rename_title', { name: dialog.role.name })
          : dialog.kind === 'delete'
            ? tr('roles.delete_roles_title', { count: dialog.roles.length })
            : dialog.kind === 'cap_add'
              ? tr('roles.own_cap')
              : tr('roles.remove_caps_title', { count: dialog.caps.length })
  );
  const blocked = $derived(busy || (dialog?.kind === 'delete' && withUsers && !dialog.replacement) || (!!many && !dialog?.check));
</script>

<div class="roles-manager" id="roles-manager">
  <section class="roles-part" id="roles-table">
    <div class="roles-part-head">
      <h3>{tr('roles.roles')}</h3>
      <div class="roles-part-actions" role="toolbar" aria-label={tr('roles.actions')}>
        <button class="btn" type="button" id="roles-new" disabled={busy} onclick={() => openCreate()}>{tr('roles.new_role')}</button>
        <button class="btn" type="button" id="roles-copy" disabled={busy || chosen.length !== 1} onclick={() => openCreate(chosen[0])}>{tr('roles.copy')}</button>
        <button class="btn" type="button" id="roles-rename" disabled={busy || chosen.length !== 1} onclick={() => openRename(chosen[0])}>{tr('roles.rename')}</button>
        <button class="btn danger" type="button" id="roles-delete" disabled={busy || !chosen.length || !!deleteHint} title={deleteHint} onclick={openDelete}>{noZero(tr('roles.delete_n', { n: chosen.length }))}</button>
      </div>
    </div>
    <DataTable rows={roleRows} columns={roleColumns} sortKey="name" bind:selected={pickedRoles} searchPlaceholder={tr('roles.search_roles')} count={[tr('roles.one'), tr('roles.roles')]}>
      {#snippet cell(row)}
        <span class="strong">{row.name}</span>{#if row.default}{' '}<span class="badge">{tr('roles.standard')}</span>{/if}
      {/snippet}
    </DataTable>
  </section>

  <section class="roles-part" id="caps-table">
    <div class="roles-part-head">
      <h3>{tr('roles.caps_title')}</h3>
      <div class="roles-part-actions" role="toolbar" aria-label={tr('roles.actions')}>
        <button class="btn" type="button" id="roles-cap-add" disabled={busy} onclick={() => (dialog = { kind: 'cap_add', cap: '' })}>{tr('roles.own_cap')}</button>
        <button class="btn danger" type="button" id="roles-cap-remove" disabled={busy || !pickedCaps.length} onclick={openRemove}>{noZero(tr('roles.remove_n', { n: pickedCaps.length }))}</button>
      </div>
    </div>
    <DataTable rows={capRows} columns={capColumns} sortKey="label" bind:selected={pickedCaps} selectable={(c) => c.removable} searchPlaceholder={tr('roles.search_caps')} count={[tr('roles.one_cap'), tr('roles.caps_title')]}>
      {#snippet cell(row)}
        <span class="strong" title={row.removable ? '' : tr('roles.fixed_cap')}>{row.label}</span>{#if row.custom}{' '}<span class="badge">{tr('roles.own')}</span>{/if}
      {/snippet}
    </DataTable>
  </section>
</div>

{#if dialog}
  <Dialog {title} size={dialog.kind === 'cap_remove' ? 'm' : 's'} onclose={() => (dialog = null)}>
    <form class="form" id="roles-dialog" onsubmit={submit}>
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
        <p class="hint">{tr('roles.key_stays', { key: dialog.role.key })}</p>
      {:else if dialog.kind === 'delete'}
        <ul class="plain-list">
          {#each dialog.roles as r (r.key)}<li><span class="strong">{r.name}</span> <span class="muted">{r.key} · {tr('roles.users_n', { count: r.users })}</span></li>{/each}
        </ul>
        {#if withUsers}
          <div class="form-row">
            <label for="rd-replacement">{tr('roles.roles_get_replacement')}</label>
            <Combobox id="rd-replacement" items={roleItems.filter((r) => !dialog.roles.some((x) => x.key === r.value))} bind:value={dialog.replacement} placeholder={tr('common.choose')} />
          </div>
        {/if}
      {:else if dialog.kind === 'cap_add'}
        <div class="form-row">
          <label for="rd-cap">{tr('roles.cap_name')}</label>
          <input class="field mono" id="rd-cap" required minlength="2" maxlength="60" pattern="[a-z0-9_\-]+" autocomplete="off" bind:value={dialog.cap} />
          <span class="hint">{tr('roles.cap_add_hint')}</span>
        </div>
      {:else}
        <div class="form-row">
          <span class="label">{tr('roles.affected_roles')}</span>
          {#if affected.length}
            <ul class="plain-list" id="rd-affected">
              {#each affected as r (r.name)}<li>{tr('roles.affected_role', r)}</li>{/each}
            </ul>
          {:else}
            <span class="muted">{tr('roles.cap_in_no_role')}</span>
          {/if}
        </div>
        <div class="form-row">
          <span class="label">{tr('roles.caps_title')}</span>
          <ul class="plain-list scroll" id="rd-caps">
            {#each dialog.caps as cap (cap)}<li>{capLabel(cap)} <span class="muted">{cap}</span></li>{/each}
          </ul>
        </div>
        {#if many}<label class="check"><input type="checkbox" id="rd-check" bind:checked={dialog.check} /> {many}</label>{/if}
      {/if}
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (dialog = null)}>{tr('common.cancel')}</button>
      {#if dialog.kind === 'delete' || dialog.kind === 'cap_remove'}
        <button class="btn danger" type="submit" form="roles-dialog" id="rd-confirm" disabled={blocked}>{dialog.kind === 'delete' ? tr('common.delete') : tr('common.remove')}</button>
      {:else}
        <button class="btn primary" type="submit" form="roles-dialog" id="rd-confirm" disabled={busy}>{dialog.kind === 'rename' ? tr('roles.rename') : dialog.kind === 'cap_add' ? tr('roles.create_cap') : tr('roles.create_role')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}
