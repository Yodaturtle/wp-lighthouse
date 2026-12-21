<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { app, fail, go, toast, securityEnabled } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize, siteStatus } from '../lib/format.js';
  import { startJob, chooseUpdates } from '../lib/actions.js';
  import DataTable from '../components/DataTable.svelte';
  import { siteMenu } from '../lib/menus.js';
  import Dialog from '../components/Dialog.svelte';
  import LiveJobs from '../components/LiveJobs.svelte';
  import BarList from '../components/charts/BarList.svelte';
  import DayBars from '../components/charts/DayBars.svelte';
  import Donut from '../components/charts/Donut.svelte';

  let dash = $state(null);
  let sites = $state([]);
  let jobs = $state([]);
  // What the account set up for its overview; empty until it changes something.
  let prefs = $state({});

  async function load() {
    try {
      [dash, sites, jobs] = await Promise.all([get('/api/dashboard'), get('/api/sites'), get('/api/jobs')]);
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    get('/api/account/prefs')
      .then((p) => (prefs = p || {}))
      .catch(() => {});
    // The list of the last jobs follows the live state; the rest reloads when a job finished.
    const jobsChanged = () => get('/api/jobs').then((j) => (jobs = j)).catch(() => {});
    // Sites changed elsewhere (a report, a sync): figures and list follow without asking.
    const sitesChanged = () =>
      Promise.all([get('/api/dashboard', { quiet: true }), get('/api/sites', { quiet: true })])
        .then(([d, s]) => ([dash, sites] = [d, s]))
        .catch(() => {});
    window.addEventListener('lh-job-closed', load);
    window.addEventListener('lh-jobs', jobsChanged);
    window.addEventListener('lh-sites', sitesChanged);
    return () => {
      window.removeEventListener('lh-job-closed', load);
      window.removeEventListener('lh-jobs', jobsChanged);
      window.removeEventListener('lh-sites', sitesChanged);
    };
  });

  // What needs a look: updates, a site that is not fine, or findings of the highest level.
  const attention = $derived(sites.filter((s) => s.update_count > 0 || siteStatus(s).kind !== 'ok' || (dash?.high_sites || []).includes(s.id)));
  const updatable = $derived(sites.filter((s) => s.update_count > 0 && s.status === 'paired' && s.level >= 2));
  const checkable = $derived(sites.filter((s) => s.status === 'paired'));
  // Both run in the background; the buttons show it until the jobs are done.
  const checking = $derived(app.running.some((j) => (j.kind === 'security.check' || j.kind === 'refresh') && j.total > 1));
  const updating = $derived(app.running.some((j) => j.kind === 'update.all'));

  async function checkAll() {
    if (await startJob({ action: 'security.check', site_ids: checkable.map((s) => s.id) }, { open: false })) toast(tr('common.scanning_all_sites'));
  }

  // Every tile there is. An account shows the ones it chose, in its order.
  const TILES = [
    { key: 'sites', label: tr('common.sites'), href: '#/sites', num: (d) => d.sites },
    { key: 'disturbed', label: tr('common.disturbed'), href: '#/sites?filter=problems', num: (d) => d.disturbed, kind: (n) => (n ? 'error' : 'ok') },
    { key: 'updates', label: tr('common.open_updates'), href: '#/sites?filter=updates', num: (d) => d.updates, kind: (n) => (n ? 'warn' : 'ok') },
    { key: 'core', label: tr('overview.wordpress_updates'), href: '#/sites?filter=core', num: () => sites.filter((s) => s.core_update).length, kind: (n) => (n ? 'warn' : 'ok') },
    { key: 'findings', label: tr('common.security_findings'), href: '#/security', num: (d) => d.findings, kind: (n, d) => (d.findings_high ? 'error' : n ? 'warn' : 'ok'), cap: (d) => (d.findings_high ? tr('overview.findings_high', { findings_high: d.findings_high }) : tr('common.security_findings')) },
    { key: 'unconfirmed', label: tr('common.confirmation_pending'), href: '#/sites?filter=problems', num: (d) => d.unconfirmed, kind: (n) => (n ? 'warn' : '') },
    { key: 'repo', label: tr('overview.repo_plugins'), href: '#/repo', num: (d) => d.repo_plugins },
    { key: 'superseded', label: tr('overview.superseded'), href: '#/plugins?filter=superseded', num: (d) => d.superseded, kind: (n) => (n ? 'warn' : 'ok') },
    { key: 'sites_with_updates', label: tr('overview.sites_with_updates'), href: '#/sites?filter=updates', num: (d) => d.sites_with_updates, kind: (n) => (n ? 'warn' : 'ok') },
    { key: 'unreachable', label: tr('overview.connector_silent'), href: '#/sites?filter=problems', num: (d) => d.unreachable, kind: (n) => (n ? 'error' : 'ok') },
    { key: 'frontend_down', label: tr('overview.site_unreachable'), href: '#/sites?filter=problems', num: (d) => d.frontend_down, kind: (n) => (n ? 'error' : 'ok') },
    { key: 'cert_expiring', label: tr('common.certificate_expiring'), href: '#/sites?filter=problems', num: (d) => d.cert_expiring, kind: (n) => (n ? 'warn' : 'ok') },
    { key: 'running', label: tr('overview.running_jobs'), href: '#/jobs', num: () => app.running.length, kind: (n) => (n ? 'info' : '') },
    { key: 'backup', label: tr('overview.without_backup'), href: '#/sites?filter=backup', num: () => sites.filter((s) => s.backup_stale).length, kind: (n) => (n ? 'warn' : 'ok') }
  ];
  // Key figures and charts that belong to the security check; without it they stay away.
  const SECURITY_PARTS = ['findings', 'severity'];
  const DEFAULT_TILES = ['sites', 'disturbed', 'updates', 'core', 'findings', 'unconfirmed', 'repo'];
  const tileByKey = Object.fromEntries(TILES.map((t) => [t.key, t]));

  // Every chart there is; an account shows the ones it chose, in its order.
  const CHARTS = [
    { key: 'state', label: tr('charts.state_title') },
    { key: 'days', label: tr('charts.jobs_days') },
    { key: 'severity', label: tr('charts.severity') },
    { key: 'activity', label: tr('charts.activity_days') },
    { key: 'wordpress', label: tr('charts.wordpress') },
    { key: 'php', label: tr('charts.php') },
    { key: 'updates', label: tr('charts.updates') },
    { key: 'findings', label: tr('charts.findings') },
    { key: 'response', label: tr('charts.response') },
    { key: 'backups', label: tr('charts.backups') },
    { key: 'certs', label: tr('charts.certs') },
    { key: 'connector', label: tr('charts.connector') },
    { key: 'groups', label: tr('charts.groups') },
    { key: 'plugins', label: tr('charts.plugins') }
  ];
  const DEFAULT_CHARTS = ['state', 'days', 'severity', 'activity', 'wordpress', 'php', 'updates', 'findings', 'response', 'backups'];
  const chartByKey = Object.fromEntries(CHARTS.map((c) => [c.key, c]));

  // The parts of the page, in the order the account set.
  const SECTIONS = [
    { key: 'tiles', label: tr('overview.figures') },
    { key: 'charts', label: tr('overview.charts') },
    { key: 'live', label: tr('overview.current_jobs') },
    { key: 'sites', label: tr('common.sites') },
    { key: 'jobs', label: tr('overview.recent_jobs') }
  ];
  const DEFAULT_SECTIONS = SECTIONS.map((x) => x.key);
  const sectionByKey = Object.fromEntries(SECTIONS.map((x) => [x.key, x]));

  // Earlier versions kept single switches for some parts; they still count until the order is saved.
  function sectionsOf(o = {}) {
    if (Array.isArray(o.sections)) return o.sections.filter((k) => sectionByKey[k]);
    return DEFAULT_SECTIONS.filter((k) => !((k === 'charts' && o.charts === false) || (k === 'live' && o.live === false) || (k === 'jobs' && o.jobs === false)));
  }

  const view = $derived({
    tiles: (Array.isArray(prefs.overview?.tiles) ? prefs.overview.tiles : DEFAULT_TILES).filter((k) => tileByKey[k] && (securityEnabled() || !SECURITY_PARTS.includes(k))),
    charts: (Array.isArray(prefs.overview?.chart_list) ? prefs.overview.chart_list : DEFAULT_CHARTS).filter((k) => chartByKey[k] && (securityEnabled() || !SECURITY_PARTS.includes(k))),
    sections: sectionsOf(prefs.overview),
    list: prefs.overview?.list === 'all' ? 'all' : 'attention',
    // Charts side by side: 0 lets the width decide.
    chartCols: [2, 3, 4, 5, 6].includes(prefs.overview?.chart_cols) ? prefs.overview.chart_cols : 0
  });

  // The charts: the state of the sites from the list, the rest as the server counted it.
  const charts = $derived(dash?.charts || null);
  const stateParts = $derived.by(() => {
    let fine = 0, updates = 0, notice = 0, disturbed = 0, pending = 0;
    for (const s of sites) {
      const kind = siteStatus(s).kind;
      if (s.status !== 'paired') pending++;
      else if (kind === 'error') disturbed++;
      else if (s.update_count > 0) updates++;
      else if (kind === 'warn') notice++;
      else fine++;
    }
    return [
      { label: tr('charts.state_fine'), value: fine, kind: 'ok', href: '#/sites' },
      { label: tr('charts.state_updates'), value: updates, kind: 'warn', href: '#/sites?filter=updates' },
      { label: tr('charts.state_notice'), value: notice, kind: 'info', href: '#/sites?filter=problems' },
      { label: tr('charts.state_disturbed'), value: disturbed, kind: 'error', href: '#/sites?filter=problems' },
      { label: tr('charts.state_pending'), value: pending, kind: 'muted', href: '#/sites?filter=problems' }
    ];
  });
  const severityParts = $derived([
    { label: tr('common.high'), value: charts?.severity?.high || 0, kind: 'error', href: '#/security' },
    { label: tr('common.medium'), value: charts?.severity?.medium || 0, kind: 'warn', href: '#/security' },
    { label: tr('common.low'), value: charts?.severity?.low || 0, kind: 'info', href: '#/security' }
  ]);
  const activitySeries = [{ key: 'ok', kind: 'info', label: tr('charts.activity_entries') }];
  const activityTip = (day, d) => tr('charts.activity_tip', { day, count: d.ok });
  // A chart without figures stays away; the state of the sites, the jobs and the findings always show.
  function hasData(key) {
    if (!charts) return false;
    if (['state', 'days', 'severity'].includes(key)) return true;
    if (key === 'activity') return Array.isArray(charts.activity);
    return (charts[key] || []).length > 0;
  }
  const shownCharts = $derived(view.charts.filter(hasData));
  const siteLink = (suffix = '') => (p) => ({ ...p, href: p.ref ? `#/sites/${encodeURIComponent(p.ref)}${suffix}` : undefined });
  const pluginLink = (p) => ({ ...p, href: p.ref ? `#/plugins/${encodeURIComponent(p.ref)}` : undefined });
  const ms = (v) => `${v} ms`;
  const daysText = (v) => tr('common.days_n', { count: v });
  const tiles = $derived(
    dash
      ? view.tiles.map((k) => {
          const t = tileByKey[k];
          const n = t.num(dash);
          return { key: k, href: t.href, num: n, kind: t.kind ? t.kind(n, dash) : '', cap: t.cap ? t.cap(dash) : t.label };
        })
      : []
  );

  async function savePrefs(overview) {
    const next = { ...prefs, overview: { ...(prefs.overview || {}), ...overview } };
    try {
      await put('/api/account/prefs', next);
      prefs = next;
      return true;
    } catch (err) {
      fail(err);
      return false;
    }
  }

  // The dialog works on a copy: each list holds the chosen entries in their order, the others below.
  let edit = $state(null);
  let editTab = $state('tiles');
  const full = (chosen, all) => [...chosen, ...all.map((x) => x.key).filter((k) => !chosen.includes(k))];
  function customize() {
    editTab = 'tiles';
    edit = {
      tiles: { order: full(view.tiles, TILES), on: [...view.tiles] },
      charts: { order: full(view.charts, CHARTS), on: [...view.charts] },
      sections: { order: full(view.sections, SECTIONS), on: [...view.sections] },
      list: view.list,
      chartCols: view.chartCols
    };
  }
  function toggle(list, key) {
    list.on = list.on.includes(key) ? list.on.filter((k) => k !== key) : [...list.on, key];
  }
  function move(list, i, by) {
    const j = i + by;
    if (j < 0 || j >= list.order.length) return;
    const order = [...list.order];
    [order[i], order[j]] = [order[j], order[i]];
    list.order = order;
  }
  function resetEdit() {
    edit = {
      tiles: { order: full(DEFAULT_TILES, TILES), on: [...DEFAULT_TILES] },
      charts: { order: full(DEFAULT_CHARTS, CHARTS), on: [...DEFAULT_CHARTS] },
      sections: { order: [...DEFAULT_SECTIONS], on: [...DEFAULT_SECTIONS] },
      list: 'attention',
      chartCols: 0
    };
  }
  const chosen = (list) => list.order.filter((k) => list.on.includes(k));
  async function saveEdit() {
    const sections = chosen(edit.sections);
    const ok = await savePrefs({
      tiles: chosen(edit.tiles),
      chart_list: chosen(edit.charts),
      sections,
      list: edit.list,
      chart_cols: Number(edit.chartCols) || 0,
      // Kept for versions that only know the single switches.
      charts: sections.includes('charts'),
      live: sections.includes('live'),
      jobs: sections.includes('jobs')
    });
    if (ok) edit = null;
  }
  const editTabs = [
    { key: 'tiles', label: tr('overview.figures') },
    { key: 'charts', label: tr('overview.charts') },
    { key: 'sections', label: tr('overview.sections') }
  ];
  const labelOf = { tiles: (k) => tileByKey[k].label, charts: (k) => chartByKey[k].label, sections: (k) => sectionByKey[k].label };

  const siteColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group_name', label: tr('common.group') },
    { key: 'wp_version', label: 'WordPress', custom: true, text: (r) => r.wp_version + (r.core_update ? ' ' + r.core_update : '') },
    { key: 'php_version', label: 'PHP', text: (r) => r.php_version || '–' },
    { key: 'update_count', label: tr('common.updates'), num: true, sort: (r) => r.update_count },
    ...(securityEnabled() ? [{ key: 'security_findings', label: tr('common.security'), custom: true, num: true, text: (r) => (!r.security_active ? tr('common.off') : r.security_findings < 0 ? '' : String(r.security_findings)), sort: (r) => (r.security_active ? r.security_findings : -2) }] : []),
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => siteStatus(r).text }
  ];
  const jobColumns = [
    { key: 'title', label: tr('common.job'), strong: true, wide: true },
    { key: 'created_by', label: tr('common.by') },
    { key: 'created_at', label: tr('common.started'), text: (r) => fmtDate(r.created_at), sort: (r) => r.created_at },
    { key: 'result', label: tr('common.result'), custom: true, text: (r) => `${r.ok}/${r.total}` }
  ];
</script>

<div class="page-head">
  <div class="title-block"><h1>{tr('common.overview')}</h1><div class="sub">{tr('overview.version_line', { v: app.info?.app_name, v2: app.session?.version })}</div></div>
  <div class="page-actions">
    <button class="btn" id="ov-customize" type="button" onclick={customize}>{tr('overview.customize')}</button>
    {#if checkable.length > 1}
      <button class="btn" id="ov-scan-all" type="button" disabled={checking} onclick={checkAll}>{checking ? tr('common.scan_running') : tr('common.scan_all')}</button>
    {/if}
    {#if updatable.length || updating}
      <button class="btn primary" id="ov-update-all" type="button" disabled={updating} onclick={() => chooseUpdates(updatable.map((s) => s.id))}>{updating ? tr('overview.updates_running') : tr('overview.install_all_updates')}</button>
    {/if}
  </div>
</div>

{#snippet chart(key)}
  <section class="chart-card" data-chart={key}>
    <h3>{chartByKey[key].label}</h3>
    {#if key === 'state'}
      <Donut parts={stateParts} center={tr('common.sites')} />
    {:else if key === 'days'}
      <DayBars days={charts.days} />
    {:else if key === 'severity'}
      <Donut parts={severityParts} center={tr('charts.open_findings')} />
    {:else if key === 'activity'}
      <DayBars days={charts.activity} label={chartByKey.activity.label} series={activitySeries} tip={activityTip} />
    {:else if key === 'wordpress' || key === 'php' || key === 'connector' || key === 'groups'}
      <BarList items={charts[key]} />
    {:else if key === 'updates'}
      <BarList items={charts.updates.map(siteLink('/plugins'))} kind="warn" />
    {:else if key === 'findings'}
      <BarList items={charts.findings.map(siteLink('/security'))} kind="error" />
    {:else if key === 'response'}
      <BarList items={charts.response.map(siteLink())} format={ms} />
    {:else if key === 'backups'}
      <BarList items={charts.backups.map(siteLink('/backups'))} format={fmtSize} kind="ok" />
    {:else if key === 'certs'}
      <BarList items={charts.certs.map(siteLink())} format={daysText} kind="warn" />
    {:else if key === 'plugins'}
      <BarList items={charts.plugins.map(pluginLink)} />
    {/if}
  </section>
{/snippet}

{#each view.sections as part (part)}
  {#if part === 'tiles' && tiles.length}
    <div class="tiles" id="ov-tiles">
      {#each tiles as t (t.key)}
        <a class="tile {t.kind}" data-tile={t.key} href={t.href}><div class="num">{t.num}</div><div class="cap">{t.cap}</div></a>
      {/each}
    </div>
  {:else if part === 'charts' && shownCharts.length}
    <div class="section" id="ov-charts">
      <div class="chart-grid" class:fixed={view.chartCols > 0} style:--chart-cols={view.chartCols || null}>
        {#each shownCharts as key (key)}{@render chart(key)}{/each}
      </div>
    </div>
  {:else if part === 'live'}
    <div class="section" id="ov-live-section">
      <div class="section-head">
        <h2>{tr('overview.current_jobs')}</h2>
        <span class="live-flag" class:on={app.live} title={app.live ? tr('overview.changes_instantly') : tr('overview.refreshes_every_few_seconds')}>{app.live ? tr('overview.live') : tr('overview.polling')}</span>
      </div>
      <LiveJobs />
    </div>
  {:else if part === 'sites'}
    <div class="section" id="ov-sites">
      <div class="section-head">
        <h2>{tr('common.sites')}</h2>
        <div class="chips segmented" id="ov-list" role="group" aria-label={tr('overview.site_list')}>
          <button class="chip" class:active={view.list === 'attention'} type="button" onclick={() => view.list !== 'attention' && savePrefs({ list: 'attention' })}>{tr('overview.attention_n', { attention: attention.length })}</button>
          <button class="chip" class:active={view.list === 'all'} type="button" onclick={() => view.list !== 'all' && savePrefs({ list: 'all' })}>{tr('overview.all_sites_n', { sites: sites.length })}</button>
        </div>
      </div>
      <div class="card">
        {#key view.list}
          <DataTable rows={view.list === 'all' ? sites : attention} columns={siteColumns} menu={siteMenu} search={view.list === 'all' && sites.length > 8} searchPlaceholder={tr('common.search_site')} sortKey={view.list === 'all' ? 'name' : 'update_count'} sortDir={view.list === 'all' ? 1 : -1} empty={view.list === 'all' ? tr('common.no_sites_yet') : tr('overview.all_sites_fine')} onrow={(r) => go('sites/' + r.id)}>
            {#snippet cell(row, col)}
              {#if col.key === 'wp_version'}
                {row.wp_version || '–'}{#if row.core_update}&nbsp;<span class="badge warn" title={tr('common.update_available')}>{row.core_update}</span>{/if}
              {:else if col.key === 'security_findings'}
                {#if !row.security_active}<span class="badge">{tr('common.off')}</span>{:else if row.security_findings < 0}<span class="muted">–</span>{:else}<span class="badge {(dash?.high_sites || []).includes(row.id) ? 'error' : row.security_findings === 0 ? 'ok' : 'warn'}" title={(dash?.high_sites || []).includes(row.id) ? tr('overview.open_findings_high') : tr('overview.open_findings')}>{row.security_findings}</span>{/if}
              {:else}
                <span class="badge {siteStatus(row).kind}" title={row.last_error || (row.http_state === 'down' ? row.http_error : '')}>{siteStatus(row).text}</span>
              {/if}
            {/snippet}
          </DataTable>
        {/key}
      </div>
    </div>
  {:else if part === 'jobs'}
    <div class="section" id="ov-jobs">
      <div class="section-head">
        <h2>{tr('overview.recent_jobs')}</h2>
        <button class="btn small" type="button" id="ov-all-jobs" onclick={() => go('jobs')}>{tr('overview.all_jobs')}</button>
      </div>
      <div class="card">
        <DataTable rows={jobs.slice(0, 8)} columns={jobColumns} search={false} empty={tr('common.no_jobs_yet')} onrow={(r) => (app.job = r.id)}>
          {#snippet cell(row)}
            {#if row.open > 0}
              <span class="badge info">{tr('common.running_progress', { v: row.ok + row.failed, total: row.total })}</span>
            {:else if row.failed > 0}
              <span class="badge error">{tr('common.failed_of_total', { failed: row.failed, total: row.total })}</span>
            {:else}
              <span class="badge ok">{tr('common.done_of_total', { ok: row.ok, total: row.total, v: row.dismissed ? " " + tr('common.dismissed_n', { dismissed: row.dismissed }) : '' })}</span>
            {/if}
          {/snippet}
        </DataTable>
      </div>
    </div>
  {/if}
{/each}

{#if edit}
  <Dialog title={tr('overview.customize_overview')} size="m" onclose={() => (edit = null)}>
    {#snippet tabs()}
      <div class="tabs" role="tablist" id="ov-edit-tabs">
        {#each editTabs as t (t.key)}
          <button class="tab" class:active={editTab === t.key} role="tab" aria-selected={editTab === t.key} type="button" data-tab={t.key} onclick={() => (editTab = t.key)}>{t.label}</button>
        {/each}
      </div>
    {/snippet}
    <div class="form">
      {#key editTab}
      {@const list = edit[editTab]}
      <div class="order-list" id={'ov-' + editTab + '-list'}>
        {#each list.order as key, i (key)}
          <div class="order-item">
            <label class="check"><input type="checkbox" value={key} checked={list.on.includes(key)} onchange={() => toggle(list, key)} /> {labelOf[editTab](key)}</label>
            <button class="icon-btn" type="button" aria-label={tr('common.move_up')} title={tr('common.move_up')} disabled={i === 0} onclick={() => move(list, i, -1)}>↑</button>
            <button class="icon-btn" type="button" aria-label={tr('common.move_down')} title={tr('common.move_down')} disabled={i === list.order.length - 1} onclick={() => move(list, i, 1)}>↓</button>
          </div>
        {/each}
      </div>
      {#if editTab === 'charts'}
        <div class="form-row">
          <label for="ov-chart-cols">{tr('overview.chart_cols')}</label>
          <select class="field" id="ov-chart-cols" bind:value={edit.chartCols}>
            <option value={0}>{tr('overview.chart_cols_auto')}</option>
            {#each [2, 3, 4, 5, 6] as n (n)}<option value={n}>{n}</option>{/each}
          </select>
        </div>
      {:else if editTab === 'sections'}
        <div class="form-row">
          <div class="label">{tr('overview.site_list')}</div>
          <div class="check-grid">
            <label class="check"><input type="radio" name="ov-list-mode" value="attention" bind:group={edit.list} /> {tr('overview.attention')}</label>
            <label class="check"><input type="radio" name="ov-list-mode" value="all" bind:group={edit.list} /> {tr('common.all_sites')}</label>
          </div>
        </div>
      {/if}
      {/key}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" style="margin-right: auto" onclick={resetEdit}>{tr('common.standard')}</button>
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" id="ov-save" onclick={saveEdit}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
