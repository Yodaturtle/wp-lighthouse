<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put } from '../lib/api.js';
  import { app, fail, go, toast } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize, siteStatus } from '../lib/format.js';
  import { startJob, chooseUpdates } from '../lib/actions.js';
  import ActionMenu from '../components/ActionMenu.svelte';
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
  const DEFAULT_TILES = ['sites', 'disturbed', 'updates', 'core', 'findings', 'unconfirmed', 'repo'];
  const tileByKey = Object.fromEntries(TILES.map((t) => [t.key, t]));

  const view = $derived({
    tiles: (Array.isArray(prefs.overview?.tiles) ? prefs.overview.tiles : DEFAULT_TILES).filter((k) => tileByKey[k]),
    list: prefs.overview?.list === 'all' ? 'all' : 'attention',
    jobs: prefs.overview?.jobs !== false,
    live: prefs.overview?.live !== false,
    charts: prefs.overview?.charts !== false,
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
  const siteLink = (suffix = '') => (p) => ({ ...p, href: p.ref ? `#/sites/${encodeURIComponent(p.ref)}${suffix}` : undefined });
  const ms = (v) => `${v} ms`;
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

  // The dialog works on a copy: chosen tiles in their order, the others below.
  let edit = $state(null);
  function customize() {
    edit = { order: [...view.tiles, ...TILES.map((t) => t.key).filter((k) => !view.tiles.includes(k))], on: [...view.tiles], list: view.list, jobs: view.jobs, live: view.live, charts: view.charts, chartCols: view.chartCols };
  }
  function toggleTile(key) {
    edit.on = edit.on.includes(key) ? edit.on.filter((k) => k !== key) : [...edit.on, key];
  }
  function moveTile(i, by) {
    const j = i + by;
    if (j < 0 || j >= edit.order.length) return;
    const order = [...edit.order];
    [order[i], order[j]] = [order[j], order[i]];
    edit.order = order;
  }
  function resetEdit() {
    edit = { order: [...DEFAULT_TILES, ...TILES.map((t) => t.key).filter((k) => !DEFAULT_TILES.includes(k))], on: [...DEFAULT_TILES], list: 'attention', jobs: true, live: true, charts: true, chartCols: 0 };
  }
  async function saveEdit() {
    if (await savePrefs({ tiles: edit.order.filter((k) => edit.on.includes(k)), list: edit.list, jobs: edit.jobs, live: edit.live, charts: edit.charts, chart_cols: Number(edit.chartCols) || 0 })) edit = null;
  }

  const siteColumns = [
    { key: 'name', label: tr('common.site'), strong: true },
    { key: 'group_name', label: tr('common.group') },
    { key: 'wp_version', label: 'WordPress', custom: true, text: (r) => r.wp_version + (r.core_update ? ' ' + r.core_update : '') },
    { key: 'php_version', label: 'PHP', text: (r) => r.php_version || '–' },
    { key: 'update_count', label: tr('common.updates'), num: true, sort: (r) => r.update_count },
    { key: 'security_findings', label: tr('common.security'), custom: true, num: true, text: (r) => (r.security_findings < 0 ? '' : String(r.security_findings)), sort: (r) => r.security_findings },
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
    <ActionMenu>
      <button class="btn" id="ov-customize" type="button" onclick={customize}>{tr('overview.customize')}</button>
      {#if checkable.length > 1}
        <button class="btn" id="ov-scan-all" type="button" disabled={checking} onclick={checkAll}>{checking ? tr('common.scan_running') : tr('common.scan_all')}</button>
      {/if}
    </ActionMenu>
    {#if updatable.length || updating}
      <button class="btn primary" id="ov-update-all" type="button" disabled={updating} onclick={() => chooseUpdates(updatable.map((s) => s.id))}>{updating ? tr('overview.updates_running') : tr('overview.install_all_updates')}</button>
    {/if}
  </div>
</div>

{#if tiles.length}
  <div class="tiles" id="ov-tiles">
    {#each tiles as t (t.key)}
      <a class="tile {t.kind}" data-tile={t.key} href={t.href}><div class="num">{t.num}</div><div class="cap">{t.cap}</div></a>
    {/each}
  </div>
{/if}

{#if view.charts && charts}
  <div class="section" id="ov-charts">
    <div class="chart-grid" class:fixed={view.chartCols > 0} style:--chart-cols={view.chartCols || null}>
      <section class="chart-card" data-chart="state">
        <h3>{tr('charts.state_title')}</h3>
        <Donut parts={stateParts} center={tr('common.sites')} />
      </section>
      <section class="chart-card" data-chart="days">
        <h3>{tr('charts.jobs_days')}</h3>
        <DayBars days={charts.days} />
      </section>
      {#if charts.wordpress.length}
        <section class="chart-card" data-chart="wordpress">
          <h3>{tr('charts.wordpress')}</h3>
          <BarList items={charts.wordpress} />
        </section>
      {/if}
      {#if charts.php.length}
        <section class="chart-card" data-chart="php">
          <h3>{tr('charts.php')}</h3>
          <BarList items={charts.php} />
        </section>
      {/if}
      {#if charts.updates.length}
        <section class="chart-card" data-chart="updates">
          <h3>{tr('charts.updates')}</h3>
          <BarList items={charts.updates.map(siteLink('/plugins'))} kind="warn" />
        </section>
      {/if}
      {#if charts.response.length}
        <section class="chart-card" data-chart="response">
          <h3>{tr('charts.response')}</h3>
          <BarList items={charts.response.map(siteLink())} format={ms} />
        </section>
      {/if}
      {#if charts.backups.length}
        <section class="chart-card" data-chart="backups">
          <h3>{tr('charts.backups')}</h3>
          <BarList items={charts.backups.map(siteLink('/backups'))} format={fmtSize} kind="ok" />
        </section>
      {/if}
    </div>
  </div>
{/if}

{#if view.live}
  <div class="section" id="ov-live-section">
    <div class="section-head">
      <h2>{tr('overview.current_jobs')}</h2>
      <span class="live-flag" class:on={app.live} title={app.live ? tr('overview.changes_instantly') : tr('overview.refreshes_every_few_seconds')}>{app.live ? tr('overview.live') : tr('overview.polling')}</span>
    </div>
    <LiveJobs />
  </div>
{/if}

<div class="section">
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
            {#if row.security_findings < 0}<span class="muted">–</span>{:else}<span class="badge {(dash?.high_sites || []).includes(row.id) ? 'error' : row.security_findings === 0 ? 'ok' : 'warn'}" title={(dash?.high_sites || []).includes(row.id) ? tr('overview.open_findings_high') : tr('overview.open_findings')}>{row.security_findings}</span>{/if}
          {:else}
            <span class="badge {siteStatus(row).kind}" title={row.last_error || (row.http_state === 'down' ? row.http_error : '')}>{siteStatus(row).text}</span>
          {/if}
        {/snippet}
      </DataTable>
    {/key}
  </div>
</div>

{#if view.jobs}
  <div class="section" id="ov-jobs">
    <h2>{tr('overview.recent_jobs')}</h2>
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

{#if edit}
  <Dialog title={tr('overview.customize_overview')} size="s" onclose={() => (edit = null)}>
    <div class="form">
    <div class="form-row">
      <div class="label">{tr('overview.figures')}</div>
      <div class="order-list" id="ov-tile-list">
        {#each edit.order as key, i (key)}
          <div class="order-item">
            <label class="check"><input type="checkbox" value={key} checked={edit.on.includes(key)} onchange={() => toggleTile(key)} /> {tileByKey[key].label}</label>
            <button class="icon-btn" type="button" aria-label={tr('common.move_up')} title={tr('common.move_up')} disabled={i === 0} onclick={() => moveTile(i, -1)}>↑</button>
            <button class="icon-btn" type="button" aria-label={tr('common.move_down')} title={tr('common.move_down')} disabled={i === edit.order.length - 1} onclick={() => moveTile(i, 1)}>↓</button>
          </div>
        {/each}
      </div>
    </div>
    <div class="form-row">
      <div class="label">{tr('overview.site_list')}</div>
      <div class="check-grid">
        <label class="check"><input type="radio" name="ov-list-mode" value="attention" bind:group={edit.list} /> {tr('overview.attention')}</label>
        <label class="check"><input type="radio" name="ov-list-mode" value="all" bind:group={edit.list} /> {tr('common.all_sites')}</label>
      </div>
    </div>
    <div><label class="check"><input type="checkbox" id="ov-show-live" bind:checked={edit.live} /> {tr('overview.show_current_jobs')}</label></div>
    <div><label class="check"><input type="checkbox" id="ov-show-jobs" bind:checked={edit.jobs} /> {tr('overview.show_recent_jobs')}</label></div>
    <div><label class="check"><input type="checkbox" id="ov-show-charts" bind:checked={edit.charts} /> {tr('overview.show_charts')}</label></div>
    {#if edit.charts}
      <div class="form-row">
        <label for="ov-chart-cols">{tr('overview.chart_cols')}</label>
        <select class="field" id="ov-chart-cols" bind:value={edit.chartCols}>
          <option value={0}>{tr('overview.chart_cols_auto')}</option>
          {#each [2, 3, 4, 5, 6] as n (n)}<option value={n}>{n}</option>{/each}
        </select>
      </div>
    {/if}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" style="margin-right: auto" onclick={resetEdit}>{tr('common.standard')}</button>
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" onclick={saveEdit}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
