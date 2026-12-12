<script>
  // Chooses the bundle that goes to the given sites.
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';

  let { sites = [], onconfirm, onclose } = $props();

  let bundles = $state([]);
  let chosen = $state('');
  let activate = $state(false);
  let busy = $state(false);

  onMount(async () => {
    try {
      bundles = await get('/api/bundles');
    } catch (err) {
      fail(err);
    }
  });
  const bundle = $derived(bundles.find((b) => String(b.id) === String(chosen)));

  async function confirm(e) {
    e.preventDefault();
    busy = true;
    await onconfirm(bundle, activate);
    busy = false;
  }
</script>

<Dialog title={sites.length === 1 ? tr('bundles.install_on_site', { name: sites[0].name }) : tr('bundles.install_on_sites', { count: sites.length })} size="m" {onclose}>
  <form class="form" id="bundle-choose" onsubmit={confirm}>
    <div class="form-row">
      <label for="bc-bundle">{tr('bundles.bundle')}</label>
      <Combobox id="bc-bundle" items={bundles.map((b) => ({ value: String(b.id), label: b.name, hint: tr('bundles.n_plugins', { count: b.items.length }) }))} bind:value={chosen} placeholder={bundles.length ? tr('bundles.choose') : tr('bundles.none')} />
    </div>
    {#if bundle}
      <dl class="facts" id="bc-items">
        <dt>{tr('bundles.contains')}</dt>
        <dd>{bundle.items.map((i) => (i.name || i.slug) + (i.version ? ' ' + i.version : '')).join(', ')}</dd>
      </dl>
    {/if}
    <label class="check"><input type="checkbox" bind:checked={activate} /> {tr('common.activate_after_install')}</label>
  </form>
  {#snippet footer()}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn primary" type="submit" form="bundle-choose" id="bc-install" disabled={!bundle || busy}>{tr('common.install')}</button>
  {/snippet}
</Dialog>
