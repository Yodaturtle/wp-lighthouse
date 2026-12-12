<script>
  import { tr } from '../lib/i18n.js';
  import { go } from '../lib/app.svelte.js';
  // The "E-Mail" tab of the settings: operating mode, sender, way of sending, connection check,
  // test mail, mail log and the notifications that use it.
  import { onMount, untrack } from 'svelte';
  import { get, post, put } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { copyText } from '../lib/actions.js';
  import { fmtDate } from '../lib/format.js';
  import Combobox from './Combobox.svelte';
  import SecretField from './SecretField.svelte';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';

  let { view: given } = $props();
  // The form starts from the settings it was opened with and keeps its own state after that.
  const initial = untrack(() => given);

  let view = $state(initial);
  let form = $state(formOf(initial));
  let notify = $state({ ...initial.notify });
  let check = $state(initial.last_check?.steps?.length ? initial.last_check : null);
  let busy = $state('');
  let testDialog = $state(null);
  let logOpen = $state(false);
  let logRows = $state([]);
  let entry = $state(null);
  let withReplyTo = $state(!!initial.reply_to);
  let withAuth = $state(!!initial.user);

  function formOf(v) {
    return {
      method: v.method, from: v.from, from_name: v.from_name, reply_to: v.reply_to, secret_expires: v.secret_expires || '',
      host: v.host, port: v.port, security: v.security, user: v.user, password: '',
      tenant: v.tenant, client_id: v.client_id, client_secret: '', object_id: v.object_id,
      account_kind: v.account_kind, account_client_id: v.account_client_id, account_secret: '', account_transport: v.account_transport, account_smtp_host: v.account_smtp_host
    };
  }

  const methods = [
    { value: 'smtp', label: tr('mail_settings.method_smtp') },
    { value: 'm365', label: tr('mail_settings.method_m365') },
    { value: 'account', label: tr('mail_settings.method_account') }
  ];
  const securities = [
    { value: 'starttls', label: 'STARTTLS' },
    { value: 'tls', label: 'SSL/TLS' },
    { value: 'none', label: tr('mail_settings.security_none') }
  ];
  const kinds = [
    { value: 'organizations', label: tr('mail_settings.kind_work') },
    { value: 'consumers', label: tr('mail_settings.kind_personal') },
    { value: 'common', label: tr('mail_settings.kind_both') }
  ];
  const transports = [
    { value: 'graph', label: tr('mail_settings.transport_graph') },
    { value: 'smtp', label: tr('mail_settings.transport_smtp') }
  ];
  const modes = ['off', 'simulation', 'live'];
  const statusKind = { unset: '', saved: '', simulation: 'warn', live: 'ok', live_error: 'error' };
  const statusKey = { unset: 'common.conn_status_unset', saved: 'common.conn_status_saved', simulation: 'mail_settings.status_simulation', live: 'common.conn_status_active', live_error: 'common.conn_status_active_error' };
  const microsoft = $derived(form.method === 'm365' || form.method === 'account');

  // The SMTP server of a connected account follows the kind of account until it is changed.
  let lastKind = initial.account_kind;
  $effect(() => {
    if (form.account_kind !== lastKind) {
      const before = lastKind === 'consumers' ? 'smtp-mail.outlook.com' : 'smtp.office365.com';
      if (!form.account_smtp_host || form.account_smtp_host === before) form.account_smtp_host = form.account_kind === 'consumers' ? 'smtp-mail.outlook.com' : 'smtp.office365.com';
      lastKind = form.account_kind;
    }
  });

  onMount(() => {
    const q = new URLSearchParams(location.hash.split('?')[1] || '');
    const result = q.get('mail_connect');
    if (result) {
      if (result === 'ok') toast(tr('mail_settings.connected_ok'));
      else toast(tr('mail_settings.connect_' + result), 'error');
      history.replaceState(null, '', location.pathname + '#/settings/mail');
    }
  });

  function apply(res) {
    view = res.mail || res;
    if (res.check) check = res.check;
  }

  async function save(e) {
    e.preventDefault();
    busy = 'save';
    const body = { ...form, reply_to: withReplyTo ? form.reply_to : '', user: withAuth ? form.user : '', password: withAuth ? form.password : '' };
    try {
      const res = await put('/api/settings/mail', body);
      apply(res);
      form = formOf(view);
      toast(tr('common.saved'));
      if (res.check && !res.check.ok) {
        const keep = !(await confirmAction({ title: tr('common.check_failed_title'), message: tr('mail_settings.check_failed_question'), action: tr('common.deactivate'), cancel: tr('common.keep_active'), danger: true }));
        if (!keep) await setMode('off');
      }
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  async function setMode(mode) {
    if (mode === view.mode) return;
    busy = 'mode';
    try {
      const res = await post('/api/settings/mail/mode', { mode });
      apply(res);
      if (res.error) toast(tr(res.error), 'error');
      else toast(tr('mail_settings.mode_set_' + mode));
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  async function runCheck() {
    busy = 'check';
    try {
      apply(await post('/api/settings/mail/check', {}));
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  async function sendTest(e) {
    e.preventDefault();
    testDialog.busy = true;
    try {
      await post('/api/settings/mail/test', { to: testDialog.to });
      toast(tr('mail_settings.test_sent', { to: testDialog.to }));
      testDialog = null;
    } catch (err) {
      fail(err);
      if (testDialog) testDialog.busy = false;
    }
  }

  async function connect() {
    try {
      const res = await post('/api/settings/mail/connect', {});
      location.href = res.url;
    } catch (err) {
      fail(err);
    }
  }

  async function disconnect() {
    if (!(await confirmAction({ title: tr('mail_settings.disconnect'), message: tr('mail_settings.disconnect_question', { address: view.connection.address }), action: tr('mail_settings.disconnect'), danger: true }))) return;
    try {
      apply(await post('/api/settings/mail/disconnect', {}));
    } catch (err) {
      fail(err);
    }
  }

  async function saveNotify(e) {
    e.preventDefault();
    try {
      apply(await put('/api/settings/notify', notify));
      notify = { ...view.notify };
      toast(tr('common.saved'));
    } catch (err) {
      fail(err);
    }
  }

  async function openLog() {
    try {
      logRows = await get('/api/mail/log');
      logOpen = true;
    } catch (err) {
      fail(err);
    }
  }

  // Failures are stored as the key of their text and what the server answered.
  function responseText(r) {
    if (!r) return '';
    const [key, ...rest] = r.split('|');
    const detail = rest.join('|');
    const text = key.startsWith('mail_errors.') || key.startsWith('mail_settings.') ? tr(key) : key;
    return detail ? `${text} (${detail})` : text;
  }
  const triggerText = (t) => (t.startsWith('notify.') ? tr('mail_log.trigger_notify') : tr('mail_log.trigger_' + t.replace('.', '_')));
  const statusText = (s) => tr('mail_log.status_' + s);
  const statusClass = { sent: 'ok', checked: 'ok', simulated: 'warn', waiting: 'warn', not_sent: '', failed: 'error' };

  const logColumns = [
    { key: 'created_at', label: tr('mail_log.time'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at, nowrap: true },
    { key: 'trigger', label: tr('mail_log.trigger'), text: (r) => triggerText(r.trigger), filter: tr('mail_log.all_triggers') },
    { key: 'to', label: tr('mail_log.to') },
    { key: 'subject', label: tr('mail_log.subject') },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => statusText(r.status), filter: tr('common.all_statuses') },
    { key: 'attempts', label: tr('mail_log.attempts'), num: true }
  ];

  // Values for the steps at the provider, ready to copy.
  const appName = $derived(view.app_name || tr('shell.product'));
  const scopeName = $derived(tr('mail_settings.scope_name', { app: appName }));
  const m365Commands = $derived.by(() => {
    const client = form.client_id || tr('mail_settings.ph_client_id');
    const object = form.object_id || tr('mail_settings.ph_object_id');
    const sender = form.from || tr('mail_settings.ph_sender');
    return [
      `New-ServicePrincipal -AppId ${client} -ObjectId ${object} -DisplayName "${appName}"`,
      `New-ManagementScope -Name "${scopeName}" -RecipientRestrictionFilter "PrimarySmtpAddress -eq '${sender}'"`,
      `New-ManagementRoleAssignment -App ${object} -Role "Application Mail.Send" -CustomResourceScope "${scopeName}"`,
      `Test-ServicePrincipalAuthorization -Identity "${appName}" -Resource ${sender}`
    ].join('\n');
  });
  const accountScopes = $derived(form.account_transport === 'smtp' ? 'SMTP.Send, offline_access, openid, email' : 'Mail.Send, offline_access, User.Read');
</script>

<div style="padding: 18px; max-width: 760px">
  <div class="mail-status" id="mail-status">
    <span class="badge {statusKind[view.status]}">{tr(statusKey[view.status])}</span>
    <div class="row" style="gap: 8px; flex-wrap: nowrap">
    <span class="muted">{tr('mail_settings.mode')}</span>
    <div class="chips segmented" role="group" aria-label={tr('mail_settings.mode')}>
      {#each modes as m (m)}
        <button class="chip" class:active={view.mode === m} type="button" data-mode={m} disabled={busy !== ''} onclick={() => setMode(m)}>{tr('mail_settings.mode_' + m)}</button>
      {/each}
    </div>
    </div>
  </div>

  <form class="form" onsubmit={save} id="mail-form">
    <h2>{tr('mail_settings.sender')}</h2>
    <div class="form-grid">
      {#if form.method !== 'account'}
        <div class="form-row">
          <label for="ml-from">{tr('mail_settings.from')}</label>
          <input class="field" id="ml-from" type="email" autocomplete="off" placeholder={tr('mail_settings.ph_from')} bind:value={form.from} />
        </div>
      {/if}
      <div class="form-row">
        <label for="ml-from-name">{tr('mail_settings.from_name')}</label>
        <input class="field" id="ml-from-name" autocomplete="off" bind:value={form.from_name} />
      </div>
    </div>
    <label class="check"><input type="checkbox" id="ml-reply-on" bind:checked={withReplyTo} /> {tr('mail_settings.set_reply_to')}</label>
    {#if withReplyTo}
      <div class="form-row">
        <label for="ml-reply">{tr('mail_settings.reply_to')}</label>
        <input class="field" id="ml-reply" type="email" autocomplete="off" bind:value={form.reply_to} />
      </div>
    {/if}

    <h2>{tr('mail_settings.delivery')}</h2>
    <div class="form-row">
      <label for="ml-method">{tr('mail_settings.method')}</label>
      <Combobox id="ml-method" items={methods} bind:value={form.method} />
    </div>
    {#if form.method === 'smtp'}
      <div class="form-grid">
        <div class="form-row">
          <label for="ml-host">{tr('settings.server')}</label>
          <input class="field" id="ml-host" autocomplete="off" placeholder={tr('mail_settings.ph_host')} bind:value={form.host} />
        </div>
        <div class="form-row">
          <label for="ml-port">{tr('settings.port')}</label>
          <input class="field" id="ml-port" type="number" min="1" max="65535" bind:value={form.port} />
        </div>
        <div class="form-row">
          <label for="ml-security">{tr('settings.encryption')}</label>
          <Combobox id="ml-security" items={securities} bind:value={form.security} />
        </div>
      </div>
      {#if form.security === 'none'}<p class="hint warn-text" id="ml-none-warning">{tr('mail_settings.security_none_warning')}</p>{/if}
      <label class="check"><input type="checkbox" id="ml-auth-on" bind:checked={withAuth} /> {tr('mail_settings.auth_required')}</label>
      {#if withAuth}
        <div class="form-grid">
          <div class="form-row">
            <label for="ml-user">{tr('common.username')}</label>
            <input class="field" id="ml-user" autocomplete="off" bind:value={form.user} />
          </div>
          <SecretField id="ml-password" label={tr('common.password')} stored={view.has_password} env={view.password_env} bind:value={form.password} />
        </div>
      {/if}
    {:else if form.method === 'm365'}
      <div class="form-grid">
        <div class="form-row">
          <label for="ml-tenant">{tr('mail_settings.tenant')}</label>
          <input class="field" id="ml-tenant" autocomplete="off" placeholder="00000000-0000-0000-0000-000000000000" bind:value={form.tenant} />
        </div>
        <div class="form-row">
          <label for="ml-client">{tr('mail_settings.client_id')}</label>
          <input class="field" id="ml-client" autocomplete="off" placeholder="00000000-0000-0000-0000-000000000000" bind:value={form.client_id} />
        </div>
        <SecretField id="ml-secret" label={tr('mail_settings.client_secret')} stored={view.has_secret} env={view.secret_env} bind:value={form.client_secret} bind:expires={form.secret_expires} />
        <div class="form-row">
          <label for="ml-object">{tr('mail_settings.object_id')}</label>
          <input class="field" id="ml-object" autocomplete="off" placeholder="00000000-0000-0000-0000-000000000000" bind:value={form.object_id} />
        </div>
      </div>
    {:else}
      <div class="form-grid">
        <div class="form-row">
          <label for="ml-kind">{tr('mail_settings.account_kind')}</label>
          <Combobox id="ml-kind" items={kinds} bind:value={form.account_kind} />
        </div>
        <div class="form-row">
          <label for="ml-transport">{tr('mail_settings.transport')}</label>
          <Combobox id="ml-transport" items={transports} bind:value={form.account_transport} />
        </div>
        <div class="form-row">
          <label for="ml-aclient">{tr('mail_settings.client_id')}</label>
          <input class="field" id="ml-aclient" autocomplete="off" placeholder="00000000-0000-0000-0000-000000000000" bind:value={form.account_client_id} />
        </div>
        <SecretField id="ml-asecret" label={tr('mail_settings.client_secret')} stored={view.has_account_secret} env={view.account_secret_env} bind:value={form.account_secret} bind:expires={form.secret_expires} />
        {#if form.account_transport === 'smtp'}
          <div class="form-row">
            <label for="ml-ahost">{tr('mail_settings.smtp_server')}</label>
            <input class="field" id="ml-ahost" autocomplete="off" bind:value={form.account_smtp_host} />
          </div>
        {/if}
      </div>
      {#if form.account_transport !== view.account_transport && view.connection.address}<p class="hint" id="ml-transport-hint">{tr('mail_settings.transport_reconnect')}</p>{/if}
      <div class="mail-connection" id="ml-connection">
        {#if view.connection.address}
          <span>{tr('mail_settings.connected_as', { address: view.connection.address })}</span>
          {#if view.connection.expired}<span class="badge error">{tr('mail_settings.connection_expired')}</span>{/if}
          <button class="btn" type="button" onclick={connect} disabled={!view.has_account_secret}>{tr('mail_settings.reconnect')}</button>
          <button class="btn danger" type="button" onclick={disconnect}>{tr('mail_settings.disconnect')}</button>
        {:else}
          <span class="muted">{tr('mail_settings.not_connected')}</span>
          <button class="btn" type="button" id="ml-connect" onclick={connect} disabled={!view.has_account_secret || !view.account_client_id} title={view.has_account_secret ? '' : tr('mail_settings.save_before_connect')}>{tr('mail_settings.connect')}</button>
        {/if}
      </div>
    {/if}

    <div class="form-row">
      <span class="label">{tr('mail_settings.log_days')}</span>
      <div class="row" id="ml-days">
        <span>{view.log_days === 0 ? tr('common.keep_forever') : tr('common.days_n', { count: view.log_days })}</span>
        <button class="btn" type="button" onclick={() => go('settings/retention')}>{tr('settings.change_in_retention')}</button>
      </div>
    </div>

    <div class="row">
      <button class="btn primary" type="submit" disabled={busy !== ''}>{tr('common.save')}</button>
      <button class="btn" type="button" id="ml-check" disabled={busy !== ''} onclick={runCheck}>{busy === 'check' ? tr('common.checking') : tr('common.check_connection')}</button>
      <button class="btn" type="button" id="ml-test" onclick={() => (testDialog = { to: (view.notify.to || '').split(',')[0].trim(), busy: false })}>{tr('mail_settings.send_test')}</button>
      <button class="btn" type="button" id="ml-log" onclick={openLog}>{tr('mail_settings.open_log')}</button>
    </div>
  </form>

  {#if check}
    <div class="section" id="mail-check">
      <h2>{tr('common.last_check_at', { at: fmtDate(check.at) })}</h2>
      <ul class="check-steps">
        {#each check.steps as s (s.key)}
          <li class:ok={s.ok} class:bad={!s.ok}>
            <span class="mark">{s.ok ? '✓' : '✗'}</span>
            <span>{tr(s.key)}{#if !s.ok}: {tr(s.error)}{#if s.detail} <span class="muted">({s.detail})</span>{/if}{/if}</span>
          </li>
        {/each}
      </ul>
    </div>
  {/if}

  {#if microsoft}
    <div class="section" id="mail-provider">
      <h2>{tr('common.provider_setup')}</h2>
      {#if form.method === 'm365'}
        <ol class="provider-steps">
          <li>{tr('mail_settings.m365_step_register')}</li>
          <li>{tr('mail_settings.m365_step_no_entra')}</li>
          <li>
            {tr('mail_settings.m365_step_exchange')}
            <div class="copy-block"><pre id="m365-commands">{m365Commands}</pre><button class="btn small" type="button" onclick={() => copyText(m365Commands)}>{tr('common.copy')}</button></div>
          </li>
        </ol>
        <p class="hint">{tr('mail_settings.m365_hint_object_id')} {tr('mail_settings.m365_hint_delay')}</p>
      {:else}
        <ol class="provider-steps">
          <li>{tr('mail_settings.account_step_register', { kind: kinds.find((k) => k.value === form.account_kind)?.label || '' })}</li>
          <li>
            {tr('mail_settings.account_step_redirect')}
            <div class="copy-block"><code id="ml-callback">{view.callback_url}</code><button class="btn small" type="button" onclick={() => copyText(view.callback_url)}>{tr('common.copy')}</button></div>
          </li>
          <li>{tr('mail_settings.account_step_secret')}</li>
          <li>{tr(form.account_transport === 'smtp' ? 'mail_settings.account_step_scopes_smtp' : 'mail_settings.account_step_scopes_graph', { scopes: accountScopes })}</li>
          {#if form.account_transport === 'smtp'}<li>{tr('mail_settings.account_step_smtp_auth')}</li>{/if}
        </ol>
        {#if form.account_kind !== 'consumers'}<p class="hint">{tr('mail_settings.account_hint_admin_consent')}</p>{/if}
      {/if}
    </div>
  {/if}

  <form class="form section" onsubmit={saveNotify} id="notify-form">
    <h2>{tr('mail_settings.notifications')}</h2>
    <div class="form-row">
      <label for="ml-to">{tr('settings.recipients')}</label>
      <input class="field" id="ml-to" autocomplete="off" placeholder={tr('mail_settings.ph_recipients')} bind:value={notify.to} />
    </div>
    <label class="check"><input type="checkbox" bind:checked={notify.job_failed} /> {tr('settings.event_failed_jobs')}</label>
    <label class="check"><input type="checkbox" bind:checked={notify.auto} /> {tr('settings.event_auto_updates')}</label>
    <label class="check"><input type="checkbox" bind:checked={notify.reach} /> {tr('settings.event_site_state')}</label>
    <label class="check"><input type="checkbox" bind:checked={notify.findings} /> {tr('settings.event_findings')}</label>
    <label class="check"><input type="checkbox" id="ml-changes" bind:checked={notify.changes} /> {tr('settings.event_site_changes')}</label>
    <label class="check"><input type="checkbox" id="ml-site-mail" bind:checked={notify.site_mail} /> {tr('settings.event_site_mails')}</label>
    <div class="row"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
  </form>
</div>

{#if testDialog}
  <Dialog title={tr('mail_settings.send_test')} size="s" onclose={() => (testDialog = null)} guard={false}>
    <form class="form" id="test-mail-form" onsubmit={sendTest}>
      <div class="form-row">
        <label for="tm-to">{tr('mail_settings.test_recipient')}</label>
        <input class="field" id="tm-to" type="email" required bind:value={testDialog.to} {@attach (node) => node.focus()} />
      </div>
      <p class="hint">{view.mode === 'live' ? tr('mail_settings.test_real') : tr('mail_settings.test_real_despite_mode', { mode: tr('mail_settings.mode_' + view.mode) })}</p>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (testDialog = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="test-mail-form" disabled={testDialog.busy}>{tr('settings.send')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if logOpen}
  <Dialog title={tr('mail_settings.mail_log')} size="xl" flush onclose={() => (logOpen = false)}>
    <DataTable rows={logRows} columns={logColumns} sortKey="created_at" sortDir={-1} searchPlaceholder={tr('mail_log.search')} empty={tr('mail_log.empty')} onrow={(r) => (entry = r)}>
      {#snippet cell(row)}
        <span class="badge {statusClass[row.status] || ''}">{statusText(row.status)}</span>
      {/snippet}
    </DataTable>
  </Dialog>
{/if}

{#if entry}
  <Dialog title={entry.subject || triggerText(entry.trigger)} size="m" onclose={() => (entry = null)}>
    <dl class="facts" id="mail-entry">
      <dt>{tr('mail_log.time')}</dt><dd>{fmtDate(entry.created_at, true)}</dd>
      <dt>{tr('mail_log.trigger')}</dt><dd>{triggerText(entry.trigger)}</dd>
      {#if entry.actor}<dt>{tr('mail_log.actor')}</dt><dd>{entry.actor}</dd>{/if}
      <dt>{tr('mail_log.from')}</dt><dd>{entry.from_name ? `${entry.from_name} <${entry.from}>` : entry.from || '–'}</dd>
      <dt>{tr('mail_log.to')}</dt><dd>{entry.to || '–'}</dd>
      {#if entry.cc}<dt>Cc</dt><dd>{entry.cc}</dd>{/if}
      {#if entry.bcc}<dt>Bcc</dt><dd>{entry.bcc}</dd>{/if}
      {#if entry.reply_to}<dt>{tr('mail_settings.reply_to')}</dt><dd>{entry.reply_to}</dd>{/if}
      <dt>{tr('mail_log.subject')}</dt><dd>{entry.subject || '–'}</dd>
      {#if entry.message_id}<dt>Message-ID</dt><dd><code>{entry.message_id}</code></dd>{/if}
      <dt>{tr('mail_settings.method')}</dt><dd>{tr('mail_settings.method_' + entry.method)}</dd>
      <dt>{tr('mail_settings.mode')}</dt><dd>{tr('mail_settings.mode_' + entry.mode)}</dd>
      <dt>{tr('common.status')}</dt><dd><span class="badge {statusClass[entry.status] || ''}">{statusText(entry.status)}</span></dd>
      <dt>{tr('mail_log.attempts')}</dt><dd>{entry.attempts}</dd>
      {#if entry.response}<dt>{tr('mail_log.response')}</dt><dd>{responseText(entry.response)}</dd>{/if}
      <dt>{tr('mail_log.attachments')}</dt><dd>{entry.attachments || tr('mail_log.no_attachments')}</dd>
    </dl>
  </Dialog>
{/if}
