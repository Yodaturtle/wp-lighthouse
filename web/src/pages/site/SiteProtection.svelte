<script>
  // The security settings of the connector for the whole site: protective switches, functions for
  // visitors, security headers and the visitor address. They are the tab "Security" of the
  // connector mask, read and saved the same way.
  import { tr } from '../../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get, put, post } from '../../lib/api.js';
  import { toast } from '../../lib/app.svelte.js';
  import Loading from '../../components/Loading.svelte';
  import SettingsPanel from '../../components/SettingsPanel.svelte';

  let { site, rest = null, onchanged = null } = $props();

  // Who uses the REST API, with the plugins and themes first; WordPress itself last.
  const owners = $derived((rest?.owners || []).slice().sort((a, b) => (a.kind === 'core') - (b.kind === 'core') || a.name.localeCompare(b.name)));
  const isOpen = (o) => o.kind === 'core' || !rest?.only_signed_in || (o.namespaces || []).some((ns) => (rest?.open || []).includes(ns));

  const CONNECTOR = 'lighthouse-connector';
  const TAB = 'security';
  let provider = $state(null);
  let error = $state('');

  // Only the security tab of the connector, without its tabs.
  function narrow(p) {
    const fields = (p.fields || []).filter((f) => f.tab === TAB);
    const used = new Set(fields.map((f) => f.section));
    return { ...p, title: tr('site_security.protection'), description: '', tabs: [], sections: (p.sections || []).filter((s) => used.has(s.key)), fields };
  }

  async function load() {
    error = '';
    try {
      const res = await get(`/api/sites/${encodeURIComponent(site.id)}/settings?plugin=${CONNECTOR}`);
      const own = (res.providers || []).find((p) => p.slug === CONNECTOR);
      const shown = own ? narrow(own) : null;
      provider = shown && shown.fields.length ? shown : null;
      if (!provider) error = tr('site_security.protection_unavailable');
    } catch (err) {
      provider = null;
      error = err.message;
    }
  }
  onMount(load);

  const loadOptions = async (p, field, column, query) =>
    (await post(`/api/sites/${encodeURIComponent(site.id)}/settings/${CONNECTOR}/options`, { field: field.key, column: column?.key || '', query })).options || [];

  async function runAction(p, field, dirty) {
    const res = await post(`/api/sites/${encodeURIComponent(site.id)}/settings/${CONNECTOR}/action`, { field: field.key });
    if (!dirty && res?.fields) await load();
    return res;
  }

  async function save(p, values) {
    let queued = null;
    try {
      const res = await put(`/api/sites/${encodeURIComponent(site.id)}/settings/${CONNECTOR}`, { values, base_hash: p.hash });
      if (res?.queued) queued = res;
      toast(queued ? queued.message : tr('site_settings.settings_saved'));
      onchanged?.();
    } finally {
      if (!queued) await load();
    }
  }
</script>

{#if provider}
  <SettingsPanel providers={[provider]} single {save} {loadOptions} {runAction} target={site.name} />
  <fieldset class="settings-section rest-map" id="rest-map">
    <legend>{tr('site_security.rest_map')}</legend>
    {#if owners.length}
      <table class="data">
        <thead><tr><th>{tr('common.name')}</th><th>{tr('site_security.rest_namespaces')}</th><th class="num">{tr('site_security.rest_routes')}</th><th class="num">{tr('site_security.rest_public')}</th><th></th></tr></thead>
        <tbody>
          {#each owners as o (o.owner)}
            <tr data-rest-owner={o.owner}>
              <td>{o.name}</td>
              <td class="muted">{(o.namespaces || []).join(', ')}</td>
              <td class="num">{o.routes}</td>
              <td class="num">{o.public}</td>
              <td>{#if o.public > 0}<span class="badge" class:warn={!isOpen(o)}>{isOpen(o) ? tr('site_security.rest_open') : tr('site_security.rest_blocked')}</span>{/if}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    {:else}
      <p class="muted">{tr('site_security.rest_none')}</p>
    {/if}
  </fieldset>
{:else if error}
  <div class="empty">{error}</div>
{:else}
  <Loading />
{/if}
