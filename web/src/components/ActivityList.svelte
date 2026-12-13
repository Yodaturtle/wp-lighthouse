<script>
  import { tr, locale } from '../lib/i18n.js';
  // The activity log: who did what on a site, or on all sites the account manages. Search and
  // filters work on the server, the list comes a page at a time.
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from './DataTable.svelte';
  import FilterSelect from './FilterSelect.svelte';
  import ActivityDialog from './ActivityDialog.svelte';

  // site: the site whose log is shown; without it the log of all sites.
  let { site = null } = $props();

  const pageSize = 100;
  const CATS = ['login', 'content', 'media', 'comments', 'users', 'settings', 'extensions', 'core', 'files', 'tools'];
  let items = $state(null);
  let total = $state(0);
  let state = $state(null);
  let actors = $state([]);
  let sites = $state([]);
  let query = $state('');
  let cat = $state([]);
  let actor = $state([]);
  let chosenSites = $state([]);
  let days = $state('');
  let offset = $state(0);
  let busy = $state(false);
  let entry = $state(null);
  let debounce;

  const catItems = CATS.map((c) => ({ value: c, label: tr('activity.cat_' + c) }));
  const actorItems = $derived(actors.map((a) => ({ value: a, label: a })));
  const siteItems = $derived(sites.map((s) => ({ value: s.id, label: s.name })).sort((a, b) => a.label.localeCompare(b.label, locale)));
  const dayItems = [
    { value: '1', label: tr('audit.last_24_hours') },
    { value: '7', label: tr('audit.last_7_days') },
    { value: '30', label: tr('audit.last_30_days') },
    { value: '90', label: tr('audit.last_90_days') }
  ];
  const filters = $derived(
    [
      `q=${encodeURIComponent(query.trim())}`,
      ...cat.map((c) => 'cat=' + encodeURIComponent(c)),
      ...actor.map((a) => 'actor=' + encodeURIComponent(a)),
      ...(site ? ['site=' + encodeURIComponent(site.id)] : chosenSites.map((s) => 'site=' + encodeURIComponent(s))),
      `days=${days}`
    ].join('&')
  );
  const base = $derived(site ? `/api/sites/${encodeURIComponent(site.id)}/activity` : '/api/activity');
  // The export covers own sites; the log of a site of another instance stays there.
  const exportable = $derived(!site || !site.remote_id);

  async function load() {
    try {
      const res = await get(`${base}?limit=${pageSize}&offset=${offset}&${filters}`, { quiet: true });
      items = res.items || [];
      total = res.total || 0;
      actors = res.actors || [];
      if (res.sites) sites = res.sites;
      state = res.state || null;
    } catch (err) {
      items = items || [];
      fail(err);
    }
  }
  onMount(() => {
    load();
    const again = () => {
      if (offset === 0) load();
    };
    window.addEventListener('lh-activity', again);
    return () => window.removeEventListener('lh-activity', again);
  });

  const refilter = () => {
    offset = 0;
    load();
  };
  function onsearch() {
    clearTimeout(debounce);
    debounce = setTimeout(refilter, 250);
  }
  function page(step) {
    offset = Math.max(0, offset + step * pageSize);
    load();
  }

  async function fetchNow() {
    busy = true;
    try {
      const res = await post(`/api/sites/${encodeURIComponent(site.id)}/activity/fetch`, {});
      toast(res.new === 1 ? tr('activity.fetched_one') : tr('activity.fetched_n', { count: res.new || 0 }));
      offset = 0;
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  const viaText = (v) => (v ? tr('activity.via_' + v) : '');
  const columns = $derived([
    { key: 'ts', label: tr('common.time'), text: (r) => fmtDate(r.ts, true), sort: (r) => r.id },
    ...(site ? [] : [{ key: 'site_name', label: tr('common.site') }]),
    { key: 'cat', label: tr('activity.col_cat'), text: (r) => tr('activity.cat_' + r.cat) },
    { key: 'text', label: tr('activity.col_action'), strong: true },
    { key: 'object', label: tr('activity.col_object'), wide: true, text: (r) => r.object_text || r.object },
    { key: 'actor', label: tr('activity.col_actor') },
    { key: 'via', label: tr('activity.col_via'), text: (r) => viaText(r.via) }
  ]);
</script>

{#if state && (!state.connector || !state.granted)}
  <p class="banner" id="activity-off">{!state.connector ? tr('activity.needs_connector', { min: state.min }) : tr('activity.not_granted')}</p>
{:else if state?.error}
  <p class="banner" id="activity-error">{tr('activity.fetch_failed', { error: state.error })}</p>
{/if}

<div id="activity-list">
  <DataTable rows={items || []} {columns} search={false} sortKey="ts" sortDir={-1} loading={items === null} empty={tr('activity.empty')} onrow={(r) => (entry = r)}>
    {#snippet tools()}
      <input class="field search" type="search" id="activity-search" placeholder={tr('activity.search')} aria-label={tr('activity.search')} bind:value={query} oninput={onsearch} />
      {#if !site}<div class="filter-field" id="activity-site"><FilterSelect items={siteItems} bind:value={chosenSites} all={tr('common.all_sites')} onchange={refilter} /></div>{/if}
      <div class="filter-field" id="activity-cat"><FilterSelect items={catItems} bind:value={cat} all={tr('activity.all_cats')} onchange={refilter} /></div>
      <div class="filter-field" id="activity-actor"><FilterSelect items={actorItems} bind:value={actor} all={tr('common.all_users')} onchange={refilter} /></div>
      <div class="filter-field" id="activity-days"><FilterSelect items={dayItems} multiple={false} bind:value={days} all={tr('audit.whole_period')} onchange={refilter} /></div>
      <span class="spacer"></span>
      <span class="muted">{tr('audit.range_of_total', { v: total === 0 ? 0 : offset + 1, min: Math.min(offset + pageSize, total), total })}</span>
      <button class="btn small" type="button" disabled={offset === 0} onclick={() => page(-1)}>{tr('common.back')}</button>
      <button class="btn small" type="button" disabled={offset + pageSize >= total} onclick={() => page(1)}>{tr('common.next')}</button>
      {#if site && state?.connector && state?.granted}<button class="btn small" type="button" id="activity-fetch" disabled={busy} onclick={fetchNow}>{tr('activity.fetch')}</button>{/if}
      {#if site && exportable}<a class="btn small" id="activity-export" href={'/api/activity.csv?' + filters} download>{tr('common.export')}</a>{/if}
    {/snippet}
  </DataTable>
</div>

{#if entry}
  <ActivityDialog {entry} siteId={site ? site.id : entry.site_id} showSite={!site} onclose={() => (entry = null)} />
{/if}
