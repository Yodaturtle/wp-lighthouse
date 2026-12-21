<script>
  // How often the sites are checked: reachability, inventory, the daily security check and how
  // many parts of jobs run at the same time. Saves only these values of the monitor settings.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { fail, toast, loadSession } from '../lib/app.svelte.js';
  import Combobox from './Combobox.svelte';
  import Loading from './Loading.svelte';
  import SettingRow from './SettingRow.svelte';
  import InventoryPeriods from './InventoryPeriods.svelte';

  // onsaved: called after a successful save, for a page that shows the same values elsewhere.
  let { title = tr('settings.part_checks'), onsaved = undefined } = $props();

  let monitor = $state(null);
  let saved = $state(null);
  // Whether the security check and the matching against vulnerability reports run in the instance.
  let security = $state(null);
  let savedSecurity = null;
  let periods = $state(false);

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

  async function load() {
    try {
      const s = await get('/api/settings');
      monitor = { ...s.monitor };
      saved = { ...s.monitor };
      security = { ...s.security };
      savedSecurity = { ...s.security };
    } catch (err) {
      fail(err);
    }
  }
  onMount(load);

  async function save(e) {
    e.preventDefault();
    const { enabled, interval, probe, inventory_hours, inventory_scope, security_hour, workers } = monitor;
    try {
      await put('/api/settings/monitor', { enabled, interval, probe, inventory_hours, inventory_scope, security_hour, workers });
      if (security.security !== savedSecurity.security || security.vulnerabilities !== savedSecurity.vulnerabilities) {
        await put('/api/settings/security', security);
        // The menu and the overview follow the switch of the instance.
        await loadSession();
      }
      toast(tr('common.saved'));
      onsaved?.();
      await load();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#if !monitor}
  <Loading />
{:else}
  <form class="settings-main form" id="monitor-form" onsubmit={save}>
    <div class="settings-head settings-bar">
      <div class="settings-title"><h2>{title}</h2></div>
      <div class="settings-actions"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
    </div>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_reach')}</legend>
      <div class="setting-list">
        <SettingRow id="m-enabled" type="bool" label={tr('settings.probe_addresses')}>
          <label class="check"><input type="checkbox" id="m-enabled" bind:checked={monitor.enabled} /></label>
        </SettingRow>
        <SettingRow id="m-interval" label={tr('settings.interval_minutes')}>
          <input class="field" id="m-interval" type="number" min="1" max="60" required disabled={!monitor.enabled} bind:value={monitor.interval} />
        </SettingRow>
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_inventory')}</legend>
      <div class="setting-list">
        <SettingRow id="m-inventory" label={tr('settings.inventory_hours')} hint={tr('settings.inventory_hours_hint')}>
          <input class="field" id="m-inventory" type="number" min="0" max="168" required bind:value={monitor.inventory_hours} />
        </SettingRow>
        <SettingRow label={tr('settings.inventory_scope')} type="radio">
          <div class="row" style="flex-wrap: nowrap">
            <div class="chips segmented" role="group" aria-label={tr('settings.inventory_scope')} id="m-inventory-scope">
              <button class="chip" class:active={monitor.inventory_scope !== 'all'} type="button" data-scope="own" onclick={() => (monitor.inventory_scope = 'own')}>{tr('settings.inventory_scope_own')}</button>
              <button class="chip" class:active={monitor.inventory_scope === 'all'} type="button" data-scope="all" title={tr('settings.inventory_scope_all_title')} onclick={() => (monitor.inventory_scope = 'all')}>{tr('settings.inventory_scope_all')}</button>
            </div>
            <button class="btn small" type="button" id="m-inventory-sites" onclick={() => (periods = true)}>{tr('settings.inventory_per_site')}</button>
          </div>
        </SettingRow>
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_security_check')}</legend>
      <div class="setting-list">
        <SettingRow id="m-security" type="bool" label={tr('site_security.check_on_instance')}>
          <label class="check"><input type="checkbox" id="m-security" bind:checked={security.security} /></label>
        </SettingRow>
        <SettingRow id="m-vulns" type="bool" label={tr('site_security.vulns_on_instance')}>
          <label class="check"><input type="checkbox" id="m-vulns" disabled={!security.security} bind:checked={security.vulnerabilities} /></label>
        </SettingRow>
        <SettingRow id="m-hour" label={tr('settings.security_hour')} hint={tr('settings.security_hour_hint')}>
          <input class="field" id="m-hour" type="number" min="0" max="23" required disabled={!security.security} bind:value={monitor.security_hour} />
        </SettingRow>
        <SettingRow id="m-probe" label={tr('common.external_check')} hint={probeHints[monitor.probe] || ''}>
          <Combobox id="m-probe" items={probeModes} disabled={!security.security} bind:value={monitor.probe} />
        </SettingRow>
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_execution')}</legend>
      <div class="setting-list">
        <SettingRow id="m-workers" label={tr('settings.job_workers')} hint={tr('settings.job_workers_hint')}>
          <input class="field" id="m-workers" type="number" min="1" max="20" required bind:value={monitor.workers} />
        </SettingRow>
      </div>
    </fieldset>
  </form>
{/if}

{#if periods}
  <InventoryPeriods hours={saved.inventory_hours} scope={saved.inventory_scope} onclose={() => (periods = false)} />
{/if}
