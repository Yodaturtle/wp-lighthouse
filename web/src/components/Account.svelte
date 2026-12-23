<script>
  import { tr } from '../lib/i18n.js';
  // The own account: passkeys, second factor with its backup codes, password. Central accounts
  // are protected at the identity provider and only see where they belong. Both see the groups
  // and sites they have hidden for themselves.
  import Loading from './Loading.svelte';
  import { onMount } from 'svelte';
  import { get, post, patch, del } from '../lib/api.js';
  import { app, loadSession, toast, fail, confirmAction } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import { copyText, downloadText } from '../lib/actions.js';
  import { passkeysSupported, createPasskey, passkeyCancelled, passkeyElsewhere } from '../lib/webauthn.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import QrCode from './QrCode.svelte';

  // setup: the account has to set up its second factor; nothing else is offered, and leaving signs out.
  let { onclose, setup = false } = $props();

  const user = $derived(app.session.user);
  const local = $derived(user.kind === 'local');
  let tab = $state(app.session.user.kind === 'local' ? 'passkeys' : 'account');
  let hidden = $state(null);
  let security = $state(null);
  let busy = $state(false);

  // One sub-step at a time takes the place of the tab's content.
  let passkey = $state(null); // { id, name } – adding (id 0) or renaming
  let totp = $state(null); // { mode: 'setup' | 'off', password, code, secret, uri }
  let codes = $state(null); // the backup codes just created
  let password = $state({ current: '', new: '', repeat: '' });

  async function load() {
    try {
      security = await get('/api/account/security');
      if (setup && tab === 'passkeys' && !canAdd && !passkey) tab = 'totp';
    } catch (err) {
      fail(err);
    }
  }
  onMount(load);
  // Pages that show accounts take up what changed here.
  const changed = () => window.dispatchEvent(new CustomEvent('lh-account-changed'));

  const tabList = $derived(
    setup
      ? [
          { key: 'passkeys', label: tr('common.passkeys') },
          { key: 'totp', label: tr('account.second_factor') }
        ]
      : [
          ...(local
            ? [
                { key: 'passkeys', label: tr('common.passkeys') },
                { key: 'totp', label: tr('account.second_factor') },
                { key: 'backup', label: tr('common.backup_codes') },
                { key: 'password', label: tr('common.password') }
              ]
            : [{ key: 'account', label: tr('account.account') }]),
          { key: 'hidden', label: tr('hidden.tab') }
        ]
  );
  // Where a second factor is required, the last one of the account stays.
  const lastFactor = $derived(
    local && !!app.session.second_factor_required && !user.factor_exempt && !!security && (security.totp_enabled ? 1 : 0) + security.passkeys.length <= 1
  );
  const hiddenColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'kind', label: tr('hidden.kind'), text: (r) => (r.kind === 'group' ? tr('hidden.kind_group') : tr('hidden.kind_site')) },
    { key: 'group_name', label: tr('hidden.kind_group'), text: (r) => (r.kind === 'site' ? r.group_name : '') },
    { key: 'created_at', label: tr('hidden.hidden_at'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at }
  ];
  async function loadHidden() {
    try {
      hidden = await get('/api/account/hidden');
    } catch (err) {
      fail(err);
    }
  }
  async function unhide(row) {
    if (!(await confirmAction({ title: tr('hidden.show_title'), message: tr('hidden.show_question', { name: row.name }), action: tr('hidden.show') }))) return;
    try {
      await del(`/api/account/hidden/${row.kind}/${encodeURIComponent(row.ref)}`);
      toast(tr('hidden.shown_toast'));
      await loadHidden();
    } catch (err) {
      fail(err);
    }
  }
  const passkeyColumns = [
    { key: 'name', label: tr('common.label'), strong: true },
    { key: 'created_at', label: tr('common.added'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at },
    { key: 'last_used_at', label: tr('account.last_used'), text: (r) => (r.last_used_at ? fmtDate(r.last_used_at) : tr('common.never')), sort: (r) => r.last_used_at }
  ];
  const canAdd = $derived(!!security?.passkeys_available && passkeysSupported());
  const passkeyNote = $derived(
    !security || canAdd ? '' : !security.passkeys_available ? tr('account.passkeys_need_domain') : tr('account.browser_no_passkeys')
  );

  function show(next) {
    tab = next;
    if (next === 'hidden') loadHidden();
    passkey = null;
    totp = null;
    codes = null;
  }

  async function savePasskey(e) {
    e.preventDefault();
    busy = true;
    try {
      if (passkey.id) {
        await patch(`/api/account/passkeys/${passkey.id}`, { name: passkey.name });
        toast(tr('common.saved'));
      } else {
        const start = await post('/api/account/passkeys/start', {});
        const credential = await createPasskey(start.options);
        await post('/api/account/passkeys/finish', { id: start.id, name: passkey.name, credential });
        toast(tr('account.passkey_added'));
      }
      passkey = null;
      await load();
      await loadSession();
      changed();
    } catch (err) {
      if (passkeyElsewhere(err)) toast(tr('common.passkey_other_address'), 'error');
      else if (!passkeyCancelled(err)) fail(err);
    }
    busy = false;
  }

  async function removePasskey() {
    if (!(await confirmAction({ title: tr('account.remove_passkey'), message: tr('account.remove_passkey_question', { name: passkey.name }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/account/passkeys/${passkey.id}`);
      toast(tr('account.passkey_removed'));
      passkey = null;
      await load();
      await loadSession();
      changed();
    } catch (err) {
      fail(err);
    }
  }

  async function totpNext(e) {
    e.preventDefault();
    busy = true;
    try {
      if (totp.mode === 'setup' && !totp.secret) {
        const res = await post('/api/account/totp/start', { password: totp.password });
        totp = { ...totp, secret: res.secret, uri: res.uri, password: '', code: '' };
      } else {
        if (totp.mode === 'setup') await post('/api/account/totp/enable', { code: totp.code });
        else await post('/api/account/totp/disable', { password: totp.password, code: totp.code });
        toast(totp.mode === 'setup' ? tr('common.second_factor_enabled') : tr('common.second_factor_disabled'));
        totp = null;
        await loadSession();
        await load();
        changed();
      }
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function newCodes() {
    if (security.backup_total && !(await confirmAction({ title: tr('account.regenerate_backup_codes'), message: tr('account.old_codes_invalid'), action: tr('account.regenerate') }))) return;
    try {
      codes = (await post('/api/account/backup-codes', {})).codes;
      await load();
      changed();
    } catch (err) {
      fail(err);
    }
  }

  async function changePassword(e) {
    e.preventDefault();
    if (password.new !== password.repeat) {
      fail({ message: tr('common.passwords_mismatch') });
      return;
    }
    busy = true;
    try {
      await post('/api/account/password', { current: password.current, new: password.new });
      toast(tr('account.password_changed'));
      password = { current: '', new: '', repeat: '' };
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<Dialog title={setup ? tr('account.setup_title') : tr('account.title_with_user', { username: user.username })} size="m" {onclose} guard={!setup} flush={(local && tab === 'passkeys' && !passkey) || tab === 'hidden'}>
  {#snippet tabs()}
    <div class="tabs" role="tablist">
      {#each tabList as t (t.key)}
        <button class="tab" class:active={tab === t.key} role="tab" aria-selected={tab === t.key} type="button" onclick={() => show(t.key)}>{t.label}</button>
      {/each}
    </div>
  {/snippet}

  {#if tab === 'hidden'}
    {#if !hidden}
      <Loading />
    {:else}
      <DataTable rows={hidden} columns={hiddenColumns} sortKey="name" search={false} empty={tr('hidden.none')}>
        {#snippet actions(row)}
          <button class="btn small" type="button" onclick={() => unhide(row)}>{tr('hidden.show')}</button>
        {/snippet}
      </DataTable>
    {/if}
  {:else if !local}
    <dl class="facts">
      <dt>{tr('common.name')}</dt><dd>{user.display_name || user.username}</dd>
      <dt>{tr('account.account')}</dt><dd>{tr('common.central_account')}</dd>
      <dt>{tr('common.protection')}</dt><dd>{tr('account.managed_by_provider')}</dd>
    </dl>
  {:else if !security}
    <Loading />
  {:else if tab === 'passkeys' && passkey}
    <form class="form" id="account-form" onsubmit={savePasskey}>
      <div class="form-row">
        <label for="pk-name">{tr('common.label')}</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input class="field" id="pk-name" maxlength="60" autofocus placeholder={tr('account.example_password_manager')} required={!!passkey.id} bind:value={passkey.name} />
      </div>
    </form>
  {:else if tab === 'passkeys'}
    <DataTable rows={security.passkeys} columns={passkeyColumns} sortKey="created_at" search={false} empty={tr('account.no_passkey')} onrow={(r) => (passkey = { id: r.id, name: r.name })}>
      {#snippet tools()}
        {#if passkeyNote}<span class="hint">{passkeyNote}</span>{/if}
        <span class="spacer"></span>
        <button class="btn primary" type="button" disabled={!canAdd} onclick={() => (passkey = { id: 0, name: '' })}>{tr('account.add_passkey')}</button>
      {/snippet}
    </DataTable>
  {:else if tab === 'totp' && totp}
    <form class="form" id="account-form" onsubmit={totpNext}>
      {#if totp.mode === 'setup' && totp.secret}
        <p>{tr('account.scan_qr_hint')}</p>
        <div class="row" style="justify-content: center"><QrCode text={totp.uri} /></div>
        <div class="form-row">
          <span class="label">{tr('common.manual_entry_key')}</span>
          <div class="row"><code id="tf-secret">{totp.secret}</code><button class="btn small" type="button" onclick={() => copyText(totp.secret)}>{tr('common.copy')}</button></div>
        </div>
        <div class="form-row">
          <label for="tf-code">{tr('common.code')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field mono" id="tf-code" inputmode="numeric" autocomplete="one-time-code" maxlength="7" required autofocus bind:value={totp.code} />
        </div>
      {:else}
        <div class="form-row">
          <label for="tf-password">{tr('common.password')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="tf-password" type="password" autocomplete="current-password" required autofocus bind:value={totp.password} />
        </div>
        {#if totp.mode === 'off'}
          <div class="form-row">
            <label for="tf-code">{tr('common.totp_or_backup_code')}</label>
            <input class="field mono" id="tf-code" autocomplete="one-time-code" maxlength="12" required bind:value={totp.code} />
          </div>
        {/if}
      {/if}
    </form>
  {:else if tab === 'backup' && codes}
    <div class="form">
      <p>{tr('account.backup_codes_hint')}</p>
      <div class="codes mono" id="backup-codes">{#each codes as c (c)}<span>{c}</span>{/each}</div>
      <div class="row">
        <button class="btn" type="button" onclick={() => copyText(codes.join('\n'))}>{tr('common.copy')}</button>
        <button class="btn" type="button" onclick={() => downloadText('lighthouse-sicherungscodes.txt', codes.join('\n'))}>{tr('common.download')}</button>
      </div>
    </div>
  {:else if tab === 'totp'}
    <dl class="facts">
      <dt>{tr('common.authenticator_app')}</dt>
      <dd>
        <span class="badge {security.totp_enabled ? 'ok' : ''}">{security.totp_enabled ? tr('common.active') : tr('common.off')}</span>
        {#if security.totp_enabled}
          <button class="btn small" type="button" disabled={lastFactor} title={lastFactor ? tr('account.last_factor') : ''} onclick={() => (totp = { mode: 'off', password: '', code: '', secret: '', uri: '' })}>{tr('common.switch_off')}</button>
        {:else}
          <button class="btn small" type="button" onclick={() => (totp = { mode: 'setup', password: '', code: '', secret: '', uri: '' })}>{tr('common.set_up')}</button>
        {/if}
      </dd>
    </dl>
  {:else if tab === 'backup'}
    <dl class="facts">
      <dt>{tr('common.backup_codes')}</dt>
      <dd>
        {#if security.totp_enabled}
          <span id="backup-left">{security.backup_total ? tr('common.backup_codes_left', { backup_left: security.backup_left, backup_total: security.backup_total }) : tr('account.none_generated')}</span>
          <button class="btn small" type="button" onclick={newCodes}>{security.backup_total ? tr('account.regenerate') : tr('account.generate')}</button>
        {:else}
          <span class="muted">{tr('account.needs_authenticator')}</span>
        {/if}
      </dd>
      <dt>{tr('account.usage')}</dt>
      <dd class="muted">{tr('account.backup_code_usage')}</dd>
    </dl>
  {:else}
    <form class="form" id="account-form" onsubmit={changePassword}>
      <div class="form-row">
        <label for="p-cur">{tr('account.current_password')}</label>
        <input class="field" id="p-cur" type="password" autocomplete="current-password" required bind:value={password.current} />
      </div>
      <div class="form-grid">
        <div class="form-row">
          <label for="p-new">{tr('common.new_password')}</label>
          <input class="field" id="p-new" type="password" autocomplete="new-password" minlength="12" required bind:value={password.new} />
        </div>
        <div class="form-row">
          <label for="p-rep">{tr('common.repeat_new_password')}</label>
          <input class="field" id="p-rep" type="password" autocomplete="new-password" minlength="12" required bind:value={password.repeat} />
        </div>
      </div>
    </form>
  {/if}

  {#snippet footer()}
    {#if local && passkey}
      {#if passkey.id}<button class="btn danger" type="button" style="margin-right: auto" disabled={lastFactor} title={lastFactor ? tr('account.last_factor') : ''} onclick={removePasskey}>{tr('common.remove')}</button>{/if}
      <button class="btn" type="button" onclick={() => (passkey = null)}>{tr('common.back')}</button>
      <button class="btn primary" type="submit" form="account-form" disabled={busy}>{passkey.id ? tr('common.save') : tr('account.create_passkey')}</button>
    {:else if local && totp}
      <button class="btn" type="button" onclick={() => (totp = null)}>{tr('common.back')}</button>
      <button class="btn {totp.mode === 'off' ? 'danger' : 'primary'}" type="submit" form="account-form" disabled={busy}>{totp.mode === 'off' ? tr('common.switch_off') : totp.secret ? tr('common.activate') : tr('common.next')}</button>
    {:else if local && codes}
      <button class="btn primary" type="button" onclick={() => (codes = null)}>{tr('common.done')}</button>
    {:else}
      <button class="btn" type="button" onclick={() => onclose?.()}>{setup ? tr('common.sign_out') : tr('common.close')}</button>
      {#if local && tab === 'password'}<button class="btn primary" type="submit" form="account-form" disabled={busy}>{tr('account.change_password')}</button>{/if}
    {/if}
  {/snippet}
</Dialog>

<style>
  .codes {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px 24px;
    padding: 14px 16px;
    border: 1px solid var(--border-strong);
    border-radius: var(--radius);
    background: var(--surface-2);
  }
</style>
