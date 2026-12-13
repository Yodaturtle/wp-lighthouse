<script>
  import { tr, locale } from '../lib/i18n.js';
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from '../components/DataTable.svelte';
  import FilterSelect from '../components/FilterSelect.svelte';

  const pageSize = 100;
  let entries = $state([]);
  let total = $state(0);
  let query = $state('');
  let offset = $state(0);
  let actor = $state([]);
  let area = $state([]);
  let days = $state('');
  let actors = $state([]);
  let areas = $state([]);
  let debounce;

  // The part of an action before the dot names its area.
  const AREAS = { storage: tr('storages.title'), account: tr('audit.area_account'), auto: tr('audit.area_auto'), coupling: tr('audit.area_coupling'), export: tr('audit.area_export'), group: tr('audit.area_groups'), job: tr('audit.area_jobs'), keys: tr('common.key'), login: tr('audit.area_login'), logout: tr('audit.area_logout'), mail: 'E-Mail', mapping: tr('audit.area_mapping'), repo: tr('common.repository'), security: tr('common.security'), settings: tr('common.settings'), site: tr('common.sites'), stepup: tr('audit.area_stepup'), user: tr('audit.area_user') };
  const actorItems = $derived(actors.map((a) => ({ value: a, label: a })));
  const areaItems = $derived(areas.map((a) => ({ value: a, label: AREAS[a] || a, hint: AREAS[a] ? a : '' })).sort((a, b) => a.label.localeCompare(b.label, locale)));
  const dayItems = [
    { value: '1', label: tr('audit.last_24_hours') },
    { value: '7', label: tr('audit.last_7_days') },
    { value: '30', label: tr('audit.last_30_days') },
    { value: '90', label: tr('audit.last_90_days') }
  ];
  const params = $derived([`q=${encodeURIComponent(query.trim())}`, ...actor.map((a) => 'actor=' + encodeURIComponent(a)), ...area.map((a) => 'area=' + encodeURIComponent(a)), `days=${days}`].join('&'));

  async function load(facets = false) {
    try {
      const res = await get(`/api/audit?limit=${pageSize}&offset=${offset}&${params}${facets ? '&facets=1' : ''}`);
      entries = res.entries;
      total = res.total;
      if (facets) {
        actors = res.actors || [];
        areas = res.areas || [];
      }
    } catch (err) {
      fail(err);
    }
  }
  onMount(() => load(true));
  const refilter = () => {
    offset = 0;
    load();
  };

  function onsearch() {
    clearTimeout(debounce);
    debounce = setTimeout(() => {
      offset = 0;
      load();
    }, 250);
  }

  function page(step) {
    offset = Math.max(0, offset + step * pageSize);
    load();
  }

  const columns = [
    { key: 'ts', label: tr('common.time'), text: (r) => fmtDate(r.ts, true), sort: (r) => r.ts },
    { key: 'actor', label: tr('common.users') },
    { key: 'action', label: tr('common.action') },
    { key: 'target', label: tr('audit.target') },
    { key: 'detail', label: tr('audit.details'), wide: true },
    { key: 'ip', label: tr('common.address') }
  ];
</script>

<ActivityTabs current="audit">
  {#snippet actions()}<a class="btn" href={'/api/export/audit.csv?' + params} download>{tr('common.export')}</a>{/snippet}
</ActivityTabs>

<div class="card">
  <DataTable rows={entries} {columns} search={false} sortKey="ts" sortDir={-1} empty={tr('common.no_entries')}>
    {#snippet tools()}
      <input class="field search" type="search" placeholder={tr('common.search_log')} aria-label={tr('common.search_log')} bind:value={query} oninput={onsearch} />
      <div class="filter-field" id="audit-actor"><FilterSelect items={actorItems} bind:value={actor} all={tr('common.all_users')} onchange={refilter} /></div>
      <div class="filter-field" id="audit-area"><FilterSelect items={areaItems} bind:value={area} all={tr('audit.all_areas')} onchange={refilter} /></div>
      <div class="filter-field" id="audit-days"><FilterSelect items={dayItems} multiple={false} bind:value={days} all={tr('audit.whole_period')} onchange={refilter} /></div>
      <span class="spacer"></span>
      <span class="muted">{tr('audit.range_of_total', { v: total === 0 ? 0 : offset + 1, min: Math.min(offset + pageSize, total), total })}</span>
      <button class="btn small" type="button" disabled={offset === 0} onclick={() => page(-1)}>{tr('common.back')}</button>
      <button class="btn small" type="button" disabled={offset + pageSize >= total} onclick={() => page(1)}>{tr('common.next')}</button>
    {/snippet}
  </DataTable>
</div>
