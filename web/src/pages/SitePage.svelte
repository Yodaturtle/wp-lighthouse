<script>
  import { tr } from '../lib/i18n.js';
  import ExtLink from '../components/ExtLink.svelte';
  import { onMount, tick } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { app, go, fail, toast, isAdmin, busyItems } from '../lib/app.svelte.js';
  import { fmtAgo, fmtDay, siteStatus, lockedOut, readableUrl, olderThan, certExpiring, channelLabel } from '../lib/format.js';
  import { startJob, backend, chooseUpdates } from '../lib/actions.js';
  import DetailHead from '../components/DetailHead.svelte';
  import Tiles from '../components/Tiles.svelte';
  import TabCard from '../components/TabCard.svelte';
  import SiteActions from '../components/SiteActions.svelte';
  import SiteSearch from '../components/SiteSearch.svelte';
  import SiteForm from './SiteForm.svelte';
  import SiteSettings from './SiteSettings.svelte';
  import SiteContent from './SiteContent.svelte';
  import SiteMedia from './SiteMedia.svelte';
  import SiteUsers from './SiteUsers.svelte';
  import SiteOverview from './site/SiteOverview.svelte';
  import SitePlugins from './site/SitePlugins.svelte';
  import SiteThemes from './site/SiteThemes.svelte';
  import SiteSecurity from './site/SiteSecurity.svelte';
  import SiteHistory from './site/SiteHistory.svelte';
  import SiteFiles from './site/SiteFiles.svelte';
  import SiteGDPR from './site/SiteGDPR.svelte';
  import SiteBackups from './site/SiteBackups.svelte';
  import SiteMenus from './site/SiteMenus.svelte';
  import SiteComments from './site/SiteComments.svelte';
  import { COMMENTS_CONNECTOR } from '../lib/comments.js';

  // A site as a page of its own: head with search and actions, key figures, and the details in
  // tabs. Tabs that belong together share one tab with a row of parts below it.
  let { id, groups = [] } = $props();

  let data = $state(null);
  let busy = $state(false);
  let formMode = $state('');

  async function load() {
    try {
      data = await get('/api/sites/' + encodeURIComponent(id));
    } catch (err) {
      fail(err);
      go('sites');
    }
  }
  onMount(() => {
    load();
    // A finished or closed job changes the inventory shown here.
    const follow = () => get('/api/sites/' + encodeURIComponent(id), { quiet: true }).then((d) => (data = d)).catch(() => {});
    window.addEventListener('lh-job-closed', load);
    window.addEventListener('lh-sites', follow);
    return () => {
      window.removeEventListener('lh-job-closed', load);
      window.removeEventListener('lh-sites', follow);
    };
  });

  const site = $derived(data?.site);
  const status = $derived(site ? siteStatus(site) : null);
  const report = $derived(data?.report || {});
  const base = $derived(`sites/${encodeURIComponent(id)}`);

  // Actions run in the background; rows and buttons show their state until the result is in.
  const job = (body) => startJob(body, { open: false });
  const busy_ = $derived(site ? busyItems(site.id) : []);
  const rowBusy = (target) => busy_.find((i) => i.target === target);

  const updateCount = $derived((data?.plugins || []).filter((p) => p.update_version && !p.update_ignored).length + (data?.themes || []).filter((t) => t.update_version && !t.update_ignored).length);
  const updates = $derived(updateCount + (site?.translation_updates > 0 ? 1 : 0));
  // Findings, unremarkable checks and covered advisories of this site, each with the site they belong to.
  const withSite = (list) => (list || []).map((f) => ({ ...f, site: { id: site.id, name: site.name, level: site.level, remote_name: site.remote_name } }));
  const findings = $derived(withSite(data?.security?.findings));
  const highFindings = $derived(findings.filter((f) => !f.accepted && f.severity === 'high').length);
  let checkingSecurity = $state(false);
  // One scan for everything: inventory with the available updates, the files on the site, the look from outside.
  async function scan() {
    checkingSecurity = true;
    try {
      const res = await post(`/api/sites/${encodeURIComponent(id)}/security/check`, {});
      toast(res.message || tr('site_page.scan_finished'));
    } catch (err) {
      fail(err);
    }
    await load();
    checkingSecurity = false;
  }
  const canUpdate = $derived(site?.level >= 2 && site?.status === 'paired' && site.caps.includes('updates'));
  const canManage = $derived(site?.level >= 3 && site?.status === 'paired' && site.caps.includes('plugins'));
  const paired = $derived(site?.status === 'paired');
  const manager = $derived(site?.level >= 3 && paired);
  const canSettings = $derived(manager && (site.caps.includes('settings') || site.caps.includes('users') || (isAdmin() && !site.remote_id)));
  const canFiles = $derived(manager && site.mode !== 'pull' && site.caps.includes('files'));
  const canBackups = $derived(manager && site.mode !== 'pull' && site.caps.includes('backup'));

  // Why content or users of this site cannot be managed from here; empty when they can.
  const manageBlock = (cap) => {
    if (!site.remote_id && olderThan(site.connector_version, '0.7.0')) return tr('site_page.needs_connector_07');
    if (!site.caps.includes(cap)) return tr('site_page.management_off', { v: cap === 'users' ? tr('site_page.kind_users') : tr('site_page.kind_content') });
    return '';
  };

  // The tabs, and the parts of the tabs that hold several. The address keeps the part.
  const extensionParts = $derived([
    { key: 'plugins', label: tr('site_page.plugins_n', { v: data?.plugins.length ?? 0 }) },
    { key: 'themes', label: tr('site_page.themes_n', { v: data?.themes.length ?? 0 }) }
  ]);
  const contentParts = $derived([
    { key: 'content', label: tr('site_page.content') },
    ...(manager ? [{ key: 'comments', label: site.comments?.hold ? tr('comments.n_action', { label: tr('comments.title'), n: site.comments.hold }) : tr('comments.title') }] : []),
    { key: 'media', label: tr('site_page.media') },
    { key: 'menus', label: tr('site_menus.title') }
  ]);
  const GROUP = { plugins: 'extensions', themes: 'extensions', content: 'content', media: 'content', menus: 'content', comments: 'content', history: 'history', log: 'history' };
  const tabList = $derived([
    { key: 'overview', label: tr('common.overview') },
    { key: 'extensions', label: tr('site_page.extensions_n', { v: (data?.plugins.length ?? 0) + (data?.themes.length ?? 0) }) },
    ...(paired ? [{ key: 'content', label: tr('site_page.content') }] : []),
    ...(manager ? [{ key: 'users', label: tr('common.users') }] : []),
    // The rights of the instance are set there too, so administrators of an own site always have the tab.
    ...(canSettings ? [{ key: 'settings', label: tr('common.settings') }] : []),
    { key: 'security', label: site?.security_findings > 0 ? tr('site_page.security_n', { security_findings: site.security_findings }) : tr('common.security') },
    // Backups and files are reached where the site grants the right and is called directly.
    ...(canBackups ? [{ key: 'backups', label: tr('site_backups.title') }] : []),
    ...(canFiles ? [{ key: 'files', label: tr('site_files.title') }] : []),
    ...(manager ? [{ key: 'privacy', label: tr('gdpr.tab') }] : []),
    { key: 'history', label: tr('common.history') }
  ]);
  const param = $derived(app.route.params[1] || 'overview');
  const tab = $derived.by(() => {
    const key = GROUP[param] || param;
    return tabList.some((t) => t.key === key) ? key : 'overview';
  });
  const part = $derived(tab === 'extensions' ? (param === 'themes' ? 'themes' : 'plugins') : tab === 'content' ? (param !== 'content' && contentParts.some((p) => p.key === param) ? param : 'content') : '');
  const FIRST = { overview: '', extensions: 'plugins', content: 'content' };
  const setTab = (key) => go(base + (key in FIRST ? (FIRST[key] ? '/' + FIRST[key] : '') : '/' + key));
  const setPart = (key) => go(`${base}/${key}`);

  // The history has several views; an address names one of them.
  let historyView = $state(['versions', 'notes', 'activity'].includes(app.route.params[2]) ? app.route.params[2] : app.route.params[1] === 'log' ? 'log' : 'jobs');
  // The parts of the history: jobs, versions of the extensions, notifications and the log of the site.
  const historyParts = $derived([
    ...(data?.history ? [{ key: 'jobs', label: tr('site_page.history_jobs') }] : []),
    ...(manager ? [{ key: 'activity', label: tr('activity.tab') }] : []),
    ...(data?.history ? [{ key: 'versions', label: tr('site_page.versions') }] : []),
    { key: 'notes', label: tr('notifications.title') },
    { key: 'log', label: tr('common.log') }
  ]);
  $effect(() => {
    const view = app.route.params[2];
    if (app.route.params[1] === 'log') historyView = 'log';
    else if (app.route.params[1] === 'history' && ['versions', 'notes', 'activity'].includes(view)) historyView = view;
  });

  async function run(fn, done) {
    busy = true;
    try {
      await fn();
      if (done) toast(done);
      await load();
    } catch (err) {
      fail(err);
      await load();
    }
    busy = false;
  }

  const pull = $derived(site?.mode === 'pull');
  const allUpdates = $derived(updateCount + (site?.core_update ? 1 : 0) + (site?.translation_updates > 0 ? 1 : 0));
  const lastBackup = $derived(data?.backups || null);
  const tiles = $derived(site ? [
    { key: 'updates', num: allUpdates, cap: tr('common.open_updates'), kind: allUpdates ? 'warn' : data.plugins.length ? 'ok' : '', href: '#/' + base + '/plugins' },
    site.security_active
      ? { key: 'security', num: site.security_findings >= 0 ? site.security_findings : '–', cap: tr('common.security_findings'), kind: highFindings ? 'error' : site.security_findings > 0 ? 'warn' : site.security_findings === 0 ? 'ok' : '', href: '#/' + base + '/security' }
      : { key: 'security', num: tr('common.off'), cap: tr('site_security.check'), kind: '', href: '#/' + base + '/security' },
    pull
      ? { key: 'reach', num: site.http_state === 'down' ? tr('site_page.overdue') : site.last_poll_at ? tr('common.active') : '–', cap: site.last_poll_at ? tr('site_page.poll_last_ago', { fmtAgo: fmtAgo(site.last_poll_at) }) : tr('site_page.poll'), kind: site.http_state === 'down' ? 'error' : site.last_poll_at ? 'ok' : '' }
      : { key: 'reach', num: lockedOut(site) ? tr('common.no_access_site') : site.http_state === 'down' ? tr('common.disturbed') : site.http_state === 'up' ? tr('site_page.reachable') : '–', cap: site.cert_expires_at ? tr('site_page.frontend_cert_until', { fmtDay: fmtDay(site.cert_expires_at) }) : tr('site_page.frontend'), kind: site.http_state === 'down' ? 'error' : certExpiring(site) ? 'warn' : site.http_state === 'up' ? 'ok' : '' },
    lastBackup
      ? { key: 'backup', num: lastBackup.at ? fmtAgo(lastBackup.at) : '–', cap: lastBackup.at ? tr('site_page.tile_last_backup_n', { n: lastBackup.count }) : tr('site_page.tile_no_backup'), kind: !lastBackup.at || Date.now() / 1000 - lastBackup.at > 8 * 86400 ? 'warn' : 'ok', href: canBackups ? '#/' + base + '/backups' : undefined }
      : { key: 'wordpress', num: site.wp_version || '–', cap: site.core_update ? tr('site_page.wordpress_update_tile', { core_update: site.core_update }) : 'WordPress', kind: site.core_update ? 'warn' : site.wp_version ? 'ok' : '' }
  ] : []);
  const confirmPairing = () => run(() => post(`/api/sites/${site.id}/confirm`), tr('site_page.pairing_confirmed'));

  const busyLabel = (it) => (it.status === 'running' ? tr('common.running_short') : tr('site_page.scheduled'));

  // ---- search over the site -------------------------------------------------------------
  // A place on the overview is opened, scrolled to and marked for a moment.
  async function reveal(path, selector) {
    go(path);
    for (let i = 0; i < 20; i++) {
      await tick();
      const el = document.querySelector(selector);
      if (el) {
        el.scrollIntoView({ block: 'center', behavior: 'smooth' });
        el.classList.add('found');
        setTimeout(() => el.classList.remove('found'), 2400);
        return;
      }
      await new Promise((r) => setTimeout(r, 100));
    }
  }
  const where = (...parts) => parts.filter(Boolean).join(' › ');
  const functions = $derived.by(() => {
    if (!site) return [];
    const area = tr('site_search.area');
    const list = [];
    const add = (key, label, place, keywords, run) => list.push({ key, label, where: place, keywords, run });
    add('overview', tr('common.overview'), area, tr('site_search.kw_overview'), () => setTab('overview'));
    add('plugins', tr('common.plugins'), where(area, tr('site_page.extensions')), '', () => setPart('plugins'));
    add('themes', tr('common.themes'), where(area, tr('site_page.extensions')), '', () => setPart('themes'));
    if (paired) {
      for (const p of contentParts) add(p.key, p.label, where(area, tr('site_page.content')), '', () => setPart(p.key));
    }
    if (manager) add('users', tr('common.users'), area, tr('site_search.kw_users'), () => setTab('users'));
    if (canSettings) add('settings', tr('common.settings'), area, tr('site_search.kw_settings'), () => setTab('settings'));
    add('security', tr('common.security'), area, tr('site_search.kw_security'), () => setTab('security'));
    if (manager && site.caps.includes('settings')) add('protection', tr('site_security.protection'), where(area, tr('common.security')), tr('site_search.kw_protection'), () => go(base + '/security/protection'));
    if (canBackups) add('backups', tr('site_backups.title'), area, tr('site_search.kw_backups'), () => setTab('backups'));
    if (canFiles) add('files', tr('site_files.title'), area, tr('site_search.kw_files'), () => setTab('files'));
    add('history', tr('common.history'), area, tr('site_search.kw_history'), () => setTab('history'));
    add('log', tr('common.log'), where(area, tr('common.history')), '', () => go(base + '/log'));
    const ov = tr('common.overview');
    add('staging', tr('site_page.staging'), ov, tr('site_search.kw_staging'), () => reveal(base, '#site-staging'));
    if (data.recovery) add('recovery', tr('site_page.recovery_key'), ov, tr('site_search.kw_recovery'), () => reveal(base, '#recovery-line'));
    add('health', tr('site_health.title'), ov, tr('site_search.kw_health'), () => reveal(base, '#site-health'));
    add('rights', tr('common.modules'), ov, tr('site_search.kw_rights'), () => reveal(base, '#site-rights'));
    add('protect', tr('site_page.connector_protection'), ov, tr('site_search.kw_protect'), () => reveal(base, '#site-protect'));
    add('connection', tr('common.connection'), ov, tr('site_search.kw_connection'), () => reveal(base, '#site-connection'));
    if (paired) add('scan', tr('site_page.scan_site'), tr('site_search.action'), '', scan);
    if (site.can_login && paired) add('backend', tr('site_page.open_backend'), tr('site_search.action'), 'wp-admin', () => backend(site));
    if (canUpdate && updates > 0) add('updates', tr('site_page.install_all_updates_n', { updates }), tr('site_search.action'), 'update', () => chooseUpdates([site.id]));
    if (isAdmin() && !site.remote_id) {
      add('edit', tr('site_page.edit'), tr('site_search.action'), tr('site_search.kw_edit'), () => (formMode = 'edit'));
      add('pair', tr('common.pair_again'), tr('site_search.action'), tr('site_search.kw_pair'), () => (formMode = 'pair'));
    }
    return list;
  });
  const extensions = $derived([
    ...(data?.plugins || []).map((p) => ({ kind: 'plugin', slug: p.slug || p.file, name: p.name })),
    ...(data?.themes || []).map((t) => ({ kind: 'theme', slug: t.slug, name: t.name }))
  ]);
  function picked(kind, entry) {
    if (kind === 'function') entry.run();
    else if (kind === 'plugin' || kind === 'theme') go(`${base}/${kind}s?find=${encodeURIComponent(entry.name)}`);
    else if (kind === 'setting') go(`${base}/settings?plugin=${encodeURIComponent(entry.plugin)}&tab=${encodeURIComponent(entry.tab)}&field=${encodeURIComponent(entry.key)}&n=${Date.now()}`);
  }
  const focus = $derived(app.route.query?.field ? { plugin: app.route.query.plugin || '', tab: app.route.query.tab || '', field: app.route.query.field, n: app.route.query.n } : null);
</script>

{#if !site}
  <DetailHead crumb={tr('common.sites')} href="#/sites" title={tr('common.loading_short')} />
{:else}
  <DetailHead crumb={tr('common.sites')} href="#/sites" title={site.name}>
    {#snippet badges()}
      <span class="badge {status.kind}">{status.text}</span>
      {#if site.remote_id}<span class="origin-tag" title={tr('common.coupled_instance')}>{site.remote_name}</span>{/if}
    {/snippet}
    {#snippet sub()}
      <span class="site-sub">
        <ExtLink href={site.url} text={readableUrl(site.url).replace(/^https?:\/\//, '')} />
        <span class="muted">· {site.group_name} · {channelLabel(site.channel)}</span>
      </span>
    {/snippet}
    {#snippet search()}
      <SiteSearch {site} {functions} {extensions} withSettings={canSettings && site.caps.includes('settings')} onpick={picked} />
    {/snippet}
    {#snippet actions()}
      {#if paired}
        <button class="btn" type="button" id="site-scan" title={tr('common.rescan_hint')} disabled={checkingSecurity} onclick={scan}>{checkingSecurity ? tr('common.scan_running') : tr('site_page.scan_site')}</button>
      {/if}
      {#if canUpdate && (updates > 0 || busy_.length)}
        <button class="btn" type="button" disabled={busy_.length > 0} onclick={() => chooseUpdates([site.id])}>{busy_.length ? tr('site_page.running') : tr('site_page.install_all_updates_n', { updates })}</button>
      {/if}
      {#if site.can_login && paired}
        <button class="btn primary" type="button" id="site-backend" title={site.caps.includes('login_tech') ? tr('site_page.as_lighthouse_user') : ''} onclick={() => backend(site)}>{tr('site_page.open_backend')}</button>
      {/if}
      <SiteActions {site} {report} onedit={() => (formMode = 'edit')} onpair={() => (formMode = 'pair')} />
    {/snippet}
  </DetailHead>

  {#if site.status === 'unconfirmed'}
    <div class="banner">
      <span>{tr('site_page.compare_fingerprint')} <code class="strong">{data.fingerprint}</code></span>
      {#if isAdmin() && !site.remote_id}<button class="btn primary" type="button" disabled={busy} onclick={confirmPairing}>{tr('site_page.confirm_pairing')}</button>{/if}
    </div>
  {:else if site.status === 'pending'}
    <div class="banner"><span>{site.last_error || tr('site_page.not_paired_yet')}</span></div>
  {:else if site.last_error}
    <div class="banner"><span>{site.last_error} ({fmtAgo(site.last_error_at)})</span></div>
  {/if}

  <Tiles items={tiles} />

  <TabCard tabs={tabList} current={tab} onselect={setTab}>
  {#if tab === 'extensions' || tab === 'content'}
    <div class="tabs sub-tabs part-tabs" role="tablist" aria-label={tabList.find((t) => t.key === tab)?.label}>
      {#each tab === 'extensions' ? extensionParts : contentParts as p (p.key)}
        <button class="tab" class:active={part === p.key} role="tab" aria-selected={part === p.key} type="button" data-part={p.key} onclick={() => setPart(p.key)}>{p.label}</button>
      {/each}
    </div>
  {/if}
  {#if tab === 'history'}
    <div class="tabs sub-tabs part-tabs" role="tablist" aria-label={tabList.find((t) => t.key === tab)?.label} id="site-history-view">
      {#each historyParts as p (p.key)}
        <button class="tab" class:active={historyView === p.key} role="tab" aria-selected={historyView === p.key} type="button" data-view={p.key} onclick={() => (historyView = p.key)}>{p.label}</button>
      {/each}
    </div>
  {/if}
  {#if tab === 'overview'}
    <SiteOverview {data} bind:busy {load} {job} {site} {status} {report} {pull} onedit={() => (formMode = 'edit')} />
  {:else if tab === 'extensions' && part === 'plugins'}
    {#key app.route.query?.find}
      <SitePlugins {data} {job} {rowBusy} {site} {report} {canUpdate} {canManage} {busyLabel} find={app.route.query?.find || ''} />
    {/key}
  {:else if tab === 'extensions'}
    {#key app.route.query?.find}
      <SiteThemes {data} {job} {rowBusy} {site} {canUpdate} {canManage} {busyLabel} find={app.route.query?.find || ''} />
    {/key}
  {:else if tab === 'settings'}
    <SiteSettings {site} plugins={data.plugins || []} capsLocked={!!report.caps_locked} initial={app.route.query?.plugin || ''} initialTab={app.route.query?.tab || ''} {focus} onchanged={load} />
  {:else if tab === 'content' || tab === 'users'}
    {@const blocked = manageBlock(tab === 'users' ? 'users' : 'content') || (part === 'menus' && !site.remote_id && olderThan(site.connector_version, '0.46.0') ? tr('site_menus.needs_connector') : '') || (part === 'comments' && !site.remote_id && olderThan(site.connector_version, COMMENTS_CONNECTOR) ? tr('comments.needs_connector', { min: COMMENTS_CONNECTOR }) : '')}
    {#if blocked}
      <div class="empty">{blocked}</div>
    {:else if tab === 'users'}
      <SiteUsers {site} />
    {:else if part === 'menus'}
      <SiteMenus {site} />
    {:else if part === 'comments'}
      <SiteComments {site} />
    {:else if part === 'media'}
      <SiteMedia {site} />
    {:else}
      <SiteContent {site} />
    {/if}
  {:else if tab === 'security'}
    {#key app.route.params[2]}
      <SiteSecurity {data} {load} {site} {withSite} {findings} initialPart={app.route.params[2] || 'checks'} />
    {/key}
  {:else if tab === 'files'}
    <SiteFiles {site} />
  {:else if tab === 'privacy'}
    <SiteGDPR {site} />
  {:else if tab === 'backups'}
    <SiteBackups {site} />
  {:else}
    <SiteHistory {data} bind:historyView />
  {/if}
  </TabCard>
{/if}

{#if formMode}
  <SiteForm {site} mode={formMode} {groups} capsLocked={!!report.caps_locked} onclose={() => (formMode = '')} onsaved={load} />
{/if}
