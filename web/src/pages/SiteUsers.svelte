<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { manage, backend } from '../lib/actions.js';
  import DataTable from '../components/DataTable.svelte';
  import Dialog from '../components/Dialog.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';
  import { olderThan } from '../lib/format.js';
  import Combobox from '../components/Combobox.svelte';

  // Users of a site, read live from the site.
  let { site } = $props();

  let search = $state('');
  let role = $state([]);
  let items = $state([]);
  let roles = $state([]);
  let total = $state(0);
  let pages = $state(0);
  let page = $state(1);
  let loading = $state(true);
  let error = $state('');
  let edit = $state(null); // { user, form }
  let create = $state(null);
  let removal = $state(null); // { user, mode, reassign }
  let busy = $state(false);
  let seq = 0;
  let timer;

  async function load(more = false) {
    const mine = ++seq;
    loading = true;
    try {
      // Several roles need connector 0.32.1; an older one takes the first and the rest is sifted here.
      const res = await manage(site.id, 'users.list', { search: search.trim(), role: role[0] || '', roles: role, page: more ? page + 1 : 1, per_page: 100 });
      if (role.length > 1 && olderThan(site.connector_version, '0.32.1')) res.items = res.items.filter((u) => u.roles.some((r) => role.includes(r)));
      if (mine !== seq) return;
      items = more ? [...items, ...res.items] : res.items;
      page = more ? page + 1 : 1;
      total = res.total;
      pages = res.pages;
      roles = res.roles || [];
      error = '';
    } catch (err) {
      if (mine !== seq) return;
      error = err.message;
      if (!more) items = [];
    }
    if (mine === seq) loading = false;
  }
  onMount(() => load());

  function onsearch() {
    clearTimeout(timer);
    timer = setTimeout(() => load(), 350);
  }

  const roleName = (key) => roles.find((r) => r.key === key)?.name || key;
  const roleText = (u) => (u.roles.length ? u.roles.map(roleName).join(', ') : tr('common.no_role'));
  const roleItems = $derived(roles.map((r) => ({ value: r.key, label: r.name })));
  const fmtDay = (iso) => {
    const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(iso || '');
    return m ? `${m[3]}.${m[2]}.${m[1]}` : '–';
  };

  const columns = [
    { key: 'name', label: tr('common.name'), strong: true, custom: true, text: (r) => r.name || r.login },
    { key: 'login', label: tr('common.username') },
    { key: 'email', label: tr('common.email') },
    { key: 'roles', label: tr('common.role'), text: roleText },
    { key: 'registered', label: tr('site_users.registered'), text: (r) => fmtDay(r.registered), sort: (r) => r.registered }
  ];

  function open(user) {
    edit = { user, form: { first_name: user.first_name, last_name: user.last_name, name: user.name, email: user.email, role: user.roles[0] || '' } };
  }

  async function save(e) {
    e.preventDefault();
    const { user, form } = edit;
    const args = { id: user.id };
    for (const k of ['first_name', 'last_name', 'name', 'email']) if (form[k] !== user[k]) args[k] = form[k];
    if (form.role && form.role !== (user.roles[0] || '')) args.role = form.role;
    if (Object.keys(args).length === 1) {
      edit = null;
      return;
    }
    busy = true;
    try {
      const res = await manage(site.id, 'users.update', args);
      toast(res?.message || tr('common.saved'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  // Sending an e-mail always needs an explicit confirmation.
  async function sendReset() {
    const u = edit.user;
    const ok = await confirmAction({ title: tr('site_users.send_email'), message: tr('site_users.reset_link_question', { email: u.email, name: site.name }), action: tr('site_users.send_email') });
    if (!ok) return;
    try {
      const res = await manage(site.id, 'users.reset', { id: u.id });
      toast(res.message || tr('site_users.sent'));
    } catch (err) {
      fail(err);
    }
  }

  async function endSessions() {
    const u = edit.user;
    const ok = await confirmAction({ title: tr('site_users.end_sessions'), message: tr('site_users.end_sessions_question', { v: u.name || u.login, name: site.name }), action: tr('common.sign_out') });
    if (!ok) return;
    try {
      const res = await manage(site.id, 'users.logout', { id: u.id });
      toast(res.message || tr('common.resolved_done'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
  }

  function startCreate() {
    create = { login: '', email: '', first_name: '', last_name: '', role: roles.some((r) => r.key === 'subscriber') ? 'subscriber' : '', notify: false };
  }

  async function submitCreate(e) {
    e.preventDefault();
    if (!create.role) {
      fail({ message: tr('common.choose_role') });
      return;
    }
    if (create.notify) {
      const ok = await confirmAction({ title: tr('site_users.send_email'), message: tr('site_users.credentials_question', { email: create.email, name: site.name }), action: tr('common.create_and_send') });
      if (!ok) return;
    }
    busy = true;
    try {
      const res = await manage(site.id, 'users.create', { ...create });
      toast(res.message || tr('site_users.created'));
      create = null;
      load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  const others = $derived(removal ? items.filter((u) => u.id !== removal.user.id && !u.tech).map((u) => ({ value: u.id, label: u.name || u.login, hint: u.login })) : []);

  async function submitRemoval(e) {
    e.preventDefault();
    if (removal.mode === 'reassign' && !removal.reassign) {
      fail({ message: tr('site_users.choose_heir') });
      return;
    }
    busy = true;
    try {
      const res = await manage(site.id, 'users.delete', { id: removal.user.id, content: removal.mode, reassign: removal.mode === 'reassign' ? removal.reassign : 0 });
      toast(res?.message || tr('common.deleted'));
      removal = null;
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

{#if error}
  <div class="banner inset"><span>{error}</span><button class="btn small" type="button" onclick={() => load()}>{tr('common.retry')}</button></div>
{/if}
<DataTable rows={items} {columns} search={false} sortKey="name" empty={loading ? tr('common.loading_from_site') : tr('common.no_users')} onrow={open}>
  {#snippet tools()}
    <input class="field search" type="search" placeholder={tr('site_users.search_users')} aria-label={tr('site_users.search_users')} bind:value={search} oninput={onsearch} />
    <div class="filter-field"><FilterSelect items={roleItems} bind:value={role} all={tr('common.all_roles')} onchange={() => load()} /></div>
    <span class="spacer"></span>
    <button class="btn primary" type="button" disabled={!roles.length} onclick={startCreate}>{tr('common.create_user')}</button>
  {/snippet}
  {#snippet cell(row)}
    <span class="cell-clip strong" title={row.name || row.login}>{row.name || row.login}</span>
    {#if row.tech}<span class="badge tag">{tr('common.tech_user')}</span>{/if}
  {/snippet}
</DataTable>
{#if items.length}
  <div class="list-foot">
    <span class="muted">{tr('site_users.items_of_total', { items: items.length, total })}</span>
    {#if page < pages}<button class="btn small" type="button" disabled={loading} onclick={() => load(true)}>{tr('common.load_more')}</button>{/if}
  </div>
{/if}

{#if edit}
  {@const u = edit.user}
  <Dialog title={u.name || u.login} size="m" onclose={() => (edit = null)}>
    <form class="form" id="user-form" onsubmit={save}>
      {#if u.tech}<p class="hint">{tr('site_users.tech_user_managed_in_connector')}</p>{/if}
      <div class="form-grid">
        <div class="form-row">
          <label for="us-login">{tr('common.username')}</label>
          <input class="field" id="us-login" disabled value={u.login} />
        </div>
        <div class="form-row">
          <label for="us-role">{tr('common.role')}</label>
          <Combobox id="us-role" items={roleItems} disabled={u.tech} bind:value={edit.form.role} />
        </div>
        <div class="form-row">
          <label for="us-first">{tr('common.first_name')}</label>
          <input class="field" id="us-first" disabled={u.tech} bind:value={edit.form.first_name} />
        </div>
        <div class="form-row">
          <label for="us-last">{tr('common.last_name')}</label>
          <input class="field" id="us-last" disabled={u.tech} bind:value={edit.form.last_name} />
        </div>
        <div class="form-row">
          <label for="us-name">{tr('site_users.display_name')}</label>
          <input class="field" id="us-name" required disabled={u.tech} bind:value={edit.form.name} />
        </div>
        <div class="form-row">
          <label for="us-email">{tr('common.email')}</label>
          <input class="field" id="us-email" type="email" required disabled={u.tech} bind:value={edit.form.email} />
        </div>
      </div>
      {#if !u.tech}
        <div class="row">
          <button class="btn" type="button" onclick={sendReset}>{tr('site_users.send_reset_link')}</button>
          <button class="btn" type="button" disabled={!u.sessions} onclick={endSessions}>{tr('site_users.end_sessions_n', { sessions: u.sessions })}</button>
          {#if site.can_login}<button class="btn" type="button" onclick={() => backend(site, `user-edit.php?user_id=${u.id}`)}>{tr('common.in_backend')}</button>{/if}
        </div>
      {/if}
    </form>
    {#snippet footer()}
      {#if !u.tech}<button class="btn danger" type="button" onclick={() => (removal = { user: u, mode: 'reassign', reassign: 0 })}>{tr('common.delete')}</button>{/if}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (edit = null)}>{u.tech ? tr('common.close') : tr('common.cancel')}</button>
      {#if !u.tech}<button class="btn primary" type="submit" form="user-form" disabled={busy}>{tr('common.save')}</button>{/if}
    {/snippet}
  </Dialog>
{/if}

{#if create}
  <Dialog title={tr('common.create_user')} size="m" onclose={() => (create = null)}>
    <form class="form" id="user-create" onsubmit={submitCreate}>
      <div class="form-grid">
        <div class="form-row">
          <label for="uc-login">{tr('common.username')}</label>
          <input class="field" id="uc-login" required autocomplete="off" bind:value={create.login} />
        </div>
        <div class="form-row">
          <label for="uc-email">{tr('common.email')}</label>
          <input class="field" id="uc-email" type="email" required autocomplete="off" bind:value={create.email} />
        </div>
        <div class="form-row">
          <label for="uc-first">{tr('common.first_name')}</label>
          <input class="field" id="uc-first" bind:value={create.first_name} />
        </div>
        <div class="form-row">
          <label for="uc-last">{tr('common.last_name')}</label>
          <input class="field" id="uc-last" bind:value={create.last_name} />
        </div>
        <div class="form-row">
          <label for="uc-role">{tr('common.role')}</label>
          <Combobox id="uc-role" items={roleItems} bind:value={create.role} />
        </div>
      </div>
      <label class="check"><input type="checkbox" bind:checked={create.notify} /> {tr('site_users.send_password_link')}</label>
      <p class="hint">{tr('site_users.no_email_hint')}</p>
    </form>
    {#snippet footer()}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (create = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="user-create" disabled={busy}>{tr('common.create')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if removal}
  <Dialog title={tr('site_users.delete_user')} size="s" onclose={() => (removal = null)}>
    <form class="form" id="user-remove" onsubmit={submitRemoval}>
      <p>{tr('site_users.delete_user_question', { v: removal.user.name || removal.user.login, name: site.name })}</p>
      <label class="check"><input type="radio" name="ur-mode" value="reassign" bind:group={removal.mode} /> {tr('site_users.transfer_to')}</label>
      <Combobox items={others} disabled={removal.mode !== 'reassign'} placeholder={tr('site_users.choose_user')} bind:value={removal.reassign} />
      <label class="check"><input type="radio" name="ur-mode" value="delete" bind:group={removal.mode} /> {tr('site_users.delete_too')}</label>
    </form>
    {#snippet footer()}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (removal = null)}>{tr('common.cancel')}</button>
      <button class="btn danger" type="submit" form="user-remove" disabled={busy}>{tr('common.delete')}</button>
    {/snippet}
  </Dialog>
{/if}
