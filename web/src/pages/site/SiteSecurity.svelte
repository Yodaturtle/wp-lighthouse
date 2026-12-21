<script>
  // The security checks of a site, their exceptions and the check from outside.
  import { tr } from '../../lib/i18n.js';
  import { untrack } from 'svelte';
  import { post, patch, put } from '../../lib/api.js';
  import { fail, toast, confirmAction, isAdmin } from '../../lib/app.svelte.js';
  import { fmtAgo, PROBE_MODES, olderThan } from '../../lib/format.js';
  import Dialog from '../../components/Dialog.svelte';
  import Findings from '../../components/Findings.svelte';
  import SiteExceptions from '../../components/SiteExceptions.svelte';
  import Combobox from '../../components/Combobox.svelte';
  import SiteProtection from './SiteProtection.svelte';

  let { data, load, site, withSite, findings, initialPart = 'checks' } = $props();

  // The checks, and with the right to change settings the protection of the site.
  const protectable = $derived(site.level >= 3 && site.caps.includes('settings'));
  let part = $state(untrack(() => (initialPart === 'protection' ? 'protection' : 'checks')));

  // Exceptions and the settings of the checks of this site, each in a dialog of its own.
  let exceptionsOpen = $state(false);
  let probe = $state(null); // { mode, security, vulnerabilities } while the dialog is open
  const probeLabel = (mode) => PROBE_MODES.find((m) => m.value === (mode || ''))?.label || mode;
  // Whether the check and the matching run for the site, and the level that switched them off.
  const state = $derived(data?.security_state || { security: true, vulnerabilities: true, own: { security: true, vulnerabilities: true } });
  const offBy = { instance: tr('site_security.off_by_instance'), group: tr('site_security.off_by_group'), site: tr('site_security.off_by_site') };
  // The switches of the site are for system administrators; the check from outside for who manages the site.
  const canSwitch = $derived(!site.remote_id && isAdmin());
  const canProbe = $derived(!site.remote_id && site.level >= 3);
  function openChecks() {
    probe = { mode: site.probe_mode || '', security: state.own.security, vulnerabilities: state.own.vulnerabilities };
  }
  async function saveProbe(e) {
    e.preventDefault();
    try {
      if (canSwitch && (probe.security !== state.own.security || probe.vulnerabilities !== state.own.vulnerabilities)) {
        await put(`/api/sites/${encodeURIComponent(site.id)}/security-switches`, { security: probe.security, vulnerabilities: probe.vulnerabilities });
      }
      if (canProbe) await patch(`/api/sites/${encodeURIComponent(site.id)}`, { probe_mode: probe.mode });
      toast(tr('common.saved'));
      probe = null;
      load();
    } catch (err) {
      fail(err);
    }
  }
  // Evaluates the site as if it were new: decisions and exceptions of this instance are gone, a full scan follows.
  async function resetAssessment() {
    if (!(await confirmAction({ title: tr('site_page.reset_assessment'), message: tr('site_page.reset_assessment_question', { name: site.name }), action: tr('site_page.reset'), danger: true }))) return;
    try {
      const res = await post(`/api/sites/${encodeURIComponent(site.id)}/security/reset`, {});
      toast(res.message || tr('common.saved'));
      load();
    } catch (err) {
      fail(err);
    }
  }
  // The choice of another instance applies while this one has none of its own.
  const probePlaceholder = $derived(data?.security?.probe_from ? tr('site_page.probe_from_instance', { instance: data.security.probe_from, mode: probeLabel(data.security.probe_mode) }) : tr('common.as_in_settings'));
  const probeItems = $derived(PROBE_MODES.map((m) => (m.value === '' ? { ...m, label: probePlaceholder } : m)));
</script>

{#if protectable}
  <div class="tabs sub-tabs" role="tablist">
    <button class="tab" class:active={part === 'checks'} role="tab" aria-selected={part === 'checks'} type="button" id="sec-part-checks" onclick={() => (part = 'checks')}>{tr('site_security.checks')}</button>
    <button class="tab" class:active={part === 'protection'} role="tab" aria-selected={part === 'protection'} type="button" id="sec-part-protection" onclick={() => (part = 'protection')}>{tr('site_security.protection')}</button>
  </div>
{/if}
{#if protectable && part === 'protection'}
  <SiteProtection {site} rest={data?.report?.rest || null} onchanged={load} />
{:else}
{#if !state.security}
  <div class="banner" id="site-security-off">
    <span>{tr('site_security.check_off')} · {offBy[state.security_off] || ''}</span>
    {#if canSwitch && state.security_off === 'site'}<button class="btn small" type="button" onclick={openChecks}>{tr('site_page.check_settings')}</button>{/if}
  </div>
{:else}
{#if !state.vulnerabilities}
  <div class="banner" id="site-vulns-off"><span>{tr('site_security.vulns_off')} · {offBy[state.vulnerabilities_off] || ''}</span></div>
{/if}
<Findings rows={findings} passed={withSite(data.security?.passed_list)} covered={withSite(data.security?.covered)} gone={withSite(data.security?.gone)} empty={data.security?.evaluated_at ? tr('common.no_check_in_selection') : tr('common.not_evaluated_yet')} onchange={load} />
<div class="list-foot">
  <span class="muted">
    {tr('site_page.checked_outside_and_files', { v: data.security?.probe_at ? fmtAgo(data.security.probe_at) : tr('common.never'), v2: data.security?.scan_at ? fmtAgo(data.security.scan_at) : (!site.remote_id && olderThan(site.connector_version, '0.8.0') ? tr('site_page.from_connector_08') : tr('common.never')) })}
  </span>
  <span class="foot-actions">
    <button class="btn small" type="button" id="site-exceptions-open" onclick={() => (exceptionsOpen = true)}>{tr('common.exceptions')}</button>
    {#if canProbe || canSwitch}
      <button class="btn small" type="button" id="site-probe-open" title={tr('site_page.probe_label', { probeLabel: probeLabel(site.probe_mode) })} onclick={openChecks}>{tr('site_page.check_settings')}</button>
    {/if}
    {#if site.level >= 3}
      <button class="btn small quiet" type="button" id="site-security-reset" onclick={resetAssessment}>{tr('site_page.reset_assessment')}</button>
    {/if}
  </span>
</div>
{/if}
{/if}

{#if exceptionsOpen && site}
  <Dialog title={tr('site_page.exceptions_of_site', { name: site.name })} size="l fit" onclose={() => (exceptionsOpen = false)}>
    <SiteExceptions {site} onchange={load} />
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => (exceptionsOpen = false)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if probe && site}
  <Dialog title={tr('site_page.check_settings_of_site', { name: site.name })} size="s" onclose={() => (probe = null)}>
    <form class="form" id="probe-form" onsubmit={saveProbe}>
      {#if canSwitch}
        <label class="check"><input type="checkbox" id="sp-security" bind:checked={probe.security} /> {tr('site_security.check_on')}</label>
        <label class="check"><input type="checkbox" id="sp-vulns" disabled={!probe.security} bind:checked={probe.vulnerabilities} /> {tr('site_security.vulns_on')}</label>
      {/if}
      {#if canProbe}
        <div class="form-row">
          <label for="sp-probe">{tr('site_page.external_check')}</label>
          <Combobox id="sp-probe" items={probeItems} bind:value={probe.mode} placeholder={probePlaceholder} />
        </div>
      {/if}
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (probe = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="probe-form">{tr('common.save')}</button>
    {/snippet}
  </Dialog>
{/if}
