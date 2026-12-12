<script>
  // What the restore plugin is for, before it is downloaded.
  import { tr } from '../lib/i18n.js';
  import Dialog from './Dialog.svelte';

  let { onclose } = $props();
</script>

<Dialog title={tr('restore_info.title')} size="m" {onclose} guard={false}>
  <div class="form" id="restore-info">
    <p class="strong">{tr('restore_info.lead')}</p>
    <dl class="facts">
      <dt>{tr('restore_info.when_label')}</dt>
      <dd>{tr('restore_info.when')}</dd>
      <dt>{tr('restore_info.how_label')}</dt>
      <dd>{tr('restore_info.how')}</dd>
      <dt>{tr('restore_info.sources_label')}</dt>
      <dd>{tr('restore_info.sources')}</dd>
      <dt>{tr('restore_info.note_label')}</dt>
      <dd>{tr('restore_info.note')}</dd>
    </dl>
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.close')}</button>
    <a class="btn primary" href="/api/restore-plugin" download id="restore-info-download" onclick={() => setTimeout(onclose, 0)}>{tr('restore_info.download')}</a>
  {/snippet}
</Dialog>
