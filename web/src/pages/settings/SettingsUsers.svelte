<script>
  // The accounts of the instance and their rights.
  import { tr } from '../../lib/i18n.js';
  import { untrack } from 'svelte';
  import { post, put, patch, del } from '../../lib/api.js';
  import { app, fail, toast, confirmAction } from '../../lib/app.svelte.js';
  import { fmtDate } from '../../lib/format.js';
  import { copyText } from '../../lib/actions.js';
  import DataTable from '../../components/DataTable.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import Dialog from '../../components/Dialog.svelte';
  import QrCode from '../../components/QrCode.svelte';

  let { settings, groups, users, load } = $props();

  // ---- accounts ----------------------------------------------------------------
  let userDialog = $state(null); // { id, step: '' | 'password' | 'totp', password, repeat, secret, uri, code, busy }
  let newUser = $state(null); // { username, display_name, password, repeat, admin }
  const managed = $derived(userDialog ? users.find((u) => u.id === userDialog.id) : null);
  const ownAccount = $derived(!!managed && managed.id === app.session.user.id);
  // A local account that still has to set up the second factor the instance requires.
  const factorMissing = (u) => u.kind === 'local' && !!app.session.second_factor_required && !u.factor_exempt && !u.totp_enabled && !u.passkeys;
  const protection = (u) =>
    u.kind !== 'local' ? tr('settings.at_provider') : [u.factor_exempt ? tr('settings.factor_exempt_short') : '', factorMissing(u) ? tr('settings.factor_missing') : '', u.totp_enabled ? tr('common.authenticator_app') : '', u.passkeys ? `${u.passkeys} ${u.passkeys === 1 ? tr('settings.passkey') : tr('common.passkeys')}` : ''].filter(Boolean).join(' · ') || tr('settings.password_only');
  const openUser = (u) => (userDialog = { id: u.id, step: '', password: '', repeat: '', secret: '', uri: '', code: '', busy: false });
  // An account chosen in the quick search opens once, right away.
  let opened = 0;
  $effect(() => {
    const id = Number(app.route.query?.account) || 0;
    const u = id && id !== opened ? users.find((x) => x.id === id) : null;
    if (!id) opened = 0;
    if (u) {
      opened = id;
      untrack(() => openUser(u));
    }
  });
  const userStep = (step) => (userDialog = { ...userDialog, step, password: '', repeat: '', code: '' });
  async function createUser(e) {
    e.preventDefault();
    if (newUser.password !== newUser.repeat) {
      fail({ message: tr('common.passwords_mismatch') });
      return;
    }
    try {
      const restricted = !newUser.admin;
      const res = await post('/api/users', { username: newUser.username, display_name: newUser.display_name, password: newUser.password, restricted });
      toast(tr('settings.account_created'));
      newUser = null;
      await load();
      // An account without full rights gets its rights right away; until then it can do nothing.
      const created = users.find((u) => u.id === res?.id);
      if (restricted && created) {
        openUser(created);
        editRights();
      }
    } catch (err) {
      fail(err);
    }
  }
  // userAction runs one change on the open account and shows the fresh state afterwards.
  async function userAction(fn, message) {
    userDialog.busy = true;
    try {
      const res = await fn();
      if (message) toast(message);
      await load();
      if (userDialog) userDialog.busy = false;
      return res ?? true;
    } catch (err) {
      fail(err);
      if (userDialog) userDialog.busy = false;
      return null;
    }
  }
  // Rights of a local account that is not a system administrator: on the repository, on all
  // site groups, and on single ones where they go beyond that.
  const rightLevels = [
    { value: 0, label: tr('common.no_access') },
    { value: 1, label: tr('settings.level_read'), hint: tr('settings.level_read_hint') },
    { value: 2, label: tr('settings.level_maintain'), hint: tr('settings.level_maintain_hint') },
    { value: 3, label: tr('settings.level_manage'), hint: tr('settings.level_manage_hint') }
  ];
  const levelName = (n) => rightLevels.find((l) => l.value === n)?.label || '–';
  function rightsText(u) {
    if (u.kind !== 'local') return tr('settings.per_sign_in');
    if (u.sysadmin) return tr('settings.sysadmin');
    const r = u.rights || {};
    const parts = [];
    if (r.repository) parts.push(tr('common.repository'));
    if (r.all) parts.push(tr('settings.all_groups_level', { levelName: levelName(r.all) }));
    for (const g of groups) if (r.groups?.[g.id]) parts.push(`${g.name}: ${levelName(r.groups[g.id])}`);
    return parts.length ? parts.join(' · ') : tr('settings.no_rights');
  }
  function editRights() {
    const r = managed?.rights || {};
    userDialog = {
      ...userDialog,
      step: 'rights',
      rights: {
        sysadmin: !!managed?.sysadmin,
        repository: !!r.repository,
        all: r.all || 0,
        all_login: !!r.all_login,
        groups: Object.fromEntries(groups.map((g) => [g.id, r.groups?.[g.id] || 0])),
        login: Object.fromEntries(groups.map((g) => [g.id, !!r.login?.[g.id]]))
      }
    };
  }
  async function saveRights(e) {
    e.preventDefault();
    if (await userAction(() => put(`/api/users/${managed.id}/rights`, userDialog.rights), tr('settings.rights_saved'))) userStep('');
  }
  async function setUserPassword(e) {
    e.preventDefault();
    if (userDialog.password !== userDialog.repeat) {
      fail({ message: tr('common.passwords_mismatch') });
      return;
    }
    if (await userAction(() => post(`/api/users/${managed.id}/password`, { password: userDialog.password }), tr('settings.password_reset_done'))) userStep('');
  }
  async function startUserTOTP() {
    const res = await userAction(() => post(`/api/users/${managed.id}/totp/start`, {}));
    if (res) userDialog = { ...userDialog, step: 'totp', secret: res.secret, uri: res.uri, code: '' };
  }
  async function enableUserTOTP(e) {
    e.preventDefault();
    if (await userAction(() => post(`/api/users/${managed.id}/totp/enable`, { code: userDialog.code }), tr('common.second_factor_enabled'))) userStep('');
  }
  async function userTOTPOff() {
    if (!(await confirmAction({ title: tr('settings.disable_second_factor'), message: tr('settings.disable_second_factor_question', { username: managed.username }), action: tr('common.switch_off'), danger: true }))) return;
    await userAction(() => post(`/api/users/${managed.id}/totp/off`, {}), tr('common.second_factor_disabled'));
  }
  async function userPasskeysOff() {
    if (!(await confirmAction({ title: tr('settings.remove_passkeys'), message: tr('settings.remove_passkeys_question', { username: managed.username }), action: tr('common.remove'), danger: true }))) return;
    await userAction(() => post(`/api/users/${managed.id}/passkeys/off`, {}), tr('settings.passkeys_removed'));
  }
  async function saveUserEmail(e) {
    e.preventDefault();
    if (await userAction(() => patch(`/api/users/${managed.id}`, { email: userDialog.email.trim() }), tr('common.saved'))) userStep('');
  }
  async function exemptUser() {
    const on = !managed.factor_exempt;
    if (on && !(await confirmAction({ title: tr('settings.factor_exempt'), message: tr('settings.factor_exempt_question', { username: managed.username }), action: tr('settings.factor_exempt_allow'), danger: true }))) return;
    await userAction(() => patch(`/api/users/${managed.id}`, { factor_exempt: on }), tr('common.saved'));
  }
  async function lockUser() {
    await userAction(() => patch(`/api/users/${managed.id}`, { disabled: !managed.disabled }), managed.disabled ? tr('settings.account_unlocked') : tr('settings.account_locked'));
  }
  async function removeUser() {
    const u = managed;
    if (!(await confirmAction({ title: tr('settings.delete_account'), message: tr('settings.delete_account_question', { username: u.username }), action: tr('common.delete'), danger: true }))) return;
    if (await userAction(() => del(`/api/users/${u.id}`), tr('common.deleted'))) userDialog = null;
  }
  const userStatus = (u) => (u.disabled ? tr('settings.locked') : u.link === 'no_access' ? tr('signin_orphans.no_access') : tr('common.active'));
  const userColumns = [
    { key: 'username', label: tr('common.username'), strong: true },
    { key: 'display_name', label: tr('common.name') },
    { key: 'kind', label: tr('common.kind'), text: (r) => (r.kind === 'local' ? tr('settings.local') : tr('common.central_account')), filter: tr('settings.all_kinds') },
    { key: 'rights', label: tr('common.rights'), clip: true, text: rightsText },
    { key: 'protection', label: tr('common.protection'), text: protection },
    { key: 'last_login_at', label: tr('settings.last_sign_in'), text: (r) => fmtDate(r.last_login_at), sort: (r) => r.last_login_at },
    { key: 'disabled', label: tr('common.status'), custom: true, text: (r) => userStatus(r) }
  ];
</script>

<DataTable rows={users} columns={userColumns} sortKey="username" searchPlaceholder={tr('settings.search_users')} onrow={openUser}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => (newUser = { username: '', display_name: '', password: '', repeat: '', admin: true })}>{tr('settings.create_account')}</button>
  {/snippet}
  {#snippet cell(row)}
    <span class="badge {row.disabled ? 'error' : row.link === 'no_access' ? 'warn' : 'ok'}">{userStatus(row)}</span>
  {/snippet}
</DataTable>

{#if newUser}
  <Dialog title={tr('settings.create_local_account')} size="m" onclose={() => (newUser = null)}>
    <form class="form" id="user-form" onsubmit={createUser}>
      <p class="hint">{tr('settings.local_accounts_are_admins')}</p>
      <div class="form-grid">
        <div class="form-row">
          <label for="nu-name">{tr('common.username')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="nu-name" autocomplete="off" maxlength="60" required autofocus bind:value={newUser.username} />
        </div>
        <div class="form-row">
          <label for="nu-display">{tr('common.name')}</label>
          <input class="field" id="nu-display" autocomplete="off" maxlength="80" bind:value={newUser.display_name} />
        </div>
        <div class="form-row">
          <label for="nu-pass">{tr('common.password')}</label>
          <input class="field" id="nu-pass" type="password" autocomplete="new-password" minlength="12" required bind:value={newUser.password} />
        </div>
        <div class="form-row">
          <label for="nu-rep">{tr('common.repeat_password')}</label>
          <input class="field" id="nu-rep" type="password" autocomplete="new-password" minlength="12" required bind:value={newUser.repeat} />
        </div>
      </div>
      <label class="check" title={tr('settings.rights_next_step')}><input type="checkbox" id="nu-admin" bind:checked={newUser.admin} /> {tr('settings.sysadmin')}</label>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (newUser = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="user-form">{tr('common.create')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if userDialog && managed}
  <Dialog title={tr('settings.account_title', { username: managed.username })} size="m" onclose={() => (userDialog = null)}>
    {#if userDialog.step === 'rights'}
      <form class="form" id="managed-form" onsubmit={saveRights}>
        <label class="check"><input type="checkbox" id="ur-admin" bind:checked={userDialog.rights.sysadmin} /> {tr('settings.sysadmin')}</label>
        {#if !userDialog.rights.sysadmin}
          <label class="check" title={tr('settings.upload_release_distribute')}><input type="checkbox" id="ur-repo" bind:checked={userDialog.rights.repository} /> {tr('settings.maintain_repo_plugins')}</label>
          <table class="data rights-table" id="ur-table">
            <thead><tr><th>{tr('common.site_group')}</th><th>{tr('settings.right')}</th><th>{tr('common.backend_login')}</th></tr></thead>
            <tbody>
              <tr>
                <td class="strong">{tr('settings.all_site_groups')}</td>
                <td><Combobox id="ur-all" items={rightLevels} bind:value={userDialog.rights.all} /></td>
                <td><input type="checkbox" aria-label={tr('settings.backend_login_all_groups')} disabled={!userDialog.rights.all} bind:checked={userDialog.rights.all_login} /></td>
              </tr>
              {#each groups as g (g.id)}
                <tr>
                  <td>{g.name}</td>
                  <td><Combobox id={'ur-g' + g.id} items={rightLevels.filter((l) => l.value === 0 || l.value > userDialog.rights.all)} bind:value={userDialog.rights.groups[g.id]} placeholder={userDialog.rights.all ? levelName(userDialog.rights.all) : ''} /></td>
                  <td><input type="checkbox" aria-label={tr('settings.backend_login_for') + " " + g.name} disabled={userDialog.rights.all_login || !Math.max(userDialog.rights.all, userDialog.rights.groups[g.id] || 0)} checked={userDialog.rights.all_login || userDialog.rights.login[g.id]} onchange={(e) => (userDialog.rights.login[g.id] = e.currentTarget.checked)} /></td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
      </form>
    {:else if userDialog.step === 'email'}
      <form class="form" id="managed-form" onsubmit={saveUserEmail}>
        <div class="form-row">
          <label for="mu-email">{tr('settings.email')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="mu-email" type="email" maxlength="200" autofocus bind:value={userDialog.email} />
          <span class="hint">{tr('settings.email_own_account_hint')}</span>
        </div>
      </form>
    {:else if userDialog.step === 'password'}
      <form class="form" id="managed-form" onsubmit={setUserPassword}>
        <div class="form-grid">
          <div class="form-row">
            <label for="mu-pass">{tr('common.new_password')}</label>
            <!-- svelte-ignore a11y_autofocus -->
            <input class="field" id="mu-pass" type="password" autocomplete="new-password" minlength="12" required autofocus bind:value={userDialog.password} />
          </div>
          <div class="form-row">
            <label for="mu-rep">{tr('common.repeat_new_password')}</label>
            <input class="field" id="mu-rep" type="password" autocomplete="new-password" minlength="12" required bind:value={userDialog.repeat} />
          </div>
        </div>
      </form>
    {:else if userDialog.step === 'totp'}
      <form class="form" id="managed-form" onsubmit={enableUserTOTP}>
        <p>{tr('settings.second_factor_handover_hint')}</p>
        <div class="row" style="justify-content: center"><QrCode text={userDialog.uri} /></div>
        <div class="form-row">
          <span class="label">{tr('common.manual_entry_key')}</span>
          <div class="row"><code id="mu-secret">{userDialog.secret}</code><button class="btn small" type="button" onclick={() => copyText(userDialog.secret)}>{tr('common.copy')}</button></div>
        </div>
        <div class="form-row">
          <label for="mu-code">{tr('common.code')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field mono" id="mu-code" inputmode="numeric" autocomplete="off" maxlength="7" required autofocus bind:value={userDialog.code} />
        </div>
      </form>
    {:else}
      <dl class="facts">
        <dt>{tr('common.name')}</dt><dd>{managed.display_name || '–'}</dd>
        <dt>{tr('common.email')}</dt>
        <dd id="mu-email-view">
          <span>{managed.email || '–'}</span>
          {#if managed.kind === 'local'}<button class="btn small" type="button" onclick={() => (userDialog = { ...userDialog, step: 'email', email: managed.email || '' })}>{tr('common.change')}</button>{/if}
        </dd>
        <dt>{tr('common.kind')}</dt><dd>{managed.kind === 'local' ? tr('settings.local') : tr('common.central_account')}{ownAccount ? " " + tr('settings.own_account_suffix') : ''}</dd>
        {#if managed.kind !== 'local'}
          <dt>{tr('common.name')}, {tr('common.email')}</dt><dd id="mu-provided" class="muted">{tr('signin_settings.given_by', { name: settings.oidc.name })}</dd>
        {/if}
        {#if managed.link === 'no_access'}
          <dt>{tr('common.status')}</dt><dd id="mu-no-access"><span class="badge warn">{tr('signin_orphans.no_access')}</span> {tr('signin_orphans.reason_' + managed.orphan_reason)} · {fmtDate(managed.orphaned_at)}</dd>
        {/if}
        <dt>{tr('common.rights')}</dt>
        <dd>
          <span id="mu-rights">{rightsText(managed)}</span>
          {#if managed.kind === 'local' && !ownAccount}<button class="btn small" type="button" onclick={editRights}>{tr('common.change')}</button>{/if}
        </dd>
        <dt>{tr('common.status')}</dt><dd><span class="badge {managed.disabled ? 'error' : 'ok'}">{managed.disabled ? tr('settings.locked') : tr('common.active')}</span></dd>
        <dt>{tr('settings.last_sign_in')}</dt><dd>{fmtDate(managed.last_login_at)}</dd>
        {#if managed.kind === 'local'}
          <dt>{tr('common.password')}</dt>
          <dd><button class="btn small" type="button" onclick={() => userStep('password')}>{tr('settings.set_new')}</button></dd>
          <dt>{tr('common.authenticator_app')}</dt>
          <dd>
            <span class="badge {managed.totp_enabled ? 'ok' : ''}">{managed.totp_enabled ? tr('common.active') : tr('common.off')}</span>
            {#if managed.totp_enabled}
              <button class="btn small" type="button" disabled={userDialog.busy} onclick={userTOTPOff}>{tr('common.switch_off')}</button>
            {:else}
              <button class="btn small" type="button" disabled={userDialog.busy} onclick={startUserTOTP}>{tr('common.set_up')}</button>
            {/if}
          </dd>
          <dt>{tr('common.backup_codes')}</dt>
          <dd>{managed.backup_total ? tr('common.backup_codes_left', { backup_left: managed.backup_left, backup_total: managed.backup_total }) : '–'}</dd>
          <dt>{tr('common.passkeys')}</dt>
          <dd>
            <span>{managed.passkeys || '–'}</span>
            {#if managed.passkeys}<button class="btn small" type="button" disabled={userDialog.busy} onclick={userPasskeysOff}>{tr('common.remove')}</button>{/if}
          </dd>
          <dt>{tr('settings.factor_exempt')}</dt>
          <dd id="mu-factor-exempt">
            <span class="badge {managed.factor_exempt ? 'warn' : ''}">{managed.factor_exempt ? tr('settings.factor_exempt_on') : tr('common.off')}</span>
            <button class="btn small" type="button" disabled={userDialog.busy} onclick={exemptUser}>{managed.factor_exempt ? tr('settings.factor_exempt_revoke') : tr('settings.factor_exempt_allow')}</button>
          </dd>
        {:else}
          <dt>{tr('common.protection')}</dt><dd>{tr('settings.password_managed_by_provider')}</dd>
        {/if}
      </dl>
    {/if}
    {#snippet footer()}
      {#if userDialog.step}
        <button class="btn" type="button" onclick={() => userStep('')}>{tr('common.back')}</button>
        <button class="btn primary" type="submit" form="managed-form" disabled={userDialog.busy}>{userDialog.step === 'totp' ? tr('common.activate') : userDialog.step === 'rights' || userDialog.step === 'email' ? tr('common.save') : tr('settings.set_password')}</button>
      {:else}
        {#if !ownAccount}
          <button class="btn danger" type="button" disabled={userDialog.busy} onclick={removeUser}>{tr('common.delete')}</button>
          <button class="btn" type="button" style="margin-right: auto" disabled={userDialog.busy} onclick={lockUser}>{managed.disabled ? tr('settings.unlock') : tr('settings.lock')}</button>
        {/if}
        <button class="btn" type="button" onclick={() => (userDialog = null)}>{tr('common.close')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}
