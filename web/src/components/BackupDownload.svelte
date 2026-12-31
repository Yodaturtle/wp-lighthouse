<script>
  // Downloading a backup: the whole backup, the database or the files. An encrypted backup comes as
  // it is kept or decrypted after entering its password; a single archive of it is always decrypted.
  import { onDestroy } from 'svelte';
  import { tr } from '../lib/i18n.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { fmtDate, fmtSize } from '../lib/format.js';
  import { downloadBackup } from '../lib/backups.js';
  import Dialog from './Dialog.svelte';

  let { backup, onclose } = $props();
  const parts = $derived([
    { key: 'all', label: tr('backup_download.all'), size: backup.db_size + backup.files_size, ok: !!backup.db_size && !!backup.files_size },
    { key: 'database', label: tr('backup_download.database'), size: backup.db_size, ok: !!backup.db_size },
    { key: 'files', label: tr('backup_download.files'), size: backup.files_size, ok: !!backup.files_size }
  ]);
  let part = $state((() => (backup.db_size && backup.files_size ? 'all' : backup.db_size ? 'database' : 'files'))());
  let plain = $state(false);
  let password = $state('');
  let busy = $state(false);
  let progress = $state({ done: 0, total: 0 });
  let closed = false;
  onDestroy(() => (closed = true));
  const asking = $derived(!!backup.encrypted && (part !== 'all' || plain));

  async function go() {
    if (busy || (asking && !password)) return;
    busy = true;
    progress = { done: 0, total: 0 };
    try {
      const started = await downloadBackup(backup, part, { plain: asking, password: asking ? password : '', stopped: () => closed, onprogress: (done, total) => (progress = { done, total }) });
      if (!started) return;
      toast(tr('backup_download.started'));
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
    <div class="form-row">
      <div class="label">{tr('backup_download.what')}</div>
      <div class="choice-list" id="bd-part" role="radiogroup">
        {#each parts as p (p.key)}
          <label class="check"><input type="radio" name="bd-part" value={p.key} data-part={p.key} disabled={!p.ok || busy} bind:group={part} /> <span class="grow">{p.label}</span> <span class="muted">{p.ok ? fmtSize(p.size) : ''}</span></label>
        {/each}
      </div>
    </div>
    {#if backup.encrypted && part === 'all'}
      <div class="form-row">
        <div class="label">{tr('backup_download.format')}</div>
        <div class="choice-list" id="bd-kind" role="radiogroup">
          <label class="check"><input type="radio" name="bd-kind" value={false} data-kind="encrypted" bind:group={plain} /> {tr('backup_download.encrypted')}</label>
          <label class="check"><input type="radio" name="bd-kind" value={true} data-kind="plain" bind:group={plain} /> {tr('backup_download.plain')}</label>
        </div>
      </div>
    {/if}
    {#if asking}
      <div class="form-row">
        <label for="bd-password">{tr('backup_download.password')}</label>
        <input class="field" id="bd-password" type="password" autocomplete="off" bind:value={password} />
      </div>
    {/if}
    {#if busy}
      <div class="form-row" id="bd-progress" role="status">
        <span class="loading-line"><span class="spinner" aria-hidden="true"></span> {progress.total ? tr('backup_download.preparing_n', { done: fmtSize(progress.done), total: fmtSize(progress.total) }) : tr('backup_download.preparing')}</span>
        <div class="live-bar" aria-hidden="true"><span class="bar-running" style="width: {progress.total ? Math.min(100, (100 * progress.done) / progress.total) : 0}%"></span></div>
      </div>
    {/if}
  </form>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="bd-go" disabled={busy || (asking && !password)} onclick={go}>{tr('site_backups.download')}</button>
  {/snippet}
</Dialog>
