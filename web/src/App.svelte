<script>
  import { tr, language, languages } from './lib/i18n.js';
  import ActionMenu from './components/ActionMenu.svelte';
  import { PRODUCT, instanceName } from './lib/format.js';
  import { onMount, untrack } from 'svelte';
  import { fly, fade } from 'svelte/transition';
  import { app, parseRoute, loadInfo, loadSession, initTheme, setTheme, go, toast, clearToasts, closeConfirm, isAdmin, canManageAny, refreshRunning, securityEnabled, canRepo, takeIn } from './lib/app.svelte.js';
  import { api, onStepUp, post, put } from './lib/api.js';
  import Dialog from './components/Dialog.svelte';
  import ContextMenu from './components/ContextMenu.svelte';
  import BackendFrame from './components/BackendFrame.svelte';
  import UpdatePicker from './components/UpdatePicker.svelte';
  import { resumeFrame } from './lib/actions.js';
  import Loading from './components/Loading.svelte';
  import Account from './components/Account.svelte';
  import QuickSearch from './components/QuickSearch.svelte';
  import { passkeysSupported, usePasskey, passkeyCancelled, passkeyMessage } from './lib/webauthn.js';
  import Setup from './pages/Setup.svelte';
  import Login from './pages/Login.svelte';
  import SignInTest from './pages/SignInTest.svelte';
  import Overview from './pages/Overview.svelte';
  import Sites from './pages/Sites.svelte';
  import Repo from './pages/Repo.svelte';
  import Bundles from './pages/Bundles.svelte';
  import Plugins from './pages/Plugins.svelte';
  import StorePage from './pages/Store.svelte';
  import Jobs from './pages/Jobs.svelte';
  import Notifications from './pages/Notifications.svelte';
  import NotificationBell from './components/NotificationBell.svelte';
  import Security from './pages/Security.svelte';
  import Backups from './pages/Backups.svelte';
  import Comments from './pages/Comments.svelte';
  import Privacy from './pages/Privacy.svelte';
  import Users from './pages/Users.svelte';
  import Audit from './pages/Audit.svelte';
  import SiteActivity from './pages/SiteActivity.svelte';
  import ActivityRulesPage from './pages/ActivityRulesPage.svelte';
  import Settings from './pages/Settings.svelte';
  import Handoff from './pages/Handoff.svelte';
  import JobDialog from './pages/JobDialog.svelte';
  import IntakeDialog from './components/IntakeDialog.svelte';
  import RunningJobs from './components/RunningJobs.svelte';

  // Messages come and go with a short movement unless the system asks for none.
  const motion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 0 : 160;

  let stepPassword = $state('');
  let account = $state(false);
  let runningList = $state(false);
  let stepCode = $state('');
  let stepError = $state('');
  let stepBusy = $state(false);

  // Running jobs are followed as long as someone is signed in.
  $effect(() => {
    if (app.session && !app.session.second_factor_setup) untrack(refreshRunning);
  });

  // A file dropped next to a drop area must not replace Lighthouse in the browser window.
  // While files are dragged over the window, the entry of the plugins shows that it takes them.
  let dragging = $state(false);
  let overPlugins = $state(false);
  let dragEnd = 0;
  const holdFiles = (e) => {
    const files = [...(e.dataTransfer?.types || [])].includes('Files');
    clearTimeout(dragEnd);
    dragging = files && e.type === 'dragover';
    // Leaving the window sends no event of its own; without further movement the drag is over.
    if (dragging) dragEnd = setTimeout(() => (dragging = false), 400);
    if (e.defaultPrevented || !files) return;
    e.preventDefault();
    if (e.type === 'dragover') e.dataTransfer.dropEffect = 'none';
  };
  const takesFiles = (item, e) => item.name === 'plugins' && canRepo() && [...(e.dataTransfer?.types || [])].includes('Files');
  function navOver(item, e) {
    if (!takesFiles(item, e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
    overPlugins = true;
  }
  function navDrop(item, e) {
    if (!takesFiles(item, e)) return;
    e.preventDefault();
    overPlugins = false;
    takeIn(e.dataTransfer.files);
  }
  onMount(() => {
    window.addEventListener('dragover', holdFiles);
    window.addEventListener('drop', holdFiles);
    return () => {
      window.removeEventListener('dragover', holdFiles);
      window.removeEventListener('drop', holdFiles);
    };
  });

  // Without the state of the instance nothing is shown but an error; in particular not the
  // setup, which the server alone decides on.
  let stateFailed = $state(false);
  // Notices name the affected part through a key of its own in the language pack.
  const noticeText = (n) => tr(n.key, { ...n.params, secretName: n.params?.secret ? tr('notices.secret_' + n.params.secret) : '' });
  async function start() {
    stateFailed = false;
    try {
      await loadInfo();
      if (app.info.initialized) await loadSession();
    } catch (e) {
      stateFailed = true;
    }
    app.ready = true;
  }

  async function retryStart() {
    app.ready = false;
    await start();
    if (app.session && !app.session.second_factor_setup) resumeFrame();
  }

  onMount(async () => {
    initTheme();
    parseRoute();
    window.addEventListener('hashchange', parseRoute);
    window.addEventListener('hashchange', () => (runningList = false));
    window.addEventListener('lh-unauthenticated', () => (app.session = null));
    window.addEventListener('lh-factor-required', () => {
      if (app.session && !app.session.second_factor_setup) loadSession();
    });
    onStepUp(
      () =>
        new Promise((resolve) => {
          stepPassword = '';
          stepCode = '';
          stepError = '';
          app.stepUp = { resolve };
        })
    );
    await start();
    if (app.session && !app.session.second_factor_setup) resumeFrame();
  });

  // Result of a confirmation at the identity provider. The address of the result is left at
  // once and handled exactly once: showing the message changes state this effect must not
  // depend on, otherwise it would run again for every message it shows.
  let stepUpHandled = false;
  $effect(() => {
    if (!(app.ready && app.route.name === 'stepup')) {
      stepUpHandled = false;
      return;
    }
    const ok = app.route.query.result === 'ok';
    if (stepUpHandled) return;
    stepUpHandled = true;
    if (app.route.query.popup) {
      // The confirmation ran in its own window: tell the page that waits and close.
      try {
        const channel = new BroadcastChannel(STEPUP_CHANNEL);
        channel.postMessage({ result: ok ? 'ok' : 'failed' });
        channel.close();
      } catch {
        // Without the channel the waiting page notices the closed window and asks the server.
      }
      window.close();
      return;
    }
    untrack(() => {
      let back = 'overview';
      try {
        back = sessionStorage.getItem('lh-return') || back;
        sessionStorage.removeItem('lh-return');
      } catch {
        back = 'overview';
      }
      // Never return to the address of a result: it would be handled again.
      if (back.startsWith('stepup')) back = 'overview';
      go(back);
      toast(ok ? tr('shell.stepup_done_retry') : tr('shell.stepup_failed'), ok ? 'ok' : 'error');
      loadSession();
    });
  });

  const nav = $derived([
    { name: 'overview', label: tr('common.overview') },
    { name: 'sites', label: tr('common.sites') },
    { name: 'plugins', label: tr('common.plugins'), also: ['repo', 'bundles', 'store'] },
    { name: 'comments', label: tr('comments.title') },
    ...(securityEnabled() ? [{ name: 'security', label: tr('common.security') }] : []),
    ...(canManageAny() ? [{ name: 'backups', label: tr('site_backups.title') }, { name: 'users', label: tr('common.users') }] : []),
    { name: 'jobs', label: tr('common.activity'), also: ['audit', 'notifications', 'site-activity', 'activity-rules'] },
    ...(isAdmin() ? [{ name: 'privacy', label: tr('common.privacy') }, { name: 'settings', label: tr('common.settings') }] : [])
  ]);

  async function logout() {
    const viaProvider = app.session?.user?.kind === 'oidc';
    let res = null;
    try {
      res = await post('/api/logout');
    } catch {
      // The session is gone either way.
    }
    if (res?.logout_url) {
      // Signed out at the identity provider as well; it sends the browser back afterwards.
      window.location.href = res.logout_url;
      return;
    }
    try {
      sessionStorage.setItem('lh-logged-out', viaProvider ? 'oidc' : 'local');
    } catch {
      // Without storage the sign-in page may redirect again; harmless.
    }
    app.session = null;
    await loadInfo();
    go('login');
  }

  function finishStepUp(result) {
    if (stepWaiting) {
      stepWindow?.close();
      stopWaiting();
    }
    const s = app.stepUp;
    app.stepUp = null;
    s?.resolve(result);
  }

  // An account with a passkey and no authenticator app confirms only with the passkey.
  const stepPasskeyOnly = $derived(app.session?.passkeys > 0 && !app.session?.user.totp_enabled);

  async function submitStepUp(e) {
    e.preventDefault();
    stepBusy = true;
    stepError = '';
    try {
      await api('POST', '/api/stepup', { password: stepPassword, code: stepCode }, { quiet: true, retried: true });
      stepCode = '';
      await loadSession();
      finishStepUp(true);
    } catch (err) {
      stepError = err.message;
    }
    stepBusy = false;
  }

  async function stepUpWithPasskey() {
    stepBusy = true;
    stepError = '';
    try {
      const start = await api('POST', '/api/stepup/passkey/start', {}, { quiet: true, retried: true });
      const credential = await usePasskey(start.options);
      await api('POST', '/api/stepup/passkey/finish', { id: start.id, credential }, { quiet: true, retried: true });
      await loadSession();
      finishStepUp(true);
    } catch (err) {
      if (!passkeyCancelled(err)) stepError = passkeyMessage(err, tr('shell.stepup_failed'));
    }
    stepBusy = false;
  }

  // The confirmation at the identity provider runs in its own window, so the page that asked
  // for it keeps what was entered and repeats the action by itself afterwards.
  const STEPUP_CHANNEL = 'lh-stepup';
  let stepWaiting = $state(false);
  let stepWindow = null;
  let stepChannel = null;
  let stepTimer = 0;

  function stopWaiting() {
    stepWaiting = false;
    clearInterval(stepTimer);
    stepChannel?.close();
    stepChannel = null;
    stepWindow = null;
  }

  async function stepUpConfirmed() {
    stopWaiting();
    await loadSession();
    finishStepUp(true);
  }

  function stepUpAtProvider() {
    stepError = '';
    const width = 520;
    const height = 720;
    const left = Math.max(0, window.screenX + (window.outerWidth - width) / 2);
    const top = Math.max(0, window.screenY + (window.outerHeight - height) / 2);
    stepWindow = window.open('/auth/oidc/login?purpose=stepup&popup=1', 'lh-stepup', `popup=yes,width=${width},height=${height},left=${left},top=${top}`);
    if (!stepWindow) {
      // The browser refused the window: the confirmation takes over this page instead.
      try {
        const here = window.location.hash.replace(/^#\/?/, '');
        sessionStorage.setItem('lh-return', here.startsWith('stepup') ? 'overview' : here);
      } catch {
        // Without storage the user simply lands on the overview afterwards.
      }
      window.location.href = '/auth/oidc/login?purpose=stepup';
      return;
    }
    stepWaiting = true;
    try {
      stepChannel = new BroadcastChannel(STEPUP_CHANNEL);
      stepChannel.onmessage = (e) => {
        if (e.data?.result === 'ok') stepUpConfirmed();
        else {
          stopWaiting();
          stepError = tr('shell.stepup_failed');
        }
      };
    } catch {
      stepChannel = null;
    }
    // A window closed without a message: the session tells whether the confirmation went through.
    const opened = stepWindow;
    stepTimer = setInterval(async () => {
      if (!opened.closed) return;
      clearInterval(stepTimer);
      if (!stepWaiting) return;
      const before = app.session?.stepup_until || 0;
      await loadSession();
      if (!stepWaiting) return;
      if ((app.session?.stepup_until || 0) > Math.max(before, Date.now() / 1000)) stepUpConfirmed();
      else stopWaiting();
    }, 400);
  }

  // The language of the interface for this person; '' follows the instance. Another language
  // than the one shown loads the page again in it.
  async function chooseLanguage(code) {
    try {
      await put('/api/account/language', { language: code });
      await loadSession();
    } catch (err) {
      toast(err.message, 'error');
    }
  }
</script>

{#if !app.ready}
  <div class="center"><Loading /></div>
{:else if stateFailed || !app.info}
  <div class="center" id="state-failed">
    <div class="card">
      <p>{tr('shell.state_unavailable')}</p>
      <button class="btn primary" type="button" onclick={retryStart}>{tr('common.retry')}</button>
    </div>
  </div>
{:else if !app.info.initialized || app.setupPending}
  <Setup />
{:else if app.route.name === 'stepup' && app.route.query.popup}
  <div class="center"><span class="muted">{app.route.query.result === 'ok' ? tr('shell.stepup_done_close_window') : tr('shell.stepup_failed_close_window')}</span></div>
{:else if !app.session}
  <Login />
{:else if app.session.second_factor_setup}
  <!-- The second factor the instance requires comes first; until then nothing else is open. -->
  <div class="center"></div>
  <Account setup onclose={logout} />
{:else if app.route.name === 'signin-test'}
  <SignInTest />
{:else if app.route.name === 'handoff'}
  <Handoff id={app.route.params[0]} to={app.route.query.to || ''} />
{:else if !app.session.has_access}
  <div class="center">
    <div class="card">
      <div class="brand"><img src="/favicon.svg" alt="" /><span class="brand-text"><span>{PRODUCT}</span>{#if instanceName(app.session.app_name)}<small title={app.session.app_name}>{instanceName(app.session.app_name)}</small>{/if}</span></div>
      <div class="form">
        <h1>{tr('common.no_access')}</h1>
        <p>{tr('shell.account_prefix')} <strong>{app.session.user.username}</strong> {tr('shell.has_no_rights')}</p>
        <button class="btn" type="button" onclick={logout}>{tr('common.sign_out')}</button>
      </div>
    </div>
  </div>
{:else}
  <div class="shell">
    <aside class="sidebar">
      <div class="brand"><img src="/favicon.svg" alt="" /><span class="brand-text"><span>{PRODUCT}</span>{#if instanceName(app.session.app_name)}<small title={app.session.app_name}>{instanceName(app.session.app_name)}</small>{/if}</span></div>
      <nav class="nav" aria-label={tr('shell.main_navigation')}>
        {#each nav as item (item.name)}
          <!-- A click on the page that is already open reads it again. -->
          <a href={'#/' + item.name} class:active={app.route.name === item.name || item.also?.includes(app.route.name)} class:takes-files={dragging && item.name === 'plugins' && canRepo()} class:over={overPlugins && dragging && item.name === 'plugins'} title={dragging && item.name === 'plugins' && canRepo() ? tr('intake.drop_here') : undefined} ondragover={(e) => navOver(item, e)} ondragleave={() => (overPlugins = false)} ondrop={(e) => navDrop(item, e)} onclick={() => app.route.name === item.name && !app.route.params.length && window.dispatchEvent(new Event('lh-job-closed'))}>{item.label}</a>
        {/each}
      </nav>
      {#if app.running.length}
        <button class="nav-running" type="button" title={tr('shell.show_running_jobs')} onclick={() => (app.running.length === 1 ? (app.job = app.running[0].id) : (runningList = true))}>
          <span class="dot" aria-hidden="true"></span>
          {app.running.length === 1 ? tr('shell.one_job_running') : tr('shell.n_jobs_running', { running: app.running.length })}
        </button>
      {/if}
      <div class="sidebar-foot">
        <div class="user-line">
          <button class="name account" type="button" title={(app.session.user.display_name || app.session.user.username) + ' · ' + tr('shell.my_account')} onclick={() => (account = true)}>{app.session.user.display_name || app.session.user.username}</button>
          <button class="icon-btn" type="button" title={app.theme === 'dark' ? tr('shell.light_theme') : tr('shell.dark_theme')} aria-label={tr('shell.switch_theme')} onclick={() => setTheme(app.theme === 'dark' ? 'light' : 'dark')}>
            {app.theme === 'dark' ? '☀' : '☾'}
          </button>
          <ActionMenu id="language-menu" label={language.toUpperCase()}>
            <span data-menu-heading>{tr('shell.language')}</span>
            <button type="button" class:active={!app.session.user.language} onclick={() => chooseLanguage('')}>{tr('shell.language_instance', { language: tr('languages.' + app.info.language) })}</button>
            {#each languages as code (code)}
              <button type="button" class:active={app.session.user.language === code} onclick={() => chooseLanguage(code)}>{tr('languages.' + code)}</button>
            {/each}
          </ActionMenu>
        </div>
        <button class="btn small" type="button" onclick={logout}>{tr('common.sign_out')}</button>
        <span class="hint">{tr('common.version_n', { version: app.session.version })}</span>
      </div>
    </aside>
    <div class="content">
    <header class="topbar"><QuickSearch onaccount={() => (account = true)} /><span class="spacer"></span><NotificationBell /></header>
    <main class="main">
      {#if app.session.paused}
        <div class="banner"><span><strong>{tr('common.commands_paused')}</strong> {tr('shell.no_actions_sent')}</span></div>
      {/if}
      {#each app.session.notices || [] as n (n.key + (n.params?.secret || ''))}
        <div class="banner {n.kind}" data-notice={n.key}><span>{noticeText(n)}</span></div>
      {/each}
      {#if app.route.name === 'sites'}
        <Sites />
      {:else if app.route.name === 'plugins'}
        <Plugins />
      {:else if app.route.name === 'repo'}
        <Repo />
      {:else if app.route.name === 'bundles'}
        <Bundles />
      {:else if app.route.name === 'store' && canManageAny()}
        <StorePage />
      {:else if app.route.name === 'comments'}
        <Comments />
      {:else if app.route.name === 'security'}
        <Security />
      {:else if app.route.name === 'backups' && canManageAny()}
        <Backups />
      {:else if app.route.name === 'users' && canManageAny()}
        <Users />
      {:else if app.route.name === 'jobs'}
        <Jobs />
      {:else if app.route.name === 'notifications'}
        <Notifications />
      {:else if app.route.name === 'site-activity' && canManageAny()}
        <SiteActivity />
      {:else if app.route.name === 'activity-rules' && canManageAny()}
        <ActivityRulesPage />
      {:else if app.route.name === 'privacy' && isAdmin()}
        <Privacy />
      {:else if app.route.name === 'audit' && isAdmin()}
        <Audit />
      {:else if app.route.name === 'settings' && isAdmin()}
        <Settings />
      {:else}
        <Overview />
      {/if}
    </main>
    </div>
  </div>
{/if}

{#if account && app.session}
  <Account onclose={() => (account = false)} />
{/if}

{#if app.intake}
  {#key app.intake}
    <IntakeDialog files={app.intake.files} pluginId={app.intake.pluginId} onclose={(changed) => { const done = app.intake?.done; app.intake = null; if (changed) done?.(); }} />
  {/key}
{/if}

{#if runningList}
  <RunningJobs onclose={() => (runningList = false)} />
{/if}

{#if app.job}
  {#key app.job}
    <JobDialog id={app.job} onclose={() => { app.job = 0; window.dispatchEvent(new CustomEvent('lh-job-closed')); }} />
  {/key}
{/if}

{#if app.updates}
  <UpdatePicker siteIds={app.updates.siteIds} plugins={app.updates.plugins} onclose={() => (app.updates = null)} />
{/if}

{#if app.frame}
  {#key app.frame}
    <BackendFrame site={app.frame.site} to={app.frame.to} title={app.frame.title} reloaded={!!app.frame.reloaded} onclose={() => { app.frame = null; window.dispatchEvent(new CustomEvent('lh-frame-closed')); }} />
  {/key}
{/if}

<!-- Questions open on top of whatever dialog asks them. -->
{#if app.confirm}
  <Dialog title={app.confirm.title} size="s" onclose={() => closeConfirm(false)}>
    <p>{app.confirm.message}</p>
    {#if app.confirm.check}
      <label class="check" id="confirm-check"><input type="checkbox" bind:checked={app.confirm.checked} /> {app.confirm.check}</label>
    {/if}
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => closeConfirm(false)}>{app.confirm.cancel || tr('common.cancel')}</button>
      <button class="btn {app.confirm.danger ? 'danger' : 'primary'}" type="button" id="confirm-action" disabled={!!app.confirm.check && !app.confirm.checked} onclick={() => closeConfirm(true)}>{app.confirm.action}</button>
    {/snippet}
  </Dialog>
{/if}

{#if app.stepUp}
  <Dialog title={tr('shell.confirm_sign_in')} size="s" onclose={() => finishStepUp(false)}>
    {#if app.session?.user.kind === 'local' && stepPasskeyOnly}
      <p>{tr('shell.confirm_sign_in_for_action')}</p>
      {#if !passkeysSupported()}<p class="error-text">{tr('errors.confirm_with_passkey')}</p>{/if}
      {#if stepError}<p class="error-text">{stepError}</p>{/if}
    {:else if app.session?.user.kind === 'local'}
      <form class="form" id="stepup-form" onsubmit={submitStepUp}>
        <p>{tr('shell.confirm_sign_in_for_action')}</p>
        <div class="form-row">
          <label for="stepup-password">{tr('common.password')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field" id="stepup-password" type="password" autocomplete="current-password" autofocus required bind:value={stepPassword} />
        </div>
        {#if app.session.user.totp_enabled}
          <div class="form-row">
            <label for="stepup-code">{tr('common.totp_or_backup_code')}</label>
            <input class="field mono" id="stepup-code" autocomplete="one-time-code" maxlength="12" required bind:value={stepCode} />
          </div>
        {/if}
        {#if stepError}<p class="error-text">{stepError}</p>{/if}
      </form>
    {:else}
      {#if stepWaiting}
        <p class="loading-line"><span class="spinner" aria-hidden="true"></span> {tr('shell.waiting_for_sign_in_window')}</p>
      {:else}
        <p>{tr('shell.confirm_central_sign_in')}</p>
      {/if}
      {#if stepError}<p class="error-text">{stepError}</p>{/if}
    {/if}
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => finishStepUp(false)}>{tr('common.cancel')}</button>
      {#if app.session?.user.kind === 'local'}
        {#if !stepPasskeyOnly}<button class="btn {app.session.passkeys > 0 && passkeysSupported() ? '' : 'primary'}" type="submit" form="stepup-form" disabled={stepBusy}>{tr('common.confirm')}</button>{/if}
        {#if app.session.passkeys > 0 && passkeysSupported()}<button class="btn primary" type="button" id="stepup-passkey" disabled={stepBusy} onclick={stepUpWithPasskey}>{tr('shell.confirm_with_passkey')}</button>{/if}
      {:else}
        <button class="btn primary" type="button" disabled={stepWaiting} onclick={stepUpAtProvider}>{tr('shell.confirm_sign_in')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}

<ContextMenu />

<div class="toasts" aria-live="polite">
  {#each app.toasts as t (t.id)}
    <button class="toast {t.kind}" type="button" title={tr('common.close')} in:fly={{ y: 12, duration: motion }} out:fade={{ duration: motion }} onclick={clearToasts}>{t.message}</button>
  {/each}
</div>
