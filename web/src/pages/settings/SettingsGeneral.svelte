<script>
  // General settings of the instance.
  import { tr, languages } from '../../lib/i18n.js';
  import { post, put } from '../../lib/api.js';
  import { fail, toast, loadInfo, loadSession } from '../../lib/app.svelte.js';
  import { fmtAgo } from '../../lib/format.js';
  import Combobox from '../../components/Combobox.svelte';

  let { settings, general = $bindable(), inventoryDialog = $bindable(), monitor = $bindable(), advisories = $bindable(), advisoryState = $bindable(), save } = $props();

  const probeModes = [
    { value: 'standard', label: tr('common.standard'), hint: tr('common.probe_standard_hint') },
    { value: 'gentle', label: tr('common.gentle'), hint: tr('common.probe_gentle_hint') },
    { value: 'off', label: tr('common.off') }
  ];
  const probeHints = {
    standard: tr('settings.probe_standard_desc'),
    gentle: tr('settings.probe_gentle_desc'),
    off: tr('settings.probe_off_desc')
  };
  let syncing = $state(false);
  const languageItems = languages.map((code) => ({ value: code, label: tr('languages.' + code) }));
  // The language of the instance applies at once to everybody who chose none.
  const saveGeneral = (e) => (e.preventDefault(), save(async () => {
    await put('/api/settings/general', general);
    await loadInfo();
    await loadSession();
  }));
  const setPaused = (paused) => save(() => put('/api/settings/paused', { paused }), paused ? tr('common.commands_paused') : tr('settings.commands_resumed'));
  const saveMonitor = (e) => (e.preventDefault(), save(() => put('/api/settings/monitor', monitor)));
  const saveAdvisories = (e) => (e.preventDefault(), save(() => put('/api/settings/advisories', advisories)));
  async function syncAdvisories() {
    syncing = true;
    try {
      advisoryState = await post('/api/settings/advisories/sync', {});
      const on = settings.advisories.settings;
      const problem = (on.enabled && advisoryState.error) || (on.plugins && advisoryState.plugins?.error) || '';
      const parts = [];
      if (on.enabled) parts.push(tr('settings.n_advisories_keywords', { count: advisoryState.count }));
      if (on.plugins) parts.push(tr('settings.checked_of_plugins', { checked: advisoryState.plugins.checked, plugins: advisoryState.plugins.plugins }));
      toast(problem ? tr('settings.fetch_failed_colon') + " " + problem : tr('settings.fetched_list', { join: parts.join(', ') }), problem ? 'error' : undefined);
    } catch (err) {
      fail(err);
    }
    syncing = false;
  }
</script>

<div style="padding: 18px; max-width: 720px">
  <form class="form" onsubmit={saveGeneral}>
    <div class="form-grid">
      <div class="form-row">
        <label for="g-name">{tr('common.instance_name')}</label>
        <input class="field" id="g-name" required bind:value={general.app_name} />
      </div>
      <div class="form-row">
        <label for="g-url">{tr('settings.public_address')}</label>
        <input class="field" id="g-url" type="url" required bind:value={general.base_url} />
      </div>
      <div class="form-row">
        <label for="g-language">{tr('settings.default_language')}</label>
        <Combobox id="g-language" items={languageItems} bind:value={general.language} />
      </div>
    </div>
    <label class="check"><input type="checkbox" bind:checked={general.stepup_required} /> {tr('settings.stepup_required')}</label>
    <div class="row"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
  </form>
  <div class="section">
    <h2>{tr('settings.regular_checks')}</h2>
    <form class="form" onsubmit={saveMonitor}>
      <label class="check"><input type="checkbox" bind:checked={monitor.enabled} /> {tr('settings.probe_addresses')}</label>
      <div class="form-grid">
        <div class="form-row">
          <label for="m-interval">{tr('settings.interval_minutes')}</label>
          <input class="field" id="m-interval" type="number" min="1" max="60" required disabled={!monitor.enabled} bind:value={monitor.interval} />
        </div>
      </div>
      <div class="form-grid" style="align-items: start">
        <div class="form-row">
          <label for="m-inventory">{tr('settings.inventory_hours')}</label>
          <input class="field" id="m-inventory" type="number" min="0" max="168" required bind:value={monitor.inventory_hours} />
          <span class="hint">{tr('settings.inventory_hours_hint')}</span>
        </div>
        <div class="form-row">
          <span class="label">{tr('settings.inventory_scope')}</span>
          <div class="chips segmented" role="group" aria-label={tr('settings.inventory_scope')} id="m-inventory-scope">
            <button class="chip" class:active={monitor.inventory_scope !== 'all'} type="button" data-scope="own" onclick={() => (monitor.inventory_scope = 'own')}>{tr('settings.inventory_scope_own')}</button>
            <button class="chip" class:active={monitor.inventory_scope === 'all'} type="button" data-scope="all" title={tr('settings.inventory_scope_all_title')} onclick={() => (monitor.inventory_scope = 'all')}>{tr('settings.inventory_scope_all')}</button>
          </div>
          <div><button class="btn small" type="button" id="m-inventory-sites" onclick={() => (inventoryDialog = true)}>{tr('settings.inventory_per_site')}</button></div>
        </div>
        <div class="form-row">
          <label for="m-workers">{tr('settings.job_workers')}</label>
          <input class="field" id="m-workers" type="number" min="1" max="20" required bind:value={monitor.workers} />
          <span class="hint">{tr('settings.job_workers_hint')}</span>
        </div>
        <div class="form-row">
          <label for="m-probe">{tr('common.external_check')}</label>
          <Combobox id="m-probe" items={probeModes} bind:value={monitor.probe} />
        </div>
        <div class="form-row">
          <label for="m-hour">{tr('settings.security_hour')}</label>
          <input class="field" id="m-hour" type="number" min="0" max="23" required bind:value={monitor.security_hour} />
          <span class="hint">{tr('settings.security_hour_hint')}</span>
        </div>
        <div class="form-row">
          <label for="m-backup">{tr('settings.backup_days')}</label>
          <input class="field" id="m-backup" type="number" min="1" max="365" required bind:value={monitor.backup_days} />
        </div>
        <div class="form-row">
          <span class="label">{tr('settings.backup_encrypt')}</span>
          <label class="check"><input type="checkbox" id="m-backup-encrypt" bind:checked={monitor.backup_encrypt} /> {tr('settings.backup_encrypt_new')}</label>
        </div>
      </div>
      <p class="hint">{probeHints[monitor.probe] || ''}</p>
      <div class="row"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
    </form>
  </div>
  <div class="section">
    <h2>{tr('common.advisories')}</h2>
    <form class="form" onsubmit={saveAdvisories}>
      <label class="check"><input type="checkbox" bind:checked={advisories.enabled} /> {tr('settings.fetch_cert')}</label>
      <div class="form-row">
        <label for="adv-keywords">{tr('settings.keywords')}</label>
        <input class="field" id="adv-keywords" disabled={!advisories.enabled} placeholder={tr('settings.keywords_example')} bind:value={advisories.keywords} />
        <p class="hint">{tr('settings.keywords_hint')}</p>
      </div>
      <div class="form-row">
        <label for="adv-months">{tr('settings.months_back')}</label>
        <input class="field" id="adv-months" type="number" min="1" max="36" required disabled={!advisories.enabled} bind:value={advisories.months} />
      </div>
      <label class="check" title={settings.mail.mode !== 'off' ? '' : tr('settings.mail_not_set_up')}>
        <input type="checkbox" disabled={!advisories.enabled} bind:checked={advisories.mail} /> {tr('settings.mail_new_advisories')}
      </label>
      <label class="check"><input type="checkbox" id="adv-plugins" bind:checked={advisories.plugins} /> {tr('settings.wpvuln_lookup')}</label>
      {#if advisories.plugins}
        <p class="hint">{tr('settings.wpvuln_hint')}</p>
      {/if}
      <div class="row">
        <button class="btn primary" type="submit">{tr('common.save')}</button>
        <button class="btn" type="button" disabled={syncing || (!settings.advisories.settings.enabled && !settings.advisories.settings.plugins)} onclick={syncAdvisories}>{syncing ? tr('settings.fetching') : tr('settings.fetch_now')}</button>
        {#if advisoryState && settings.advisories.settings.enabled}
          <span class="muted">{tr('settings.advisories_count', { count: advisoryState.count, v: advisoryState.last_run ? tr('common.fetched_ago', { fmtAgo: fmtAgo(advisoryState.last_run) }) : tr('common.not_fetched_yet'), v2: advisoryState.last_run && !advisoryState.backfilled ? " " + tr('common.history_still_loading') : '' })}</span>
          {#if advisoryState.error}<span class="badge warn" title={advisoryState.error}>{tr('common.fetch_failed')}</span>{/if}
        {/if}
        {#if advisoryState?.plugins?.enabled}
          <span class="muted" id="adv-plugin-state">{tr('settings.checked_of_plugins_v', { checked: advisoryState.plugins.checked, plugins: advisoryState.plugins.plugins, v: advisoryState.plugins.last_run ? ` · ${fmtAgo(advisoryState.plugins.last_run)}` : '' })}</span>
          {#if advisoryState.plugins.error}<span class="badge warn" title={advisoryState.plugins.error}>{tr('settings.database_error')}</span>{/if}
        {/if}
      </div>
    </form>
  </div>
  <div class="section">
    <h2>{tr('settings.emergency_stop')}</h2>
    <p class="hint">{tr('settings.emergency_stop_hint')}</p>
    <div class="row">
      {#if settings.paused}
        <button class="btn primary" type="button" onclick={() => setPaused(false)}>{tr('settings.resume_commands')}</button>
      {:else}
        <button class="btn danger" type="button" onclick={() => setPaused(true)}>{tr('settings.pause_commands')}</button>
      {/if}
    </div>
  </div>
</div>
