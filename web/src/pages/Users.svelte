<script>
  import { tr, locale } from '../lib/i18n.js';
  // WordPress users across all sites: who has which role where. Every site is read live with its
  // own command; this view lays the answers on top of each other and runs changes site by site.
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { manage } from '../lib/actions.js';
  import DataTable from '../components/DataTable.svelte';
  import { personMenu } from '../lib/menus.js';
  import Dialog from '../components/Dialog.svelte';
  import Combobox from '../components/Combobox.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';

  let sites = $state([]); // sites whose users may be managed from here
  let skipped = $state(0); // paired sites without the capability or the right
  let read = $state({}); // site id -> { users, roles, error }
  let loading = $state(true);
  let roleFilter = $state([]);
  let siteFilter = $state([]);
  let person = $state(null); // key of the open person
  let picked = $state([]); // site ids chosen in the dialog
  let action = $state(null); // { kind: 'add' | 'role' | 'remove', ... }
  let busy = $state(false);
  let results = $state(null); // [{ site, ok, message }]

  const PER_SITE = 1000;

  async function readSite(site) {
    const users = [];
    let roles = [];
    try {
      for (let page = 1; users.length < PER_SITE; page++) {
        // overview: the site lists only the accounts with the roles chosen in its connector settings.
        const res = await manage(site.id, 'users.list', { page, per_page: 100, overview: true });
        users.push(...res.items);
        roles = res.roles || roles;
        if (page >= (res.pages || 1)) break;
      }
      read[site.id] = { users, roles, error: '' };
    } catch (err) {
      read[site.id] = { users: [], roles: [], error: err.message };
    }
  }

  // A few sites at a time: enough to be quick, few enough not to open dozens of connections.
  async function readAll(list) {
    const queue = [...list];
    await Promise.all(Array.from({ length: Math.min(4, queue.length) }, async () => {
      while (queue.length) await readSite(queue.shift());
    }));
  }

  async function load() {
    loading = true;
    try {
      const all = await get('/api/sites');
      const paired = all.filter((s) => s.status === 'paired');
      sites = paired.filter((s) => s.caps?.includes('users') && s.level >= 3).sort((a, b) => a.name.localeCompare(b.name, locale));
      skipped = paired.length - sites.length;
      read = {};
      await readAll(sites);
    } catch (err) {
      fail(err);
    }
    loading = false;
  }
  onMount(load);

  const done = $derived(sites.filter((s) => read[s.id]).length);
  const failed = $derived(sites.filter((s) => read[s.id]?.error));
  const roleNames = $derived.by(() => {
    const names = {};
    for (const s of sites) for (const r of read[s.id]?.roles || []) names[r.key] ??= r.name;
    return names;
  });
  const roleName = (key) => roleNames[key] || key;



  // One person is one e-mail address; accounts without an address go by their user name.
  const people = $derived.by(() => {
    const byKey = new Map();
    for (const s of sites) {
      for (const u of read[s.id]?.users || []) {
        // The connector's own service account belongs to the connection, not to a person.
        if (u.tech) continue;
        const key = (u.email || '').trim().toLowerCase() || 'login:' + u.login.toLowerCase();
        let p = byKey.get(key);
        if (!p) byKey.set(key, (p = { key, email: u.email || '', name: u.name || u.login, entries: [] }));
        if (!p.name && u.name) p.name = u.name;
        p.entries.push({ site: s, user: u });
      }
    }
    return [...byKey.values()].map((p) => {
      const counts = {};
      for (const e of p.entries) for (const r of e.user.roles.length ? e.user.roles : ['']) counts[r] = (counts[r] || 0) + 1;
      return { ...p, logins: [...new Set(p.entries.map((e) => e.user.login))], roles: counts, admin: !!counts.administrator };
    });
  });
  $effect(() => {
    app.people = people.map((p) => ({ name: p.name, email: p.email, logins: p.logins, sites: p.entries.length }));
  });
  const rolesText = (p) => Object.entries(p.roles).sort((a, b) => b[1] - a[1]).map(([k, n]) => `${k ? roleName(k) : tr('common.no_role')}${p.entries.length > 1 ? ` (${n})` : ''}`).join(', ');
  const rows = $derived(people.filter((p) => (!roleFilter.length || roleFilter.some((r) => p.roles[r])) && (!siteFilter.length || p.entries.some((e) => siteFilter.includes(e.site.id)))));
  const roleItems = $derived([...Object.keys(roleNames).map((k) => ({ value: k, label: roleNames[k] })).sort((a, b) => a.label.localeCompare(b.label, locale))]);
  const siteItems = $derived(sites.map((s) => ({ value: s.id, label: s.name })));
  const columns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'email', label: tr('common.email'), text: (r) => r.email || '–' },
    { key: 'logins', label: tr('common.username'), clip: '220px', text: (r) => r.logins.join(', ') },
    { key: 'sites', label: tr('common.sites'), clip: '260px', text: (r) => r.entries.map((e) => e.site.name).sort((a, b) => a.localeCompare(b, locale)).join(', '), sort: (r) => r.entries.length },
    { key: 'roles', label: tr('users.roles'), clip: '320px', text: rolesText }
  ];

  const current = $derived(person ? people.find((p) => p.key === person) : null);
  const missing = $derived(current ? sites.filter((s) => read[s.id] && !read[s.id].error && !current.entries.some((e) => e.site.id === s.id)) : []);
  const entryColumns = [
    { key: 'site', label: tr('common.site'), strong: true, text: (r) => r.site.name },
    { key: 'login', label: tr('common.username'), text: (r) => r.user.login },
    { key: 'roles', label: tr('common.role'), text: (r) => (r.user.roles.length ? r.user.roles.map(roleName).join(', ') : tr('common.no_role')) }
  ];

  function open(p) {
    person = p.key;
    picked = [];
    action = null;
  }
  function close() {
    person = null;
    action = null;
  }

  // Roles every chosen site knows; a role that exists on one site only cannot be set on all.
  const commonRoles = (ids) => {
    const lists = ids.map((id) => (read[id]?.roles || []).map((r) => r.key));
    return lists.length ? lists[0].filter((k) => lists.every((l) => l.includes(k))).map((k) => ({ value: k, label: roleName(k) })) : [];
  };
  // People who have an account on every chosen site; they can take over content there.
  const heirs = (ids) => people.filter((p) => p.key !== person && ids.every((id) => p.entries.some((e) => e.site.id === id))).map((p) => ({ value: p.key, label: p.name, hint: p.email }));

  function startAdd(base) {
    // The sites report the display name only; its last word is taken as the surname.
    const words = base && base.name !== base.logins[0] ? base.name.trim().split(/\s+/) : [];
    const last_name = words.length > 1 ? words.pop() : '';
    action = { kind: 'add', sites: [], login: base?.logins[0] || '', email: base?.email || '', first_name: words.join(' '), last_name, role: '', notify: false, fresh: !base };
  }
  const startRole = () => (action = { kind: 'role', role: '' });
  const startRemove = () => (action = { kind: 'remove', mode: 'reassign', heir: '' });
  const toggle = (list, id) => (list.includes(id) ? list.filter((x) => x !== id) : [...list, id]);

  // Runs one command per site and collects what each site answered.
  async function runEach(targets, fn) {
    busy = true;
    const out = [];
    for (const t of targets) {
      try {
        const res = await fn(t);
        out.push({ site: t.site.name, ok: true, message: res?.message || tr('common.resolved_done') });
      } catch (err) {
        out.push({ site: t.site.name, ok: false, message: err.message });
        // Without a confirmed sign-in nothing further would work either.
        if (err.code === 'STEPUP_CANCELLED' || err.code === 'UNAUTHENTICATED') break;
      }
    }
    await readAll([...new Set(targets.map((t) => t.site))]);
    busy = false;
    const bad = out.filter((r) => !r.ok).length;
    // One site that went well needs no table; everything else shows what each site answered.
    results = out.length > 1 || bad ? out : null;
    action = null;
    picked = [];
    if (person && !people.some((p) => p.key === person)) person = null;
    toast(bad ? tr('users.done_on_n_of_out', { v: out.length - bad, out: out.length }) : out.length === 1 ? tr('common.resolved_done') : tr('users.done_on_out', { out: out.length }), bad ? 'error' : undefined);
  }

  async function submitAdd(e) {
    e.preventDefault();
    const targets = sites.filter((s) => action.sites.includes(s.id)).map((site) => ({ site }));
    if (!targets.length || !action.role) {
      fail({ message: !targets.length ? tr('users.choose_one_site') : tr('common.choose_role') });
      return;
    }
    // Sending e-mails always needs an explicit confirmation.
    if (action.notify) {
      const ok = await confirmAction({ title: tr('users.send_emails'), message: tr('users.credentials_question', { email: action.email, v: targets.length === 1 ? targets[0].site.name : tr('users.n_sites_each', { targets: targets.length }) }), action: tr('common.create_and_send') });
      if (!ok) return;
    }
    const a = action;
    await runEach(targets, (t) => manage(t.site.id, 'users.create', { login: a.login, email: a.email, first_name: a.first_name, last_name: a.last_name, role: a.role, notify: a.notify }));
  }

  const chosen = $derived(current ? current.entries.filter((e) => picked.includes(e.site.id)) : []);

  async function submitRole(e) {
    e.preventDefault();
    if (!action.role) {
      fail({ message: tr('common.choose_role') });
      return;
    }
    const role = action.role;
    await runEach(chosen, (t) => manage(t.site.id, 'users.update', { id: t.user.id, role }));
  }

  async function submitRemove(e) {
    e.preventDefault();
    const a = action;
    const heir = a.mode === 'reassign' ? people.find((p) => p.key === a.heir) : null;
    if (a.mode === 'reassign' && !heir) {
      fail({ message: tr('users.choose_heir') });
      return;
    }
    const ok = await confirmAction({
      title: tr('users.remove_user'),
      message: tr('users.delete_question', { name: current.name, v: chosen.length === 1 ? chosen[0].site.name : tr('users.n_sites_chosen', { chosen: chosen.length }), v2: heir ? tr('users.content_goes_to', { name: heir.name }) : tr('users.content_deleted_too') }),
      action: tr('common.delete'),
      danger: true
    });
    if (!ok) return;
    await runEach(chosen, (t) => manage(t.site.id, 'users.delete', { id: t.user.id, content: a.mode, reassign: heir ? heir.entries.find((x) => x.site.id === t.site.id).user.id : 0 }));
  }
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('common.users')}</h1><div class="sub">{tr('users.wordpress_accounts')}{#if sites.length}{tr('users.read_progress', { v: ' · ', done, sites: sites.length })}{/if}</div></div>
  <div class="page-actions">
    <button class="btn" type="button" disabled={loading} onclick={load}>{loading ? tr('users.reading') : tr('users.reread')}</button>
    <button class="btn primary" id="us-new" type="button" disabled={loading || !sites.length} onclick={() => { person = null; startAdd(null); }}>{tr('common.create_user')}</button>
  </div>
</div>

{#if failed.length}
  <div class="banner"><span>{tr('users.not_read', { join: failed.map((s) => `${s.name} (${read[s.id].error})`).join(' · ') })}</span></div>
{/if}

<div class="card">
  {#key app.route.query?.q}
  <DataTable {rows} {columns} find={app.route.query?.q || ''} rowKey={(r) => r.key} menu={personMenu} sortKey="name" searchPlaceholder={tr('users.search_hint')} loading={loading && !people.length ? tr('users.reading_sites') : false} empty={sites.length ? tr('common.no_users') : tr('users.no_users_right')} onrow={open} count={[tr('common.users'), tr('common.users')]} total={people.length}>
    {#snippet tools()}
      <div class="filter-field"><FilterSelect items={siteItems} bind:value={siteFilter} all={tr('common.all_sites')} /></div>
      <div class="filter-field"><FilterSelect items={roleItems} bind:value={roleFilter} all={tr('common.all_roles')} /></div>
    {/snippet}
  </DataTable>
  {/key}
</div>
{#if skipped}<p class="hint" style="margin-top: 10px">{tr('users.skipped_hint', { skipped, v: skipped === 1 ? tr('users.site_missing') : tr('users.sites_missing') })}</p>{/if}

{#if current && !action}
  <Dialog title={current.name} size="m" onclose={close} flush>
    <dl class="facts" style="padding: 14px 18px 4px">
      <dt>{tr('common.email')}</dt><dd>{current.email || '–'}</dd>
      <dt>{tr('common.sites')}</dt><dd>{tr('users.entries_of_sites', { entries: current.entries.length, sites: sites.length })}</dd>
    </dl>
    <DataTable rows={current.entries} columns={entryColumns} rowKey={(r) => r.site.id} bind:selected={picked} search={false} sortKey="site" />
    {#snippet footer()}
      <span class="muted" style="margin-right: auto">{picked.length ? tr('common.n_selected', { picked: picked.length }) : ''}</span>
      {#if missing.length}<button class="btn" type="button" onclick={() => startAdd(current)}>{tr('users.create_on_more_sites')}</button>{/if}
      <button class="btn" type="button" disabled={!picked.length} onclick={startRole}>{tr('users.change_role')}</button>
      <button class="btn danger" type="button" disabled={!picked.length} onclick={startRemove}>{tr('common.remove')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if action?.kind === 'add'}
  {@const offer = action.fresh ? sites.filter((s) => read[s.id] && !read[s.id].error) : missing}
  <Dialog title={action.fresh ? tr('common.create_user') : tr('users.create_name_on_more_sites', { name: current.name })} size="m" onclose={() => (action = null)}>
    <form class="form" id="us-form" onsubmit={submitAdd}>
      <div class="form-grid">
        <div class="form-row">
          <label for="us-login">{tr('common.username')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="us-login" autocomplete="off" required autofocus bind:value={action.login} />
        </div>
        <div class="form-row">
          <label for="us-email">{tr('common.email')}</label>
          <input class="field" id="us-email" type="email" autocomplete="off" required bind:value={action.email} />
        </div>
        <div class="form-row">
          <label for="us-first">{tr('common.first_name')}</label>
          <input class="field" id="us-first" autocomplete="off" bind:value={action.first_name} />
        </div>
        <div class="form-row">
          <label for="us-last">{tr('common.last_name')}</label>
          <input class="field" id="us-last" autocomplete="off" bind:value={action.last_name} />
        </div>
      </div>
      <div class="form-row">
        <div class="label">{tr('common.sites')}</div>
        <div class="check-list" id="us-sites" role="group" aria-label={tr('common.sites')}>
          {#each offer as s (s.id)}
            <label class="check"><input type="checkbox" value={s.id} checked={action.sites.includes(s.id)} onchange={() => { action.sites = toggle(action.sites, s.id); if (!commonRoles(action.sites).some((r) => r.value === action.role)) action.role = ''; }} /> {s.name}</label>
          {/each}
        </div>
      </div>
      <div class="form-row">
        <label for="us-role">{tr('common.role')}</label>
        <Combobox id="us-role" items={commonRoles(action.sites)} bind:value={action.role} placeholder={action.sites.length ? '' : tr('users.choose_sites_first')} disabled={!action.sites.length} />
      </div>
      <label class="check"><input type="checkbox" id="us-notify" bind:checked={action.notify} /> {tr('users.send_credentials')}</label>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (action = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="us-form" disabled={busy}>{busy ? tr('users.creating') : tr('users.create_v', { v: action.sites.length > 1 ? ` (${action.sites.length})` : '' })}</button>
    {/snippet}
  </Dialog>
{:else if action?.kind === 'role' && current}
  <Dialog title={tr('users.change_role_of', { name: current.name })} size="s" onclose={() => (action = null)}>
    <form class="form" id="us-form" onsubmit={submitRole}>
      <p>{chosen.map((e) => e.site.name).join(', ')}</p>
      <div class="form-row">
        <label for="us-role">{tr('users.new_role')}</label>
        <Combobox id="us-role" items={commonRoles(picked)} bind:value={action.role} />
      </div>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (action = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="us-form" disabled={busy}>{busy ? tr('common.saving') : tr('common.save')}</button>
    {/snippet}
  </Dialog>
{:else if action?.kind === 'remove' && current}
  <Dialog title={tr('users.remove_name', { name: current.name })} size="s" onclose={() => (action = null)}>
    <form class="form" id="us-form" onsubmit={submitRemove}>
      <p>{chosen.map((e) => e.site.name).join(', ')}</p>
      <label class="check"><input type="radio" name="us-mode" value="reassign" bind:group={action.mode} /> {tr('users.hand_over_content')}</label>
      {#if action.mode === 'reassign'}
        <div class="form-row">
          <label for="us-heir">{tr('users.takes_over_content')}</label>
          <Combobox id="us-heir" items={heirs(picked)} bind:value={action.heir} placeholder={heirs(picked).length ? '' : tr('users.nobody_on_all_sites')} />
        </div>
      {/if}
      <label class="check"><input type="radio" name="us-mode" value="delete" bind:group={action.mode} /> {tr('users.delete_content_too')}</label>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (action = null)}>{tr('common.cancel')}</button>
      <button class="btn danger" type="submit" form="us-form" disabled={busy}>{busy ? tr('users.deleting') : tr('common.delete')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if results}
  <Dialog title={tr('users.result_per_site')} size="m" onclose={() => (results = null)} flush>
    <table class="data" id="us-results">
      <thead><tr><th>{tr('common.site')}</th><th>{tr('common.result')}</th><th>{tr('common.message')}</th></tr></thead>
      <tbody>
        {#each results as r, i (i)}
          <tr><td class="strong">{r.site}</td><td><span class="badge {r.ok ? 'ok' : 'error'}">{r.ok ? tr('common.state_done') : tr('common.error')}</span></td><td>{r.message}</td></tr>
        {/each}
      </tbody>
    </table>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => (results = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}

