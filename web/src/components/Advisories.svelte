<script>
  import { tr } from '../lib/i18n.js';
  import { go } from '../lib/app.svelte.js';
  import { fmtDate, fmtAgo, SEVERITY, DECISIONS, webLink } from '../lib/format.js';
  import DataTable from './DataTable.svelte';
  import FilterSelect from './FilterSelect.svelte';
  import Dialog from './Dialog.svelte';

  // Security advisories of CERT-Bund and vulnerabilities looked up per plugin, with the sites they
  // hit and the sites that are already patched.
  let { list = [], state: info = null, enabled = true, plugins = false } = $props();

  let filter = $state(['affected']);
  let current = $state(null);

  const openHits = (a) => a.affected.filter((s) => !s.decision).length;
  const filters = $derived([
    { value: 'affected', label: tr('common.affected'), hint: `${list.filter((a) => a.affected.length).length}` },
    { value: 'covered', label: tr('common.not_affected'), hint: `${list.filter((a) => !a.affected.length && a.covered.length).length}` }
  ]);
  const KINDS = { affected: (a) => a.affected.length > 0, covered: (a) => !a.affected.length && a.covered.length > 0 };
  // Fetched, and no site hit: the list of affected advisories says so.
  const fetched = $derived(!!(info?.last_run || info?.plugins?.last_run));
  const allClear = $derived(fetched && filter.length === 1 && filter[0] === 'affected' && !list.some((a) => a.affected.length));
  const shown = $derived(filter.length ? list.filter((a) => filter.some((f) => KINDS[f]?.(a))) : list);

  // The CVE number comes first; an advisory without one goes by its own number.
  const refOf = (r) => (r.cves?.length ? r.cves[0] + (r.cves.length > 1 ? ` +${r.cves.length - 1}` : '') : r.name);
  const columns = [
    { key: 'severity', label: tr('common.severity'), custom: true, text: (r) => SEVERITY[r.severity]?.text || '', sort: (r) => SEVERITY[r.severity]?.rank ?? 9, filter: tr('common.all_severities') },
    { key: 'title', label: tr('common.advisory'), strong: true, wide: true, text: (r) => `${refOf(r)} · ${r.title}` },
    { key: 'name', label: tr('advisories.identifier') },
    { key: 'published', label: tr('common.published'), text: (r) => fmtDate(r.published).split(',')[0] + (r.updated ? " " + tr('advisories.updated_short_v', { v: fmtDate(r.updated).split(',')[0] }) : ''), sort: (r) => r.published },
    { key: 'affected', label: tr('advisories.affected'), custom: true, num: true, text: (r) => String(r.affected.length), sort: (r) => r.affected.length },
    { key: 'covered', label: tr('common.not_affected'), custom: true, num: true, text: (r) => String(r.covered.length), sort: (r) => r.covered.length }
  ];

  function toSite(id) {
    current = null;
    go(`sites/${id}/security`);
  }
</script>

<DataTable rows={shown} {columns} rowKey={(r) => r.name} sortKey="published" sortDir={-1} searchPlaceholder={tr('advisories.search_advisory')} emptyOk={allClear} empty={allClear ? tr('advisories.no_site_affected') : list.length ? tr('advisories.none_in_selection') : !enabled && !plugins ? tr('advisories.fetch_disabled') : info?.last_run || info?.plugins?.last_run ? (enabled ? tr('advisories.none_for_keywords') : tr('advisories.no_site_affected')) : tr('advisories.not_fetched_yet')} onrow={(r) => (current = r)}>
  {#snippet tools()}
    <div class="filter-field" data-filter="affected"><FilterSelect items={filters} bind:value={filter} all={tr('advisories.all_n', { list: list.length })} /></div>
  {/snippet}
  {#snippet cell(row, col)}
    {#if col.key === 'severity'}
      <span class="badge {SEVERITY[row.severity]?.cls || ''}">{SEVERITY[row.severity]?.text}</span>
    {:else if col.key === 'affected'}
      {#if row.affected.length}<span class="badge {openHits(row) ? 'error' : 'ok'}" title={openHits(row) ? tr('advisories.sites_with_affected_version') : tr('advisories.decided_for_all_affected')}>{row.affected.length}</span>{:else}<span class="muted">–</span>{/if}
    {:else if row.covered.length}
      <span class="badge ok" title={tr('advisories.sites_with_fixed_version')}>{row.covered.length}</span>
    {:else}
      <span class="muted">–</span>
    {/if}
  {/snippet}
</DataTable>
{#if info && enabled}
  <div class="list-foot">
    <span class="muted">
      {tr('advisories.source_cert', { v: info.last_run ? tr('common.fetched_ago', { fmtAgo: fmtAgo(info.last_run) }) : tr('common.not_fetched_yet'), v2: info.last_run && !info.backfilled ? " " + tr('common.history_still_loading') : '' })}
    </span>
    {#if info.error}<span class="badge warn" title={info.error}>{tr('common.fetch_failed')}</span>{/if}
  </div>
{/if}
{#if info?.plugins?.enabled}
  <div class="list-foot" id="adv-plugin-source">
    <span class="muted">
      {tr('advisories.source_wpvuln', { checked: info.plugins.checked, plugins: info.plugins.plugins, v: info.plugins.last_run ? tr('common.fetched_ago', { fmtAgo: fmtAgo(info.plugins.last_run) }) : tr('common.not_fetched_yet') })}
    </span>
    {#if info.plugins.error}<span class="badge warn" title={info.plugins.error}>{tr('common.fetch_failed')}</span>{/if}
  </div>
{/if}

{#if current}
  <Dialog title={current.title} size="l" onclose={() => (current = null)}>
    <dl class="facts">
      <dt>{tr('common.severity')}</dt><dd><span class="badge {SEVERITY[current.severity]?.cls || ''}">{SEVERITY[current.severity]?.text}</span></dd>
      <dt>{tr('advisories.identifier')}</dt><dd>{current.name}{current.status === 'UPDATE' ? " " + tr('advisories.updated_suffix') : ''}</dd>
      <dt>{tr('common.published')}</dt><dd>{fmtDate(current.published).split(',')[0]}{current.updated ? " " + tr('advisories.updated_v', { v: fmtDate(current.updated).split(',')[0] }) : ''}</dd>
      {#if current.summary}<dt>{tr('common.description')}</dt><dd>{current.summary}</dd>{/if}
      {#if current.products?.length}
        <dt>{tr('common.fixed_in')}</dt>
        <dd>
          {#each current.products as p (p.vendor + p.name)}
            <div><strong>{p.name}</strong> {p.fixed?.length ? p.fixed.join(', ') : tr('advisories.not_stated')}</div>
          {/each}
        </dd>
      {/if}
      {#if current.cves?.length}<dt>{tr('advisories.cve')}</dt><dd>{current.cves.slice(0, 12).join(', ')}{current.cves.length > 12 ? " " + tr('advisories.and_n_more', { v: current.cves.length - 12 }) : ''}</dd>{/if}
      <dt>{tr('advisories.affected')}</dt>
      <dd>
        {#if current.affected.length}
          <ul class="site-list">
            {#each current.affected as s (s.site_id)}
              <li>
                <button type="button" onclick={() => toSite(s.site_id)}>{s.site}</button>
                <span class="muted">{s.detail.split(' · ')[0]}</span>
                {#if s.decision}<span class="badge ok">{DECISIONS[s.decision]?.text}</span>{/if}
              </li>
            {/each}
          </ul>
        {:else}
          {tr('advisories.no_site')}
        {/if}
      </dd>
      {#if !current.name.startsWith('WPV-') || current.covered.length}
      <dt>{tr('common.not_affected')}</dt>
      <dd>
        {#if current.covered.length}
          <ul class="site-list">
            {#each current.covered as s (s.site_id + s.product)}
              <li><button type="button" onclick={() => toSite(s.site_id)}>{s.site}</button><span class="muted">{tr('common.product_version_fixed_in', { product: s.product, version: s.version, fixed_in: s.fixed_in })}</span></li>
            {/each}
          </ul>
        {:else}
          {tr('advisories.no_site')}
        {/if}
      </dd>
      {/if}
    </dl>
    {#snippet footer()}
      {#if webLink(current.url)}<a class="btn" href={webLink(current.url)} target="_blank" rel="noopener noreferrer">{tr('common.open_advisory')}</a>{/if}
      <span class="spacer"></span>
      <button class="btn primary" type="button" onclick={() => (current = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}
