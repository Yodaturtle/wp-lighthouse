<script>
  import { untrack } from 'svelte';
  import { tr } from '../lib/i18n.js';
  // The sign-in tab of the settings: the connection to the identity provider with its state,
  // the check, the test sign-in, what to enter at the provider, and the tools for the
  // accounts that come from there. Saving stores the settings only; switching the connection
  // on is a step of its own that runs the check.
  import { post, put } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { copyText } from '../lib/actions.js';
  import { fmtDate } from '../lib/format.js';
  import SecretField from './SecretField.svelte';
  import ProvisionDialog from './ProvisionDialog.svelte';
  import OrphansDialog from './OrphansDialog.svelte';

  // onchanged: the state of the sign-in changed, so the rest of the settings reads it again.
  let { view: given, onchanged, children } = $props();
  // The form starts from the settings it was opened with and keeps its own state after that.
  const initial = untrack(() => given);

  const defaults = { scopes: 'openid profile email', claim_paths: 'roles, groups, realm_access.roles, resource_access.{client_id}.roles', tolerance: 30, session_hours: 12 };
  const profiles = [
    { key: 'keycloak', label: 'Keycloak' },
    { key: 'entra', label: 'Microsoft Entra ID' },
    { key: 'generic', label: tr('signin_settings.profile_generic') }
  ];

  let view = $state(initial);
  let form = $state(formOf(initial));
  let check = $state(initial.last_check || null);
  let busy = $state('');
  let dialog = $state('');
  let advanced = $state(isAdvanced(initial.config));

  function formOf(v) {
    return { ...v.config, client_secret: '' };
  }
  function isAdvanced(c) {
    return c.scopes !== defaults.scopes || c.tolerance !== defaults.tolerance || c.session_hours !== defaults.session_hours ||
      (c.profile === 'generic' && (c.claim_paths !== defaults.claim_paths || !!c.claim_username || !!c.claim_name || !!c.claim_email));
  }

  const statusKind = { unset: '', saved: '', active: 'ok', active_error: 'error' };
  const hasDirectory = $derived(form.profile !== 'generic');
  // The issuer follows from what the profile asks for; only the generic profile takes it as it is.
  const issuer = $derived(
    form.profile === 'keycloak' ? (form.server && form.realm ? form.server.replace(/\/+$/, '') + '/realms/' + form.realm : '') : form.profile === 'entra' ? (form.tenant ? view.issuer_pattern.replace('{tenant}', form.tenant.toLowerCase()) : '') : form.issuer
  );
  const name = $derived(form.display_name.trim() || profiles.find((p) => p.key === form.profile).label.replace(/ \(.*/, ''));

  // What the provider needs, per profile, with the steps to take there.
  const provider = $derived.by(() => {
    const u = view.urls;
    if (form.profile === 'keycloak') {
      return {
        values: [
          ['kc-root', 'Root URL', u.base], ['kc-home', 'Home URL', u.home], ['kc-redirect', 'Valid redirect URIs', u.redirect],
          ['kc-post-logout', 'Valid post logout redirect URIs', u.post_logout], ['kc-origins', 'Web origins', u.base], ['kc-backchannel', 'Backchannel logout URL', u.backchannel]
        ],
        steps: ['kc_client', 'kc_flows', 'kc_admin_url', 'kc_backchannel', 'kc_frontchannel', 'kc_pkce', 'kc_groups_mapper', ...(form.directory ? ['kc_service_account', 'kc_service_roles'] : [])]
      };
    }
    if (form.profile === 'entra') {
      return {
        values: [['en-redirect', tr('signin_provider.en_redirect'), u.redirect], ['en-frontchannel', tr('signin_provider.en_frontchannel'), u.frontchannel]],
        steps: ['en_registration', 'en_secret', 'en_groups_claim', 'en_sid_claim', 'en_assignment', 'en_delegated', ...(form.directory ? ['en_application'] : []), 'en_no_backchannel']
      };
    }
    return {
      values: [
        ['ge-redirect', 'Redirect URI', u.redirect], ['ge-post-logout', 'Post-Logout-Redirect', u.post_logout],
        ['ge-backchannel', tr('signin_provider.ge_backchannel'), u.backchannel], ['ge-frontchannel', tr('signin_provider.ge_frontchannel'), u.frontchannel]
      ],
      steps: ['ge_flow', 'ge_pkce']
    };
  });

  function apply(res) {
    view = res.oidc;
    if (res.check) check = res.check;
  }

  async function save(e) {
    e?.preventDefault();
    busy = 'save';
    // Advanced values that are hidden go back to their defaults.
    const body = advanced ? { ...form } : { ...form, scopes: '', claim_paths: '', claim_username: '', claim_name: '', claim_email: '', tolerance: defaults.tolerance, session_hours: defaults.session_hours };
    body.issuer = form.profile === 'generic' ? form.issuer : '';
    body.orphan_days = Number(body.orphan_days) || 0;
    body.sync_minutes = Number(body.sync_minutes) || 0;
    body.tolerance = Number(body.tolerance) || 0;
    body.session_hours = Number(body.session_hours) || 0;
    let ok = false;
    try {
      const res = await put('/api/settings/oidc', body);
      apply(res);
      form = formOf(view);
      toast(tr('common.saved'));
      ok = true;
      if (res.check && !res.check.ok) {
        const keep = !(await confirmAction({ title: tr('common.check_failed_title'), message: tr('signin_settings.check_failed_question'), action: tr('common.deactivate'), cancel: tr('common.keep_active'), danger: true }));
        if (!keep) await switchTo(false, false);
      }
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = '';
    return ok;
  }

  async function switchTo(active, ask = true) {
    if (active === view.enabled) return;
    if (!active && ask && !(await confirmAction({ title: tr('signin_settings.deactivate_title'), message: tr('signin_settings.deactivate_question'), action: tr('common.deactivate'), danger: true }))) return;
    busy = 'state';
    try {
      const res = await post('/api/settings/oidc/active', { active });
      apply(res);
      if (res.error) toast(tr(res.error), 'error');
      else toast(tr(active ? 'signin_settings.activated' : 'signin_settings.deactivated'));
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  async function runCheck() {
    busy = 'check';
    try {
      apply(await post('/api/settings/oidc/check', {}));
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  // The test runs a real sign-in in a window of its own; nobody is signed in by it.
  function runTest() {
    const width = 720;
    const height = 760;
    window.open('/auth/oidc/login?purpose=test', 'lh-signin-test', `popup=yes,width=${width},height=${height},left=${Math.max(0, (screen.width - width) / 2)},top=${Math.max(0, (screen.height - height) / 2)}`);
  }
  // The window reports when it is done, so the state here shows the test.
  $effect(() => {
    const channel = new BroadcastChannel('lh-signin-test');
    channel.onmessage = () => onchanged?.().then(() => (view = { ...view, tested: true }));
    return () => channel.close();
  });

  async function sync() {
    busy = 'sync';
    try {
      const res = await post('/api/settings/oidc/sync', {});
      view = res.oidc;
      toast(tr('signin_settings.synced', { groups: res.sync.groups, roles: res.sync.roles }));
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = '';
  }

  const checkText = (s) => (s.skipped ? tr(s.detail || 'common.step_unverified') : !s.ok ? tr(s.error) + (s.detail ? ` (${s.detail})` : '') : s.detail ? tr(s.detail) : '');
</script>

<div style="padding: 18px; max-width: 820px">
  <div class="mail-status" id="signin-status">
    <span class="badge {statusKind[view.status]}">{tr('common.conn_status_' + view.status)}</span>
    <div class="row" style="gap: 8px; flex-wrap: nowrap">
      <span class="muted">{tr('signin_settings.connection_active')}</span>
      <div class="chips segmented" role="group" aria-label={tr('signin_settings.connection_active')}>
        <button class="chip" class:active={!view.enabled} type="button" data-state="off" disabled={busy !== ''} onclick={() => switchTo(false)}>{tr('common.off')}</button>
        <button class="chip" class:active={view.enabled} type="button" data-state="active" disabled={busy !== ''} onclick={() => switchTo(true)}>{tr('common.active')}</button>
      </div>
    </div>
  </div>

  <form class="form" onsubmit={save} id="signin-form">
    <div class="form-row">
      <span class="label">{tr('signin_settings.provider')}</span>
      <div class="chips segmented" role="group" aria-label={tr('signin_settings.provider')} id="o-profile">
        {#each profiles as p (p.key)}
          <button class="chip" class:active={form.profile === p.key} type="button" data-profile={p.key} onclick={() => (form.profile = p.key)}>{p.label}</button>
        {/each}
      </div>
    </div>

    {#if form.profile === 'keycloak'}
      <div class="form-grid">
        <div class="form-row">
          <label for="o-server">{tr('signin_settings.server')}</label>
          <input class="field" id="o-server" type="text" autocomplete="off" placeholder="https://id.example.org" bind:value={form.server} />
        </div>
        <div class="form-row">
          <label for="o-realm">{tr('signin_settings.realm')}</label>
          <input class="field" id="o-realm" autocomplete="off" bind:value={form.realm} />
        </div>
      </div>
    {:else if form.profile === 'entra'}
      <div class="form-row">
        <label for="o-tenant">{tr('signin_settings.tenant')}</label>
        <input class="field mono" id="o-tenant" autocomplete="off" placeholder="00000000-0000-0000-0000-000000000000" bind:value={form.tenant} />
      </div>
    {:else}
      <div class="form-row">
        <label for="o-issuer">{tr('signin_settings.issuer')}</label>
        <input class="field" id="o-issuer" type="text" autocomplete="off" placeholder="https://login.example.org" bind:value={form.issuer} />
      </div>
    {/if}
    {#if form.profile !== 'generic'}
      <div class="form-row">
        <span class="label">{tr('signin_settings.issuer')}</span>
        <code id="o-issuer-derived" class="info-value">{issuer || '–'}</code>
      </div>
    {/if}
    <div class="form-grid" style="align-items: start">
      <div class="form-row">
        <label for="o-client">{tr('settings.client_id')}</label>
        <input class="field" id="o-client" autocomplete="off" bind:value={form.client_id} />
      </div>
      <SecretField id="o-secret" label={tr('settings.client_secret')} stored={view.has_secret} env={view.secret_env} bind:value={form.client_secret} bind:expires={form.secret_expires} />
    </div>

    <div class="form-row">
      <span class="label">{tr('signin_settings.behaviour')}</span>
      <div class="chips segmented" role="group" aria-label={tr('signin_settings.behaviour')} id="o-behaviour">
        <button class="chip" class:active={!form.auto_redirect} type="button" data-behaviour="button" onclick={() => (form.auto_redirect = false)}>{tr('signin_settings.behaviour_button')}</button>
        <button class="chip" class:active={form.auto_redirect} type="button" data-behaviour="redirect" onclick={() => (form.auto_redirect = true)}>{tr('signin_settings.behaviour_redirect')}</button>
      </div>
    </div>
    <div class="form-grid">
      <div class="form-row">
        <label for="o-name">{tr('signin_settings.display_name')}</label>
        <input class="field" id="o-name" autocomplete="off" placeholder={name} bind:value={form.display_name} />
      </div>
    </div>
    <label class="check"><input type="checkbox" id="o-provider-logout" bind:checked={form.provider_logout} /> {tr('signin_settings.provider_logout')}</label>

    <h2>{tr('signin_settings.accounts')}</h2>
    <label class="check"><input type="checkbox" id="o-auto-create" bind:checked={form.auto_create} /> {tr('signin_settings.auto_create')}</label>
    <label class="check"><input type="checkbox" id="o-link-email" bind:checked={form.link_by_email} /> {tr('signin_settings.link_by_email')}</label>
    <label class="check"><input type="checkbox" id="o-trust-email" bind:checked={form.trust_email} /> {tr('signin_settings.trust_email')}</label>
    <label class="check"><input type="checkbox" id="o-orphan-delete" bind:checked={form.orphan_delete} /> {tr('signin_settings.orphan_delete')}</label>
    {#if form.orphan_delete}
      <div class="form-row" style="max-width: 220px">
        <label for="o-orphan-days">{tr('signin_settings.orphan_days')}</label>
        <input class="field" id="o-orphan-days" type="number" min="1" max="3650" bind:value={form.orphan_days} />
      </div>
    {/if}

    {#if hasDirectory}
      <h2>{tr('signin_settings.directory')}</h2>
      <label class="check"><input type="checkbox" id="o-directory" bind:checked={form.directory} /> {tr('signin_settings.directory_read')}</label>
      {#if form.directory}
        <label class="check"><input type="checkbox" id="o-sync-auto" bind:checked={form.sync_auto} /> {tr('signin_settings.sync_auto')}</label>
        {#if form.sync_auto}
          <div class="form-row" style="max-width: 220px">
            <label for="o-sync-minutes">{tr('signin_settings.sync_minutes')}</label>
            <input class="field" id="o-sync-minutes" type="number" min="5" max="10080" bind:value={form.sync_minutes} />
          </div>
        {/if}
      {/if}
    {/if}

    <label class="check"><input type="checkbox" id="o-advanced" bind:checked={advanced} /> {tr('signin_settings.advanced')}</label>
    {#if advanced}
      <div class="form-grid">
        <div class="form-row">
          <label for="o-scopes">{tr('settings.scopes')}</label>
          <input class="field" id="o-scopes" autocomplete="off" bind:value={form.scopes} />
        </div>
        <div class="form-row">
          <label for="o-tolerance">{tr('signin_settings.tolerance')}</label>
          <input class="field" id="o-tolerance" type="number" min="0" max="120" bind:value={form.tolerance} />
        </div>
        <div class="form-row">
          <label for="o-session-hours">{tr('signin_settings.session_hours')}</label>
          <input class="field" id="o-session-hours" type="number" min="1" max="720" bind:value={form.session_hours} />
        </div>
      </div>
      {#if form.profile === 'generic'}
        <div class="form-row">
          <label for="o-claims">{tr('signin_settings.claim_paths')}</label>
          <input class="field mono" id="o-claims" autocomplete="off" bind:value={form.claim_paths} />
        </div>
        <div class="form-grid">
          <div class="form-row">
            <label for="o-claim-username">{tr('signin_settings.claim_username')}</label>
            <input class="field mono" id="o-claim-username" autocomplete="off" placeholder="preferred_username" bind:value={form.claim_username} />
          </div>
          <div class="form-row">
            <label for="o-claim-name">{tr('signin_settings.claim_name')}</label>
            <input class="field mono" id="o-claim-name" autocomplete="off" placeholder="name" bind:value={form.claim_name} />
          </div>
          <div class="form-row">
            <label for="o-claim-email">{tr('signin_settings.claim_email')}</label>
            <input class="field mono" id="o-claim-email" autocomplete="off" placeholder="email" bind:value={form.claim_email} />
          </div>
        </div>
      {/if}
    {/if}

    <div class="row" id="signin-actions">
      <button class="btn primary" type="submit" disabled={busy !== ''}>{tr('common.save')}</button>
      <button class="btn" type="button" id="o-check" disabled={busy !== ''} onclick={runCheck}>{busy === 'check' ? tr('common.checking') : tr('common.check_connection')}</button>
      <button class="btn" type="button" id="o-test" disabled={busy !== '' || view.status === 'unset'} onclick={runTest}>{tr('signin_settings.test_sign_in')}</button>
      {#if view.directory}
        <button class="btn" type="button" id="o-sync" disabled={busy !== ''} onclick={sync}>{busy === 'sync' ? tr('signin_settings.syncing') : tr('signin_settings.sync_directory')}</button>
        <button class="btn" type="button" id="o-provision" disabled={busy !== ''} onclick={() => (dialog = 'provision')}>{tr('signin_settings.provision')}</button>
      {/if}
      <button class="btn" type="button" id="o-orphans" disabled={busy !== '' || view.status === 'unset'} onclick={() => (dialog = 'orphans')}>{tr('signin_settings.orphans')}</button>
    </div>
    {#if view.last_sync}
      <p class="hint" id="signin-sync">{tr('signin_settings.last_sync', { at: fmtDate(view.last_sync.at), groups: view.last_sync.groups, roles: view.last_sync.roles })}</p>
    {/if}
  </form>

  {#if check}
    <div class="section" id="signin-check">
      <h2>{tr('common.last_check_at', { at: fmtDate(check.at) })}{#if view.tested}{' · ' + tr('signin_settings.tested')}{/if}</h2>
      <ul class="check-steps">
        {#each check.steps as s (s.key)}
          <li class:ok={s.ok} class:bad={!s.ok && !s.skipped} data-step={s.key}>
            <span class="mark">{s.skipped ? '–' : s.ok ? '✓' : '✗'}</span>
            <span>{tr(s.key)}{#if checkText(s)}: <span class:muted={s.ok || s.skipped}>{checkText(s)}</span>{/if}</span>
          </li>
        {/each}
      </ul>
    </div>
  {/if}

  <div class="section" id="signin-provider">
    <h2>{tr('common.provider_setup')}</h2>
    {#each provider.values as [id, label, value] (id)}
      <div class="form-row">
        <span class="label">{label}</span>
        <div class="copy-block" style="margin-top: 0"><code {id}>{value}</code><button class="btn small" type="button" onclick={() => copyText(value)}>{tr('common.copy')}</button></div>
      </div>
    {/each}
    <ul class="checklist" id="signin-checklist">
      {#each provider.steps as step (step)}
        <li data-step={step}>{tr('signin_provider.step_' + step)}</li>
      {/each}
    </ul>
  </div>

  {@render children?.()}

  <div class="section" id="local-login">
    <h2>{tr('signin_settings.local_login')}</h2>
    <div class="copy-block" style="margin-top: 0"><code id="o-local-url">{view.urls.local_login}</code><button class="btn small" type="button" onclick={() => copyText(view.urls.local_login)}>{tr('common.copy')}</button></div>
  </div>
</div>

{#if dialog === 'provision'}
  <ProvisionDialog onclose={() => (dialog = '')} onchanged={() => onchanged?.()} />
{:else if dialog === 'orphans'}
  <OrphansDialog onclose={() => (dialog = '')} onchanged={() => onchanged?.()} />
{/if}
