<script>
  import { tr } from '../lib/i18n.js';
  import { REQUESTABLE_CAPS, settleCaps } from '../lib/caps.js';
  // Settings of prepared plugins for several sites at once. Every site is read and written on
  // its own; this view only lays the answers on top of each other.
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { isAdmin, toast } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import { CAP_LABELS } from '../lib/format.js';
  import SettingsPanel from './SettingsPanel.svelte';
  import { cleanRows, rowText } from '../lib/settings.js';
  import Dialog from './Dialog.svelte';

  // protection: only the security settings of the connector, also for a single site.
  let { sites = [], onclose, protection = false } = $props();

  let loaded = $state(null); // [{ site, providers, error }]
  let fresh = $state(null); // the chosen sites as they are now, for their rights

  async function load() {
    try {
      const all = await get('/api/sites');
      fresh = sites.map((s) => all.find((x) => x.id === s.id) || s);
    } catch {
      fresh = sites;
    }
    loaded = await Promise.all(
      sites.map(async (site) => {
        try {
          return { site, providers: (await get(`/api/sites/${encodeURIComponent(site.id)}/settings`)).providers || [], error: '' };
        } catch (err) {
          return { site, providers: [], error: err.message };
        }
      })
    );
  }
  onMount(load);

  // In the protection view a site whose connector offers no security settings is left out and named.
  const hasProtection = (x) => (x.providers || []).some((p) => p.slug === CONNECTOR && (p.fields || []).some((f) => f.tab === SECURITY_TAB));
  const lacking = $derived(protection ? (loaded || []).filter((x) => !x.error && !hasProtection(x)) : []);
  const reachable = $derived((loaded || []).filter((x) => !x.error && (!protection || hasProtection(x))));
  const failed = $derived((loaded || []).filter((x) => x.error));

  // The rights of this instance on the sites, as on the page of a single site: the first section
  // of the WP Lighthouse Connector mask.
  const CONNECTOR = 'lighthouse-connector';
  const CAPS = '__caps';
  const SECURITY_TAB = 'security';
  const REQUESTABLE = REQUESTABLE_CAPS;
  const rightsSites = $derived(
    isAdmin() && !protection ? (fresh || sites).filter((s) => !s.remote_id && s.status === 'paired' && (s.connector_version || '0').localeCompare('0.12.0', undefined, { numeric: true }) >= 0) : []
  );
  const capsOf = (s) => REQUESTABLE.filter((c) => (s.caps || []).includes(c));
  // Ticked are the rights every chosen site has. Saving adds what was ticked and removes what was
  // unticked; a right only some sites have stays as it is until it is ticked or unticked.
  const commonCaps = $derived(REQUESTABLE.filter((c) => rightsSites.length && rightsSites.every((s) => capsOf(s).includes(c))));
  function rightsField() {
    const partly = REQUESTABLE.filter((c) => !commonCaps.includes(c) && rightsSites.some((s) => capsOf(s).includes(c)));
    return {
      key: CAPS,
      label: tr('bulk_settings.instance_may_on_sites'),
      type: 'checkboxes',
      section: '__rights',
      options: REQUESTABLE.map((c) => ({ value: c, label: CAP_LABELS[c] })),
      value: commonCaps,
      help: partly.length
        ? tr('bulk_settings.only_some_sites', { join: partly.map((c) => `${CAP_LABELS[c]} (${rightsSites.filter((s) => capsOf(s).includes(c)).map((s) => s.name).join(', ')})`).join('; ') })
        : tr('common.inventory_always_included')
    };
  }

  const listTypes = ['multiselect', 'checkboxes', 'list'];
  const text = (f) => {
    if (f.type === 'secret') return f.has_value ? tr('common.stored') : tr('common.empty');
    if (f.type === 'bool') return f.value ? tr('common.yes') : tr('common.no');
    const label = (x) => [...(f.options || []), ...(f.labels || [])].find((o) => o.value === String(x))?.label ?? String(x);
    if (f.type === 'rows') {
      const rows = cleanRows(f.value);
      const cell = (c, x) => [...(c.options || []), ...(c.labels || [])].find((o) => o.value === String(x))?.label ?? String(x);
      return rows.length ? `${rows.length} ${rows.length === 1 ? tr('common.row') : tr('bulk_settings.rows')}: ${rows.map((r) => rowText(f, r, cell)).join('; ')}` : tr('bulk_settings.no_rows');
    }
    if (listTypes.includes(f.type)) return f.value?.length ? f.value.map(label).join(', ') : '–';
    if (f.type === 'select' || f.type === 'radio') return label(f.value);
    return f.value === '' || f.value === null ? '–' : String(f.value);
  };
  const key = (f) => (f.type === 'secret' ? String(!!f.has_value) : f.type === 'rows' ? JSON.stringify(cleanRows(f.value)) : JSON.stringify(listTypes.includes(f.type) && f.type !== 'list' ? [...(f.value || [])].sort() : f.value));
  // Rows are edited together only with the same columns everywhere.
  const columnsOf = (f) => JSON.stringify((f.columns || []).map((c) => [c.key, c.type, c.options_load || '']));
  const mergeLabels = (lists) => {
    const out = [];
    for (const list of lists) for (const e of list || []) if (!out.some((x) => x.value === e.value)) out.push(e);
    return out;
  };

  // One form per plugin: the fields every site with that plugin has, with the value they share.
  const providers = $derived.by(() => {
    const out = [];
    for (const entry of reachable) {
      for (const p of entry.providers) {
        let m = out.find((x) => x.slug === p.slug);
        if (!m) out.push((m = { ...p, members: [] }));
        m.members.push({ site: entry.site, provider: p });
      }
    }
    const shared = out
      .filter((m) => (protection ? m.slug === CONNECTOR : m.members.length > 1))
      .map((m) => {
        const fields = [];
        for (const f of m.fields) {
          if (protection && f.tab !== SECURITY_TAB) continue;
          // Actions run on one site at a time, in its own settings.
          if (f.type === 'action') continue;
          const copies = m.members.map((x) => x.provider.fields.find((y) => y.key === f.key && y.type === f.type && columnsOf(y) === columnsOf(f) && (y.options_load || '') === (f.options_load || '')));
          if (copies.some((c) => !c)) continue;
          // Only the choices every site offers can be set everywhere; choices loaded on demand are
          // searched on the first site and checked by every site when saving.
          const options = (f.options || []).filter((o) => copies.every((c) => c.options.some((x) => x.value === o.value)));
          const field = { ...f, options, labels: mergeLabels(copies.map((c) => c.labels)) };
          if (f.type === 'rows') {
            field.columns = f.columns.map((col, i) => ({
              ...col,
              options: (col.options || []).filter((o) => copies.every((c) => c.columns[i].options.some((x) => x.value === o.value))),
              labels: mergeLabels(copies.map((c) => c.columns[i].labels))
            }));
          }
          if (new Set(copies.map(key)).size > 1) field.mixed = copies.map((c, i) => ({ site: m.members[i].site.name, text: text(c) }));
          fields.push(field);
        }
        const all = m.members.length === reachable.length;
        const narrow = protection ? { title: tr('site_security.protection'), description: '', tabs: [], sections: (m.sections || []).filter((s) => fields.some((f) => f.section === s.key)) } : {};
        return { ...m, ...narrow, fields, count: all ? tr('bulk_settings.n_sites_members', { members: m.members.length }) : tr('bulk_settings.members_of_reachable', { members: m.members.length, reachable: reachable.length }) };
      })
      .filter((m) => m.fields.length);
    if (rightsSites.length < 2) return shared;
    const section = { key: '__rights', label: tr('common.modules') };
    const own = shared.find((p) => p.slug === CONNECTOR);
    if (own) return shared.map((p) => (p === own ? { ...p, sections: [section, ...(p.sections || [])], fields: [rightsField(), ...p.fields] } : p));
    return [{ slug: CONNECTOR, title: tr('shell.connector'), hash: '', sections: [section], fields: [rightsField()], members: [], count: tr('bulk_settings.n_sites_rights', { rightsSites: rightsSites.length }) }, ...shared];
  });

  // Choices loaded on demand are searched on the first site that has the plugin.
  const loadOptions = async (provider, field, column, query) => {
    const site = provider.members?.[0]?.site;
    if (!site) return [];
    return (await post(`/api/sites/${encodeURIComponent(site.id)}/settings/${encodeURIComponent(provider.slug)}/options`, { field: field.key, column: column?.key || '', query })).options || [];
  };

  // Saving runs as a job: the window stays free, the result stands per site in the job.
  // The values themselves stay in the memory of Lighthouse and never in the stored job.
  async function save(provider, values) {
    values = { ...values };
    const settings = { slug: provider.slug, values: {}, hashes: {}, caps: {} };
    const ids = new Set();
    if (CAPS in values) {
      const wanted = values[CAPS];
      const added = wanted.filter((c) => !commonCaps.includes(c));
      const removed = commonCaps.filter((c) => !wanted.includes(c));
      delete values[CAPS];
      for (const site of rightsSites) {
        settings.caps[site.id] = settleCaps([...new Set([...capsOf(site), ...added])].filter((c) => !removed.includes(c)));
        ids.add(site.id);
      }
    }
    if (Object.keys(values).length) {
      settings.values = values;
      for (const member of provider.members) {
        settings.hashes[member.site.id] = member.provider.hash;
        ids.add(member.site.id);
      }
    }
    if (!ids.size) return false;
    if (await startJob({ action: 'settings.apply', site_ids: [...ids], settings }, { open: false })) {
      toast(tr('bulk_settings.saving_background'));
      return true;
    }
    return false;
  }
  onMount(() => {
    window.addEventListener('lh-job-closed', load);
    return () => window.removeEventListener('lh-job-closed', load);
  });
</script>

<Dialog title={protection ? (sites.length === 1 ? tr('bulk_settings.protection_title_one', { site: sites[0].name }) : tr('bulk_settings.protection_title', { sites: sites.length })) : tr('bulk_settings.title_n_sites', { sites: sites.length })} size="xl" {onclose} flush>
  {#if loaded === null}
    <div class="empty">{tr('bulk_settings.reading_settings')}</div>
  {:else}
    {#if lacking.length}
      <div class="notice" id="bulk-lacking">{tr('bulk_settings.protection_lacking', { join: lacking.map((x) => x.site.name).join(', ') })}</div>
    {/if}
    {#if failed.length}
      <div class="notice" title={failed.map((x) => `${x.site.name}: ${x.error}`).join('\n')}>
        {tr('bulk_settings.not_included', { join: failed.map((x) => x.site.name).join(', '), error: failed[0].error, v: failed.length > 1 && failed.some((x) => x.error !== failed[0].error) ? " " + tr('bulk_settings.and_other_reasons') : '' })}
      </div>
    {/if}
    <SettingsPanel {providers} {save} {loadOptions} single={protection} target={tr('bulk_settings.n_sites_reachable', { reachable: reachable.length })} sites={reachable.map((x) => x.site.name)} empty={protection ? tr('bulk_settings.no_protection') : reachable.length < 2 ? tr('bulk_settings.needs_two_sites') : tr('bulk_settings.no_common_plugin')} />
  {/if}
  {#snippet footer()}
    <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
  {/snippet}
</Dialog>
