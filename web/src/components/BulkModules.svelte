<script>
  // The modules of this instance on several sites at once: per module switch it on, switch it
  // off or leave it as it is on every site. Every site keeps what is left unchanged.
  import { tr } from '../lib/i18n.js';
  import { REQUESTABLE_CAPS, settleCaps } from '../lib/caps.js';
  import { CAP_LABELS, olderThan } from '../lib/format.js';
  import { toast } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import Dialog from './Dialog.svelte';

  let { sites = [], onclose } = $props();

  // Modules are set where the site belongs and from connector 0.12.0 on.
  const targets = $derived(sites.filter((s) => !s.remote_id && s.status === 'paired' && !olderThan(s.connector_version, '0.12.0')));
  const left = $derived(sites.filter((s) => !targets.includes(s)));
  const capsOf = (s) => REQUESTABLE_CAPS.filter((c) => (s.caps || []).includes(c));
  const count = (cap) => targets.filter((s) => capsOf(s).includes(cap)).length;

  // What happens to each module: '' unchanged, 'on' or 'off'.
  let wanted = $state(Object.fromEntries(REQUESTABLE_CAPS.map((c) => [c, ''])));
  const changes = $derived(REQUESTABLE_CAPS.filter((c) => wanted[c]));
  // The sign-in carries the modules that build on it: switching them on switches it on,
  // switching it off switches them off.
  const NEEDS_LOGIN = ['login_tech', 'embed'];
  function choose(cap, value) {
    wanted[cap] = value;
    if (wanted[cap] === 'on' && NEEDS_LOGIN.includes(cap) && wanted.login === 'off') wanted.login = '';
    if (cap === 'login' && wanted.login === 'off') for (const c of NEEDS_LOGIN) if (wanted[c] === 'on') wanted[c] = '';
  }

  function nextCaps(site) {
    let caps = capsOf(site);
    for (const c of changes) {
      if (wanted[c] === 'on' && !caps.includes(c)) caps = [...caps, c];
      if (wanted[c] === 'off') caps = caps.filter((x) => x !== c);
    }
    if (wanted.login === 'off') caps = caps.filter((c) => !NEEDS_LOGIN.includes(c));
    return settleCaps(caps);
  }

  let saving = $state(false);
  async function save() {
    const caps = {};
    for (const site of targets) {
      const next = nextCaps(site);
      const before = settleCaps(capsOf(site));
      if ([...next].sort().join() !== [...before].sort().join()) caps[site.id] = next;
    }
    const ids = Object.keys(caps);
    if (!ids.length) {
      toast(tr('bulk_modules.nothing_changes'));
      return;
    }
    saving = true;
    if (await startJob({ action: 'settings.apply', site_ids: ids, settings: { slug: 'lighthouse-connector', values: {}, hashes: {}, caps } }, { open: false })) {
      toast(tr('bulk_settings.saving_background'));
      onclose?.();
    }
    saving = false;
  }
</script>

<Dialog title={sites.length === 1 ? tr('bulk_modules.title_one', { site: sites[0].name }) : tr('bulk_modules.title', { sites: sites.length })} size="m" {onclose}>
  {#if left.length}
    <div class="notice" id="modules-left">{tr('bulk_modules.left_out', { names: left.map((s) => s.name).join(', ') })}</div>
  {/if}
  {#if !targets.length}
    <div class="empty">{tr('bulk_modules.no_site')}</div>
  {:else}
    <table class="data" id="modules-table">
      <thead>
        <tr><th>{tr('common.modules')}</th><th class="num">{tr('bulk_modules.active_on')}</th><th></th></tr>
      </thead>
      <tbody>
        {#each REQUESTABLE_CAPS as cap (cap)}
          <tr data-module={cap}>
            <td>{CAP_LABELS[cap] || cap}</td>
            <td class="num muted">{count(cap)} / {targets.length}</td>
            <td style="text-align: right">
              <div class="chips segmented" role="group" aria-label={CAP_LABELS[cap] || cap}>
                <button class="chip" class:active={!wanted[cap]} type="button" data-value="" onclick={() => choose(cap, '')}>{tr('bulk_modules.unchanged')}</button>
                <button class="chip" class:active={wanted[cap] === 'on'} type="button" data-value="on" onclick={() => choose(cap, 'on')}>{tr('bulk_modules.switch_on')}</button>
                <button class="chip" class:active={wanted[cap] === 'off'} type="button" data-value="off" onclick={() => choose(cap, 'off')}>{tr('bulk_modules.switch_off')}</button>
              </div>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
    <p class="hint">{tr('common.inventory_always_included')}</p>
  {/if}
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="modules-save" disabled={saving || !changes.length || !targets.length} onclick={save}>{tr('common.apply')}</button>
  {/snippet}
</Dialog>
