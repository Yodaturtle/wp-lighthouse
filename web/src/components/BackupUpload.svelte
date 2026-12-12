<script>
  // Uploading a backup from elsewhere, piece by piece: the one-file backup or both archives. Into
  // the backups of a site, or without one: then it goes to the site it is of when that site is
  // here. An encrypted backup asks for its password; one that is here already is not kept twice.
  import { tr } from '../lib/i18n.js';
  import { api, post, del } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { fmtSize } from '../lib/format.js';
  import Dialog from './Dialog.svelte';

  let { site = null, onclose, ondone = null } = $props();

  let single = $state(true);
  let bundle = $state(null);
  let dbFile = $state(null);
  let filesFile = $state(null);
  let state = $state('');
  let busy = $state(false);
  let pending = $state(0); // an upload waiting for its password
  let password = $state('');
  let cancel = false;

  const ready = $derived(pending ? !!password : single ? !!bundle : !!dbFile && !!filesFile);

  async function sendArchive(id, name, file, piece, label) {
    let offset = 0;
    while (offset < file.size) {
      if (cancel) throw new Error(tr('site_backups.upload_failed', { error: tr('common.cancel') }));
      const res = await api('PUT', '/api/backups/' + id + '/upload/' + name + '?offset=' + offset, file.slice(offset, offset + piece));
      offset = res.size;
      state = tr('site_backups.upload_progress', { name: label, done: fmtSize(offset), all: fmtSize(file.size) });
    }
  }

  async function finish(id) {
    state = tr('site_backups.upload_checking');
    try {
      const res = await post('/api/backups/' + id + '/upload/finish', { password });
      pending = 0;
      if (res.duplicate) toast(tr('backup_upload.duplicate', { site: res.site_name }));
      else if (!site && res.site_id) toast(tr('backup_upload.assigned', { site: res.site_name }));
      else toast(tr('site_backups.upload_done'));
      ondone?.(res);
      onclose();
    } catch (err) {
      if (err.code === 'PASSWORD_REQUIRED' || err.code === 'WRONG_PASSWORD') {
        if (pending && err.code === 'WRONG_PASSWORD') fail(err);
        pending = id;
        state = '';
        return;
      }
      throw err;
    }
  }

  async function upload() {
    if (!ready || busy) return;
    busy = true;
    cancel = false;
    let id = pending || null;
    try {
      if (!pending) {
        const started = await post(site ? '/api/sites/' + site.id + '/backups/upload' : '/api/backups/upload', {});
        id = started.id;
        if (single) {
          await sendArchive(id, 'all', bundle, started.piece, tr('site_backups.upload_bundle'));
        } else {
          await sendArchive(id, 'database', dbFile, started.piece, tr('site_backups.upload_database'));
          await sendArchive(id, 'files', filesFile, started.piece, tr('site_backups.upload_files'));
        }
      }
      await finish(id);
    } catch (err) {
      if (id) del('/api/backups/' + id).catch(() => {});
      pending = 0;
      state = '';
      fail(err);
    } finally {
      busy = false;
    }
  }

  function close() {
    if (busy) {
      cancel = true;
      return;
    }
    if (pending) del('/api/backups/' + pending).catch(() => {});
    onclose();
  }
</script>

<Dialog title={tr('site_backups.upload_title')} size="m" onclose={close} guard={false}>
  <div class="form" id="sb-upload-form">
    {#if pending}
      <div class="form-row">
        <label for="sb-upload-password">{tr('backup_upload.password')}</label>
        <input class="field" id="sb-upload-password" type="password" autocomplete="off" bind:value={password} onkeydown={(e) => e.key === 'Enter' && upload()} />
      </div>
    {:else}
      <div class="seg" id="sb-upload-kind">
        <button type="button" class:active={single} data-kind="one" disabled={busy} onclick={() => (single = true)}>{tr('site_backups.upload_one')}</button>
        <button type="button" class:active={!single} data-kind="two" disabled={busy} onclick={() => (single = false)}>{tr('site_backups.upload_two')}</button>
      </div>
      {#if single}
        <label for="sb-upload-bundle">{tr('site_backups.upload_bundle')}</label>
        <input type="file" id="sb-upload-bundle" accept=".zip,application/zip" disabled={busy} onchange={(e) => (bundle = e.currentTarget.files?.[0] || null)} />
      {:else}
        <label for="sb-upload-db">{tr('site_backups.upload_database')}</label>
        <input type="file" id="sb-upload-db" accept=".zip,application/zip" disabled={busy} onchange={(e) => (dbFile = e.currentTarget.files?.[0] || null)} />
        <label for="sb-upload-files">{tr('site_backups.upload_files')}</label>
        <input type="file" id="sb-upload-files" accept=".zip,application/zip" disabled={busy} onchange={(e) => (filesFile = e.currentTarget.files?.[0] || null)} />
      {/if}
    {/if}
    {#if state}<p class="muted" id="sb-upload-state">{state}</p>{/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={close}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="sb-upload-go" disabled={!ready || busy} onclick={upload}>{pending ? tr('backup_upload.unlock') : tr('site_backups.upload_start')}</button>
  {/snippet}
</Dialog>
