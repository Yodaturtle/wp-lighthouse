<script>
  // General values for backups: the age up to which the newest backup counts as current and
  // whether new sites get encrypted backups. Saves only these values of the monitor settings.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import Loading from './Loading.svelte';
  import SettingRow from './SettingRow.svelte';

  // onsaved: called after a successful save, for a page that shows the same values elsewhere.
  let { title = tr('settings.part_backups'), onsaved = undefined } = $props();

  let values = $state(null);

  async function load() {
    try {
      const s = await get('/api/settings');
      values = { backup_days: s.monitor.backup_days, backup_encrypt: s.monitor.backup_encrypt };
    } catch (err) {
      fail(err);
    }
  }
  onMount(load);

  async function save(e) {
    e.preventDefault();
    try {
      await put('/api/settings/monitor', { backup_days: values.backup_days, backup_encrypt: values.backup_encrypt });
      toast(tr('common.saved'));
      onsaved?.();
      await load();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#if !values}
  <Loading />
{:else}
  <form class="settings-main form" id="backup-defaults" onsubmit={save}>
    <div class="settings-head settings-bar">
      <div class="settings-title"><h2>{title}</h2></div>
      <div class="settings-actions"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
    </div>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_backup_defaults')}</legend>
      <div class="setting-list">
        <SettingRow id="m-backup" label={tr('settings.backup_days')}>
          <input class="field" id="m-backup" type="number" min="1" max="365" required bind:value={values.backup_days} />
        </SettingRow>
        <SettingRow id="m-backup-encrypt" type="bool" label={tr('settings.backup_encrypt_row')}>
          <label class="check"><input type="checkbox" id="m-backup-encrypt" bind:checked={values.backup_encrypt} /></label>
        </SettingRow>
      </div>
    </fieldset>
  </form>
{/if}
