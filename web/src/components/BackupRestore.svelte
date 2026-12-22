<script>
  // Playing a backup onto a site of this instance that grants restoring: the backed-up site
  // itself or another one, with safety backup, exact restore, test copy and a new address.
  import { tr } from '../lib/i18n.js';
  import { get, post } from '../lib/api.js';
  import { app, fail, toast, confirmAction, refreshRunning } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';

  let { backup: restoring, onclose } = $props();
  const home = $derived(restoring.site_id);
  let targets = $state(null); // sites that may take a backup
  let target = $state('');
  let safety = $state(true);
  let exact = $state(true);
  let testCopy = $state(false);
  let busy = $state(false);
  const chosenTarget = $derived((targets || []).find((s) => s.id === target) || null);
  const canSafety = $derived(!!chosenTarget && (chosenTarget.caps || []).includes('backup'));
  // Exact restore and test copies need connector 0.48.
  const newer = (v, min) => {
    const a = String(v || '0').split('.').map((n) => parseInt(n, 10) || 0);
    const b = min.split('.').map((n) => parseInt(n, 10) || 0);
    for (let i = 0; i < 3; i++) if ((a[i] || 0) !== b[i]) return (a[i] || 0) > b[i];
    return true;
  };
  const canOptions = $derived(!!chosenTarget && newer(chosenTarget.connector_version, '0.48.0'));
  // Moving the target to a new address afterwards: the primary instance of a site with connector 0.49.
  let moveTo = $state(null); // the new address, null when the target keeps its address
  const canMove = $derived(!!chosenTarget && newer(chosenTarget.connector_version, '0.49.0'));
  // A copy onto another site than the backed-up one is a test copy unless chosen otherwise.
  $effect(() => {
    testCopy = !!target && target !== restoring.site_id;
  });
  loadTargets();

  // Sites of this instance that grant the right to be restored; the backed-up site itself first.
  async function loadTargets() {
    target = '';
    safety = true;
    exact = true;
    moveTo = null;
    targets = null;
    try {
      const sites = await get('/api/sites', { quiet: true });
      targets = sites
        .filter((s) => s.status === 'paired' && !s.remote_id && s.mode !== 'pull' && s.level >= 3 && (s.caps || []).includes('restore'))
        .sort((a, b) => (b.id === home) - (a.id === home) || a.name.localeCompare(b.name));
    } catch (err) {
      targets = [];
      fail(err);
    }
  }

  async function restore() {
    if (!restoring || !target || busy) return;
    const chosen = (targets || []).find((s) => s.id === target);
    if (!chosen) return;
    if (!(await confirmAction({ title: tr('site_backups.restore_title'), message: [
          tr('site_backups.restore_warning', { site: chosen.name, source: restoring.site_name, date: fmtDate(restoring.created_at) }),
          canSafety && safety && canOptions && exact ? tr('site_backups.restore_exact_warning') : '',
          canOptions && testCopy ? tr('site_backups.restore_testcopy_note') : '',
          moveTo !== null ? tr('site_backups.restore_move_note', { url: moveTo.trim() }) : '',
          canSafety && safety ? tr('site_backups.restore_safe') : tr('site_backups.restore_unsafe')
        ]
          .filter(Boolean)
          .join(' '), action: tr('site_backups.restore_confirm'), danger: true }))) return;
    busy = true;
    try {
      const res = await post('/api/backups/' + restoring.id + '/restore', {
        site_id: target,
        safety: canSafety && safety,
        exact: canOptions && canSafety && safety && exact,
        test_copy: canOptions && testCopy,
        new_url: canMove && moveTo !== null ? moveTo.trim() : ''
      });
      if (res.skipped?.length) toast(tr('actions.skipped_list', { join: res.skipped.join('; ') }), 'error');
      else toast(tr('site_backups.restore_started'));
      onclose();
      if (res.id) app.job = res.id;
      refreshRunning();
    } catch (err) {
      fail(err);
    } finally {
      busy = false;
    }
  }

</script>

<Dialog title={tr('site_backups.restore_title')} size="m" {onclose} guard={false}>
  <div class="form" id="sb-restore">
    <dl class="facts">
      <dt>{tr('site_backups.one')}</dt>
      <dd>{tr('site_backups.detail_title', { date: fmtDate(restoring.created_at) })} · {restoring.site_name}{#if restoring.origin === 'upload'} · {tr('site_backups.uploaded')}{/if}</dd>
    </dl>
    <label for="sb-restore-target">{tr('site_backups.restore_target')}</label>
    {#if targets && !targets.length}
      <p class="muted">{tr('site_backups.restore_no_target')}</p>
    {:else}
      <Combobox id="sb-restore-target" items={(targets || []).map((s) => ({ value: s.id, label: s.id === home ? s.name + ' (' + tr('site_backups.restore_self') + ')' : s.name, hint: s.url }))} bind:value={target} placeholder={tr('site_backups.restore_target_placeholder')} />
      <label class="check" class:disabled={!canSafety}>
        <input type="checkbox" id="sb-restore-safety" bind:checked={safety} disabled={!canSafety} />
        {tr('site_backups.restore_safety')}
      </label>
      <label class="check" class:disabled={!canOptions || !canSafety || !safety} title={chosenTarget && canOptions && !(canSafety && safety) ? tr('site_backups.restore_exact_needs_safety') : undefined}>
        <input type="checkbox" id="sb-restore-exact" bind:checked={exact} disabled={!canOptions || !canSafety || !safety} />
        {tr('site_backups.restore_exact')}
      </label>
      <label class="check" class:disabled={!canOptions}>
        <input type="checkbox" id="sb-restore-testcopy" bind:checked={testCopy} disabled={!canOptions} />
        {tr('site_backups.restore_testcopy')}
      </label>
      <label class="check" class:disabled={!canMove}>
        <input type="checkbox" id="sb-restore-move" checked={moveTo !== null} disabled={!canMove} onchange={(e) => (moveTo = e.currentTarget.checked ? '' : null)} />
        {tr('site_backups.restore_move')}
      </label>
      {#if moveTo !== null && canMove}
        <input class="field" id="sb-restore-move-url" type="url" placeholder="https://www.example.org" bind:value={moveTo} />
      {/if}
    {/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn danger" type="button" id="sb-restore-go" disabled={!target || busy || (moveTo !== null && !/^https?:\/\/[^\s/]+/.test(moveTo.trim()))} onclick={restore}>{tr('site_backups.restore_confirm')}</button>
  {/snippet}
</Dialog>
