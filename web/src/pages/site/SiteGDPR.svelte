<script>
  import { untrack } from 'svelte';
  import { tr } from '../../lib/i18n.js';
  // The privacy report of the whole site: what runs on it, the settings of WordPress that matter
  // for a privacy statement and the privacy reports of its plugins, with exports as PDF and Markdown.
  import { get } from '../../lib/api.js';
  import { fail, toast } from '../../lib/app.svelte.js';
  import { fmtAgo, webLink } from '../../lib/format.js';
  import DataTable from '../../components/DataTable.svelte';
  import Dialog from '../../components/Dialog.svelte';
  import Loading from '../../components/Loading.svelte';
  import SitePrivacy from '../../components/SitePrivacy.svelte';

  let { site } = $props();
  // Only another site starts the view over, not a reloaded copy of the same one.
  const siteId = $derived(site.id);
  let data = $state(null);
  let busy = $state(false);
  let detail = $state(null);

  async function load(refresh = false) {
    busy = true;
    try {
      data = await get(`/api/sites/${site.id}/gdpr${refresh ? '?refresh=1' : ''}`);
      if (refresh) toast(tr('gdpr.refreshed'));
    } catch (err) {
      fail(err);
      if (!data) data = { facts: [], settings: [], extensions: [] };
    }
    busy = false;
  }
  $effect(() => {
    siteId;
    untrack(() => {
      load();
    });
  });

  const kindText = (r) => tr('gdpr.kind_' + r.kind);
  const stateText = (r) => (r.kind === 'mu' || r.kind === 'dropin' ? tr('gdpr.state_always') : r.active ? tr('gdpr.state_active') : tr('gdpr.state_inactive'));
  const sourceText = (r) => (r.source === 'wporg' ? tr('gdpr.source_wporg') : r.source === 'repository' || r.source === 'foreign' ? tr('gdpr.source_repository') : tr('gdpr.source_other'));
  const columns = [
    { key: 'name', label: tr('gdpr.col_name'), strong: true },
    { key: 'kind', label: tr('gdpr.col_kind'), text: kindText, filter: tr('gdpr.all_kinds') },
    { key: 'version', label: tr('gdpr.col_version') },
    { key: 'author', label: tr('gdpr.col_author'), text: (r) => r.author || '–' },
    { key: 'active', label: tr('gdpr.col_state'), text: stateText, filter: tr('gdpr.all_states') },
    { key: 'source', label: tr('gdpr.col_source'), text: sourceText, filter: tr('gdpr.all_sources') },
    { key: 'report', label: tr('gdpr.col_report'), custom: true, text: (r) => (r.report ? tr('common.yes') : tr('common.no')), filter: tr('gdpr.all_reports') }
  ];
</script>

{#snippet reportCell(row)}
  {#if row.report}<span class="badge ok">{tr('common.yes')}</span>{:else if row.kind === 'plugin'}<span class="badge warn">{tr('common.no')}</span>{:else}<span class="muted">–</span>{/if}
{/snippet}

{#if data === null}
  <Loading />
{:else}
  <div class="section-head" id="site-gdpr">
    <h2>{tr('gdpr.title')}</h2>
    <span class="page-actions">
      <button class="btn" type="button" id="gdpr-refresh" disabled={busy} onclick={() => load(true)}>{tr('gdpr.refresh')}</button>
      <a class="btn" id="gdpr-md" href={`/api/sites/${site.id}/gdpr.md`} download>{tr('gdpr.export_md')}</a>
      <a class="btn primary" id="gdpr-pdf" href={`/api/sites/${site.id}/gdpr.pdf`} download>{tr('gdpr.export_pdf')}</a>
    </span>
  </div>
  {#if !data.detailed}<div class="banner" id="gdpr-old"><span>{tr('gdpr.needs_connector', { version: '1.4.0' })}</span></div>{/if}
  {#if data.problem}<div class="banner" id="gdpr-problem"><span>{tr('gdpr.problem', { problem: data.problem })}</span></div>{/if}
  <div class="gdpr-facts">
    <div class="card">
      <div class="table-title"><h3>{tr('gdpr.h_site')}</h3></div>
      <dl class="facts" id="gdpr-site">
        {#each data.facts as f, i (i)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}
        {#if data.fetched_at}<dt>{tr('gdpr.reports_read')}</dt><dd>{fmtAgo(data.fetched_at)}</dd>{/if}
      </dl>
    </div>
    <div class="card">
      <div class="table-title"><h3>{tr('gdpr.h_settings')}</h3></div>
      {#if data.settings.length}
        <dl class="facts" id="gdpr-settings">
          {#each data.settings as f, i (i)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}
        </dl>
      {:else}<div class="empty">{tr('gdpr.no_settings')}</div>{/if}
    </div>
  </div>
  <div class="card" id="gdpr-extensions">
    <DataTable rows={data.extensions} {columns} rowKey={(r) => r.kind + ":" + (r.file || r.slug || r.name)} sortKey="name" persist="gdpr-extensions" searchPlaceholder={tr('gdpr.search')} empty={tr('gdpr.none')} onrow={(r) => (detail = r)} cell={reportCell} />
  </div>
{/if}

{#if detail}
  <Dialog title={detail.name} size={detail.report ? 'l' : 'm'} onclose={() => (detail = null)}>
    <dl class="facts" id="gdpr-detail">
      <dt>{tr('gdpr.col_kind')}</dt><dd>{kindText(detail)}</dd>
      {#if detail.version}<dt>{tr('gdpr.col_version')}</dt><dd>{detail.version}</dd>{/if}
      <dt>{tr('gdpr.col_author')}</dt><dd>{detail.author || '–'}</dd>
      <dt>{tr('gdpr.col_state')}</dt><dd>{stateText(detail)}</dd>
      <dt>{tr('gdpr.col_source')}</dt><dd>{sourceText(detail)}</dd>
      {#if detail.about}<dt>{tr('gdpr.about')}</dt><dd>{detail.about}</dd>{/if}
      {#if webLink(detail.uri)}<dt>{tr('gdpr.uri')}</dt><dd><a href={webLink(detail.uri)} target="_blank" rel="noopener noreferrer">{detail.uri}</a></dd>{/if}
      {#if detail.file}<dt>{tr('gdpr.file')}</dt><dd class="mono">{detail.file}</dd>{/if}
    </dl>
    {#if detail.report}<SitePrivacy {site} slug={detail.slug} />{/if}
  </Dialog>
{/if}

<style>
  .gdpr-facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 420px), 1fr)); gap: 14px; margin-bottom: 16px; }
  .gdpr-facts .facts { padding: 8px 18px 16px; }
  #gdpr-detail { margin-bottom: 12px; }
</style>
