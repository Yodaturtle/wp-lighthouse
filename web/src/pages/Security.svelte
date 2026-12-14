<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, del } from '../lib/api.js';
  import { app, fail, go, toast, confirmAction, isAdmin } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import { isOpenFinding, fmtDate, FILE_FINDINGS } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import Findings from '../components/Findings.svelte';
  import Advisories from '../components/Advisories.svelte';
  import TabCard from '../components/TabCard.svelte';
  import MonitorSettings from '../components/MonitorSettings.svelte';
  import AdvisorySettings from '../components/AdvisorySettings.svelte';

  // Security findings of all sites and the advisories they are matched against.
  let sites = $state(null);
  let advisories = $state(null);
  let exceptions = $state([]);

  const tab = $derived(['advisories', 'exceptions'].includes(app.route.params[0]) || (app.route.params[0] === 'settings' && isAdmin()) ? app.route.params[0] : 'findings');
  // The settings of the checks and of the advisories, the same as under the settings of the instance.
  const settingsPart = $derived(app.route.params[1] === 'advisories' ? 'advisories' : 'checks');

  async function load() {
    try {
      [sites, advisories, exceptions] = await Promise.all([get('/api/security').then((r) => r.sites), get('/api/advisories'), get('/api/security/exceptions').then((r) => r.exceptions)]);
    } catch (err) {
      fail(err);
    }
  }

  // Files left out of the findings of the file check.
  const exceptionColumns = [
    { key: 'path', label: tr('common.file'), strong: true, wide: true },
    { key: 'key', label: tr('common.check'), text: (r) => FILE_FINDINGS[r.key] || r.key },
    { key: 'site_name', label: tr('common.applies_to'), text: (r) => (r.site_id ? r.site_name : tr('common.all_own_sites')) },
    { key: 'note', label: tr('common.reason'), text: (r) => r.note || '–' },
    { key: 'created_at', label: tr('common.created'), text: (r) => `${fmtDate(r.created_at)} · ${r.created_by}`, sort: (r) => r.created_at }
  ];
  const mayRemove = (r) => (r.site_id ? (sites || []).some((s) => s.id === r.site_id && s.level >= 3) : isAdmin());
  async function removeException(r) {
    if (!(await confirmAction({ title: tr('common.remove_exception'), message: tr('security.reported_again', { path: r.path }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/security/exceptions/${r.id}`);
      toast(tr('common.removed'));
      await load();
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    // A finished job (updates, clean-up) changes the findings.
    window.addEventListener('lh-job-closed', load);
    return () => window.removeEventListener('lh-job-closed', load);
  });

  const withSite = (pick) => (sites || []).flatMap((s) => (pick(s) || []).map((f) => ({ ...f, site: { id: s.id, name: s.name, level: s.level, remote_name: s.remote_name } })));
  const rows = $derived(withSite((s) => s.findings));
  const passed = $derived(withSite((s) => s.passed_list));
  const covered = $derived(withSite((s) => s.covered));
  const gone = $derived(withSite((s) => s.gone));
  const open = $derived(rows.filter(isOpenFinding));
  const high = $derived(open.filter((r) => r.severity === 'high').length);
  const medium = $derived(open.filter((r) => r.severity === 'medium').length);
  const low = $derived(open.filter((r) => r.severity === 'low').length);
  const clean = $derived((sites || []).filter((s) => s.evaluated_at > 0 && !s.findings.some(isOpenFinding)).length);
  const pending = $derived((sites || []).filter((s) => !s.evaluated_at).length);
  // Green only once something was checked; before that the tiles stay neutral.
  const scanned = $derived((sites || []).some((s) => s.evaluated_at > 0));
  const tone = (n, bad) => (n ? bad : scanned ? 'ok' : '');
  const hit = $derived((advisories?.advisories || []).filter((a) => a.affected.some((s) => !s.decision)).length);

  // Scans every connected site, like the button of the overview; the button shows it until the jobs are done.
  const checking = $derived(app.running.some((j) => (j.kind === 'security.check' || j.kind === 'refresh') && j.total > 1));
  async function checkAll() {
    try {
      const ids = (await get('/api/sites')).filter((s) => s.status === 'paired').map((s) => s.id);
      if (!ids.length) return toast(tr('security.no_connected_site'));
      if (await startJob({ action: 'security.check', site_ids: ids }, { open: false })) toast(tr('common.scanning_all_sites'));
    } catch (err) {
      fail(err);
    }
  }

  const tabs = $derived([
    { key: 'findings', label: tr('security.checks_n_open', { open: open.length }) },
    { key: 'advisories', label: hit ? tr('security.advisories_n', { hit }) : tr('common.advisories') },
    { key: 'exceptions', label: exceptions.length ? tr('security.exceptions_n', { exceptions: exceptions.length }) : tr('common.exceptions') },
    ...(isAdmin() ? [{ key: 'settings', label: tr('common.settings') }] : [])
  ]);
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('common.security')}</h1><div class="sub">{tr('security.checks_hint')}</div></div>
  <div class="page-actions">
    <button class="btn" type="button" id="sec-check-all" disabled={checking} onclick={checkAll}>{checking ? tr('common.scan_running') : tr('common.scan_all')}</button>
  </div>
</div>

{#if sites}
  <div class="tiles">
    <div class="tile {tone(high, 'error')}" data-tile="high"><div class="num">{high}</div><div class="cap">{tr('common.high')}</div></div>
    <div class="tile {tone(medium, 'warn')}" data-tile="medium"><div class="num">{medium}</div><div class="cap">{tr('common.medium')}</div></div>
    <div class="tile {tone(low, '')}" data-tile="low"><div class="num">{low}</div><div class="cap">{tr('common.low')}</div></div>
    <div class="tile {hit ? 'error' : advisories?.state?.last_run || advisories?.state?.plugins?.last_run ? 'ok' : ''}" data-tile="advisories"><div class="num">{hit}</div><div class="cap">{tr('security.advisories_with_sites')}</div></div>
    <div class="tile {clean ? 'ok' : ''}" data-tile="clean"><div class="num">{clean}</div><div class="cap">{tr('security.sites_without_findings')}</div></div>
    {#if pending}<div class="tile"><div class="num">{pending}</div><div class="cap">{tr('common.not_evaluated_yet')}</div></div>{/if}
  </div>
  <TabCard {tabs} current={tab} onselect={(k) => go(k === 'findings' ? 'security' : 'security/' + k)}>
    {#if tab === 'findings'}
      <Findings {rows} {passed} {covered} {gone} showSite empty={sites.length ? tr('common.no_check_in_selection') : tr('security.no_paired_sites')} onchange={load} />
    {:else if tab === 'settings'}
      <div class="tabs sub-tabs part-tabs" role="tablist" id="security-settings-parts">
        <button class="tab" class:active={settingsPart === 'checks'} role="tab" aria-selected={settingsPart === 'checks'} type="button" data-part="checks" onclick={() => go('security/settings')}>{tr('settings.part_checks')}</button>
        <button class="tab" class:active={settingsPart === 'advisories'} role="tab" aria-selected={settingsPart === 'advisories'} type="button" data-part="advisories" onclick={() => go('security/settings/advisories')}>{tr('common.advisories')}</button>
      </div>
      {#key settingsPart}
        {#if settingsPart === 'advisories'}<AdvisorySettings />{:else}<MonitorSettings />{/if}
      {/key}
    {:else if tab === 'advisories'}
      <Advisories list={advisories?.advisories || []} state={advisories?.state} enabled={advisories?.enabled !== false} plugins={!!advisories?.plugins} />
    {:else}
      <DataTable rows={exceptions} columns={exceptionColumns} sortKey="path" searchPlaceholder={tr('common.search_file')} empty={tr('security.no_exceptions')}>
        {#snippet actions(row)}
          {#if mayRemove(row)}<button class="btn small danger" type="button" onclick={() => removeException(row)}>{tr('common.remove')}</button>{/if}
        {/snippet}
      </DataTable>
    {/if}
  </TabCard>
{/if}
