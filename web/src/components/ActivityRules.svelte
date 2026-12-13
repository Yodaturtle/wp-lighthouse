<script>
  import { tr, locale } from '../lib/i18n.js';
  // Rules that turn the activity of sites into notifications: which sites, areas and accounts,
  // how and to whom. Everything is logged either way; the rules only pick out what is reported.
  import { onMount } from 'svelte';
  import { get, post, put, del } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';
  import MultiChoice from './MultiChoice.svelte';

  let rules = $state(null);
  let actors = $state([]);
  let cats = $state([]);
  let groups = $state([]);
  let sites = $state([]);
  let central = $state(false);
  let edit = $state(null);
  let busy = $state(false);

  async function load() {
    try {
      const res = await get('/api/activity/rules');
      rules = res.rules || [];
      actors = res.actors || [];
      cats = res.cats || [];
      groups = res.groups || [];
      sites = res.sites || [];
      central = !!res.central;
    } catch (err) {
      rules = rules || [];
      fail(err);
    }
  }
  onMount(load);

  const scopes = [
    { value: 'all', label: tr('activity.scope_all') },
    { value: 'groups', label: tr('activity.scope_groups') },
    { value: 'sites', label: tr('activity.scope_sites') }
  ];
  const groupScopes = [
    { value: 'groups', label: tr('activity.scope_group') },
    { value: 'sites', label: tr('activity.scope_sites') }
  ];
  const groupName = (id) => groups.find((g) => g.id === id)?.name || '#' + id;
  const owners = $derived([...(central ? [{ value: '0', label: tr('activity.owner_central') }] : []), ...groups.map((g) => ({ value: String(g.id), label: g.name })).sort((a, b) => a.label.localeCompare(b.label, locale))]);
  const userModes = [
    { value: 'only', label: tr('activity.users_only') },
    { value: 'except', label: tr('activity.users_except') }
  ];
  const deliveries = [
    { value: 'now', label: tr('activity.delivery_now') },
    { value: 'bell', label: tr('activity.delivery_bell') },
    { value: 'daily', label: tr('activity.delivery_daily') }
  ];
  const hours = Array.from({ length: 24 }, (_, h) => ({ value: String(h), label: tr('activity.hour', { hour: String(h).padStart(2, '0') }) }));
  const groupItems = $derived(groups.map((g) => ({ value: String(g.id), label: g.name })).sort((a, b) => a.label.localeCompare(b.label, locale)));
  const siteItems = $derived(
    sites
      .filter((s) => !edit?.group_id || s.group_id === edit.group_id)
      .map((s) => ({ value: s.id, label: s.name, hint: groupName(s.group_id) }))
      .sort((a, b) => a.label.localeCompare(b.label, locale))
  );
  const actorItems = $derived(actors.map((a) => ({ value: a, label: a })));

  const catText = (r) => (r.cats.length ? r.cats.map((c) => tr('activity.cat_' + c)).join(', ') : tr('activity.all_cats'));
  const scopeText = (r) => {
    if (r.scope === 'groups') return r.groups.map(groupName).join(', ');
    if (r.scope === 'sites') return r.sites.length === 1 ? sites.find((s) => s.id === r.sites[0])?.name || r.sites[0] : tr('activity.n_sites', { count: r.sites.length });
    return tr('activity.scope_all');
  };
  const userText = (r) => (r.users_mode === 'only' ? tr('activity.only_list', { list: r.users.join(', ') }) : r.users_mode === 'except' ? tr('activity.except_list', { list: r.users.join(', ') }) : tr('common.all_users'));
  const deliveryText = (r) => (r.delivery === 'daily' ? tr('activity.daily_at', { hour: String(r.hour).padStart(2, '0') }) : tr('activity.delivery_' + r.delivery));

  const columns = [
    { key: 'name', label: tr('common.name'), strong: true, text: (r) => r.name || tr('activity.rule_default') },
    { key: 'owner', label: tr('activity.owner'), text: (r) => (r.group_id ? groupName(r.group_id) : tr('activity.owner_central')) },
    { key: 'scope', label: tr('common.sites'), text: scopeText },
    { key: 'cats', label: tr('activity.col_cat'), text: catText },
    { key: 'users', label: tr('activity.col_actor'), text: userText },
    { key: 'delivery', label: tr('activity.delivery'), text: deliveryText },
    { key: 'enabled', label: tr('common.status'), custom: true, text: (r) => (r.enabled ? tr('common.active') : tr('common.inactive')) }
  ];

  function create() {
    const owner = central ? 0 : Number(owners[0]?.value || 0);
    edit = { id: 0, name: '', enabled: true, group_id: owner, scope: owner ? 'groups' : 'all', groups: owner ? [owner] : [], sites: [], cats: [], users_mode: '', users: [], skip_lighthouse: true, delivery: 'now', hour: 7, recipients: '', byUsers: false, ownRecipients: false };
  }
  function setOwner(v) {
    const owner = Number(v);
    edit = { ...edit, group_id: owner, scope: owner ? 'groups' : edit.scope, groups: owner ? [owner] : [], sites: owner ? edit.sites.filter((id) => sites.find((s) => s.id === id)?.group_id === owner) : edit.sites };
  }
  function open(r) {
    edit = { ...r, name: r.name || tr('activity.rule_default'), groups: [...r.groups], sites: [...r.sites], cats: [...r.cats], users: [...r.users], byUsers: !!r.users_mode, ownRecipients: !!r.recipients };
  }
  function toggleCat(c) {
    edit.cats = edit.cats.includes(c) ? edit.cats.filter((x) => x !== c) : [...edit.cats, c];
  }

  async function save(e) {
    e.preventDefault();
    busy = true;
    const body = {
      name: edit.name, enabled: edit.enabled, group_id: edit.group_id, scope: edit.scope, groups: edit.group_id ? [edit.group_id] : edit.groups.map(Number), sites: edit.sites, cats: edit.cats,
      users_mode: edit.byUsers ? edit.users_mode || 'only' : '', users: edit.byUsers ? edit.users : [], skip_lighthouse: edit.skip_lighthouse,
      delivery: edit.delivery, hour: Number(edit.hour), recipients: edit.ownRecipients ? edit.recipients : ''
    };
    try {
      if (edit.id) await put(`/api/activity/rules/${edit.id}`, body);
      else await post('/api/activity/rules', body);
      toast(tr('common.saved'));
      edit = null;
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function remove(r) {
    if (!(await confirmAction({ title: tr('common.remove'), message: tr('activity.rule_remove_question', { name: r.name || tr('activity.rule_default') }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/activity/rules/${r.id}`);
      toast(tr('activity.rule_removed'));
      edit = null;
      await load();
    } catch (err) {
      fail(err);
    }
  }
</script>

<div class="section" id="activity-rules">
  <div class="table-title"><h2>{tr('activity.rules_title')}</h2></div>
  <DataTable rows={rules || []} {columns} loading={rules === null} sortKey="name" searchPlaceholder={tr('activity.rules_search')} empty={tr('activity.rules_none')} onrow={open}>
    {#snippet cell(row)}
      <span class="badge {row.enabled ? 'ok' : ''}">{row.enabled ? tr('common.active') : tr('common.inactive')}</span>
    {/snippet}
    {#snippet tools()}
      <span class="spacer"></span>
      <button class="btn primary" type="button" id="activity-rule-add" onclick={create}>{tr('activity.rule_add')}</button>
    {/snippet}
  </DataTable>
</div>

{#if edit}
  <Dialog title={edit.id ? edit.name || tr('activity.rule_default') : tr('activity.rule_add')} size="m" onclose={() => (edit = null)}>
    <form class="form" id="activity-rule-form" onsubmit={save}>
      <div class="form-row">
        <label for="ar-name">{tr('common.name')}</label>
        <input class="field" id="ar-name" required maxlength="120" autocomplete="off" bind:value={edit.name} />
      </div>
      <label class="check"><input type="checkbox" id="ar-enabled" bind:checked={edit.enabled} /> {tr('activity.rule_enabled')}</label>
      {#if owners.length > 1}
        <div class="form-row">
          <label for="ar-owner">{tr('activity.owner')}</label>
          <Combobox id="ar-owner" items={owners} value={String(edit.group_id)} onchange={setOwner} />
        </div>
      {/if}
      <div class="form-row">
        <label for="ar-scope">{tr('common.sites')}</label>
        <Combobox id="ar-scope" items={edit.group_id ? groupScopes : scopes} bind:value={edit.scope} />
      </div>
      {#if edit.scope === 'groups' && !edit.group_id}
        <div class="form-row">
          <label for="ar-groups">{tr('activity.scope_groups')}</label>
          <MultiChoice id="ar-groups" value={edit.groups.map(String)} items={groupItems} onchange={(v) => (edit.groups = v)} />
        </div>
      {:else if edit.scope === 'sites'}
        <div class="form-row">
          <label for="ar-sites">{tr('activity.scope_sites')}</label>
          <MultiChoice id="ar-sites" value={edit.sites} items={siteItems} onchange={(v) => (edit.sites = v)} />
        </div>
      {/if}
      <fieldset class="form-row">
        <legend>{tr('activity.col_cat')}</legend>
        <div class="check-grid" id="ar-cats">
          {#each cats as c (c)}
            <label class="check"><input type="checkbox" data-cat={c} checked={edit.cats.includes(c)} onchange={() => toggleCat(c)} /> {tr('activity.cat_' + c)}</label>
          {/each}
        </div>
        <p class="hint">{tr('activity.cats_none_all')}</p>
      </fieldset>
      <label class="check"><input type="checkbox" id="ar-by-users" bind:checked={edit.byUsers} /> {tr('activity.by_users')}</label>
      {#if edit.byUsers}
        <div class="form-row">
          <label for="ar-users-mode">{tr('activity.users_mode')}</label>
          <Combobox id="ar-users-mode" items={userModes} value={edit.users_mode || 'only'} onchange={(v) => (edit.users_mode = v)} />
        </div>
        <div class="form-row">
          <label for="ar-users">{tr('activity.wp_users')}</label>
          <MultiChoice id="ar-users" value={edit.users} items={actorItems} allowCustom onchange={(v) => (edit.users = v)} />
        </div>
      {/if}
      <label class="check"><input type="checkbox" id="ar-skip-lighthouse" bind:checked={edit.skip_lighthouse} /> {tr('activity.skip_lighthouse')}</label>
      <div class="form-row">
        <label for="ar-delivery">{tr('activity.delivery')}</label>
        <Combobox id="ar-delivery" items={deliveries} bind:value={edit.delivery} />
      </div>
      {#if edit.delivery === 'daily'}
        <div class="form-row">
          <label for="ar-hour">{tr('activity.daily_hour')}</label>
          <Combobox id="ar-hour" items={hours} value={String(edit.hour)} onchange={(v) => (edit.hour = Number(v))} />
        </div>
      {/if}
      {#if edit.delivery !== 'bell'}
        <label class="check"><input type="checkbox" id="ar-own-recipients" bind:checked={edit.ownRecipients} /> {tr('activity.own_recipients')}</label>
        {#if edit.ownRecipients}
          <div class="form-row">
            <label for="ar-recipients">{tr('settings.recipients')}</label>
            <input class="field" id="ar-recipients" required autocomplete="off" placeholder={tr('mail_settings.ph_recipients')} bind:value={edit.recipients} />
          </div>
        {/if}
      {/if}
    </form>
    {#snippet footer()}
      {#if edit.id}
        <button class="btn danger" type="button" id="ar-remove" onclick={() => remove(edit)}>{tr('common.remove')}</button>
        <span class="spacer"></span>
      {/if}
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="activity-rule-form" id="ar-save" disabled={busy}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
