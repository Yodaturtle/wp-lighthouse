<script>
  import { tr } from '../lib/i18n.js';
  import { REQUESTABLE_CAPS, toggleCap as toggleCapList } from '../lib/caps.js';
  // One mask for adding a site, editing it and issuing a new pairing package.
  import { untrack } from 'svelte';
  import { get, post, patch, put, download } from '../lib/api.js';
  import { fail, toast, isAdmin } from '../lib/app.svelte.js';
  import { CAP_LABELS, CHANNELS, PROBE_MODES, fmtDate, readableUrl } from '../lib/format.js';
  import { copyText, downloadText } from '../lib/actions.js';
  import Dialog from '../components/Dialog.svelte';
  import Combobox from '../components/Combobox.svelte';

  let { site = null, mode = site ? 'edit' : 'create', groups = [], capsLocked = false, onclose, onsaved } = $props();

  // What Lighthouse may do on the site. The embedded backend builds on the backend sign-in.
  const requestable = REQUESTABLE_CAPS;
  const standard = ['updates', 'plugins', 'settings', 'content', 'users', 'login'];
  // A paired site takes changed capabilities from Lighthouse since connector 0.12.
  const paired = untrack(() => mode === 'edit' && site?.status === 'paired' && !site.remote_id);
  const capsRemote = untrack(() => paired && (site.connector_version || '0').localeCompare('0.12.0', undefined, { numeric: true }) >= 0);
  const probeModes = PROBE_MODES;
  // The form starts from the values the dialog was opened with.
  let form = $state(
    untrack(() => ({
      name: site?.name || '',
      url: readableUrl(site?.url) || 'https://',
      group_id: site?.group_id || groups[0]?.id || '',
      channel: site?.channel || 'stable',
      mode: site?.mode || 'push',
      notes: site?.notes || '',
      probe_mode: site?.probe_mode || '',
      probe_keyword: site?.probe_keyword || '',
      route: site?.route || '',
      capabilities: (paired ? site.caps : site ? site.requested_caps : standard).filter((c) => requestable.includes(c)),
      hide_tech_user: site?.hide_tech_user || false
    }))
  );
  let busy = $state(false);
  // Ways to reach the site: directly or through one of the gateways (administrators only).
  let gateways = $state([]);
  const startRoute = untrack(() => form.route);
  const routeItems = $derived([
    { value: '', label: tr('site_form.route_direct') },
    ...gateways.flatMap((g) => [
      { value: 'gw:' + g.id, label: tr('site_form.route_gateway', { name: g.name }) },
      { value: 'auto:' + g.id, label: tr('site_form.route_auto', { name: g.name }) }
    ])
  ]);
  $effect(() => {
    if (mode === 'edit' && site && !site.remote_id && isAdmin()) {
      untrack(() => get('/api/gateways').then((res) => (gateways = res.gateways || []), () => {}));
    }
  });
  let pkg = $state('');
  let expires = $state(0);

  const groupItems = $derived(groups.map((g) => ({ value: g.id, label: g.name })));
  const modes = [
    { value: 'push', label: tr('site_form.mode_push') },
    { value: 'pull', label: tr('site_form.mode_pull') }
  ];
  const title = $derived(pkg ? tr('site_form.pairing_package') : mode === 'create' ? tr('common.add_site') : mode === 'pair' ? tr('common.pair_again') : tr('site_form.edit_site'));

  function toggleCap(cap) {
    form.capabilities = toggleCapList(form.capabilities, cap);
  }
  const startCaps = untrack(() => [...form.capabilities].sort().join(','));
  const startHidden = untrack(() => form.hide_tech_user);
  const capsChanged = $derived([...form.capabilities].sort().join(',') !== startCaps || form.hide_tech_user !== startHidden);
  const capsEditable = $derived(mode !== 'edit' || (capsRemote && !capsLocked));

  // The connector as an archive with the pairing package inside: installed and activated, it
  // pairs the site by itself. Taking it ends the package shown before.
  let createdId = $state('');
  let provision = $state({ days: '7', from: '', busy: false, until: 0 });
  // The settings of the connector of a connected site can go along as presets.
  let presetSources = $state([{ value: '', label: tr('site_form.no_presets') }]);
  $effect(() => {
    if (!pkg || presetSources.length > 1) return;
    get('/api/sites')
      .then((list) => {
        const own = createdId || site?.id;
        presetSources = [
          { value: '', label: tr('site_form.no_presets') },
          ...list.filter((s) => s.status === 'paired' && !s.remote_id && s.id !== own && (s.caps || []).includes('settings')).map((s) => ({ value: s.id, label: s.name }))
        ];
      })
      .catch(() => {});
  });
  const dayItems = [1, 3, 7, 14, 30].map((d) => ({ value: String(d), label: d === 1 ? tr('site_form.one_day') : tr('site_form.n_days', { days: d }) }));
  async function downloadConnector() {
    provision.busy = true;
    try {
      const days = Number(provision.days) || 7;
      await download('POST', `/api/sites/${createdId || site.id}/provision`, { capabilities: form.capabilities, hide_tech_user: form.hide_tech_user, days, presets_from: provision.from });
      provision.until = Math.floor(Date.now() / 1000) + days * 86400;
      onsaved?.();
    } catch (err) {
      fail(err);
    }
    provision.busy = false;
  }

  async function submit(e) {
    e.preventDefault();
    busy = true;
    try {
      if (mode === 'create') {
        const res = await post('/api/sites', form);
        pkg = res.pairing_package;
        expires = res.site.pairing_expires_at;
        createdId = res.site.id;
      } else if (mode === 'pair') {
        const res = await post(`/api/sites/${site.id}/pairing`, { capabilities: form.capabilities, hide_tech_user: form.hide_tech_user });
        pkg = res.pairing_package;
        expires = Math.floor(Date.now() / 1000) + 30 * 60;
      } else {
        const res = await patch(`/api/sites/${site.id}`, { name: form.name, url: form.url, group_id: form.group_id, channel: form.channel, mode: form.mode, notes: form.notes, probe_mode: form.probe_mode, probe_keyword: form.probe_keyword });
        if (form.route !== startRoute) {
          await put(`/api/sites/${site.id}/route`, { route: form.route });
        }
        if (paired && capsEditable && capsChanged) {
          try {
            await put(`/api/sites/${site.id}/capabilities`, { capabilities: form.capabilities, hide_tech_user: form.hide_tech_user });
          } catch (err) {
            // The rest is saved; the dialog stays open with what the site answered.
            onsaved?.();
            throw err;
          }
        }
        toast(res?.message ? tr('site_form.saved_message', { message: res.message }) : tr('common.saved'));
        onsaved?.();
        onclose?.();
        return;
      }
      onsaved?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<Dialog {title} size="m" {onclose}>
  {#if pkg}
    <div class="form">
      {#if provision.until}
        <p id="provision-done">{tr('site_form.connector_taken', { until: fmtDate(provision.until) })}</p>
      {:else}
        <p>{tr('site_form.paste_package_hint', { fmtDate: fmtDate(expires) })}</p>
        <textarea class="field mono" rows="7" readonly aria-label={tr('site_form.pairing_package')} onfocus={(e) => e.target.select()}>{pkg}</textarea>
        <div class="row">
          <button class="btn" type="button" onclick={() => copyText(pkg)}>{tr('common.copy')}</button>
          <button class="btn" type="button" onclick={() => downloadText('lighthouse-kopplungspaket.txt', pkg)}>{tr('common.save_as_file')}</button>
        </div>
      {/if}
      <p class="hint">{tr('site_form.rights_apply_hint')}</p>
      <div class="section" id="provision">
        <h2>{tr('site_form.connector_with_package')}</h2>
        <div class="row">
          <label for="sf-days">{tr('site_form.valid_for')}</label>
          <div style="width: 150px"><Combobox id="sf-days" items={dayItems} bind:value={provision.days} /></div>
          <label for="sf-presets">{tr('site_form.presets_from')}</label>
          <div style="width: 220px"><Combobox id="sf-presets" items={presetSources} bind:value={provision.from} /></div>
          <button class="btn" type="button" id="provision-download" disabled={provision.busy} onclick={downloadConnector}>{tr('site_form.download_connector')}</button>
        </div>
        <p class="hint">{tr('site_form.connector_hint')}</p>
      </div>
    </div>
  {:else}
    <form class="form" id="site-form" onsubmit={submit}>
      {#if mode !== 'pair'}
        <div class="form-grid">
          <div class="form-row">
            <label for="sf-name">{tr('common.name')}</label>
            <input class="field" id="sf-name" required bind:value={form.name} />
          </div>
          <div class="form-row">
            <label for="sf-url">{tr('common.address')}</label>
            <input class="field" id="sf-url" type="url" required disabled={mode === 'edit' && site.status !== 'pending'} bind:value={form.url} />
          </div>
          <div class="form-row">
            <label for="sf-group">{tr('common.site_group')}</label>
            <Combobox id="sf-group" items={groupItems} bind:value={form.group_id} />
          </div>
          <div class="form-row">
            <label for="sf-channel">{tr('common.channel')}</label>
            <Combobox id="sf-channel" items={CHANNELS} bind:value={form.channel} />
          </div>
          <div class="form-row">
            <label for="sf-mode">{tr('common.connection')}</label>
            <Combobox id="sf-mode" items={modes} bind:value={form.mode} />
          </div>
        </div>
        <div class="form-grid">
          <div class="form-row">
            <label for="sf-probe">{tr('common.external_check')}</label>
            <Combobox id="sf-probe" items={probeModes} bind:value={form.probe_mode} placeholder={tr('common.as_in_settings')} />
          </div>
          {#if gateways.length || form.route}
            <div class="form-row">
              <label for="sf-route">{tr('site_form.route')}</label>
              <Combobox id="sf-route" items={routeItems} bind:value={form.route} />
            </div>
          {/if}
        </div>
        {#if form.mode === 'pull'}
          <p class="hint">{tr('site_form.pull_mode_hint')}</p>
        {/if}
        {#if mode === 'edit'}
          <div class="form-row">
            <label for="sf-keyword">{tr('site_form.probe_keyword')}</label>
            <input class="field" id="sf-keyword" maxlength="100" autocomplete="off" placeholder={tr('site_form.ph_probe_keyword')} bind:value={form.probe_keyword} />
          </div>
        {/if}
        <div class="form-row">
          <label for="sf-notes">{tr('common.notes')}</label>
          <textarea class="field" id="sf-notes" rows="2" bind:value={form.notes}></textarea>
        </div>
      {/if}
      {#if mode !== 'edit'}
        <fieldset class="settings-section" id="sf-caps">
          <legend>{tr('common.modules')}</legend>
          <div class="check-grid">
            <label class="check"><input type="checkbox" checked disabled /> {CAP_LABELS.inventory}</label>
            {#each requestable as cap (cap)}
              <label class="check"><input type="checkbox" value={cap} checked={form.capabilities.includes(cap)} disabled={!capsEditable} onchange={() => toggleCap(cap)} /> {CAP_LABELS[cap]}</label>
            {/each}
          </div>
          {#if form.capabilities.includes('login')}
            <label class="check"><input type="checkbox" bind:checked={form.hide_tech_user} disabled={!capsEditable} /> {tr('site_form.hide_tech_user')}</label>
          {/if}
          {#if mode === 'edit' && capsLocked}
            <span class="hint">{tr('common.locked_on_site')}</span>
          {:else if mode === 'edit' && !capsRemote}
            <span class="hint">{tr('common.changeable_from_connector_012')}</span>
          {/if}
        </fieldset>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    {#if pkg}
      <button class="btn primary" type="button" onclick={onclose}>{tr('common.close')}</button>
    {:else}
      <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="site-form" disabled={busy || !form.group_id}>{mode === 'edit' ? tr('common.save') : tr('site_form.create_pairing_package')}</button>
    {/if}
  {/snippet}
</Dialog>
