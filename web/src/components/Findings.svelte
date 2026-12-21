<script>
  import { tr, valueIn } from '../lib/i18n.js';
  import { post } from '../lib/api.js';
  import { fail, toast, go, confirmAction, isAdmin } from '../lib/app.svelte.js';
  import { startJob, chooseUpdates, copyText } from '../lib/actions.js';
  import { fmtDate, fmtSize, SEVERITY, DECISIONS, decisionOf, isOpenFinding, webLink } from '../lib/format.js';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';
  import FilterSelect from './FilterSelect.svelte';
  import { findingMenu } from '../lib/menus.js';

  // Everything the security evaluation looked at, as one table with a detail dialog. Used for one
  // site and for all sites. Every entry carries site: { id, name, level, remote_name }.
  // rows: findings (open or decided) · passed: checks without a finding · covered: advisories the installed versions already fix ·
  // gone: findings that are no longer reported, with the reason.
  let { rows = [], passed = [], covered = [], gone = [], showSite = false, empty = tr('findings.no_checks'), onchange = null, extra = null } = $props();

  // Two filters instead of a row of tabs: what is still open (the default) and the severity.
  let onlyOpen = $state(true);
  let level = $state([]);
  let current = $state(null);
  let decision = $state('');
  let note = $state('');
  let busy = $state(false);
  let selected = $state([]);
  let bulk = $state(null); // { decision, note }
  let exception = $state(null); // { file, scope } – a file to leave out of the finding

  const day = (t) => fmtDate(t).split(',')[0];
  // One list: open findings by severity first, then what was decided, then what is fine.
  // An advisory is named by its number first, a CVE as a rule, so it reads differently from a check of the hardening.
  const fromAdvisory = (r) => r.source === 'advisory' || (r.key || '').startsWith('advisory:');
  const named = (ref, title) => (ref ? `${ref} · ${title}` : title);
  const all = $derived([
    ...rows.map((r) => {
      const advisory = fromAdvisory(r);
      return { ...r, advisory, label: advisory ? named(r.ref || r.key.slice(9), r.title) : r.title, state: r.accepted ? 'done' : 'open', id: `${r.site.id}:${r.key}` };
    }),
    ...gone.map((g) => {
      const advisory = fromAdvisory(g);
      return { ...g, advisory, label: advisory ? named(g.ref || g.key.slice(9), g.title) : g.title, state: 'gone', id: `${g.site.id}:gone:${g.id}` };
    }),
    ...covered.map((m) => ({ ...m, advisory: true, label: named(m.ref || m.name, m.title), state: 'covered', id: `${m.site.id}:covered:${m.name}:${m.product}`, detail: tr('common.product_version_fixed_in', { product: m.product, version: m.version, fixed_in: m.fixed_in }) })),
    ...passed.map((p) => ({ ...p, advisory: false, label: p.title, state: 'passed', id: `${p.site.id}:passed:${p.key}`, detail: '' }))
  ]);
  // Advisories come from CERT-Bund, vulnerabilities looked up per plugin from WPVulnerability.
  const adviser = (r) => ((r.key || '').startsWith('advisory:WPV-') ? 'WPVulnerability' : 'CERT-Bund');
  const sourceOf = (r) => (r.advisory ? adviser(r) : tr('findings.hardening'));
  // The day an advisory came out, with its latest revision on hover.
  const noticeOf = (r) => (r.advisory && r.published ? day(r.published) : '');
  const noticeTitle = (r) => (r.updated ? tr('findings.published_updated', { day: day(r.published), day2: day(r.updated) }) : r.published ? tr('findings.published_day', { day: day(r.published) }) : '');
  const openCount = $derived(rows.filter(isOpenFinding).length);
  // Checked, and nothing open: the list says so instead of looking empty.
  const allClear = $derived(onlyOpen && !level.length && openCount === 0 && all.length > 0);
  const levels = [
    { value: 'high', label: tr('common.high') },
    { value: 'medium', label: tr('common.medium') },
    { value: 'low', label: tr('common.low') },
    { value: 'advice', label: tr('common.recommendation') }
  ];
  // Open means: findings to decide and recommendations to look at. Without the tick everything
  // that was checked is listed, also what was settled and what is fine.
  const shown = $derived(all.filter((r) => (!onlyOpen || r.state === 'open') && (!level.length || level.includes(r.severity)) && (!level.length || r.state === 'open' || r.state === 'done' || r.state === 'gone')));

  $effect(() => {
    onlyOpen;
    level;
    selected = [];
  });

  // The first column says where an entry stands: the severity while it is open, the decision or a green result otherwise.
  const status = (r) => {
    if (r.state === 'open') return { text: SEVERITY[r.severity]?.text || r.severity, cls: SEVERITY[r.severity]?.cls || '', rank: SEVERITY[r.severity]?.rank ?? 2 };
    if (r.state === 'done') return { text: DECISIONS[decisionOf(r)]?.text || tr('common.resolved'), cls: 'ok', rank: 4 };
    if (r.state === 'gone') return { text: r.fixed ? tr('findings.fixed') : tr('findings.dropped'), cls: 'ok', rank: 5 };
    if (r.state === 'covered') return { text: tr('common.not_affected'), cls: 'ok', rank: 6 };
    return { text: tr('findings.ok'), cls: 'ok', rank: 7 };
  };
  const since = (r) => {
    if (r.state === 'open') return { text: tr('findings.since_day', { day: day(r.since) }), at: r.since };
    if (r.state === 'done') return { text: `${day(r.accepted_at)} · ${r.accepted_by}${r.decided_in ? ' · ' + tr('texts.quoted', { text: r.decided_in }) : ''}`, at: r.accepted_at };
    if (r.state === 'gone') return { text: `${day(r.ended_at)} · ${r.reason}`, at: r.ended_at };
    return { text: '', at: 0 };
  };
  const columns = $derived([
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => status(r).text, sort: (r) => status(r).rank, filter: tr('findings.all_states') },
    ...(showSite ? [{ key: 'site', label: tr('common.site'), text: (r) => r.site.name, filter: tr('common.all_sites') }] : []),
    { key: 'source', label: tr('common.source'), text: sourceOf, filter: tr('common.all_sources') },
    // The two text columns share what the window leaves, so the table never needs to scroll sideways.
    { key: 'label', label: tr('common.label'), strong: true, clip: showSite ? 'clamp(200px, 20vw, 540px)' : 'clamp(220px, 24vw, 580px)' },
    { key: 'detail', label: tr('findings.details'), clip: showSite ? 'clamp(150px, 14vw, 400px)' : 'clamp(170px, 18vw, 440px)' },
    { key: 'notice', label: tr('findings.advisory_date'), custom: true, text: noticeOf, sort: (r) => (r.advisory ? r.published || 0 : -1) },
    { key: 'since', label: tr('common.state'), text: (r) => since(r).text, sort: (r) => since(r).at }
  ]);

  function open(row) {
    current = row;
    decision = '';
    note = '';
  }

  const isFinding = (r) => r.state === 'open' || r.state === 'done';
  // Sites of a coupled instance are decided there; the access decides whether that is allowed.
  const mayDecide = (r) => isFinding(r) && r.site.level >= 3;
  const canChange = $derived(current && mayDecide(current));
  const choices = (manual, advisory = false) => [
    ...(manual ? [{ value: 'confirmed', label: DECISIONS.confirmed.text, hint: tr('findings.confirmed_hint') }] : []),
    ...(advisory ? [] : [{ value: 'intended', label: DECISIONS.intended.text, hint: tr('findings.intended_hint') }]),
    { value: 'accepted', label: DECISIONS.accepted.text, hint: tr('findings.accepted_hint') },
    { value: 'irrelevant', label: DECISIONS.irrelevant.text, hint: tr('findings.irrelevant_hint') }
  ];

  // What Lighthouse can do about the finding itself: a protective switch on the site or a job.
  const jobLevel = { 'job:update.all': 2 };
  const remedy = $derived(current?.state === 'open' && !current.site.remote_name && current.remedy && current.site.level >= (jobLevel[current.remedy] || 3) ? current.remedy : '');

  // Where a security header comes from, as the badge in the finding.
  const HEADER_SOURCE = {
    upstream: { text: tr('findings.header_upstream'), cls: 'ok' },
    htaccess: { text: '.htaccess', cls: 'ok' },
    php: { text: 'PHP', cls: 'ok' },
    missing: { text: tr('findings.header_missing'), cls: 'warn' }
  };
  // The lines for the hosting provider: Apache and Nginx, each under a comment.
  const providerText = (c) => `# Apache (.htaccess, VirtualHost)\n${c.apache}\n\n# Nginx (server)\n${c.nginx}`;

  async function fix() {
    const f = current;
    if (f.remedy === 'headers') {
      const missing = (f.headers || []).filter((h) => h.source === 'missing').map((h) => h.name).join(', ') || f.detail;
      const ok = await confirmAction({ title: tr('findings.headers_fix_title'), message: tr('findings.headers_question', { headers: missing, name: f.site.name }), action: f.remedy_label });
      if (!ok) return;
    }
    if (f.remedy === 'switch' || f.remedy === 'proxy' || f.remedy === 'headers') {
      const proxy = valueIn('checks.proxy_seen', f.detail, 'address') || tr('findings.reported_address');
      const ok = f.remedy === 'headers' || await confirmAction(
        f.remedy === 'proxy'
          ? { title: f.remedy_label, message: tr('findings.trust_proxy_question', { proxy, name: f.site.name }), action: tr('findings.add_entry') }
          : { title: f.remedy_label, message: tr('findings.switch_question', { name: f.site.name }), action: tr('findings.switch_on') }
      );
      if (!ok) return;
      busy = true;
      try {
        const res = await post(`/api/sites/${encodeURIComponent(f.site.id)}/security/fix`, { key: f.key });
        toast(res.message || tr('common.resolved_done'));
        current = null;
        onchange?.();
      } catch (err) {
        fail(err);
      }
      busy = false;
      return;
    }
    const action = f.remedy.replace('job:', '');
    if (action === 'update.all') {
      // The updates are listed first; installing starts from that list.
      current = null;
      chooseUpdates([f.site.id]);
      return;
    }
    if (action === 'plugins.cleanup') {
      const ok = await confirmAction({ title: f.remedy_label, message: tr('findings.delete_question', { name: f.site.name, detail: f.detail }), action: tr('common.delete'), danger: true });
      if (!ok) return;
    }
    if (action === 'core.update') {
      const ok = await confirmAction({ title: f.remedy_label, message: tr('findings.update_wordpress_question', { name: f.site.name }), action: tr('common.update') });
      if (!ok) return;
    }
    if (await startJob({ action, site_ids: [f.site.id] }, { open: false })) {
      toast(action === 'plugins.cleanup' ? tr('findings.deleting_background') : tr('common.updates_running_background'));
      current = null;
    }
  }

  // Leaves a file out of the finding, on this site or on all sites.
  // A site of a coupled instance keeps its exceptions there, so "all sites" is not on offer for it.
  const scopes = $derived(current ? [{ value: 'site', label: tr('findings.only_name', { name: current.site.name }) }, ...(isAdmin() && !current.site.remote_name ? [{ value: 'all', label: tr('common.all_own_sites') }] : [])] : []);
  // The folders above a file, nearest first: "a/b/" and "a/" for "a/b/c.php".
  const foldersOf = (path) => {
    const parts = path.split('/').slice(0, -1);
    return parts.map((_, i) => parts.slice(0, parts.length - i).join('/') + '/');
  };
  const reaches = $derived(exception ? [{ value: 'file', label: tr('findings.only_this_file') }, ...foldersOf(exception.file.path).map((f) => ({ value: f, label: tr('findings.all_files_in', { f }) }))] : []);
  async function saveException(e) {
    e.preventDefault();
    busy = true;
    try {
      const path = exception.reach === 'file' ? exception.file.path : exception.reach;
      await post('/api/security/exceptions', { site_id: exception.scope === 'all' ? '' : current.site.id, key: current.key, path, note: (exception.note || '').trim() });
      toast(tr('findings.exception_added'));
      exception = null;
      current = null;
      onchange?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function decide(value) {
    busy = true;
    try {
      await post(`/api/sites/${encodeURIComponent(current.site.id)}/security/decide`, { key: current.key, decision: value, note: value ? note : '' });
      toast(value ? DECISIONS[value].done : tr('findings.reopened'));
      current = null;
      onchange?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  // Several findings at once.
  const picked = $derived(shown.filter((r) => selected.includes(r.id)));
  const pickedOpen = $derived(picked.filter((r) => r.state === 'open'));
  const pickedDone = $derived(picked.filter((r) => r.state === 'done'));
  const allManual = $derived(pickedOpen.length > 0 && pickedOpen.every((r) => r.manual));

  async function decideMany(list, value, text = '') {
    busy = true;
    try {
      const res = await post('/api/security/decide', { items: list.map((r) => ({ site_id: r.site.id, key: r.key })), decision: value, note: text });
      if (res.failed.length) toast(tr('findings.not_changed', { join: res.failed.join('; ') }), 'error');
      if (res.changed) toast(res.changed === 1 ? tr('findings.one_finding_changed') : tr('findings.n_findings_changed', { changed: res.changed }));
      bulk = null;
      selected = [];
      onchange?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<DataTable rows={shown} {columns} rowKey={(r) => r.id} menu={(r) => findingMenu(r, showSite)} bind:selected selectable={mayDecide} sortKey="status" count={[tr('findings.count_one'), tr('findings.count_many')]} total={all.length} searchPlaceholder={tr('findings.search_findings')} empty={allClear ? tr('findings.all_clear') : empty} emptyOk={allClear} onrow={open}>
  {#snippet selection()}
    <button class="btn" type="button" disabled={!pickedOpen.length} onclick={() => (bulk = { decision: '', note: '' })}>{tr('findings.decide_v', { v: pickedDone.length && pickedOpen.length ? ` (${pickedOpen.length})` : '' })}</button>
    <button class="btn" type="button" disabled={busy || !pickedDone.length} onclick={() => decideMany(pickedDone, '')}>{tr('findings.reopen_v', { v: pickedOpen.length && pickedDone.length ? ` (${pickedDone.length})` : '' })}</button>
  {/snippet}
  {#snippet tools()}
    <label class="check" title={tr('findings.only_open_hint')}><input type="checkbox" bind:checked={onlyOpen} /> {tr('findings.only_open_n', { openCount })}</label>
    <div class="filter-field findings-level"><FilterSelect items={levels} bind:value={level} all={tr('common.all_severities')} /></div>
    {#if extra}{@render extra()}{/if}
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'notice'}
      {#if noticeOf(row)}<span class="notice-day" title={noticeTitle(row)}>{noticeOf(row)}{#if row.updated}<span class="muted">{'\u00a0· ' + tr('findings.updated_mark')}</span>{/if}</span>{:else}<span class="muted">–</span>{/if}
    {:else}
      <span class="badge {status(row).cls}">{status(row).text}</span>
    {/if}
  {/snippet}
</DataTable>


{#if current && isFinding(current)}
  <Dialog title={current.label} size={current.files?.length ? 'l fit' : 'm'} onclose={() => (current = null)}>
    <div class="form">
      <dl class="facts">
        <dt>{current.severity === 'advice' ? tr('common.kind') : tr('common.severity')}</dt><dd><span class="badge {SEVERITY[current.severity]?.cls || ''}">{SEVERITY[current.severity]?.text}</span></dd>
        <dt>{tr('common.source')}</dt><dd>{current.advisory ? (adviser(current) === 'CERT-Bund' ? tr('findings.source_cert') : tr('findings.source_wpvuln')) : tr('findings.hardening_check')}</dd>
        {#if current.advisory && current.published}
          <dt>{tr('common.published')}</dt><dd>{day(current.published)}{current.updated ? " " + tr('findings.updated_day', { day: day(current.updated) }) : ''}</dd>
        {/if}
        <dt>{tr('common.site')}</dt><dd>{current.site.name}{current.site.remote_name ? ` · ${current.site.remote_name}` : ''}</dd>
        {#if current.files?.length}
          <dt>{tr('findings.files')}</dt>
          <dd>
            <div class="file-list">
              {#each current.files as f (f.path)}
                <div>
                  <span class="file-path">{f.path}</span>
                  {#if f.size || f.modified}<span class="file-meta">{f.size ? fmtSize(f.size) : ''}{f.size && f.modified ? ' · ' : ''}{f.modified ? tr('findings.changed_day', { day: day(f.modified) }) : ''}</span>{/if}
                  {#if f.note}<span class="file-note" class:bad={f.class === 'suspicious'}>{f.note}</span>{/if}
                  {#if canChange}<button class="btn small" type="button" title={tr('findings.stop_reporting_file')} onclick={() => (exception = { file: f, scope: 'site', reach: 'file', note: '' })}>{tr('findings.exception')}</button>{/if}
                </div>
              {/each}
            </div>
            {#if current.excepted}<div class="hint">{tr('findings.stored_as_exception', { v: current.excepted === 1 ? tr('findings.one_more_file_is') : tr('findings.n_more_files_are', { excepted: current.excepted }) })}</div>{/if}
          </dd>
        {:else if current.detail}
          <dt>{tr('findings.details')}</dt><dd>{current.detail}</dd>
        {/if}
        {#if current.method}<dt>{tr('findings.check_method')}</dt><dd>{current.method}</dd>{/if}
        {#if current.headers?.length}{@render headerList(current.headers, current.headers_checked)}{/if}
        {#if current.header_notes?.length}
          <dt>{tr('findings.connector_notes')}</dt>
          <dd id="fd-header-notes">{#each current.header_notes as n (n)}<div>{n}</div>{/each}</dd>
        {/if}
        <dt>{tr('findings.meaning')}</dt><dd>{current.why}</dd>
        {#if current.blocked}
          <dt>{tr('findings.not_fixable')}</dt><dd id="fd-blocked">{current.blocked}</dd>
          <dt>{tr('common.recommendation')}</dt><dd>{tr('findings.headers_provider_hint')}</dd>
        {:else}
          <dt>{tr('common.recommendation')}</dt><dd>{current.fix}</dd>
        {/if}
        <dt>{current.advisory ? tr('findings.detected') : tr('findings.exists_since')}</dt><dd>{fmtDate(current.since)}</dd>
        {#if current.state === 'done'}
          <dt>{tr('findings.decision')}</dt>
          <dd>
            <span class="badge ok">{DECISIONS[decisionOf(current)]?.text}</span>
            <div class="muted">{fmtDate(current.accepted_at)} · {current.accepted_by}{decisionOf(current) === 'confirmed' ? " " + tr('findings.valid_until_day', { day: day(current.accepted_at + 365 * 86400) }) : ''}</div>
            {#if current.note}<div>{current.note}</div>{/if}
            {#if current.decided_in}<div class="muted" id="fd-decided-in">{tr('findings.decided_in_instance', { instance: current.decided_in })}</div>{/if}
          </dd>
        {/if}
      </dl>
      {#if canChange && current.state === 'open'}
        <div class="section">
          <div class="form-grid">
            <div class="form-row">
              <label for="fd-decision">{tr('findings.decision')}</label>
              <Combobox id="fd-decision" items={choices(current.manual, current.advisory)} bind:value={decision} placeholder={tr('findings.leave_open')} />
            </div>
            <div class="form-row">
              <label for="fd-note">{tr('findings.note')}</label>
              <input class="field" id="fd-note" maxlength="300" placeholder={tr('findings.reason_or_proof')} bind:value={note} />
            </div>
          </div>
        </div>
      {/if}
    </div>
    {#snippet footer()}
      {#if showSite}<button class="btn" type="button" onclick={() => { const id = current.site.id; current = null; go(`sites/${id}/security`); }}>{tr('findings.to_site')}</button>{/if}
      {#if webLink(current.url)}<a class="btn" href={webLink(current.url)} target="_blank" rel="noopener noreferrer">{tr('common.open_advisory')}</a>{/if}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (current = null)}>{tr('common.close')}</button>
      {#if canChange}
        {#if current.state === 'done'}
          <button class="btn primary" type="button" disabled={busy} title={current.decided_in ? tr('findings.reopen_here_only', { instance: current.decided_in }) : ''} onclick={() => decide('')}>{tr('findings.reopen')}</button>
        {:else}
          <button class="btn" class:primary={!remedy} type="button" disabled={busy || !decision} onclick={() => decide(decision)}>{tr('findings.save_decision')}</button>
        {/if}
      {/if}
      {#if current.provider_config && !remedy && current.state === 'open'}<button class="btn" type="button" id="fd-provider-copy" onclick={() => copyText(providerText(current.provider_config))}>{tr('findings.copy_provider_config')}</button>{/if}
      {#if remedy}<button class="btn primary" type="button" disabled={busy} onclick={fix}>{current.remedy_label}</button>{/if}
    {/snippet}
  </Dialog>
{:else if current}
  <Dialog title={current.label} size="m" onclose={() => (current = null)}>
    <dl class="facts">
      <dt>{tr('common.result')}</dt><dd><span class="badge ok">{status(current).text}</span></dd>
      <dt>{tr('common.site')}</dt><dd>{current.site.name}{current.site.remote_name ? ` · ${current.site.remote_name}` : ''}</dd>
      {#if current.state === 'gone'}
        <dt>{current.severity === 'advice' ? tr('common.kind') : tr('common.severity')}</dt><dd><span class="badge {SEVERITY[current.severity]?.cls || ''}">{SEVERITY[current.severity]?.text}</span></dd>
        <dt>{tr('common.source')}</dt><dd>{current.advisory ? (adviser(current) === 'CERT-Bund' ? tr('findings.source_cert') : tr('findings.source_wpvuln')) : tr('findings.hardening_check')}</dd>
        {#if current.detail}<dt>{tr('findings.details')}</dt><dd>{current.detail}</dd>{/if}
        <dt>{current.advisory ? tr('findings.detected') : tr('findings.exists_since')}</dt><dd>{fmtDate(current.since)}</dd>
        <dt>{tr('findings.gone_since')}</dt><dd id="fd-gone-at">{fmtDate(current.ended_at)}</dd>
        <dt>{tr('common.reason')}</dt><dd id="fd-gone-reason">{current.reason}</dd>
        {#if current.decision}<dt>{tr('findings.decision')}</dt><dd><span class="badge ok">{DECISIONS[current.decision]?.text || current.decision}</span></dd>{/if}
      {:else if current.state === 'covered'}
        <dt>{tr('common.advisory')}</dt><dd>{current.name}</dd>
        <dt>{tr('common.severity')}</dt><dd><span class="badge {SEVERITY[current.severity]?.cls || ''}">{SEVERITY[current.severity]?.text}</span></dd>
        <dt>{tr('common.published')}</dt><dd>{day(current.published)}{current.updated ? " " + tr('findings.updated_day', { day: day(current.updated) }) : ''}</dd>
        <dt>{tr('findings.product')}</dt><dd>{current.product}</dd>
        <dt>{tr('common.installed')}</dt><dd>{current.version}</dd>
        <dt>{tr('common.fixed_in')}</dt><dd>{current.fixed_in}</dd>
      {:else if current.why}
        <dt>{tr('findings.checked_risk')}</dt><dd>{current.why}</dd>
      {/if}
      {#if current.state === 'passed' && current.headers?.length}{@render headerList(current.headers, current.headers_checked)}{/if}
    </dl>
    {#snippet footer()}
      {#if showSite}<button class="btn" type="button" onclick={() => { const id = current.site.id; current = null; go(`sites/${id}/security`); }}>{tr('findings.to_site')}</button>{/if}
      {#if webLink(current.url)}<a class="btn" href={webLink(current.url)} target="_blank" rel="noopener noreferrer">{tr('common.open_advisory')}</a>{/if}
      <span class="spacer"></span>
      <button class="btn primary" type="button" onclick={() => (current = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}

{#snippet headerList(list, checked)}
  {#if checked}<dt>{tr('findings.headers_checked')}</dt><dd id="fd-headers-checked"><code>{checked}</code></dd>{/if}
  <dt>{tr('findings.header_origin')}</dt>
  <dd>
    <div class="file-list" id="fd-headers">
      {#each list as h (h.name)}
        <div data-header={h.name}><span class="file-path">{h.name}</span><span class="badge {HEADER_SOURCE[h.source]?.cls || ''}" data-source={h.source}>{HEADER_SOURCE[h.source]?.text || h.source}</span>{#if h.value}<span class="header-value" title={h.value}>{h.value}</span>{/if}</div>
      {/each}
    </div>
  </dd>
{/snippet}

{#if exception && current}
  <Dialog title={tr('findings.add_exception')} size="s" onclose={() => (exception = null)}>
    <form class="form" id="exception-form" onsubmit={saveException}>
      <div class="form-row">
        <span class="label">{tr('common.file')}</span>
        <span class="mono" style="overflow-wrap: anywhere">{exception.file.path}</span>
      </div>
      {#if reaches.length > 1}
        <div class="form-row">
          <label for="ex-reach">{tr('findings.scope')}</label>
          <Combobox id="ex-reach" items={reaches} bind:value={exception.reach} />
        </div>
      {/if}
      <div class="form-row">
        <label for="ex-scope">{tr('common.applies_to')}</label>
        <Combobox id="ex-scope" items={scopes} bind:value={exception.scope} />
      </div>
      <div class="form-row">
        <label for="ex-note">{tr('common.reason')}</label>
        <input class="field" id="ex-note" maxlength="300" placeholder={tr('findings.scope_example')} bind:value={exception.note} />
      </div>
      <p class="hint">{tr('findings.exception_effect', { v: exception.reach !== 'file' ? tr('findings.files_in_folder') : tr('findings.the_file'), v2: exception.reach !== 'file' ? tr('findings.are') : tr('findings.is'), title: current.title, v3: current.site.remote_name ? " " + tr('findings.exception_at_remote', { remote_name: current.site.remote_name }) : '' })}</p>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (exception = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="exception-form" disabled={busy}>{tr('findings.add_exception')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if bulk}
  <Dialog title={pickedOpen.length === 1 ? tr('findings.decide_one') : tr('findings.decide_n', { pickedOpen: pickedOpen.length })} size="m" onclose={() => (bulk = null)}>
    <div class="form">
      <div class="form-grid">
        <div class="form-row">
          <label for="fb-decision">{tr('findings.decision')}</label>
          <Combobox id="fb-decision" items={choices(allManual, pickedOpen.some((r) => r.advisory))} bind:value={bulk.decision} placeholder={tr('common.choose')} />
        </div>
        <div class="form-row">
          <label for="fb-note">{tr('findings.note')}</label>
          <input class="field" id="fb-note" maxlength="300" placeholder={tr('findings.reason_or_proof')} bind:value={bulk.note} />
        </div>
      </div>
      {#if !allManual && pickedOpen.some((r) => r.manual)}<p class="hint">{tr('findings.choice_only_manual', { text: DECISIONS.confirmed.text })}</p>{/if}
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (bulk = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="button" disabled={busy || !bulk.decision} onclick={() => decideMany(pickedOpen, bulk.decision, bulk.note)}>{tr('common.apply')}</button>
    {/snippet}
  </Dialog>
{/if}
