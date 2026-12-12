<script>
  import { tr } from '../lib/i18n.js';
  import { post } from '../lib/api.js';
  import { isAdmin, toast } from '../lib/app.svelte.js';
  import Dialog from './Dialog.svelte';
  import Combobox from './Combobox.svelte';

  // Takes the update of one plugin or theme out of "all updates" and of automatic runs.
  let { site, kind, row, onclose, ondone = () => {} } = $props();

  let version = $state('one');
  let scope = $state('site');
  let note = $state('');
  let busy = $state(false);

  const versions = $derived([
    { value: 'one', label: tr('ignore_update.only_version', { version: row.update_version }) },
    { value: 'all', label: tr('ignore_update.every_version') }
  ]);
  const scopes = $derived([
    { value: 'site', label: tr('ignore_update.this_site', { site: site.name }) },
    { value: 'all', label: tr('common.all_sites') }
  ]);

  async function submit(e) {
    e.preventDefault();
    busy = true;
    try {
      await post('/api/update-ignores', { site_id: scope === 'all' ? '' : site.id, kind, slug: row.slug, version: version === 'one' ? row.update_version : '', note });
      toast(tr('ignore_update.done'));
      ondone();
      onclose();
    } catch {
      busy = false;
    }
  }
</script>

<Dialog title={tr('ignore_update.title', { name: row.name })} size="s" {onclose}>
  <form class="form" id="ignore-update" onsubmit={submit}>
    <div class="form-row">
      <label for="iu-version">{tr('ignore_update.version')}</label>
      <Combobox id="iu-version" items={versions} bind:value={version} />
    </div>
    {#if isAdmin()}
      <div class="form-row">
        <label for="iu-scope">{tr('ignore_update.scope')}</label>
        <Combobox id="iu-scope" items={scopes} bind:value={scope} />
      </div>
    {/if}
    <div class="form-row">
      <label for="iu-note">{tr('common.notes')}</label>
      <input class="field" id="iu-note" maxlength="300" autocomplete="off" bind:value={note} />
    </div>
  </form>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="submit" form="ignore-update" disabled={busy}>{tr('ignore_update.ignore')}</button>
  {/snippet}
</Dialog>
