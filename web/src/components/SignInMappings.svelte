<script>
  import { tr } from '../lib/i18n.js';
  // The permissions of the accounts that sign in through the identity provider: which group
  // or role gives which right. Entries are picked from the directory where it is read, or
  // typed in; a picked entry follows its group or role by id.
  import { onMount } from 'svelte';
  import { get, post, del } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { shortPath } from '../lib/format.js';
  import { rightText, claimKind } from '../lib/settings.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Combobox from './Combobox.svelte';

  // oidc: the view of the sign-in settings; groups: the site groups; rights: the rights to choose from.
  let { oidc, groups, rights } = $props();

  let mappings = $state([]);
  let suggestions = $state([]);
  let directory = $state(null); // { entries, missing } or { error }
  let adding = $state(false);
  let manual = $state(false);
  let entry = $state({ picked: '', type: '', value: '', include_children: true, right: 'read', group_id: '' });
  let busy = $state(false);

  const profile = $derived(oidc.config.profile);
  // The directory is asked once the connection is known to work.
  const reads = $derived(!!oidc.directory && (oidc.enabled || !!oidc.last_check?.ok));
  const kinds = $derived(profile === 'keycloak' ? ['group', 'realm-role', 'client-role'] : profile === 'entra' ? ['group', 'app-role'] : []);
  const global = (right) => right === 'repository' || right === 'sysadmin';
  const statusOf = (m) => (m.kc_missing ? 'orphaned' : m.source === 'directory' ? 'linked' : 'name');
  const statusKind = { linked: 'ok', name: '', orphaned: 'error' };

  const columns = [
    { key: 'kc_type', label: tr('signin_mappings.kind'), text: (r) => claimKind(r.kc_type) || '–', filter: tr('signin_mappings.all_kinds') },
    { key: 'claim_value', label: tr('signin_mappings.name_or_path'), strong: true, wide: true, custom: true },
    { key: 'right', label: tr('signin_mappings.permission'), text: (r) => rightText(r.right) + (global(r.right) ? '' : ' · ' + (r.group_id ? groups.find((g) => g.id === r.group_id)?.name || '?' : tr('settings.all_site_groups'))) },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => tr('signin_mappings.status_' + statusOf(r)), sort: (r) => statusOf(r) }
  ];

  async function load() {
    try {
      const m = await get('/api/mappings');
      mappings = m.mappings;
      suggestions = m.suggestions;
    } catch (err) {
      fail(err);
    }
  }
  async function loadDirectory() {
    if (!reads) return (directory = null);
    try {
      directory = await get('/api/directory');
      await load(); // renamed or deleted groups and roles were just taken over
    } catch (err) {
      directory = { error: err.message };
    }
  }
  onMount(load);
  // Read again whenever the directory was synchronised or switched on.
  $effect(() => {
    oidc.last_sync?.at;
    if (reads) loadDirectory();
    else directory = null;
  });

  const picks = $derived((directory?.entries || []).map((e) => ({ value: `${e.type}|${e.id}`, label: e.name, display: shortPath(e.name, 46), tag: claimKind(e.type), hint: e.description || '' })));
  const pickedType = $derived(manual ? entry.type : entry.picked.split('|')[0]);
  const isGroup = $derived(pickedType === 'group' || (manual && !entry.type && entry.value.startsWith('/')));
  const complete = $derived((manual ? entry.value.trim() !== '' : entry.picked !== '') && !!entry.right);

  function open() {
    entry = { picked: '', type: kinds[0] || '', value: '', include_children: true, right: 'read', group_id: '' };
    manual = !reads;
    adding = true;
  }

  async function add(e) {
    e.preventDefault();
    const body = { right: entry.right, group_id: global(entry.right) || !entry.group_id ? null : entry.group_id, include_children: isGroup && entry.include_children };
    if (manual) {
      // Entra puts the ids of groups into the token; everywhere else the name counts.
      const byID = profile === 'entra' && entry.type === 'group';
      Object.assign(body, { source: 'manual', kc_type: entry.type, claim_value: entry.value.trim(), kc_id: byID ? entry.value.trim().toLowerCase() : '' });
    } else {
      const [type, ...id] = entry.picked.split('|');
      Object.assign(body, { source: 'directory', kc_type: type, kc_id: id.join('|') });
    }
    busy = true;
    try {
      await post('/api/mappings', body);
      toast(tr('settings.mapping_added'));
      adding = false;
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function remove(row) {
    if (!(await confirmAction({ title: tr('signin_mappings.remove_title'), message: tr('signin_mappings.remove_question', { name: row.claim_value, right: rightText(row.right) }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/mappings/${row.id}`);
      toast(tr('settings.mapping_removed'));
      await load();
    } catch (err) {
      fail(err);
    }
  }
</script>

<div class="section" id="signin-mappings">
  <div class="section-head">
    <h2>{tr('signin_mappings.title')}</h2>
    <button class="btn primary" type="button" id="mapping-add" onclick={open}>{tr('signin_mappings.add')}</button>
  </div>
  {#if directory?.error}
    <p class="table-note"><span class="badge error">{tr('signin_settings.directory')}</span> <span>{directory.error}</span></p>
  {/if}
  <DataTable rows={mappings} {columns} sortKey="claim_value" searchPlaceholder={tr('settings.search_mapping')} empty={tr('settings.no_mappings')}>
    {#snippet cell(row, col)}
      {#if col.key === 'status'}
        <span class="badge {statusKind[statusOf(row)]}" data-status={statusOf(row)}>{tr('signin_mappings.status_' + statusOf(row))}</span>
      {:else}
        <span class="cell-clip strong" title={row.claim_value}>{shortPath(row.claim_value, 60)}</span>{#if (row.kc_type === 'group' || (!row.kc_type && row.claim_value.startsWith('/'))) && !row.include_children} <span class="muted">{tr('signin_mappings.without_children')}</span>{/if}
      {/if}
    {/snippet}
    {#snippet actions(row)}
      <button class="btn small danger" type="button" onclick={() => remove(row)}>{tr('common.remove')}</button>
    {/snippet}
  </DataTable>
</div>

{#if adding}
  <Dialog title={tr('signin_mappings.add_title')} size="m" onclose={() => (adding = false)}>
    <form class="form" id="mapping-form" onsubmit={add}>
      {#if reads}
        <div class="chips segmented" role="group" id="mapping-mode">
          <button class="chip" class:active={!manual} type="button" onclick={() => (manual = false)}>{tr('signin_mappings.from_directory')}</button>
          <button class="chip" class:active={manual} type="button" onclick={() => (manual = true)}>{tr('signin_mappings.manual')}</button>
        </div>
      {/if}
      {#if !manual}
        <div class="form-row">
          <label for="map-value">{tr('signin_mappings.entry')}</label>
          <Combobox id="map-value" items={picks} bind:value={entry.picked} placeholder={tr('signin_mappings.search_entry')} />
        </div>
      {:else}
        {#if kinds.length}
          <div class="form-row">
            <span class="label">{tr('signin_mappings.kind')}</span>
            <div class="chips segmented" role="group" id="mapping-kind">
              {#each kinds as k (k)}
                <button class="chip" class:active={entry.type === k} type="button" data-kind={k} onclick={() => (entry.type = k)}>{claimKind(k)}</button>
              {/each}
            </div>
          </div>
        {/if}
        <div class="form-row">
          <label for="map-manual">{profile === 'entra' && entry.type === 'group' ? tr('signin_mappings.object_id') : tr('signin_mappings.name_or_path')}</label>
          {#if kinds.length}
            <input class="field" id="map-manual" autocomplete="off" bind:value={entry.value} />
          {:else}
            <Combobox id="map-manual" items={suggestions.map((v) => ({ value: v, label: v }))} bind:value={entry.value} allowCustom placeholder={tr('settings.token_role_or_group')} />
          {/if}
        </div>
      {/if}
      {#if isGroup && profile !== 'entra'}
        <label class="check"><input type="checkbox" id="map-children" bind:checked={entry.include_children} /> {tr('signin_mappings.include_children')}</label>
      {/if}
      <div class="form-grid">
        <div class="form-row">
          <label for="map-right">{tr('signin_mappings.permission')}</label>
          <Combobox id="map-right" items={rights} bind:value={entry.right} placeholder={tr('settings.right')} />
        </div>
        <div class="form-row">
          <label for="map-group">{tr('common.site_group')}</label>
          <Combobox id="map-group" items={groups.map((g) => ({ value: g.id, label: g.name }))} bind:value={entry.group_id} placeholder={tr('settings.all_site_groups')} disabled={global(entry.right)} />
        </div>
      </div>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (adding = false)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="mapping-form" id="mapping-save" disabled={busy || !complete}>{tr('settings.add')}</button>
    {/snippet}
  </Dialog>
{/if}
