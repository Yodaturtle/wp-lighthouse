<script>
  // The overview of a site as a dashboard: its state, system, backups, protection, connection and
  // modules in cards, and what happened last.
  import { tr } from '../../lib/i18n.js';
  import ExtLink from '../../components/ExtLink.svelte';
  import { post, put, del } from '../../lib/api.js';
  import { app, go, fail, toast, confirmAction, isAdmin } from '../../lib/app.svelte.js';
  import { fmtDate, fmtAgo, fmtDay, fmtSize, certExpiring, channelLabel, CAP_LABELS, lockedOut, readableUrl, JOB_STATUS, webLink, olderThan } from '../../lib/format.js';
  import { startJob, copyText } from '../../lib/actions.js';
  import Dialog from '../../components/Dialog.svelte';
  import BulkModules from '../../components/BulkModules.svelte';
  import { REQUESTABLE_CAPS, toggleCap, shownCaps } from '../../lib/caps.js';
  import SiteHealthDialog from '../../components/SiteHealthDialog.svelte';

  let { data, busy = $bindable(), load, job, site, status, report, pull, onedit } = $props();

  // The newest jobs on the site, or without them the newest entries of its log.
  const recent = $derived(
    (data.history || []).length
      ? (data.history || []).slice().sort((a, b) => b.created_at - a.created_at).slice(0, 6).map((r, i) => ({ key: 'j' + i, job: r.job_id, status: r.status, text: `${r.job_title} · ${r.label}`, at: r.created_at }))
      : (data.log || []).slice().sort((a, b) => b.ts - a.ts).slice(0, 6).map((r, i) => ({ key: 'l' + i, text: r.detail, at: r.ts }))
  );

  let stagingForm = $state(null); // the dialog for a new staging copy
  let healthOpen = $state(false);
  // What the site found when it checked itself, counted by result.
  const health = $derived.by(() => {
    const h = report.health;
    if (!h || !Array.isArray(h.tests)) return null;
    const count = (s) => h.tests.filter((t) => t.status === s).length;
    return { at: h.at, tests: h.tests, critical: count('critical'), recommended: count('recommended'), good: count('good') };
  });
  let unlock = $state(null); // { code, expires_at }
  let recoveryKey = $state(null); // { key, recovery }
  // One backup plugin in a line: when, what, where, and whether it runs on its own.
  function backupLine(b) {
    const parts = [(b.ok === false ? tr('site_page.backup_last_run_errors') + " " : tr('common.latest') + " ") + fmtAgo(b.last)];
    if (b.database === true && b.files === false) parts.push(tr('site_page.backup_database_only'));
    if (b.database === false && b.files === true) parts.push(tr('site_page.backup_files_only'));
    if (b.remote === true) parts.push(tr('site_page.backup_also_external'));
    if (b.remote === false) parts.push(tr('site_page.backup_webserver_only'));
    if (b.schedule === 'manual') parts.push(tr('site_page.backup_no_schedule'));
    return parts.join(' · ');
  }
  // Staging copy (connector 0.17): its state, the job working on it, and whether it may be changed here.
  const staging = $derived(report.staging && typeof report.staging === 'object' ? report.staging : null);
  const stagingJob = $derived(site ? app.running.find((j) => String(j.kind).startsWith('staging.') && j.items.some((it) => it.site_id === site.id)) : null);
  const stagingStep = $derived(stagingJob?.items.find((it) => it.site_id === site?.id && it.status === 'running')?.message || '');
  const canStaging = $derived(site?.level >= 3 && site?.status === 'paired' && site.caps.includes('staging') && site.site_mode !== 'pull' && site.mode !== 'pull');
  // Why something cannot be started for the site; empty when it can.
  const why = (cap, missing) => {
    if (site.status !== 'paired') return tr('site_page.not_paired_short');
    if (site.level < 3) return tr('site_page.needs_manage');
    if (!site.caps.includes(cap)) return missing;
    if (site.mode === 'pull' || (cap === 'staging' && site.site_mode === 'pull')) return tr('site_page.not_in_pull');
    return '';
  };
  const backupRuns = $derived(app.running.some((j) => j.items.some((it) => it.site_id === site.id && it.command === 'backup.create' && (it.status === 'queued' || it.status === 'running'))));
  const backupBlocked = $derived(why('backup', tr('site_page.no_backup_module')) || (backupRuns ? tr('site_page.backup_runs') : ''));
  const stagingBlocked = $derived(why('staging', tr('site_page.no_staging_module')) || (staging ? '' : tr('site_page.staging_not_reported')));
  async function backupNow() {
    if (await startJob({ action: 'backup.create', site_ids: [site.id] }, { open: false })) toast(tr('site_page.backup_started'));
  }
  // The settings of WordPress can be read where the site shares them.
  const settingsOpen = $derived(site.level >= 3 && site.status === 'paired' && site.caps.includes('settings'));
  function newStaging() {
    const parent = staging?.root ? staging.root.replace(/\/[^/]+$/, '') : '';
    stagingForm = { mode: 'subdir', name: 'staging', dir: parent ? parent + '/staging' : '', url: '' };
  }
  async function createStaging(rebuild = false) {
    const cur = staging?.current;
    const spec = rebuild
      ? { mode: cur.mode, name: cur.mode === 'subdir' ? cur.dir.replace(/^.*\//, '') : undefined, dir: cur.mode === 'path' ? cur.dir : undefined, url: cur.mode === 'path' ? cur.url : undefined, rebuild: true }
      : { mode: stagingForm.mode, ...(stagingForm.mode === 'subdir' ? { name: stagingForm.name.trim() } : { dir: stagingForm.dir.trim(), url: stagingForm.url.trim() }) };
    if (rebuild && !(await confirmAction({ title: tr('site_page.staging_rebuild'), message: tr('site_page.staging_rebuild_question', { url: cur.url, name: site.name }), action: tr('site_page.rebuild'), danger: true }))) return;
    if (await startJob({ action: 'staging.create', site_ids: [site.id], staging: spec }, { open: false })) {
      stagingForm = null;
      toast(rebuild ? tr('site_page.staging_rebuilding') : tr('site_page.staging_creating'));
    }
  }
  // Transferring the copy to the site (connector 1.7): files only, or files and database; a backup comes first.
  let publishForm = $state(null);
  const canPublish = $derived(canStaging && !olderThan(site?.connector_version, '1.7.0'));
  async function publishStaging() {
    if (await startJob({ action: 'staging.publish', site_ids: [site.id], staging: { scope: publishForm.scope } }, { open: false })) {
      publishForm = null;
      toast(tr('site_page.staging_publishing'));
    }
  }
  async function deleteStaging() {
    const cur = staging?.current;
    if (!(await confirmAction({ title: tr('site_page.staging_delete'), message: tr('site_page.staging_delete_question', { url: cur.url }), action: tr('common.delete'), danger: true }))) return;
    if (await startJob({ action: 'staging.delete', site_ids: [site.id] }, { open: false })) toast(tr('site_page.staging_deleting'));
  }
  async function setProtection(on) {
    busy = true;
    try {
      await post(`/api/sites/${site.id}/protect`, { enabled: on });
      toast(on ? tr('site_page.protection_on') : tr('site_page.protection_off'));
    } catch (err) {
      fail(err);
    }
    await load();
    busy = false;
  }
  async function showRecovery() {
    try {
      recoveryKey = await post(`/api/sites/${site.id}/recovery-key/show`);
    } catch (err) {
      fail(err);
    }
  }
  async function rotateRecovery() {
    const ok = await confirmAction({ title: tr('site_page.recovery_rotate'), message: tr('site_page.recovery_rotate_question', { name: site.name }), action: tr('site_page.recovery_rotate'), danger: true });
    if (!ok) return;
    busy = true;
    try {
      await post(`/api/sites/${site.id}/recovery-key`);
      toast(tr('site_page.recovery_rotated'));
      recoveryKey = await post(`/api/sites/${site.id}/recovery-key/show`);
    } catch (err) {
      fail(err);
    }
    await load();
    busy = false;
  }
  async function makeUnlockCode() {
    try {
      unlock = await post(`/api/sites/${site.id}/unlock-code`);
    } catch (err) {
      fail(err);
    }
  }
  // On a site with several Lighthouse instances one of them is the primary one: it updates and
  // protects the connector. Connectors before 0.13 know one instance only.
  const secondary = $derived(report?.role === 'secondary');
  const others = $derived(report?.role === 'primary' ? report.instances || [] : []);
  // What a further instance may do on the site, set from here.
  let instCaps = $state(null); // { inst, caps, own }
  const INSTANCE_CAPS = REQUESTABLE_CAPS;
  function editInstance(inst) {
    instCaps = { inst, caps: (inst.capabilities || []).filter((c) => c !== 'inventory'), own: !inst.locked };
  }
  function toggleInstCap(cap) {
    instCaps.caps = toggleCap(instCaps.caps, cap);
  }
  async function saveInstance() {
    busy = true;
    try {
      const res = await put(`/api/sites/${site.id}/instances/${instCaps.inst.id}`, { capabilities: instCaps.caps, locked: !instCaps.own });
      toast(res?.message || tr('common.saved'));
      instCaps = null;
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
  async function decideInstance(inst, remove) {
    if (remove) {
      const ok = await confirmAction({ title: tr('common.remove_instance'), message: tr('site_page.remove_instance_question', { name: inst.name, name2: site.name }), action: tr('common.remove'), danger: true });
      if (!ok) return;
    }
    busy = true;
    try {
      const res = remove ? await del(`/api/sites/${site.id}/instances/${inst.id}`) : await post(`/api/sites/${site.id}/instances/${inst.id}/approve`);
      toast(res?.message || tr('common.resolved_done'));
    } catch (err) {
      fail(err);
    }
    await load();
    busy = false;
  }
  async function updateCore() {
    const ok = await confirmAction({ title: tr('common.update_wordpress'), message: tr('site_page.update_wordpress_question', { name: site.name, wp_version: site.wp_version, core_update: site.core_update }), action: tr('common.update') });
    if (ok) await job({ action: 'core.update', site_ids: [site.id] });
  }
  let modulesOpen = $state(false);
</script>

<div class="dash">
  <div class="dash-cols">
  <section class="dash-card" id="site-state">
    <h3>{tr('site_page.card_state')}</h3>
    <dl class="facts">
      <dt>{tr('common.status')}</dt>
      <dd><span class="badge {status.kind}">{status.text}</span></dd>
      {#if site.http_checked_at && !pull}
        <dt>{tr('site_page.frontend')}</dt>
        <dd>
          <span class="badge {site.http_state === 'down' ? 'error' : site.http_error ? 'warn' : 'ok'}">{lockedOut(site) ? tr('site_page.no_access_for_lighthouse') : site.http_state === 'down' ? tr('common.unreachable') : tr('site_page.reachable')}</span>
          {tr('site_page.checked_from_server', { v: site.http_error || tr('site_page.http_status_ms', { http_status: site.http_status, http_ms: site.http_ms }), fmtAgo: fmtAgo(site.http_checked_at) })}
          {#if lockedOut(site)}<div class="hint">{tr('site_page.server_refused_hint')}</div>{/if}
        </dd>
        {#if site.cert_expires_at}
          <dt>{tr('site_page.certificate')}</dt>
          <dd>{tr('site_page.valid_until', { fmtDay: fmtDay(site.cert_expires_at) })}{#if certExpiring(site)} <span class="badge warn">{tr('site_page.expiring')}</span>{/if}</dd>
        {/if}
      {/if}
      {#if health}
        <dt>{tr('site_health.title')}</dt>
        <dd id="site-health">
          {#if !health.at}
            <span class="muted">{tr('site_health.pending')}</span>
          {:else}
            {#if health.critical}<span class="badge error">{tr('site_health.n_critical', { n: health.critical })}</span>{/if}
            {#if health.recommended}<span class="badge warn">{tr('site_health.n_recommended', { n: health.recommended })}</span>{/if}
            {#if !health.critical && !health.recommended}<span class="badge ok">{tr('site_health.all_good')}</span>{/if}
            <span class="muted">{tr('site_health.checked', { ago: fmtAgo(health.at) })}</span>
            <button class="btn small" type="button" id="site-health-open" onclick={() => (healthOpen = true)}>{tr('common.show')}</button>
          {/if}
        </dd>
      {/if}
      <dt>{tr('common.last_contact')}</dt>
      <dd>{fmtDate(site.last_seen_at)}</dd>
    </dl>
  </section>

  <section class="dash-card" id="site-backups-card">
    <h3>{tr('site_page.card_backup')}</h3>
    <dl class="facts">
      {#if data.backups}
        <dt>{tr('site_page.backups_lighthouse')}</dt>
        <dd>{data.backups.at ? tr('site_page.backups_last', { ago: fmtAgo(data.backups.at), n: data.backups.count }) : tr('site_page.tile_no_backup')}</dd>
      {/if}
      {#if Array.isArray(report.backups)}
        <dt>{tr('site_page.backup')}</dt>
        <dd id="site-backup">
          {#if !report.backups.length}
            <span class="muted">{tr('site_page.no_backup_plugin')}</span>
          {:else}
            {#each report.backups as b (b.plugin)}
              <div>
                {b.name}:
                {#if b.error}<span class="muted">{b.error}</span>
                {:else if b.last}{backupLine(b)}
                {:else}{tr('site_page.no_backup_yet')}{/if}
              </div>
            {/each}
            {#if site.backup_stale}<span class="badge warn">{tr('site_page.not_current')}</span>{/if}
          {/if}
        </dd>
      {/if}
      {#if staging && (site.caps.includes('staging') || staging.current)}
        <dt>{tr('site_page.staging')}</dt>
        <dd id="site-staging">
          {#if stagingJob}
            <span class="badge info">{stagingJob.title.replace(/ – .*$/, '')}</span> <span class="muted">{stagingStep}</span>
          {:else if staging.current}
            {@const cur = staging.current}
            {#if cur.status === 'ready'}
              <a href={webLink(cur.url + '/wp-admin/')} target="_blank" rel="noopener noreferrer">{readableUrl(cur.url).replace(/^https?:\/\//, '')}</a>
              <span class="muted">{tr('site_page.staging_details', { fmtAgo: fmtAgo(cur.finished || cur.created), fmtSize: fmtSize(cur.bytes), tables: cur.tables })}</span>
              {@const left = { views: Number(cur.views) || 0, triggers: Number(cur.triggers) || 0, files: Number(cur.skipped) || 0 }}
              {#if left.views + left.triggers + left.files > 0}
                <span class="badge warn" id="staging-left" title={tr('site_page.staging_left_details', left)}>{tr('site_page.staging_left', { count: left.views + left.triggers + left.files })}</span>
              {/if}
              {#if cur.publish_error}
                <span class="badge error" id="staging-publish-error" title={cur.publish_error}>{tr('site_page.publish_failed')}</span>
              {:else if cur.published}
                <span class="muted" id="staging-published">{tr('site_page.staging_published', { ago: fmtAgo(cur.published), scope: cur.published_scope === 'all' ? tr('site_page.publish_all') : tr('site_page.publish_files') })}</span>
              {/if}
            {:else if cur.status === 'failed'}
              <span class="badge error">{tr('common.failed')}</span> <span class="muted">{cur.error}</span>
            {:else}
              <span class="badge warn">{tr('site_page.incomplete')}</span> <span class="muted">{readableUrl(cur.url)}</span>
            {/if}
            {#if canStaging}
              <div class="dd-actions">
                {#if cur.status === 'ready' && canPublish}<button class="btn small" type="button" id="staging-publish" disabled={!site.caps.includes('backup')} title={site.caps.includes('backup') ? '' : tr('site_page.publish_needs_backup')} onclick={() => (publishForm = { scope: 'files' })}>{tr('site_page.staging_publish')}</button>{/if}
                {#if cur.status === 'ready'}<button class="btn small" type="button" id="staging-rebuild" onclick={() => createStaging(true)}>{tr('site_page.rebuild')}</button>{/if}
                <button class="btn small danger" type="button" id="staging-delete" onclick={deleteStaging}>{tr('common.delete')}</button>
              </div>
            {/if}
          {:else}
            <span class="muted">{tr('site_page.no_copy')}</span>
          {/if}
        </dd>
      {/if}
    </dl>
    <div class="dash-actions">
      <button class="btn small" type="button" id="backup-now" disabled={!!backupBlocked} title={backupBlocked} onclick={backupNow}>{tr('site_page.backup_now')}</button>
      {#if !staging?.current && !stagingJob}<button class="btn small" type="button" id="staging-new" disabled={!!stagingBlocked} title={stagingBlocked} onclick={newStaging}>{tr('site_page.create_staging')}</button>{/if}
    </div>
  </section>

  <section class="dash-card" id="site-connection">
    <h3>{tr('site_page.card_connection')}</h3>
    <dl class="facts">
      <dt>{tr('common.address')}</dt>
      <dd><ExtLink href={site.url} text={readableUrl(site.url)} /></dd>
      <dt>{tr('common.site_group')}</dt>
      <dd>{site.group_name}</dd>
      {#if site.remote_id}
        <dt>{tr('common.instance')}</dt>
        <dd><span class="origin-tag">{site.remote_name}</span> <span class="hint">{tr('site_page.managed_there')}</span></dd>
      {/if}
      <dt>{tr('common.channel')}</dt>
      <dd>{channelLabel(site.channel)}</dd>
      {#if !site.remote_id}
        <dt>{tr('common.connection')}</dt>
        <dd>
          {pull ? tr('site_page.mode_pull_hint') : tr('site_page.mode_push_hint')}
          {#if site.site_mode && site.site_mode !== site.mode && site.status !== 'pending'}<span class="badge warn">{tr('site_page.mode_switch_pending')}</span>{/if}
          {#if !pull && data.route}<span class="badge" id="site-route">{data.route.kind === 'gw' ? tr('site_page.route_gateway', { name: data.route.name }) : tr('site_page.route_auto', { name: data.route.name })}</span>{/if}
          {#if pull}<span class="hint">· {site.last_poll_at ? tr('site_page.last_poll_ago', { fmtAgo: fmtAgo(site.last_poll_at) }) : tr('site_page.no_poll_yet')}{report.cron === 'wp' ? ' ' + tr('site_page.via_wp_cron') : report.cron === 'system' ? ' ' + tr('site_page.via_system_cron') : ''}</span>{/if}
        </dd>
      {/if}
      <dt>{tr('site_page.fingerprint')}</dt>
      <dd><code>{data.fingerprint || '–'}</code></dd>
    </dl>
    {#if isAdmin() && !site.remote_id}
      <div class="dash-actions"><button class="btn small" type="button" id="connection-edit" onclick={onedit}>{tr('common.edit')}</button></div>
    {/if}
  </section>

  <section class="dash-card" id="site-system">
    <h3>{tr('site_page.card_system')}</h3>
    <dl class="facts">
      <dt>WordPress</dt>
      <dd>
        {site.wp_version || '–'}{#if report.core_update} <span class="badge warn">{tr('site_page.update_version', { core_update: report.core_update })}</span>{/if}
        {#if site.core_update && site.level >= 3 && site.status === 'paired' && site.caps.includes('updates')}
          <button class="btn small" type="button" id="core-update" onclick={updateCore}>{tr('site_page.update_wordpress_to', { core_update: site.core_update })}</button>
        {/if}
      </dd>
      <dt>{tr('common.translations')}</dt>
      <dd>{site.translation_updates > 0 ? tr('site_page.translation_updates_n', { translation_updates: site.translation_updates }) : tr('site_page.up_to_date')}</dd>
      <dt>PHP</dt>
      <dd>{site.php_version || '–'}</dd>
      <dt>{tr('common.database')}</dt>
      <dd>{report.db_version || '–'}</dd>
      <dt>{tr('site_page.connector')}</dt>
      <dd>
        {site.connector_version || '–'}
        {#if secondary}<span class="badge info" title={tr('site_page.other_is_primary')}>{tr('site_page.secondary_instance')}</span>{:else if report.shared}<span class="badge info">{tr('site_page.primary_instance')}</span>{/if}
        {#if report.settings_locked}<span class="badge" title={tr('site_page.settings_view_only_in_wp')}>{tr('site_page.locked_in_wp')}</span>{/if}
      </dd>
    </dl>
    {#if settingsOpen}
      <div class="dash-actions"><a class="btn small" id="wp-settings" href={`#/sites/${encodeURIComponent(site.id)}/settings?plugin=wordpress-core&tab=general`}>{tr('site_page.wp_settings')}</a></div>
    {/if}
  </section>

  <section class="dash-card" id="site-protect">
    <h3>{tr('site_page.card_protection')}</h3>
    <dl class="facts">
      {#if 'protected' in report}
        <dt>{tr('site_page.connector_protection')}</dt>
        <dd>
          {report.protected ? (report.unlocked_until ? tr('site_page.deactivation_allowed_until', { fmtDate: fmtDate(report.unlocked_until) }) : tr('site_page.locked')) : tr('site_page.allowed')}
          {#if isAdmin() && !site.remote_id && site.status === 'paired' && !secondary}
            <div class="dd-actions">
              <button class="btn small" type="button" id="site-protection-toggle" disabled={busy} onclick={() => setProtection(!report.protected)}>{report.protected ? tr('site_page.protection_switch_off') : tr('site_page.protect_from_deactivation')}</button>
              {#if report.protected}<button class="btn small" type="button" id="site-unlock-code" onclick={makeUnlockCode}>{tr('site_page.create_release_code')}</button>{/if}
            </div>
          {/if}
        </dd>
      {/if}
      {#if 'settings_locked' in report}
        <dt>{tr('site_page.settings_in_wp')}</dt>
        <dd id="site-settings-lock">
          {report.settings_locked ? tr('site_page.locked') : tr('site_page.changeable')}
          {#if isAdmin() && !site.remote_id && site.status === 'paired' && !secondary}
            <div class="dd-actions"><button class="btn small" type="button" id="site-settings-lock-edit" onclick={() => go(`sites/${encodeURIComponent(site.id)}/settings?plugin=lighthouse-connector&tab=access&field=settings_locked&n=${Date.now()}`)}>{tr('common.change')}</button></div>
          {/if}
        </dd>
      {/if}
      {#if data.recovery && !site.remote_id && site.status === 'paired' && !secondary}
        {@const rec = data.recovery}
        <dt>{tr('site_page.recovery_key')}</dt>
        <dd class="recovery-line" id="recovery-line">
          {#if !rec.supported && !rec.present}
            <span class="muted">{tr('site_page.recovery_needs_connector', { min: '0.33.0' })}</span>
          {:else if !rec.present}
            <span class="muted">{tr('site_page.recovery_pending_create')}</span>
          {:else}
            <span>{tr('site_page.recovery_id', { id: rec.id, fmtDate: fmtDate(rec.created_at) })}</span>
            {#if rec.on_site}<span class="badge ok" data-recovery-state="on-site">{tr('site_page.recovery_on_site')}</span>{:else}<span class="badge warn" data-recovery-state="pending">{tr('site_page.recovery_on_its_way')}</span>{/if}
            {#if rec.used_at}<span class="badge error" data-recovery-used title={tr('site_page.recovery_used_hint')}>{tr('site_page.recovery_used', { fmtDate: fmtDate(rec.used_at), user: rec.used_by || '–' })}</span>{/if}
            <button class="btn small" type="button" id="recovery-show" onclick={showRecovery}>{tr('site_page.recovery_show')}</button>
            {#if rec.supported}<button class="btn small" type="button" id="recovery-rotate" disabled={busy} onclick={rotateRecovery}>{tr('site_page.recovery_rotate')}</button>{/if}
          {/if}
        </dd>
      {/if}
      <dt>{tr('common.tech_user')}</dt>
      <dd>{report.tech_user?.exists ? `${report.tech_user.login}${report.tech_user.hidden ? ' ' + tr('site_page.hidden_suffix') : ''}` : '–'}</dd>
    </dl>
  </section>

  <section class="dash-card" id="site-rights">
    <h3>{tr('common.modules')}</h3>
    <div class="row wrap">
      {#each shownCaps(site.caps) as cap (cap)}<span class="badge">{CAP_LABELS[cap] || cap}</span>{:else}–{/each}
      {#if report.caps_locked}<span class="badge warn" title={tr('site_page.only_here_changeable')}>{tr('site_page.locked_on_site')}</span>{/if}
    </div>
    {#if isAdmin() && !site.remote_id && site.status === 'paired'}
      <div class="dash-actions"><button class="btn small" id="caps-edit" type="button" onclick={() => (modulesOpen = true)}>{tr('common.change')}</button></div>
    {/if}
    {#if others.length}
      <h4>{tr('site_page.further_instances')}</h4>
      <div class="instances" id="site-instances">
        {#each others as inst (inst.id)}
          <div class="row">
            <span class="strong">{inst.name}</span><span class="muted">{inst.host}</span>
            <span class="badge {inst.approved ? 'ok' : 'warn'}">{inst.approved ? tr('site_page.connected') : tr('site_page.awaiting_approval')}</span>
            <span class="muted cell-clip" title={shownCaps(inst.capabilities).map((c) => CAP_LABELS[c] || c).join(', ')}>{shownCaps(inst.capabilities).map((c) => CAP_LABELS[c] || c).join(', ')}</span>
            {#if inst.locked}<span class="badge" title={tr('site_page.cannot_change_rights')}>{tr('site_page.fixed')}</span>{/if}
            {#if isAdmin() && report.approval_required}
              {#if !inst.approved}<button class="btn small" type="button" disabled={busy} onclick={() => decideInstance(inst, false)}>{tr('common.release')}</button>{/if}
              <button class="btn small" type="button" disabled={busy} onclick={() => editInstance(inst)}>{tr('common.change')}</button>
              <button class="btn small danger" type="button" disabled={busy} onclick={() => decideInstance(inst, true)}>{tr('common.remove')}</button>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </section>

  {#if site.notes}
    <section class="dash-card" id="site-notes-card">
      <h3>{tr('common.notes')}</h3>
      <p class="pre-line">{site.notes}</p>
    </section>
  {/if}

  </div>

  <section class="dash-card" id="site-recent">
    <div class="dash-card-head">
      <h3>{tr('site_page.card_recent')}</h3>
      <a class="btn small" href={`#/sites/${encodeURIComponent(site.id)}/history`}>{tr('site_page.recent_all')}</a>
    </div>
    {#if recent.length}
      <ul class="recent-list">
        {#each recent as r (r.key)}
          <li>
            {#if r.job}
              <button type="button" class="recent-item" onclick={() => (app.job = r.job)}>
                <span class="badge {JOB_STATUS[r.status]?.kind || ''}">{JOB_STATUS[r.status]?.text || r.status}</span>
                <span class="recent-text">{r.text}</span>
                <span class="muted" title={fmtDate(r.at)}>{fmtAgo(r.at)}</span>
              </button>
            {:else}
              <span class="recent-item">
                <span class="recent-text">{r.text}</span>
                <span class="muted" title={fmtDate(r.at)}>{fmtAgo(r.at)}</span>
              </span>
            {/if}
          </li>
        {/each}
      </ul>
    {:else}
      <p class="muted">{tr('site_page.no_entries_yet')}</p>
    {/if}
  </section>
</div>

{#if instCaps}
  <Dialog title={tr('site_page.rights_of_instance', { name: instCaps.inst.name, name2: site.name })} size="s" onclose={() => (instCaps = null)}>
    <div class="form" id="inst-caps">
      <div class="check-grid">
        <label class="check"><input type="checkbox" checked disabled /> {CAP_LABELS.inventory}</label>
        {#each INSTANCE_CAPS as cap (cap)}
          <label class="check"><input type="checkbox" value={cap} checked={instCaps.caps.includes(cap)} onchange={() => toggleInstCap(cap)} /> {CAP_LABELS[cap]}</label>
        {/each}
      </div>
      <label class="check" title={tr('site_page.rights_fixed_hint')}><input type="checkbox" id="inst-own" bind:checked={instCaps.own} /> {tr('site_page.instance_may_change_rights')}</label>
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (instCaps = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" disabled={busy} onclick={saveInstance}>{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if recoveryKey}
  <Dialog title={tr('site_page.recovery_key')} size="m" onclose={() => (recoveryKey = null)}>
    <div class="form">
      <p>{tr('site_page.recovery_dialog_hint', { id: recoveryKey.recovery?.id || '' })}</p>
      <div class="secret mono" id="recovery-key">{recoveryKey.key}</div>
      <div class="row"><button class="btn" type="button" onclick={() => copyText(recoveryKey.key)}>{tr('common.copy')}</button></div>
    </div>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => (recoveryKey = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if unlock}
  <Dialog title={tr('site_page.release_code')} size="m" onclose={() => (unlock = null)}>
    <div class="form">
      <p>{tr('site_page.release_code_hint', { fmtDate: fmtDate(unlock.expires_at) })}</p>
      <div class="secret mono">{unlock.code}</div>
      <div class="row"><button class="btn" type="button" onclick={() => copyText(unlock.code)}>{tr('common.copy')}</button></div>
    </div>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => (unlock = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if stagingForm}
  <Dialog title={tr('site_page.create_staging')} size="m" onclose={() => (stagingForm = null)}>
    <form class="form" id="staging-form" onsubmit={(e) => { e.preventDefault(); createStaging(); }}>
      <div class="form-row">
        <div class="label">{tr('site_page.copy_location')}</div>
        <div class="check-grid">
          <label class="check"><input type="radio" name="stg-mode" value="subdir" bind:group={stagingForm.mode} /> {tr('site_page.subfolder')}</label>
          <label class="check"><input type="radio" name="stg-mode" value="path" bind:group={stagingForm.mode} /> {tr('site_page.own_directory')}</label>
        </div>
      </div>
      {#if stagingForm.mode === 'subdir'}
        <div class="form-row">
          <label for="stg-name">{tr('site_page.subfolder_name')}</label>
          <input class="field" id="stg-name" required pattern={'[a-z0-9][a-z0-9\\-]{0,30}'} bind:value={stagingForm.name} />
          <span class="hint">{tr('site_page.address_v', { v: staging?.home, name: stagingForm.name })}</span>
        </div>
      {:else}
        <div class="form-row">
          <label for="stg-dir">{tr('site_page.directory_empty')}</label>
          <input class="field" id="stg-dir" required bind:value={stagingForm.dir} />
          {#if staging?.root}<span class="hint">{tr('site_page.site_directory', { root: staging.root })}</span>{/if}
        </div>
        <div class="form-row">
          <label for="stg-url">{tr('site_page.directory_address')}</label>
          <input class="field" id="stg-url" type="url" required placeholder={tr('site_page.ph_staging_url')} bind:value={stagingForm.url} />
        </div>
      {/if}
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (stagingForm = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="staging-form">{tr('common.create')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if publishForm}
  <Dialog title={tr('site_page.staging_publish_title')} size="m" onclose={() => (publishForm = null)}>
    <form class="form" id="publish-form" onsubmit={(e) => { e.preventDefault(); publishStaging(); }}>
      <div class="form-row">
        <div class="label">{tr('site_page.publish_scope')}</div>
        <label class="check"><input type="radio" name="pub-scope" value="files" bind:group={publishForm.scope} /> {tr('site_page.publish_files')}</label>
        <span class="hint">{tr('site_page.publish_files_hint')}</span>
        <label class="check"><input type="radio" name="pub-scope" value="all" bind:group={publishForm.scope} /> {tr('site_page.publish_all')}</label>
        <span class="hint">{tr('site_page.publish_all_hint')}</span>
      </div>
      {#if publishForm.scope === 'all'}<div class="banner" id="publish-warning"><span>{tr('site_page.publish_all_warning')}</span></div>{/if}
      <p class="muted">{tr('site_page.publish_backup')}</p>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (publishForm = null)}>{tr('common.cancel')}</button>
      <button class={publishForm.scope === 'all' ? 'btn danger' : 'btn primary'} type="submit" form="publish-form" id="publish-start">{tr('site_page.publish_start')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if healthOpen && health}
  <SiteHealthDialog {health} name={site.name} onclose={() => (healthOpen = false)} />
{/if}

{#if modulesOpen}
  <BulkModules sites={[site]} onclose={() => { modulesOpen = false; load?.(); }} />
{/if}
