<script>
  // The groups of sites.
  import { tr } from '../../lib/i18n.js';
  import { get, post, patch, del } from '../../lib/api.js';
  import { app, fail, toast, confirmAction } from '../../lib/app.svelte.js';
  import DataTable from '../../components/DataTable.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import Dialog from '../../components/Dialog.svelte';

  let { settings, groups, save } = $props();

  let groupDialog = $state(null);
  // Storages the backups of the group may go to: the central ones and the group's own.
  let storages = $state([]);
  const dialogOpen = $derived(!!groupDialog);
  $effect(() => {
    if (dialogOpen) get('/api/storages', { quiet: true }).then((r) => (storages = r.storages || [])).catch(() => (storages = []));
  });
  const storageItems = $derived([{ value: '', label: tr('storages.local') }, ...storages.filter((s) => !s.group_id || s.group_id === groupDialog?.id).map((s) => ({ value: s.id, label: s.name, hint: tr('storages.kind_' + s.kind) }))]);
  const scopes = [
    { value: 'off', label: tr('common.off') },
    { value: 'repo', label: tr('settings.auto_repo_plugins') },
    { value: 'all', label: tr('settings.auto_plugins_themes') },
    { value: 'all_core', label: tr('settings.auto_everything') }
  ];
  const weekdays = [
    { value: -1, label: tr('settings.daily') },
    { value: 1, label: tr('settings.monday') },
    { value: 2, label: tr('settings.tuesday') },
    { value: 3, label: tr('settings.wednesday') },
    { value: 4, label: tr('settings.thursday') },
    { value: 5, label: tr('settings.friday') },
    { value: 6, label: tr('settings.saturday') },
    { value: 0, label: tr('settings.sunday') }
  ];
  const hours = Array.from({ length: 24 }, (_, h) => ({ value: h, label: String(h).padStart(2, '0') + tr('settings.hour_suffix') }));
  const policyText = (g) => {
    if (!g.auto_scope) return tr('common.off');
    const day = g.auto_weekday < 0 ? tr('settings.daily_lower') : [tr('settings.sun_short'), tr('settings.mon_short'), tr('settings.tue_short'), tr('settings.wed_short'), tr('settings.thu_short'), tr('settings.fri_short'), tr('settings.sat_short')][g.auto_weekday];
    return `${scopes.find((x) => x.value === g.auto_scope)?.label} · ${day} ${String(g.auto_hour).padStart(2, '0')}:00`;
  };
  const dayText = (weekday) => (weekday < 0 ? tr('settings.daily_lower') : [tr('settings.sun_short'), tr('settings.mon_short'), tr('settings.tue_short'), tr('settings.wed_short'), tr('settings.thu_short'), tr('settings.fri_short'), tr('settings.sat_short')][weekday]);
  const backupText = (g) => (g.backup_on ? `${dayText(g.backup_weekday)} ${String(g.backup_hour).padStart(2, '0')}:00` + (g.backup_keep ? ' · ' + tr('settings.backup_keep_n', { n: g.backup_keep }) : '') : tr('common.off'));
  const backupModes = [
    { value: false, label: tr('common.off') },
    { value: true, label: tr('settings.backup_scheduled') }
  ];
  const editGroup = (g) => (groupDialog = { id: g.id, name: g.name, notify_to: g.notify_to || '', scope: g.auto_scope || 'off', weekday: g.auto_weekday, hour: g.auto_hour, saved: g.auto_scope, backup_on: !!g.backup_on, backup_weekday: g.backup_weekday ?? -1, backup_hour: g.backup_hour ?? 2, backup_keep: g.backup_keep ?? 0, backup_storage: g.backup_storage || '', security_on: g.security_on !== false, vulns_on: g.vulns_on !== false });
  async function saveGroup(e) {
    e.preventDefault();
    const g = groupDialog;
    const body = { name: g.name, notify_to: g.notify_to || '', auto_scope: g.scope === 'off' ? '' : g.scope, auto_weekday: g.weekday, auto_hour: g.hour, backup_on: !!g.backup_on, backup_weekday: g.backup_weekday ?? -1, backup_hour: g.backup_hour ?? 2, backup_keep: Number(g.backup_keep) || 0, backup_storage: g.backup_storage || '', security_on: g.security_on !== false, vulns_on: g.vulns_on !== false };
    await save(async () => {
      if (g.id) return patch(`/api/groups/${g.id}`, body);
      const created = await post('/api/groups', { name: g.name });
      if (body.auto_scope || body.backup_on || body.notify_to || body.backup_storage || !body.security_on || !body.vulns_on) await patch(`/api/groups/${created.id}`, body);
    });
    groupDialog = null;
  }
  async function runPolicy() {
    const g = groupDialog;
    if (!(await confirmAction({ title: tr('settings.run_auto_updates'), message: tr('settings.run_auto_updates_question', { name: g.name }), action: tr('settings.run') }))) return;
    try {
      const res = await post(`/api/groups/${g.id}/auto-run`, {});
      groupDialog = null;
      if (res.job_id) {
        toast(tr('settings.started'));
        app.job = res.job_id;
      } else {
        toast(tr('settings.no_updates'));
      }
    } catch (err) {
      fail(err);
    }
  }
  async function hideGroup(g) {
    if (!(await confirmAction({ title: tr('hidden.hide_group'), message: tr('hidden.hide_question', { name: g.name }), action: tr('hidden.hide') }))) return;
    save(() => post('/api/account/hidden', { kind: 'group', ref: String(g.id) }), tr('hidden.hidden_toast'));
  }
  async function removeGroup(g) {
    if (await confirmAction({ title: tr('settings.delete_group'), message: tr('settings.delete_group_question', { name: g.name }), action: tr('common.delete'), danger: true })) save(() => del(`/api/groups/${g.id}`), tr('common.deleted'));
  }
  const groupColumns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'site_count', label: tr('common.sites'), num: true, sort: (r) => r.site_count },
    { key: 'auto_scope', label: tr('settings.auto_updates'), text: policyText },
    { key: 'backup_on', label: tr('settings.backups_scheduled'), text: backupText },
    { key: 'security_on', label: tr('site_security.check'), text: (g) => (g.security_on === false ? tr('common.off') : g.vulns_on === false ? tr('site_security.without_vulns') : tr('common.on')) }
  ];
</script>

<DataTable rows={groups} columns={groupColumns} sortKey="name" search={false} empty={tr('settings.no_groups')} onrow={editGroup}>
  {#snippet tools()}
    <span class="spacer"></span>
    <button class="btn primary" type="button" onclick={() => (groupDialog = { id: 0, name: '', notify_to: '', scope: 'off', weekday: -1, hour: 3, saved: '', backup_on: false, backup_weekday: -1, backup_hour: 2, backup_keep: 0, backup_storage: '', security_on: true, vulns_on: true })}>{tr('settings.add_group')}</button>
  {/snippet}
  {#snippet actions(row)}
    <button class="btn small" type="button" onclick={() => hideGroup(row)}>{tr('hidden.hide')}</button>
    <button class="btn small danger" type="button" disabled={row.site_count > 0} title={row.site_count > 0 ? tr('settings.group_has_sites') : ''} onclick={() => removeGroup(row)}>{tr('common.delete')}</button>
  {/snippet}
</DataTable>

{#if groupDialog}
  <Dialog title={groupDialog.id ? tr('settings.edit_group') : tr('settings.add_group')} size="m" onclose={() => (groupDialog = null)}>
    <form class="form" id="group-form" onsubmit={saveGroup}>
      <div class="form-row">
        <label for="gr-name">{tr('common.name')}</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input class="field" id="gr-name" required autofocus bind:value={groupDialog.name} />
      </div>
      <div class="form-row">
        <label for="gr-notify">{tr('settings.group_notify_to')}</label>
        <input class="field" id="gr-notify" type="text" autocomplete="off" placeholder={tr('settings.group_notify_placeholder')} bind:value={groupDialog.notify_to} />
      </div>
      <div class="form-row">
        <label for="gr-scope">{tr('settings.auto_updates')}</label>
        <Combobox id="gr-scope" items={scopes} bind:value={groupDialog.scope} />
      </div>
      {#if groupDialog.scope !== 'off'}
        <div class="form-grid">
          <div class="form-row">
            <label for="gr-day">{tr('settings.day')}</label>
            <Combobox id="gr-day" items={weekdays} bind:value={groupDialog.weekday} />
          </div>
          <div class="form-row">
            <label for="gr-hour">{tr('settings.time_of_day')}</label>
            <Combobox id="gr-hour" items={hours} bind:value={groupDialog.hour} />
          </div>
        </div>
        <span class="hint">{tr('settings.server_time_now', { server_time: settings.server_time, timezone: settings.timezone })}</span>
      {/if}
      <div class="form-row">
        <label for="gr-backup">{tr('settings.backups_scheduled')}</label>
        <Combobox id="gr-backup" items={backupModes} bind:value={groupDialog.backup_on} />
      </div>
      {#if groupDialog.backup_on}
        <div class="form-grid">
          <div class="form-row">
            <label for="gr-backup-day">{tr('settings.day')}</label>
            <Combobox id="gr-backup-day" items={weekdays} bind:value={groupDialog.backup_weekday} />
          </div>
          <div class="form-row">
            <label for="gr-backup-hour">{tr('settings.time_of_day')}</label>
            <Combobox id="gr-backup-hour" items={hours} bind:value={groupDialog.backup_hour} />
          </div>
          <div class="form-row">
            <label for="gr-backup-keep">{tr('settings.backup_keep')}</label>
            <input class="field" id="gr-backup-keep" type="number" min="0" max="365" bind:value={groupDialog.backup_keep} />
          </div>
        </div>
      {/if}
      <div class="form-row">
        <label for="gr-backup-storage">{tr('storages.place')}</label>
        <Combobox id="gr-backup-storage" items={storageItems} bind:value={groupDialog.backup_storage} />
      </div>
      <div class="form-row">
        <div class="label">{tr('site_security.check')}</div>
        <label class="check"><input type="checkbox" id="gr-security" bind:checked={groupDialog.security_on} /> {tr('site_security.check_on_group')}</label>
        <label class="check"><input type="checkbox" id="gr-vulns" disabled={!groupDialog.security_on} bind:checked={groupDialog.vulns_on} /> {tr('site_security.vulns_on')}</label>
      </div>
    </form>
    {#snippet footer()}
      {#if groupDialog.id && groupDialog.saved}
        <button class="btn" type="button" style="margin-right: auto" onclick={runPolicy}>{tr('settings.run_now')}</button>
      {/if}
      <button class="btn" type="button" onclick={() => (groupDialog = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="group-form">{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
