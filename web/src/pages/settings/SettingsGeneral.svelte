<script>
  // Name, address and language of the instance, the confirmation before sensitive actions and the
  // emergency stop.
  import { tr, languages } from '../../lib/i18n.js';
  import { put } from '../../lib/api.js';
  import { app, confirmAction, loadInfo, loadSession } from '../../lib/app.svelte.js';
  import Combobox from '../../components/Combobox.svelte';
  import SettingRow from '../../components/SettingRow.svelte';

  let { settings, general = $bindable(), save } = $props();

  const languageItems = languages.map((code) => ({ value: code, label: tr('languages.' + code) }));
  // The language of the instance applies at once to everybody who chose none.
  const saveGeneral = (e) => (e.preventDefault(), save(async () => {
    await put('/api/settings/general', general);
    await loadInfo();
    await loadSession();
  }));
  const setPaused = async (paused) => {
    if (paused && app.running.length && !(await confirmAction({ title: tr('settings.emergency_stop'), message: tr('settings.pause_confirm', { count: app.running.length }), action: tr('settings.pause_commands'), cancel: tr('job_dialog.keep_running'), danger: true }))) return;
    save(() => put('/api/settings/paused', { paused }), paused ? tr('common.commands_paused') : tr('settings.commands_resumed'));
  };
</script>

<form class="settings-main form" id="general-form" onsubmit={saveGeneral}>
  <div class="settings-head settings-bar">
    <div class="settings-title"><h2>{tr('common.instance')}</h2></div>
    <div class="settings-actions"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
  </div>
  <fieldset class="settings-section">
    <legend>{tr('settings.section_identity')}</legend>
    <div class="setting-list">
      <SettingRow id="g-name" label={tr('common.instance_name')}>
        <input class="field" id="g-name" required bind:value={general.app_name} />
      </SettingRow>
      <SettingRow id="g-url" label={tr('settings.public_address')}>
        <input class="field" id="g-url" type="url" required bind:value={general.base_url} />
      </SettingRow>
      <SettingRow id="g-language" label={tr('settings.default_language')}>
        <Combobox id="g-language" items={languageItems} bind:value={general.language} />
      </SettingRow>
    </div>
  </fieldset>
  <fieldset class="settings-section">
    <legend>{tr('common.security')}</legend>
    <div class="setting-list">
      <SettingRow id="g-stepup" type="bool" label={tr('settings.stepup_required')}>
        <label class="check"><input type="checkbox" id="g-stepup" bind:checked={general.stepup_required} /></label>
      </SettingRow>
      <SettingRow id="g-second-factor" type="bool" label={tr('settings.second_factor_required')}>
        <label class="check"><input type="checkbox" id="g-second-factor" bind:checked={general.second_factor_required} /></label>
      </SettingRow>
    </div>
  </fieldset>
  <fieldset class="settings-section" id="emergency-stop">
    <legend>{tr('settings.emergency_stop')}</legend>
    <div class="setting-list">
      <SettingRow label={settings.paused ? tr('settings.state_paused') : tr('settings.commands_running')} hint={tr('settings.emergency_stop_hint')} type="action">
        <div class="row">
          {#if settings.paused}
            <button class="btn primary" type="button" onclick={() => setPaused(false)}>{tr('settings.resume_commands')}</button>
          {:else}
            <button class="btn danger" type="button" onclick={() => setPaused(true)}>{tr('settings.pause_commands')}</button>
          {/if}
        </div>
      </SettingRow>
    </div>
  </fieldset>
</form>
