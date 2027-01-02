<script>
  // Who gets which notifications of the instance by e-mail.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { fail, toast, go } from '../lib/app.svelte.js';
  import Loading from './Loading.svelte';
  import SettingRow from './SettingRow.svelte';

  // onsaved: called after a successful save, for a page that shows the same values elsewhere.
  let { onsaved = undefined } = $props();

  let notify = $state(null);
  let mailOn = $state(true);

  async function load() {
    try {
      const s = await get('/api/settings');
      notify = { ...s.mail.notify };
      mailOn = s.mail.mode !== 'off';
    } catch (err) {
      fail(err);
    }
  }
  onMount(load);

  async function save(e) {
    e.preventDefault();
    try {
      const view = await put('/api/settings/notify', notify);
      notify = { ...view.notify };
      toast(tr('common.saved'));
      onsaved?.();
    } catch (err) {
      fail(err);
    }
  }

  const events = [
    ['job_failed', tr('settings.event_failed_jobs')],
    ['auto', tr('settings.event_auto_updates')],
    ['reach', tr('settings.event_site_state')],
    ['findings', tr('settings.event_findings')],
    ['comments', tr('settings.event_comments')],
    ['site_mail', tr('settings.event_site_mails')]
  ];
</script>

{#if !notify}
  <Loading />
{:else}
  <form class="settings-main form" id="notify-form" onsubmit={save}>
    <div class="settings-head settings-bar">
      <div class="settings-title"><h2>{tr('settings.part_events')}</h2></div>
      <div class="settings-actions"><button class="btn primary" type="submit">{tr('common.save')}</button></div>
    </div>
    {#if !mailOn}
      <div class="banner" id="notify-mail-off">
        <span>{tr('settings.mail_not_set_up')}</span>
        <button class="btn small" type="button" onclick={() => go('settings/mail')}>{tr('settings.tab_mail')}</button>
      </div>
    {/if}
    <fieldset class="settings-section">
      <legend>{tr('settings.section_recipients')}</legend>
      <div class="setting-list">
        <SettingRow id="ml-to" label={tr('settings.recipients')}>
          <input class="field" id="ml-to" autocomplete="off" placeholder={tr('mail_settings.ph_recipients')} bind:value={notify.to} />
        </SettingRow>
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_events')}</legend>
      <div class="setting-list">
        {#each events as [key, label] (key)}
          <SettingRow id={'ml-' + key.replace('_', '-')} type="bool" {label}>
            <label class="check"><input type="checkbox" id={'ml-' + key.replace('_', '-')} data-event={key} bind:checked={notify[key]} /></label>
          </SettingRow>
        {/each}
      </div>
    </fieldset>
    <fieldset class="settings-section">
      <legend>{tr('settings.section_comments')}</legend>
      <div class="setting-list">
        <SettingRow id="ml-comments-from" label={tr('settings.comments_from')} hint={tr('settings.comments_from_hint')}>
          <input class="field" id="ml-comments-from" type="number" min="0" max="100000" required bind:value={notify.comments_from} />
        </SettingRow>
      </div>
    </fieldset>
  </form>
{/if}
