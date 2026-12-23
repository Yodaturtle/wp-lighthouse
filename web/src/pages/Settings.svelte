<script>
  import { tr } from '../lib/i18n.js';
  import Loading from '../components/Loading.svelte';
  import { onMount, tick } from 'svelte';
  import { get } from '../lib/api.js';
  import { app, fail, toast, go, loadSession, loadInfo } from '../lib/app.svelte.js';
  import MailSettings from '../components/MailSettings.svelte';
  import SignInSettings from '../components/SignInSettings.svelte';
  import SignInMappings from '../components/SignInMappings.svelte';
  import MonitorSettings from '../components/MonitorSettings.svelte';
  import BackupDefaults from '../components/BackupDefaults.svelte';
  import AdvisorySettings from '../components/AdvisorySettings.svelte';
  import NotifySettings from '../components/NotifySettings.svelte';
  import ActivityRules from '../components/ActivityRules.svelte';
  import PrivacyReport from '../components/PrivacyReport.svelte';
  import Gateways from '../components/Gateways.svelte';
  import Storages from '../components/Storages.svelte';
  import SettingsGeneral from './settings/SettingsGeneral.svelte';
  import SettingsGroups from './settings/SettingsGroups.svelte';
  import SettingsCoupling from './settings/SettingsCoupling.svelte';
  import SettingsSystem from './settings/SettingsSystem.svelte';
  import SettingsUsers from './settings/SettingsUsers.svelte';
  import SettingsRetention from './settings/SettingsRetention.svelte';
  import SettingsInstance from './settings/SettingsInstance.svelte';
  import { settingsTabs } from '../lib/settingsindex.js';

  const tabs = settingsTabs();
  const tabOfPart = Object.fromEntries(tabs.flatMap((t) => t.parts.map((p) => [p.key, t.key])));

  // System status, refreshed while the tab is open.
  let system = $state(null);
  $effect(() => {
    if (part !== 'system') return;
    let timer;
    const tick = async () => {
      try {
        system = await get('/api/system', { quiet: true });
      } catch (err) {
        fail(err);
      }
      timer = setTimeout(tick, 10000);
    };
    tick();
    return () => clearTimeout(timer);
  });
  // The address names a part; a tab alone leads to its first part. The permissions moved into
  // the sign-in part; their old address leads there.
  const part = $derived.by(() => {
    const p = app.route.params[0] === 'rights' ? 'login' : app.route.params[0];
    if (tabOfPart[p]) return p;
    return tabs.find((t) => t.key === p)?.parts[0].key || 'general';
  });
  const tab = $derived(tabOfPart[part]);
  const parts = $derived(tabs.find((t) => t.key === tab).parts);

  let settings = $state(null);
  let general = $state({ app_name: '', base_url: '', stepup_required: true, second_factor_required: false, language: '' });
  let retention = $state({ audit_days: 365, job_days: 180, history_days: 730, mail_log_days: 90, notification_days: 90, fetched_days: 7, backup_days: 30 });
  let groups = $state([]);
  let users = $state([]);
  let coupling = $state({ tokens: [], remotes: [] });
  let ownPlugins = $state([]);

  const rights = [
    { value: 'read', label: tr('settings.level_read'), hint: tr('settings.level_read_hint') },
    { value: 'update', label: tr('settings.level_maintain'), hint: tr('settings.level_maintain_hint') },
    { value: 'manage', label: tr('settings.level_manage'), hint: tr('settings.level_manage_hint') },
    { value: 'login', label: tr('common.backend_login'), hint: tr('settings.login_backend_hint') },
    { value: 'repository', label: tr('settings.maintain_repo'), hint: tr('settings.maintain_repo_hint') },
    { value: 'sysadmin', label: tr('settings.sysadmin'), hint: tr('settings.sysadmin_hint') }
  ];

  async function load() {
    try {
      const [s, g, u, cp, rp] = await Promise.all([get('/api/settings'), get('/api/groups'), get('/api/users'), get('/api/coupling'), get('/api/repo/plugins')]);
      coupling = cp;
      // What can be handed over: plugins uploaded here. The connector lives in every instance already.
      ownPlugins = rp.filter((x) => !x.remote_id && x.slug !== 'lighthouse-connector').sort((a, b) => a.name.localeCompare(b.name));
      settings = s;
      general = { app_name: s.app_name, base_url: s.base_url, stepup_required: s.stepup_required, second_factor_required: s.second_factor_required, language: s.language };
      retention = { ...s.retention };
      groups = g;
      users = u;
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    // The own account is changed in its own dialog; the list of accounts follows.
    window.addEventListener('lh-account-changed', load);
    return () => window.removeEventListener('lh-account-changed', load);
  });

  // A setting chosen in the quick search: its label is looked for on the tab, the field comes into
  // view, is marked for a moment and gets the focus. Parts that load later are waited for briefly.
  let body = $state();
  $effect(() => {
    const find = app.route.query?.find;
    if (!find || !settings || !body) return;
    part;
    let timer;
    let tries = 0;
    const norm = (t) => t.replace(/\s+/g, ' ').trim();
    const seek = async () => {
      await tick();
      const hit = [...body.querySelectorAll('label, legend, h2, h3')].find((n) => norm(n.textContent) === norm(find));
      if (!hit) {
        if (++tries < 20) timer = setTimeout(seek, 150);
        return;
      }
      const spot = hit.closest('.setting, .form-row, .check, fieldset, .card, section') || hit;
      spot.scrollIntoView({ block: 'center', behavior: 'smooth' });
      spot.classList.add('spot');
      timer = setTimeout(() => spot.classList.remove('spot'), 2400);
      const field = hit.htmlFor ? document.getElementById(hit.htmlFor) : hit.querySelector('input, select, textarea');
      field?.focus({ preventScroll: true });
    };
    seek();
    return () => clearTimeout(timer);
  });

  // Returns whether the change went through, so a dialog can stay open with what was entered.
  async function save(fn, message = tr('common.saved')) {
    try {
      await fn();
      toast(message);
      await load();
      await loadSession();
      await loadInfo();
      return true;
    } catch (err) {
      fail(err);
      return false;
    }
  }

  // After a change made inside a tab of its own: the settings, the session and the sign-in page follow.
  async function refresh() {
    await load();
    await loadSession();
    await loadInfo();
  }
</script>

<div class="page-head"><h1>{tr('common.settings')}</h1></div>

<div class="card" id="settings-card">
  <div class="dialog-tabs">
    <div class="tabs" role="tablist" id="settings-tabs">
      {#each tabs as t (t.key)}
        <button class="tab" class:active={tab === t.key} role="tab" aria-selected={tab === t.key} type="button" data-tab={t.key} onclick={() => go('settings/' + t.parts[0].key)}>{t.label}</button>
      {/each}
    </div>
  </div>
  {#if parts.length > 1}
    <div class="tabs sub-tabs part-tabs" role="tablist" id="settings-parts" aria-label={tabs.find((t) => t.key === tab).label}>
      {#each parts as p (p.key)}
        <button class="tab" class:active={part === p.key} role="tab" aria-selected={part === p.key} type="button" data-part={p.key} onclick={() => go('settings/' + p.key)}>{p.label}</button>
      {/each}
    </div>
  {/if}

  <div bind:this={body}>
  {#if !settings}
    <Loading />
  {:else if part === 'general'}
    <SettingsGeneral {settings} bind:general {save} />
  {:else if part === 'checks'}
    <MonitorSettings onsaved={load} />
  {:else if part === 'backups'}
    <BackupDefaults onsaved={load} />
  {:else if part === 'advisories'}
    <AdvisorySettings onsaved={load} />
  {:else if part === 'login'}
    <SignInSettings view={settings.oidc} onchanged={refresh}>
      <SignInMappings oidc={settings.oidc} {groups} {rights} />
    </SignInSettings>
  {:else if part === 'groups'}
    <SettingsGroups {settings} {groups} {save} />
  {:else if part === 'mail'}
    <MailSettings view={settings.mail} />
  {:else if part === 'events'}
    <NotifySettings onsaved={load} />
  {:else if part === 'rules'}
    <ActivityRules />
  {:else if part === 'coupling'}
    <SettingsCoupling {groups} {coupling} {ownPlugins} {load} {save} />
  {:else if part === 'storages'}
    <Storages repository={true} back="settings/storages" />
  {:else if part === 'gateways'}
    <Gateways />
  {:else if part === 'system'}
    <SettingsSystem {system} />
  {:else if part === 'users'}
    <SettingsUsers {settings} {groups} {users} {load} />
  {:else if part === 'retention'}
    <SettingsRetention bind:retention {save} />
  {:else if part === 'privacy'}
    <PrivacyReport />
  {:else}
    <SettingsInstance {settings} {load} />
  {/if}
  </div>
</div>
