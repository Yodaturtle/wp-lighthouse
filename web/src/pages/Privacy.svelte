<script>
  import { tr } from '../lib/i18n.js';
  // The privacy area: the report of this instance and the privacy reports the plugins of all
  // sites show in their settings, as last read. Reports open in a dialog and go into one PDF.
  import { onMount } from 'svelte';
  import { get, download } from '../lib/api.js';
  import { fail, go, toast } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import Dialog from '../components/Dialog.svelte';
  import Loading from '../components/Loading.svelte';
  import PrivacyView from '../components/PrivacyView.svelte';

  let data = $state(null);
  let selected = $state([]);
  let open = $state(null); // { row, report }
  let busy = $state(false);

  async function load() {
    try {
      data = await get('/api/privacy/center');
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => {
    load();
    window.addEventListener('lh-privacy', load);
    window.addEventListener('lh-job-closed', load);
    return () => {
      window.removeEventListener('lh-privacy', load);
      window.removeEventListener('lh-job-closed', load);
    };
  });

  const OWN = 'own';
  // One row per report; a site without a report has one row that says why.
  const rows = $derived.by(() => {
    if (!data) return [];
    const out = [{ id: OWN, own: true, site: null, site_name: tr('privacy.this_instance'), title: data.application, version: data.version, state: 'live' }];
    for (const s of data.sites) {
      const site = { id: s.id, name: s.name, url: s.url, remote_name: s.remote_name };
      const failed = s.fetch.error && s.fetch.tried_at > s.fetch.ok_at;
      for (const r of s.reports) {
        out.push({ id: `${s.id}/${r.slug}`, site, site_name: s.name, group: s.group_name, slug: r.slug, title: r.title, version: r.version, structure: r.structure, fetched_at: r.fetched_at, changed_at: r.changed_at, state: r.structure && r.structure !== 'privacy-report/1' ? 'error' : failed ? 'stale' : 'ok', note: r.problems || (failed ? s.fetch.error : '') });
      }
      if (!s.reports.length) {
        const state = s.blocked ? 'blocked' : failed ? 'error' : s.fetch.ok_at ? 'none' : s.fetch.tried_at ? 'waiting' : 'never';
        out.push({ id: `${s.id}/`, site, site_name: s.name, group: s.group_name, slug: '', title: '', version: '', fetched_at: s.fetch.ok_at, state, note: s.blocked || s.fetch.error || '' });
      }
    }
    return out;
  });

  const STATES = {
    live: tr('privacy.state_live'),
    ok: tr('privacy.state_ok'),
    stale: tr('privacy.state_stale'),
    none: tr('privacy.state_none'),
    blocked: tr('privacy.state_blocked'),
    error: tr('privacy.state_error'),
    waiting: tr('privacy.state_waiting'),
    never: tr('privacy.state_never')
  };
  const BADGE = { live: 'ok', ok: 'ok', stale: 'warn', none: '', blocked: '', error: 'error', waiting: '', never: '' };

  const columns = [
    { key: 'site_name', label: tr('common.site'), strong: true },
    { key: 'title', label: tr('privacy.col_report'), wide: true, text: (r) => r.title || '–' },
    { key: 'version', label: tr('common.version'), text: (r) => r.version || '–' },
    { key: 'structure', label: tr('privacy.structure'), custom: true, text: (r) => (r.own || r.structure === 'privacy-report/1' ? tr('privacy.structured') : r.slug ? tr('privacy.unstructured') : '–') },
    { key: 'group', label: tr('common.group'), text: (r) => r.group || '–', filter: { all: tr('sites.all_groups'), none: tr('common.not_specified') } },
    { key: 'fetched_at', label: tr('privacy.col_fetched'), text: (r) => (r.own ? tr('privacy.live') : r.fetched_at ? fmtDate(r.fetched_at) : '–'), sort: (r) => (r.own ? Infinity : r.fetched_at || 0) },
    { key: 'changed_at', label: tr('privacy.col_changed'), text: (r) => (r.changed_at ? fmtDate(r.changed_at) : '–'), sort: (r) => r.changed_at || 0 },
    { key: 'state', label: tr('common.status'), custom: true, text: (r) => STATES[r.state], filter: { all: tr('privacy.all_states'), values: (r) => r.state, label: (v) => STATES[v] } }
  ];

  const hasReport = (r) => r.own || !!r.slug;
  const picked = $derived(rows.filter((r) => selected.includes(r.id)));
  const pickedReports = $derived(picked.filter(hasReport));
  // Sites that can be read again: allowed and not of this instance itself.
  const readable = (list) => [...new Set(list.filter((r) => r.site && r.state !== 'blocked').map((r) => r.site.id))];
  const pickedSites = $derived(readable(picked));
  const allSites = $derived(readable(rows));
  const allReports = $derived(rows.filter(hasReport));

  async function refresh(siteIds) {
    if (!siteIds.length) return;
    if (await startJob({ action: 'privacyreports.fetch', site_ids: siteIds })) selected = [];
  }

  async function exportPdf(list) {
    if (!list.length) return;
    busy = true;
    try {
      await download('POST', '/api/privacy/center/export.pdf', {
        own: list.some((r) => r.own),
        picks: list.filter((r) => !r.own).map((r) => ({ site_id: r.site.id, slug: r.slug }))
      });
      toast(tr('privacy.pdf_ready'));
    } catch (err) {
      fail(err);
    } finally {
      busy = false;
    }
  }

  async function show(row) {
    if (!hasReport(row)) {
      go('sites/' + row.site.id);
      return;
    }
    try {
      const q = row.own ? '' : `?site=${encodeURIComponent(row.site.id)}&slug=${encodeURIComponent(row.slug)}`;
      open = { row, report: await get('/api/privacy/center/report' + q) };
    } catch (err) {
      fail(err);
    }
  }
</script>

<div class="page-head">
  <h1>{tr('privacy.center_title')}</h1>
  <div class="page-actions">
    <button class="btn primary" type="button" id="privacy-export-all" disabled={busy || !allReports.length} onclick={() => exportPdf(allReports)}>{tr('privacy.export_all_pdf')}</button>
  </div>
</div>

<div class="card" id="privacy-center">
  {#if !data}
    <Loading />
  {:else}
    <DataTable {rows} {columns} persist="privacy" bind:selected sortKey="site_name" onrow={show} count={[tr('privacy.row_one'), tr('privacy.row_other')]} empty={tr('common.no_entries')}>
      {#snippet selection()}
        <span data-menu-heading>{tr('common.selection')}</span>
        <button class="btn" type="button" id="privacy-refresh" disabled={!pickedSites.length} onclick={() => refresh(pickedSites)}>{tr('privacy.refresh')}</button>
        <button class="btn" type="button" id="privacy-export" disabled={busy || !pickedReports.length} onclick={() => exportPdf(pickedReports)}>{tr('privacy.export_pdf')}</button>
        <span data-menu-heading>{tr('privacy.all_reports')}</span>
        <button class="btn" type="button" id="privacy-refresh-all" disabled={!allSites.length} onclick={() => refresh(allSites)}>{tr('privacy.refresh_all')}</button>
      {/snippet}
      {#snippet cell(row, col)}
        {#if col.key === 'state'}
          <span class="badge {BADGE[row.state]}" title={row.note || STATES[row.state]}>{STATES[row.state]}</span>
        {:else if row.own || row.structure === 'privacy-report/1'}
          <span class="badge ok" data-structured>{tr('privacy.structured')}</span>
        {:else if row.slug}
          <span class="badge warn" data-structured="no">{tr('privacy.unstructured')}</span>
        {:else}
          <span class="muted">–</span>
        {/if}
      {/snippet}
    </DataTable>
  {/if}
</div>

{#if open}
  {@const r = open.report}
  <Dialog title={open.row.own ? r.title : `${r.title} – ${open.row.site.name}`} size="l" onclose={() => (open = null)}>
    <div id="privacy-dialog">
      <PrivacyView view={r} extra={open.row.own ? [] : [{ label: tr('common.site'), value: `${open.row.site.name} · ${open.row.site.url}` }, { label: tr('privacy.col_fetched'), value: fmtDate(r.fetched_at) }, { label: tr('privacy.col_changed'), value: fmtDate(r.changed_at) }]} />
    </div>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (open = null)}>{tr('common.close')}</button>
      <button class="btn primary" type="button" id="privacy-dialog-pdf" disabled={busy || (r.structure && r.structure !== 'privacy-report/1')} onclick={() => exportPdf([open.row])}>{tr('privacy.export_pdf')}</button>
    {/snippet}
  </Dialog>
{/if}
