<script>
  import { tr } from '../lib/i18n.js';
  // Packages about to be uploaded, and what is to happen with them right after: the choice of
  // the split button, carried out with one click.
  import { fmtSize } from '../lib/format.js';
  import { uploadModes, rememberedMode, rememberMode } from '../lib/upload.js';
  import Dialog from './Dialog.svelte';
  import SplitButton from './SplitButton.svelte';

  let { files = [], onconfirm, onclose } = $props();

  let mode = $state(rememberedMode());
  const zips = $derived([...files].filter((f) => f.name.toLowerCase().endsWith('.zip')));
  const others = $derived([...files].filter((f) => !f.name.toLowerCase().endsWith('.zip')));

  function confirm(chosen) {
    rememberMode(chosen);
    onconfirm?.(zips, chosen);
  }
</script>

<Dialog title={zips.length === 1 ? tr('upload_dialog.title_one') : tr('upload_dialog.title_n', { count: zips.length })} size="m" {onclose} guard={false}>
  <div class="form" id="upload-dialog">
    <table class="data">
      <thead><tr><th>{tr('common.file')}</th><th class="num">{tr('common.size')}</th></tr></thead>
      <tbody>
        {#each zips as f (f.name)}
          <tr><td><span class="cell-clip" title={f.name}>{f.name}</span></td><td class="num">{fmtSize(f.size)}</td></tr>
        {/each}
      </tbody>
    </table>
    {#if others.length}<p class="hint">{tr('upload_dialog.not_zip', { names: others.map((f) => f.name).join(', ') })}</p>{/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <SplitButton id="upload-confirm" items={uploadModes()} bind:value={mode} disabled={!zips.length} onclick={confirm} />
  {/snippet}
</Dialog>
