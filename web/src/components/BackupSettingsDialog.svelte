<script>
  // Backup settings of one or more sites: schedule, how many to keep, encryption. With more than
  // one site every field may stay as each site has it. One site also shows and changes its password.
  import { untrack } from 'svelte';
  import { tr } from '../lib/i18n.js';
  import { get, put } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { weekdays, hours } from '../lib/backups.js';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';

  let { rows: given, storages: givenStorages = [], onclose, onsaved = null } = $props();

  // The dialog edits the sites it was opened for.
  const rows = untrack(() => given);
  const storages = untrack(() => givenStorages);
  const one = rows.length === 1;
  const first = rows[0];
  const KEEP = '_keep';
  const same = (key) => rows.every((r) => r[key] === first[key]);
  // The value all sites share, or "leave as it is" when they differ.
  const start = (key) => (one || same(key) ? first[key] : KEEP);

  let schedule = $state(start('schedule'));
  let weekday = $state(start('weekday'));
  let hour = $state(start('hour'));
  let keep = $state(one || same('keep') ? String(first.keep) : '');
  let encrypt = $state(start('encrypt'));
  let storage = $state(start('storage'));
  let busy = $state(false);

  const keepItem = one ? [] : [{ value: KEEP, label: tr('settings_panel.keep_unchanged') }];
  const schedules = [
    ...keepItem,
    { value: 'group', label: tr('backup_settings.schedule_group') },
    { value: 'own', label: tr('backup_settings.schedule_own') },
    { value: 'off', label: tr('common.off') }
  ];
  const crypts = [...keepItem, { value: true, label: tr('backup_settings.encrypted') }, { value: false, label: tr('backup_settings.plain') }];
  // A storage of a group can take the backups of its sites only; a central one those of all.
  const storageName = (id) => storages.find((s) => s.id === id)?.name || tr('storages.local');
  const groupPlaces = [...new Set(rows.map((r) => r.group_storage || ''))];
  const places = [
    ...keepItem,
    { value: 'group', label: tr('storages.as_group', { place: groupPlaces.length === 1 ? storageName(groupPlaces[0]) : tr('storages.per_group') }) },
    { value: 'local', label: tr('storages.local') },
    ...storages.filter((s) => !s.group_id || rows.every((r) => r.group_id === s.group_id)).map((s) => ({ value: s.id, label: s.name, hint: tr('storages.kind_' + s.kind) }))
  ];

  // Password of the site: hidden until shown, changed to an own one or a new one.
  let password = $state('');
  let shown = $state(false);
  let changing = $state(false);
  let ownPassword = $state('');

  async function show() {
    try {
      password = (await get('/api/sites/' + encodeURIComponent(first.site_id) + '/backup-password')).password;
      shown = true;
    } catch (err) {
      fail(err);
    }
  }

  async function setPassword(generate) {
    try {
      password = (await put('/api/sites/' + encodeURIComponent(first.site_id) + '/backup-password', { password: generate ? '' : ownPassword })).password;
      shown = true;
      changing = false;
      ownPassword = '';
      toast(tr('backup_settings.password_changed'));
    } catch (err) {
      fail(err);
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(password);
      toast(tr('common.copied'));
    } catch {
      /* the field stays selectable */
    }
  }

  async function save() {
    if (busy) return;
    const body = { site_ids: rows.map((r) => r.site_id) };
    if (schedule !== KEEP) body.schedule = schedule;
    if (schedule === 'own' || (schedule === KEEP && rows.every((r) => r.schedule === 'own'))) {
      if (weekday !== KEEP) body.weekday = Number(weekday);
      if (hour !== KEEP) body.hour = Number(hour);
    }
    if (String(keep).trim() !== '') body.keep = Number(keep) || 0;
    if (encrypt !== KEEP) body.encrypt = !!encrypt;
    if (storage !== KEEP) body.storage = storage;
    busy = true;
    try {
      await put('/api/backup-settings', body);
      toast(tr('common.saved'));
      onsaved?.();
      onclose();
    } catch (err) {
      fail(err);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title={one ? tr('backup_settings.title_one', { site: first.name }) : tr('backup_settings.title_n', { n: rows.length })} size="m" {onclose}>
  <div class="form" id="bs-form">
    <div class="form-row">
      <label for="bs-schedule">{tr('backups.schedule')}</label>
      <Combobox id="bs-schedule" items={schedules} bind:value={schedule} />
    </div>
    {#if schedule === 'own'}
      <div class="form-grid">
        <div class="form-row">
          <label for="bs-day">{tr('settings.day')}</label>
          <Combobox id="bs-day" items={[...keepItem.filter(() => weekday === KEEP), ...weekdays()]} bind:value={weekday} />
        </div>
        <div class="form-row">
          <label for="bs-hour">{tr('settings.time_of_day')}</label>
          <Combobox id="bs-hour" items={[...keepItem.filter(() => hour === KEEP), ...hours()]} bind:value={hour} />
        </div>
      </div>
    {/if}
    <div class="form-row">
      <label for="bs-keep">{tr('backup_settings.keep')}</label>
      <input class="field" id="bs-keep" type="number" min="0" max="365" placeholder={one ? '' : tr('settings_panel.keep_unchanged')} bind:value={keep} />
    </div>
    <div class="form-row">
      <label for="bs-encrypt">{tr('backup_settings.encryption')}</label>
      <Combobox id="bs-encrypt" items={crypts} bind:value={encrypt} />
    </div>
    <div class="form-row">
      <label for="bs-storage">{tr('storages.place')}</label>
      <Combobox id="bs-storage" items={places} bind:value={storage} />
    </div>
    {#if one}
      <div class="form-row">
        <label for="bs-password">{tr('backup_settings.password')}</label>
        <div class="row" style="flex-wrap: nowrap">
          <input class="field mono" id="bs-password" readonly value={shown ? password : '••••••••••••'} />
          {#if shown}
            <button class="btn" type="button" id="bs-password-copy" onclick={copy}>{tr('common.copy')}</button>
          {:else}
            <button class="btn" type="button" id="bs-password-show" onclick={show}>{tr('backup_settings.show')}</button>
          {/if}
          <button class="btn" type="button" id="bs-password-change" onclick={() => (changing = !changing)}>{tr('backup_settings.change')}</button>
        </div>
      </div>
      {#if changing}
        <div class="form-row">
          <label for="bs-password-own">{tr('backup_settings.own_password')}</label>
          <div class="row" style="flex-wrap: nowrap">
            <input class="field" id="bs-password-own" type="text" autocomplete="off" bind:value={ownPassword} />
            <button class="btn" type="button" id="bs-password-set" disabled={ownPassword.length < 12} onclick={() => setPassword(false)}>{tr('backup_settings.take')}</button>
            <button class="btn" type="button" id="bs-password-new" onclick={() => setPassword(true)}>{tr('backup_settings.generate')}</button>
          </div>
        </div>
      {/if}
    {/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="bs-save" disabled={busy} onclick={save}>{tr('common.save')}</button>
  {/snippet}
</Dialog>
