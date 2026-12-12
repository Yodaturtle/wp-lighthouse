<script>
  import { tr } from '../lib/i18n.js';
  // Confirms the replacement of a plugin by its successor on one or more sites and starts the job.
  import { startJob } from '../lib/actions.js';
  import Dialog from './Dialog.svelte';

  // rows: the sites ({ site_id, site_name }); ondone: the job was started.
  let { name, slug, successor, rows, onclose, ondone = null } = $props();

  let deleteOld = $state(false);
  const where = $derived(rows.length === 1 ? rows[0].site_name : tr('plugin_page.n_sites', { n: rows.length }));

  async function replace() {
    const jobId = await startJob({ action: 'plugin.replace', site_ids: rows.map((r) => r.site_id), slug, delete_old: deleteOld });
    if (jobId) (ondone || onclose)?.();
  }
</script>

<Dialog title={tr('plugin_page.replace_title', { name })} size="s" {onclose}>
  <div class="form" id="replace-dialog">
    <p>{tr('plugin_page.replace_question', { name, successor, where })}</p>
    <label class="check"><input type="checkbox" id="replace-delete" bind:checked={deleteOld} /> {tr('plugin_page.replace_delete_old')}</label>
    {#if deleteOld}<p class="hint" id="replace-delete-hint">{tr('plugin_page.replace_delete_hint')}</p>{/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn {deleteOld ? 'danger' : 'primary'}" type="button" id="replace-confirm" onclick={replace}>{tr('plugin_page.replace')}</button>
  {/snippet}
</Dialog>
