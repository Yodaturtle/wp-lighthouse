<script module>
  // Settings read from a site stay for a while per site, as does the plugin opened last.
  const cache = new Map(); // site id -> { at, raw, loaded, last }
  const KEEP_MS = 10 * 60 * 1000;
</script>

<script>
  import { tr } from '../lib/i18n.js';
  // Settings of the prepared plugins of one site. The rights of this instance belong to the
  // WP Lighthouse Connector and are shown at the top of its mask; they are set even when the site
  // does not offer its settings yet, so the right to do that can be granted here.
  import Loading from '../components/Loading.svelte';
  import { onMount, untrack } from 'svelte';
  import { get, put, post } from '../lib/api.js';
  import { isAdmin, toast } from '../lib/app.svelte.js';
  import { CAP_LABELS } from '../lib/format.js';
  import SettingsPanel from '../components/SettingsPanel.svelte';
  import RolesEditor from '../components/RolesEditor.svelte';
  import { REQUESTABLE_CAPS, settleCaps } from '../lib/caps.js';
  import { olderThan } from '../lib/format.js';
  import { isPrivacyTab } from '../lib/settings.js';
  import SitePrivacy from '../components/SitePrivacy.svelte';

  let { site, capsLocked = false, initial = '', initialTab = '', focus = null, plugins = [], onchanged = null } = $props();

  const CONNECTOR = 'lighthouse-connector';
  const CAPS = '__caps';
  // The roles of the site: a tab of WordPress, or a plugin entry of its own when the site does
  // not share its settings. They need the right to manage users and connector 0.31.
  const CORE = 'wordpress-core';
  const ROLES = '__roles';
  const ROLES_CONNECTOR = '0.31.0';
  const rolesAllowed = $derived(site.level >= 3 && site.caps.includes('users') && (!!site.remote_id || !olderThan(site.connector_version, ROLES_CONNECTOR)));
  let rolesDirty = $state(false);
  // Plugins whose privacy report Lighthouse holds in its structure get a tab that shows it.
  const PRIVACY = '__privacy';
  let structured = $state([]);
  const extraTabs = (p) => [
    ...(rolesAllowed && (p.slug === CORE || p.slug === ROLES) ? [{ key: ROLES, label: tr('roles.tab') }] : []),
    ...(structured.includes(p.slug) ? [{ key: PRIVACY, label: tr('privacy.tab') }] : [])
  ];
  function withRoles(list) {
    if (!rolesAllowed || list.some((p) => p.slug === CORE)) return list;
    return [...list, { slug: ROLES, title: tr('roles.tab'), hash: '', tabs: [], sections: [], fields: [] }];
  }
  // What Lighthouse may do on the site; the inventory is always part of it.
  // Signing in as the Lighthouse user needs connector 0.32.
  const REQUESTABLE = $derived(REQUESTABLE_CAPS.filter((c) => c !== 'login_tech' || !olderThan(site.connector_version, '0.32.0') || site.caps.includes('login_tech')));

  // raw: the plugins as the site names them; loaded: the settings read per plugin.
  let raw = $state(null);
  let loaded = $state({});
  let error = $state('');
  // The plugin to open first: the one asked for, or the one opened last on this site.
  const kept = untrack(() => (Date.now() - (cache.get(site.id)?.at || 0) < KEEP_MS ? cache.get(site.id) : null));
  const startWith = untrack(() => initial || kept?.last || '');
  const reading = new Map(); // slug -> the request under way
  // The plugin that is open; it comes first when everything is read anew.
  let openSlug = untrack(() => startWith);
  // Plugins read while this tab is open; one kept from before is read again when it is opened.
  const fresh = new Set();
  // The plugins are still being named, or their settings read.
  let naming = $state(false);
  let filling = $state(false);

  // WordPress itself is there before the site answered: its tabs are the same everywhere.
  const CORE_TABS = ['general', 'writing', 'reading', 'discussion', 'media', 'permalinks', 'privacy'];
  const CORE_LABELS = {
    general: tr('site_settings.t_general'),
    writing: tr('site_settings.t_writing'),
    reading: tr('site_settings.t_reading'),
    discussion: tr('site_settings.t_discussion'),
    media: tr('site_settings.t_media'),
    permalinks: tr('site_settings.t_permalinks'),
    privacy: tr('site_settings.t_privacy')
  };
  const coreEntry = () => ({ slug: CORE, title: 'WordPress', partial: true, tabs: CORE_TABS.map((key) => ({ key, label: CORE_LABELS[key] })) });
  // A plugin asked for before the site named its plugins.
  const askedEntry = (slug) => ({ slug, title: slug === CONNECTOR ? tr('shell.connector') : plugins.find((p) => p.slug === slug)?.name || slug, partial: true });

  // Whether a plugin is really gone is known once the site has named its plugins.
  const shaped = (p) => (loaded[p.slug]?.gone && naming ? null : loaded[p.slug]) || (p.partial ? { ...p, pending: true, tabs: p.slug === CORE ? coreEntry().tabs : [], sections: [], fields: [] } : p);
  // listed: the site named its plugins; otherwise only the rights of this instance can be shown.
  let listed = $state(false);
  // The forms shown; built anew only when something read from the site changed, so what is typed stays.
  let providers = $state(null);
  function compose() {
    const list = raw === null ? null : withRoles(listed ? withRights(raw.map(shaped), naming) : isAdmin() && !site.remote_id ? withRights([]) : []);
    // WordPress stands first.
    providers = list && [...list.filter((p) => p.slug === CORE), ...list.filter((p) => p.slug !== CORE)];
  }

  function remember() {
    cache.set(site.id, { at: Date.now(), raw, loaded, last: cache.get(site.id)?.last || '' });
  }

  // Reads the settings of one plugin when it is opened.
  function readOne(p) {
    if (!reading.has(p.slug)) reading.set(p.slug, fetchOne(p));
    return reading.get(p.slug);
  }
  async function fetchOne(p) {
    touched.add(p.slug);
    try {
      const res = await get(`/api/sites/${encodeURIComponent(site.id)}/settings?plugin=${encodeURIComponent(p.slug)}`);
      const found = (res.providers || []).find((x) => x.slug === p.slug);
      fresh.add(p.slug);
      // Unchanged settings keep the form as it is, with what was typed.
      if (!found || loaded[p.slug]?.hash !== found.hash || !loaded[p.slug]) {
        loaded = { ...loaded, [p.slug]: found || { ...p, pending: false, gone: true, tabs: [], sections: [], fields: [] } };
        compose();
      }
    } catch (err) {
      loaded = { ...loaded, [p.slug]: { ...p, pending: false, failed: err.message, tabs: [], sections: [], fields: [] } };
      compose();
    } finally {
      reading.delete(p.slug);
      fresh.add(p.slug);
    }
    remember();
  }

  // Plugins read or changed on their own while all were read at once: that answer may be older.
  const touched = new Set();

  // Reads the settings of all plugins at once, after WordPress and the names, so that every mask
  // is there when it is opened. A site that only polls is asked for a plugin when it is opened.
  async function fill() {
    if (site.mode === 'pull' || !raw?.some((p) => p.partial && !loaded[p.slug])) return;
    filling = true;
    touched.clear();
    try {
      const all = (await get(`/api/sites/${encodeURIComponent(site.id)}/settings`, { quiet: true })).providers || [];
      const next = { ...loaded };
      for (const p of all) {
        if (next[p.slug] || touched.has(p.slug) || reading.has(p.slug) || !raw.some((r) => r.slug === p.slug)) continue;
        next[p.slug] = p;
        fresh.add(p.slug);
      }
      loaded = next;
      compose();
      remember();
    } catch {
      // Each plugin is then read when it is opened.
    }
    filling = false;
  }

  // After a change the plugin is read again.
  function reread(slug) {
    touched.add(slug);
    const next = { ...loaded };
    delete next[slug];
    fresh.delete(slug);
    loaded = next;
    compose();
    remember();
  }

  function opened(p) {
    openSlug = p.slug;
    const entry = cache.get(site.id);
    if (entry) entry.last = p.slug;
    if (p.pending || (loaded[p.slug] && !fresh.has(p.slug))) readOne(p);
  }

  const capsEditable = $derived(isAdmin() && !site.remote_id && site.status === 'paired' && !capsLocked && (site.connector_version || '0').localeCompare('0.12.0', undefined, { numeric: true }) >= 0);
  const capsHint = $derived(
    capsLocked ? tr('common.locked_on_site') : !capsEditable && isAdmin() ? tr('common.changeable_from_connector_012') : tr('common.inventory_always_included')
  );

  function rightsField() {
    return {
      key: CAPS,
      label: tr('site_settings.instance_may_on_site'),
      type: 'checkboxes',
      section: '__rights',
      options: REQUESTABLE.map((c) => ({ value: c, label: CAP_LABELS[c] })),
      value: site.caps.filter((c) => REQUESTABLE.includes(c)),
      readonly: !capsEditable,
      help: capsHint
    };
  }

  // The connector mask gets the rights as its first section; without it the rights stand alone.
  function withRights(list, waiting = false) {
    // The connector is still to be named with the other plugins.
    if (waiting && !list.some((p) => p.slug === CONNECTOR)) return list;
    const section = { key: '__rights', label: tr('common.modules') };
    const own = list.find((p) => p.slug === CONNECTOR);
    if (own) {
      return list.map((p) => (p.slug === CONNECTOR ? { ...p, sections: [section, ...(p.sections || [])], fields: [rightsField(), ...(p.fields || [])] } : p));
    }
    return [{ slug: CONNECTOR, title: tr('shell.connector'), hash: '', sections: [section], fields: [rightsField()] }, ...list];
  }

  async function load(anew = false) {
    error = '';
    if (!site.caps.includes('settings')) {
      // Without the right there is no report to show either.
      structured = [];
      listed = false;
      raw = [];
      compose();
      return;
    }
    const entry = cache.get(site.id);
    if (!anew && entry && Date.now() - entry.at < KEEP_MS) {
      raw = entry.raw;
      loaded = entry.loaded;
      listed = true;
      compose();
    } else {
      // The mask stands at once: WordPress, and the plugin asked for.
      naming = true;
      raw = [coreEntry(), ...(openSlug && openSlug !== CORE && openSlug !== ROLES ? [askedEntry(openSlug)] : [])];
      loaded = {};
      listed = true;
      compose();
      // What is open comes first, WordPress next, and only then the site is asked for its plugins.
      const first = raw.find((p) => p.slug === openSlug) || raw[0];
      const before = [readOne(first), ...(site.mode === 'pull' ? [readOne(raw[0])] : [])];
      if (site.mode !== 'pull') {
        await before[0];
        if (first.slug !== CORE) await readOne(raw.find((p) => p.slug === CORE) || coreEntry());
      }
    }
    try {
      // The plugins by name; a site that cannot name them without their settings sends all of them.
      const list = (await get(`/api/sites/${encodeURIComponent(site.id)}/settings?index=1`)).providers || [];
      const same = !naming && raw && list.length === raw.length && list.every((p, i) => p.slug === raw[i].slug);
      // A site that sent the full forms sent them fresh.
      const full = list.some((p) => !p.partial) && JSON.stringify(list) !== JSON.stringify(raw);
      naming = false;
      if (!same || anew || full) {
        // What was read while the plugins were being named is kept.
        loaded = Object.fromEntries(Object.entries(loaded).filter(([slug, p]) => list.some((x) => x.slug === slug) && !p.failed && !p.gone));
        raw = list;
        compose();
      }
      remember();
      // The reports are an addition; without them the settings still show.
      get(`/api/sites/${encodeURIComponent(site.id)}/privacy/reports`)
        .then((list) => (structured = list.filter((r) => r.structure === 'privacy-report/1').map((r) => r.slug)))
        .catch(() => {});
      fill();
    } catch (err) {
      naming = false;
      error = err.message;
      // WordPress was read and stays usable although the plugins could not be named.
      const kept = raw?.filter((p) => loaded[p.slug] && !loaded[p.slug].failed && !loaded[p.slug].gone) || [];
      if (!kept.length) {
        structured = [];
        listed = false;
      }
      raw = kept;
      compose();
    }
  }
  onMount(() => load());

  // Choices loaded on demand come straight from the site and stay in this form only.
  const loadOptions = async (provider, field, column, query) =>
    (await post(`/api/sites/${encodeURIComponent(site.id)}/settings/${encodeURIComponent(provider.slug)}/options`, { field: field.key, column: column?.key || '', query })).options || [];

  // An action field runs on the site; without typed changes the form shows the state afterwards.
  async function runAction(provider, field, dirty, file) {
    const res = await post(`/api/sites/${encodeURIComponent(site.id)}/settings/${encodeURIComponent(provider.slug)}/action`, { field: field.key, ...(file ? { file } : {}) });
    if (!dirty && res?.fields) {
      if (provider.slug === CONNECTOR) reread(CONNECTOR);
      else if (loaded[provider.slug]) {
        loaded = { ...loaded, [provider.slug]: { ...loaded[provider.slug], ...res, message: undefined, action: undefined, file: undefined } };
        compose();
        remember();
      }
    }
    return res;
  }

  async function save(provider, values) {
    // A site in pull mode takes the change with its next poll; the form keeps what was typed.
    let queued = null;
    const rights = CAPS in values;
    try {
      if (rights) {
        const caps = settleCaps(values[CAPS]);
        await put(`/api/sites/${encodeURIComponent(site.id)}/capabilities`, { capabilities: caps });
        delete values[CAPS];
        // The site view reloads first, so the mask below starts from the new rights.
        await onchanged?.();
      }
      if (Object.keys(values).length) {
        const res = await put(`/api/sites/${encodeURIComponent(site.id)}/settings/${encodeURIComponent(provider.slug)}`, { values, base_hash: provider.hash });
        if (res?.queued) queued = res;
      }
      toast(queued ? queued.message : tr('site_settings.settings_saved'));
    } finally {
      // Also after a refusal: the form shows what the site has now. Changed rights may add or take the settings of all plugins.
      if (rights) await load(true);
      else if (!queued) reread(provider.slug);
    }
  }
</script>

{#if providers === null}
  <Loading />
{:else if error && !providers.length}
  <div class="empty">{error}</div>
{:else}
  {#if error}<div class="banner"><span>{error}</span></div>{/if}
  <SettingsPanel {providers} keepTyped more={naming || filling ? tr('site_settings.loading_plugins') : ''} {save} initial={startWith} {initialTab} {focus} onopen={opened} {loadOptions} {runAction} {extraTabs} extraDirty={rolesDirty} target={site.name} empty={tr('site_settings.no_plugin_settings')}>
    {#snippet extra(p, key)}
      {#if key === PRIVACY}
        <SitePrivacy {site} slug={p.slug} />
      {:else}
        <RolesEditor {site} ondirty={(d) => (rolesDirty = d)} />
      {/if}
    {/snippet}
    {#snippet tabActions(p, key)}
      {#if isPrivacyTab(p, key)}
        <a class="btn" id="privacy-pdf" href={`/api/sites/${site.id}/privacy.pdf?slug=${encodeURIComponent(p.slug)}`} download>{tr('privacy.export_pdf')}</a>
        <a class="btn" id="privacy-pdf-site" href={`/api/sites/${site.id}/privacy.pdf`} download title={tr('privacy.export_site_pdf_hint')}>{tr('privacy.export_site_pdf')}</a>
      {/if}
    {/snippet}
  </SettingsPanel>
{/if}
