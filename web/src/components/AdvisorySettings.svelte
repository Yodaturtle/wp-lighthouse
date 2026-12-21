<script>
  // Where the advisories come from: the reports of the CERT-Bund and the lookup of plugins in
  // WPVulnerability, with the state of the last fetch and a way to fetch at once.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, post, put } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { fmtAgo } from '../lib/format.js';
  import Loading from './Loading.svelte';
  import SettingRow from './SettingRow.svelte';

  // onsaved: called after a successful save, for a page that shows the same values elsewhere.
  let { title = tr('common.advisories'), onsaved = undefined } = $props();

  let advisories = $state(null);
  let saved = $state(null);
  let advisoryState = $state(null);
  let mailOn = $state(false);
  // The matching of the instance as a whole; without it nothing is fetched.
  let matching = $state(true);
  let syncing = $state(false);

  async function load() {
    try {
      const s = await get('/api/settings');
      advisories = { ...s.advisories.settings };
      saved = { ...s.advisories.settings };
      advisoryState = s.advisories.state;
      mailOn = s.mail.mode !== 'off';
      matching = s.security.security && s.security.vulnerabilities;
    } catch (err) {
      fail(err);
    }
  }
  onMount(load);

  async function save(e) {
    e.preventDefault();
    try {
      await put('/api/settings/advisories', advisories);
      toast(tr('common.saved'));
      onsaved?.();
      await load();
    } catch (err) {
      fail(err);
    }
  }

  async function sync() {
    syncing = true;
    try {
      advisoryState = await post('/api/settings/advisories/sync', {});
      const problem = (saved.enabled && advisoryState.error) || (saved.plugins && advisoryState.plugins?.error) || '';
      const parts = [];
      if (saved.enabled) parts.push(tr('settings.n_advisories_keywords', { count: advisoryState.count }));
      if (saved.plugins) parts.push(tr('settings.checked_of_plugins', { checked: advisoryState.plugins.checked, plugins: advisoryState.plugins.plugins }));
      toast(problem ? tr('settings.fetch_failed_colon') + ' ' + problem : tr('settings.fetched_list', { join: parts.join(', ') }), problem ? 'error' : undefined);
    } catch (err) {
      fail(err);
    }
    syncing = false;
  }
</script>

{#if !advisories}
  <Loading />
{:else}
  <form class="settings-main form" id="advisory-form" onsubmit={save}>
    <div class="settings-head settings-bar">
      <div class="settings-title"><h2>{title}</h2></div>
      <div class="settings-actions">
        <button class="btn" type="button" id="adv-sync" disabled={syncing || !matching || (!saved.enabled && !saved.plugins)} onclick={sync}>{syncing ? tr('settings.fetching') : tr('settings.fetch_now')}</button>
        <button class="btn primary" type="submit">{tr('common.save')}</button>
      </div>
    </div>
    {#if !matching}
      <div class="banner" id="adv-matching-off"><span>{tr('site_security.vulns_off')} · {tr('site_security.off_by_instance')}</span></div>
    {/if}
    <fieldset class="settings-section">
      <legend>{tr('settings.section_cert')}</legend>
      <div class="setting-list">
        <SettingRow id="adv-enabled" type="bool" label={tr('settings.fetch_cert')}>
          <label class="check"><input type="checkbox" id="adv-enabled" bind:checked={advisories.enabled} /></label>
        </SettingRow>
        <SettingRow id="adv-keywords" label={tr('settings.keywords')} hint={tr('settings.keywords_hint')}>
          <input class="field" id="adv-keywords" disabled={!advisories.enabled} placeholder={tr('settings.keywords_example')} bind:value={advisories.keywords} />
        </SettingRow>
        <SettingRow id="adv-months" label={tr('settings.months_back')}>
          <input class="field" id="adv-months" type="number" min="1" max="36" required disabled={!advisories.enabled} bind:value={advisories.months} />
        </SettingRow>
        <SettingRow id="adv-mail" type="bool" label={tr('settings.mail_new_advisories')} hint={mailOn ? '' : tr('settings.mail_not_set_up')}>
          <label class="check"><input type="checkbox" id="adv-mail" disabled={!advisories.enabled} bind:checked={advisories.mail} /></label>
        </SettingRow>
        {#if advisoryState && saved.enabled}
          <SettingRow label={tr('settings.advisory_state')} type="info">
            <span class="info-value row" style="justify-content: flex-end">
              <span class="muted" id="adv-state">{tr('settings.advisories_count', { count: advisoryState.count, v: advisoryState.last_run ? tr('common.fetched_ago', { fmtAgo: fmtAgo(advisoryState.last_run) }) : tr('common.not_fetched_yet'), v2: advisoryState.last_run && !advisoryState.backfilled ? ' ' + tr('common.history_still_loading') : '' })}</span>
              {#if advisoryState.error}<span class="badge warn" title={advisoryState.error}>{tr('common.fetch_failed')}</span>{/if}
            </span>
          </SettingRow>
        {/if}
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_wpvuln')}</legend>
      <div class="setting-list">
        <SettingRow id="adv-plugins" type="bool" label={tr('settings.wpvuln_lookup')} hint={advisories.plugins ? tr('settings.wpvuln_hint') : ''}>
          <label class="check"><input type="checkbox" id="adv-plugins" bind:checked={advisories.plugins} /></label>
        </SettingRow>
        {#if advisoryState?.plugins?.enabled}
          <SettingRow label={tr('settings.advisory_state')} type="info">
            <span class="info-value row" style="justify-content: flex-end">
              <span class="muted" id="adv-plugin-state">{tr('settings.checked_of_plugins_v', { checked: advisoryState.plugins.checked, plugins: advisoryState.plugins.plugins, v: advisoryState.plugins.last_run ? ` · ${fmtAgo(advisoryState.plugins.last_run)}` : '' })}</span>
              {#if advisoryState.plugins.error}<span class="badge warn" title={advisoryState.plugins.error}>{tr('settings.database_error')}</span>{/if}
            </span>
          </SettingRow>
        {/if}
      </div>
    </fieldset>
  </form>
{/if}
