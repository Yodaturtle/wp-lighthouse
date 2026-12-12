<script>
  import { tr } from '../lib/i18n.js';
  import Loading from '../components/Loading.svelte';
  import PluginTabs from '../components/PluginTabs.svelte';
  // Search the WordPress.org plugin directory and install plugins on selected sites.
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtCount, fmtNumber } from '../lib/format.js';
  import { startJob } from '../lib/actions.js';
  import Dialog from '../components/Dialog.svelte';
  import SitePicker from '../components/SitePicker.svelte';
  import { wporgCandidates } from '../lib/candidates.js';

  let query = $state('');
  let result = $state(null);
  let page = $state(1);
  let loading = $state(false);
  let detail = $state(null);
  let choosing = $state(false);
  let sites = $state([]);
  let matrix = $state([]);
  let debounce;

  async function search() {
    loading = true;
    try {
      result = await get(`/api/store/search?q=${encodeURIComponent(query)}&page=${page}`);
    } catch (err) {
      fail(err);
    }
    loading = false;
  }
  onMount(async () => {
    search();
    try {
      [sites, matrix] = await Promise.all([get('/api/sites'), get('/api/plugins')]);
    } catch (err) {
      fail(err);
    }
  });

  function oninput() {
    clearTimeout(debounce);
    debounce = setTimeout(() => {
      page = 1;
      search();
    }, 350);
  }

  function turn(step) {
    page += step;
    search();
  }

  async function open(plugin) {
    detail = plugin;
    choosing = false;
    try {
      detail = await get('/api/store/plugins/' + encodeURIComponent(plugin.slug));
    } catch (err) {
      fail(err);
    }
  }

  const candidates = $derived(detail ? wporgCandidates(sites, new Map((matrix.find((m) => m.slug === detail.slug)?.installs || []).map((i) => [i.site_id, i.version]))) : []);

  async function install(targets, activate) {
    const id = await startJob({ action: 'wporg.install', site_ids: targets, slug: detail.slug, activate });
    if (id) {
      detail = null;
      choosing = false;
    }
  }

  const stars = (rating) => fmtNumber(rating / 20, 1);
</script>

<PluginTabs current="store" />

<div class="card">
  <div class="table-tools">
    <input class="field search" type="search" placeholder={tr('common.search_wporg')} aria-label={tr('common.search_wporg')} bind:value={query} {oninput} />
    <span class="spacer"></span>
    {#if result}
      <span class="muted">{tr('store.results_page', { total: result.total, page: result.page, max: Math.max(result.pages, 1) })}</span>
      <button class="btn small" type="button" disabled={page <= 1 || loading} onclick={() => turn(-1)}>{tr('common.back')}</button>
      <button class="btn small" type="button" disabled={page >= result.pages || loading} onclick={() => turn(1)}>{tr('common.next')}</button>
    {/if}
  </div>
  {#if result?.plugins.length}
    <div class="store-grid">
      {#each result.plugins as p (p.slug)}
        <button class="store-item" type="button" onclick={() => open(p)}>
          {#if p.icon}<img src={p.icon} alt="" loading="lazy" width="48" height="48" />{:else}<span class="store-noicon" aria-hidden="true">{p.name.slice(0, 1)}</span>{/if}
          <span class="store-text">
            <span class="strong store-clip" title={p.name}>{p.name}</span>
            <span class="hint store-clip" title={p.author}>{p.author}</span>
            <span class="store-summary">{p.summary}</span>
            <span class="hint">{tr('store.installs_rating', { fmtCount: fmtCount(p.active_installs), stars: stars(p.rating), v: p.tested || '–' })}</span>
          </span>
        </button>
      {/each}
    </div>
  {:else}
    {#if loading}<Loading />{:else}<div class="empty">{tr('common.no_matches')}</div>{/if}
  {/if}
</div>

{#if detail && choosing}
  <SitePicker title={tr('store.install_name', { name: detail.name })} {candidates} verb={tr('common.install_lower')} onconfirm={install} onclose={() => (choosing = false)} />
{:else if detail}
  <Dialog title={detail.name} size="l" onclose={() => (detail = null)}>
    <dl class="facts">
      <dt>{tr('common.version')}</dt>
      <dd>{detail.version}</dd>
      <dt>{tr('common.author')}</dt>
      <dd>{detail.author || '–'}</dd>
      <dt>{tr('common.active_installs')}</dt>
      <dd>{fmtCount(detail.active_installs)}</dd>
      <dt>{tr('store.rating')}</dt>
      <dd>{tr('store.rating_of_5', { stars: stars(detail.rating), num_ratings: detail.num_ratings })}</dd>
      <dt>{tr('store.requirements')}</dt>
      <dd>{tr('store.requires_tested', { v: detail.requires || '–', v2: detail.tested || '–', v3: detail.requires_php || '–' })}</dd>
      <dt>{tr('store.last_updated')}</dt>
      <dd>{detail.last_updated || '–'}</dd>
      <dt>{tr('common.description')}</dt>
      <dd style="white-space: pre-line">{detail.description || detail.summary}</dd>
    </dl>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (detail = null)}>{tr('common.close')}</button>
      <button class="btn primary" type="button" onclick={() => (choosing = true)}>{tr('common.install')}</button>
    {/snippet}
  </Dialog>
{/if}
