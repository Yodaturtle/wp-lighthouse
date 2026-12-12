<script>
  import { tr } from '../lib/i18n.js';
  import { PRODUCT, instanceName } from '../lib/format.js';
  import { onMount } from 'svelte';
  import { app, loadSession, go } from '../lib/app.svelte.js';
  import { api } from '../lib/api.js';
  import { passkeysSupported, autofillSupported, usePasskey, passkeyCancelled, passkeyHere, passkeyElsewhere, passkeyMessage } from '../lib/webauthn.js';

  let username = $state('');
  let password = $state('');
  let code = $state('');
  let needCode = $state(false);
  // After the password: the account has a passkey that confirms the sign-in.
  let second = $state(null);
  let busy = $state(false);
  let error = $state('');

  const providerErrors = {
    oidc_disabled: tr('login.oidc_inactive'),
    rate_limited: tr('login.too_many_attempts'),
    provider: tr('login.provider_unreachable'),
    disabled: tr('login.account_locked'),
    no_access: tr('login.no_access'),
    session: tr('login.session_expired')
  };
  const providerError = $derived(app.route.query.error ? providerErrors[app.route.query.error] || tr('login.sign_in_failed') : '');

  // With "skip the sign-in page" the browser goes straight to the identity provider. ?local=1 keeps the
  // page for local accounts; after signing out or an error it stays as well, so nothing loops.
  // /logged-out and /login?local=1 are the addresses the identity provider and bookmarks use;
  // the same with ?logged_out=1 and /?local=1 comes from earlier versions.
  const search = new URLSearchParams(window.location.search);
  let loggedOut = $state(search.get('logged_out') === '1' || window.location.pathname === '/logged-out');
  // Whoever signed out of a local account gets the form again, not the way to the provider.
  let localSession = $state(false);
  const local = search.get('local') === '1' || app.route.query.local === '1';
  let redirecting = $state(false);
  // After signing out through the identity provider one button leads back in; the form for
  // local accounts only shows on request.
  let showLocal = $state(false);
  const signedOut = $derived(loggedOut && app.info.oidc_enabled && !showLocal && !localSession && !providerError);
  onMount(() => {
    try {
      const was = sessionStorage.getItem('lh-logged-out');
      if (was) loggedOut = true;
      if (was === 'local') localSession = true;
      sessionStorage.removeItem('lh-logged-out');
    } catch {
      // No storage available.
    }
    if (app.info.oidc_auto && !local && !loggedOut && !providerError) {
      redirecting = true;
      window.location.replace('/auth/oidc/login');
      return;
    }
    offerPasskeys();
    return stopOffer;
  });

  // Passkeys: as soon as the page is open, the browser may offer them in the name field, so
  // nobody has to type a name first. The button below does the same on request.
  const passkeys = app.info.passkeys && passkeysSupported();
  // Opened under another address than the one the passkeys belong to, they are not offered.
  let elsewhere = $state(false);
  let offer = null; // the request waiting in the background
  let renew = 0;

  // Pause before passkeys are offered again after a failure, in milliseconds.
  let offerPause = 2000;

  function stopOffer() {
    clearTimeout(renew);
    offer?.abort();
    offer = null;
  }

  async function signedIn() {
    await loadSession();
    if (app.route.name === 'login') go('overview');
  }

  async function offerPasskeys() {
    stopOffer();
    if (!passkeys || !(await autofillSupported())) return;
    const mine = new AbortController();
    offer = mine;
    try {
      const start = await api('POST', '/api/login/passkey/start', {}, { quiet: true });
      if (!passkeyHere(start.options)) {
        elsewhere = true;
        offer = null;
        return;
      }
      // A challenge is valid for a limited time; a page left open gets a new one before that.
      renew = setTimeout(offerPasskeys, 8 * 60 * 1000);
      const credential = await usePasskey(start.options, { autofill: true, signal: mine.signal });
      busy = true;
      error = '';
      await api('POST', '/api/login/passkey/finish', { id: start.id, credential }, { quiet: true });
      await signedIn();
    } catch (err) {
      if (passkeyElsewhere(err)) {
        elsewhere = true;
        clearTimeout(renew);
      } else if (offer === mine && !passkeyCancelled(err)) {
        error = passkeyMessage(err, tr('login.passkey_failed'));
        // Offered again after a pause that grows, so a failing offer does not repeat at once.
        clearTimeout(renew);
        renew = setTimeout(offerPasskeys, offerPause);
        offerPause = Math.min(offerPause * 2, 60000);
      }
    }
    busy = false;
  }

  async function passkeyLogin() {
    stopOffer();
    busy = true;
    error = '';
    try {
      const start = await api('POST', '/api/login/passkey/start', {}, { quiet: true });
      if (!passkeyHere(start.options)) throw new DOMException('', 'SecurityError');
      const credential = await usePasskey(start.options);
      await api('POST', '/api/login/passkey/finish', { id: start.id, credential }, { quiet: true });
      await signedIn();
    } catch (err) {
      if (!passkeyCancelled(err)) error = passkeyMessage(err, tr('login.passkey_failed'));
      if (passkeyElsewhere(err)) elsewhere = true;
      else offerPasskeys();
    }
    busy = false;
  }

  async function submit(e) {
    e.preventDefault();
    busy = true;
    error = '';
    try {
      const res = await api('POST', '/api/login', { username, password, code: needCode ? code : '' }, { quiet: true });
      if (res?.passkey_required) {
        // The password was accepted; the account confirms with its passkey.
        stopOffer();
        second = res;
        busy = false;
        await confirmSecond();
        return;
      }
      stopOffer();
      await signedIn();
    } catch (err) {
      if (err.code === 'TOTP_REQUIRED') {
        // The password was accepted; the account has a second factor.
        needCode = true;
      } else {
        error = err.message;
        if (err.code !== 'TOTP_INVALID') needCode = false;
        code = '';
      }
    }
    busy = false;
  }

  async function confirmSecond() {
    busy = true;
    error = '';
    try {
      if (!passkeyHere(second.options)) throw new DOMException('', 'SecurityError');
      const credential = await usePasskey(second.options);
      await api('POST', '/api/login/passkey/second', { id: second.id, credential }, { quiet: true });
      await signedIn();
    } catch (err) {
      if (!passkeyCancelled(err)) error = passkeyMessage(err, tr('login.passkey_failed'));
      // A ceremony is used once; a new try starts with the password again.
      if (err?.code === 'PASSKEY_EXPIRED' || err?.code === 'PASSKEY_FAILED' || err?.code === 'RATE_LIMITED') restart();
    }
    busy = false;
  }

  // Back to the form; the passkey asked for after the password has to be requested anew.
  function restart() {
    second = null;
    needCode = false;
    code = '';
    password = '';
    offerPasskeys();
  }

  function useCode() {
    second = null;
    needCode = true;
  }
</script>

<div class="center">
  <div class="card">
    <div class="brand"><img src="/favicon.svg" alt="" /><span class="brand-text"><span>{PRODUCT}</span>{#if instanceName(app.info.app_name)}<small>{instanceName(app.info.app_name)}</small>{/if}</span></div>
    <div class="form">
      {#if providerError}<p class="error-text">{providerError}</p>{/if}
      {#if loggedOut}<p class="signed-out">{tr('login.signed_out')}</p>{/if}
      {#if redirecting}<p class="muted">{tr('login.redirecting')}</p>{/if}
      {#if app.info.oidc_enabled}
        <a class="btn primary" id="l-central" href="/auth/oidc/login">{signedOut ? tr('login.sign_in_again') : tr('login.sign_in_with', { name: app.info.oidc_name })}</a>
      {/if}
      {#if signedOut}
        <button class="btn" type="button" onclick={() => (showLocal = true)}>{tr('login.sign_in_local')}</button>
      {/if}
      {#if !signedOut && (!app.info.oidc_auto || local || loggedOut || providerError)}
        {#if second}
          <div class="form">
            <p class="muted">{tr('login.passkey_second_hint')}</p>
            {#if error}<p class="error-text">{error}</p>{/if}
            <button class="btn primary" type="button" id="login-second" disabled={busy} onclick={confirmSecond}>{tr('login.passkey_second')}</button>
            {#if second.code_allowed}<button class="btn" type="button" id="login-use-code" disabled={busy} onclick={useCode}>{tr('login.use_code_instead')}</button>{/if}
            <button class="btn" type="button" id="login-back" disabled={busy} onclick={restart}>{tr('common.back')}</button>
          </div>
        {:else}
        <form class="form" onsubmit={submit}>
          {#if passkeys && !elsewhere}<button class="btn {app.info.oidc_enabled ? '' : 'primary'}" type="button" id="login-passkey" disabled={busy} onclick={passkeyLogin}>{tr('login.sign_in_passkey')}</button>{/if}
          <div class="form-row">
            <label for="l-user">{tr('common.username')}</label>
            <input class="field" id="l-user" autocomplete="username webauthn" required bind:value={username} />
          </div>
          <div class="form-row">
            <label for="l-pass">{tr('common.password')}</label>
            <input class="field" id="l-pass" type="password" autocomplete="current-password" required bind:value={password} />
          </div>
          {#if needCode}
            <div class="form-row">
              <label for="l-code">{tr('common.totp_or_backup_code')}</label>
              <!-- svelte-ignore a11y_autofocus -->
              <input class="field mono" id="l-code" autocomplete="one-time-code" maxlength="12" required autofocus bind:value={code} />
            </div>
          {/if}
          {#if error}<p class="error-text">{error}</p>{/if}
          <button class="btn {app.info.oidc_enabled || (passkeys && !elsewhere) ? '' : 'primary'}" type="submit" disabled={busy}>{tr('login.sign_in')}</button>
        </form>
        {/if}
      {/if}
      <span class="hint">{tr('common.version_n', { version: app.info.version })}</span>
    </div>
  </div>
</div>

<style>
  .signed-out {
    margin: 0;
    font-weight: 600;
  }
</style>
