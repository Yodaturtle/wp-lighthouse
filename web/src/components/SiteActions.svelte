<script>
  // The actions on a site as a whole, in one menu of its head: change it, pair it again, hide it
  // for the own account, take it out of Lighthouse or remove the connector from it.
  import { tr } from '../lib/i18n.js';
  import { post, del } from '../lib/api.js';
  import { go, fail, toast, confirmAction, isAdmin } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import { olderThan } from '../lib/format.js';
  import ActionMenu from './ActionMenu.svelte';
  import Dialog from './Dialog.svelte';

  let { site, report = {}, onedit, onpair } = $props();

  let busy = $state(false);
  let removed = $state(null); // steps reported by the connector
  const secondary = $derived(report?.role === 'secondary');
  const own = $derived(isAdmin() && !site.remote_id);
  // Moving to a new address: own sites in direct mode, by the primary instance, with the right to restore.
  const movable = $derived(!site.remote_id && site.status === 'paired' && site.mode !== 'pull' && !secondary && (site.level ?? 0) >= 3 && !olderThan(site.connector_version, '0.49.0'));
  const canMove = $derived(movable && (site.caps || []).includes('restore'));
  let moving = $state(null); // { url }
  async function move() {
    if (!(await confirmAction({ title: tr('site_move.title'), message: tr('site_move.question', { name: site.name, from: site.url, to: moving.url.trim() }), action: tr('site_move.start'), danger: true }))) return;
    if (await startJob({ action: 'site.move', site_ids: [site.id], new_url: moving.url.trim() }, { open: true })) moving = null;
  }

  async function hide() {
    if (!(await confirmAction({ title: tr('hidden.hide_site'), message: tr('hidden.hide_question', { name: site.name }), action: tr('hidden.hide') }))) return;
    try {
      await post('/api/account/hidden', { kind: 'site', ref: site.id });
      toast(tr('hidden.hidden_toast'));
      go('sites');
    } catch (err) {
      fail(err);
    }
  }
  async function remove() {
    if (!(await confirmAction({ title: tr('site_page.remove_site'), message: tr('site_page.remove_site_question', { name: site.name }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/sites/${site.id}`);
      toast(tr('site_page.site_removed'));
      go('sites');
    } catch (err) {
      fail(err);
    }
  }
  async function uninstall() {
    const ok = await confirmAction(
      secondary
        ? { title: tr('site_page.remove_connection'), message: tr('site_page.remove_connection_completely_question', { name: site.name }), action: tr('common.remove'), danger: true }
        : { title: tr('site_page.remove_connector'), message: tr('site_page.remove_connector_question', { name: site.name, v: report?.shared ? ' ' + tr('site_page.others_lose_site') : '' }), action: tr('common.remove'), danger: true }
    );
    if (!ok) return;
    busy = true;
    try {
      const res = await post(`/api/sites/${site.id}/uninstall`);
      removed = res.steps || [];
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<ActionMenu id="site-actions">
  {#if own}
    <button class="btn" type="button" id="site-edit" onclick={onedit}>{tr('site_page.edit')}</button>
    <button class="btn" type="button" id="site-pair" onclick={onpair}>{tr('common.pair_again')}</button>
  {/if}
  {#if movable}<button class="btn" type="button" id="site-move" disabled={!canMove} title={canMove ? '' : tr('site_move.needs_right')} onclick={() => (moving = { url: '' })}>{tr('site_move.title')}</button>{/if}
  <button class="btn" type="button" id="site-hide" onclick={hide}>{tr('hidden.hide')}</button>
  {#if own}
    <span data-menu-heading>{tr('site_page.menu_remove')}</span>
    <button class="btn danger" type="button" id="site-remove" onclick={remove}>{tr('site_page.remove_from_lighthouse')}</button>
    {#if site.status === 'paired' && 'protected' in report}
      <button class="btn danger" type="button" id="site-uninstall" disabled={busy} onclick={uninstall}>{secondary ? tr('site_page.remove_connection_completely') : tr('site_page.remove_connector_completely')}</button>
    {/if}
  {/if}
</ActionMenu>

{#if moving}
  <Dialog title={tr('site_move.title')} size="m" onclose={() => (moving = null)}>
    <form class="form" id="site-move-form" onsubmit={(e) => { e.preventDefault(); move(); }}>
      <div class="form-row">
        <label for="move-from">{tr('site_move.current')}</label>
        <input class="field" id="move-from" type="text" value={site.url} readonly />
      </div>
      <div class="form-row">
        <label for="move-url">{tr('site_move.new')}</label>
        <input class="field" id="move-url" type="url" placeholder="https://www.example.org" bind:value={moving.url} required />
      </div>
    </form>
    {#snippet footer()}
      <button class="btn" type="button" onclick={() => (moving = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="site-move-form" id="move-go" disabled={!/^https?:\/\/[^\s/]+/.test(moving.url.trim())}>{tr('site_move.start')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if removed}
  <Dialog title={tr('site_page.connector_removed')} size="m" onclose={() => go('sites')}>
    <div class="form">
      <p>{tr('site_page.site_confirmed_removal')}</p>
      <ul>{#each removed as step}<li>{step}</li>{/each}</ul>
    </div>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => go('sites')}>{tr('site_page.to_site_list')}</button>
    {/snippet}
  </Dialog>
{/if}
