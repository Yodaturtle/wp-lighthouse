<script>
  // Downloading an encrypted backup: as it is kept, under the password of its site, or decrypted
  // after entering that password; one archive of it is always decrypted.
  import { tr } from '../lib/i18n.js';
  import { fail } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import { downloadBackup } from '../lib/backups.js';
  import Dialog from './Dialog.svelte';

  let { backup, archive = 'all', onclose } = $props();
  let plain = $state(false);
  let password = $state('');
  let busy = $state(false);
  const asking = $derived(archive !== 'all' || plain);

  async function go() {
    if (busy || (asking && !password)) return;
    busy = true;
    try {
      await downloadBackup(backup, archive, { plain: asking, password: asking ? password : '' });
      onclose();
    } catch (err) {
      fail(err);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title={tr('backup_download.title', { date: fmtDate(backup.created_at) })} size="s" {onclose} guard={false}>
  <form class="form" id="bd-form" onsubmit={(e) => { e.preventDefault(); go(); }}>
    {#if archive === 'all'}
      <div class="seg" id="bd-kind">
        <button type="button" class:active={!plain} data-kind="encrypted" onclick={() => (plain = false)}>{tr('backup_download.encrypted')}</button>
        <button type="button" class:active={plain} data-kind="plain" onclick={() => (plain = true)}>{tr('backup_download.plain')}</button>
      </div>
    {/if}
    {#if asking}
      <div class="form-row">
        <label for="bd-password">{tr('backup_download.password')}</label>
        <input class="field" id="bd-password" type="password" autocomplete="off" bind:value={password} />
      </div>
    {/if}
  </form>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="bd-go" disabled={busy || (asking && !password)} onclick={go}>{tr('site_backups.download')}</button>
  {/snippet}
</Dialog>
