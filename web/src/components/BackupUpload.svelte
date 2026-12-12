<script>
  // Uploading a backup from elsewhere, piece by piece: the one-file backup or both archives, told
  // apart by their content. Into the backups of a site, or without one: then it goes to the site it
  // is of when that site is here. An encrypted backup asks for its password; one that is here
  // already is not kept twice.
  import { tr } from '../lib/i18n.js';
  import { api, post, del } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { fmtSize } from '../lib/format.js';
  import { backupPart } from '../lib/ziplist.js';
  import Dialog from './Dialog.svelte';
  import DropTarget from './DropTarget.svelte';

  let { site = null, onclose, ondone = null } = $props();

  let chosen = $state([]); // [{ file, part }]
  let reading = $state(false);
  let state = $state('');
  let busy = $state(false);
  let pending = $state(0); // an upload waiting for its password
  let password = $state('');
  let input = $state();
  let cancel = false;

  const PARTS = { all: tr('backup_upload.part_all'), database: tr('backup_upload.part_database'), files: tr('backup_upload.part_files'), '': tr('backup_upload.part_none') };
  // A backup is one complete file, or one database archive with one files archive.
  const plan = $derived.by(() => {
    const kinds = chosen.map((c) => c.part).sort().join(',');
    if (kinds === 'all') return [{ name: 'all', file: chosen[0].file }];
    if (kinds === 'database,files') return ['database', 'files'].map((name) => ({ name, file: chosen.find((c) => c.part === name).file }));
    return null;
  });
  const invalid = $derived(!reading && chosen.length > 0 && !plan);
  const ready = $derived(pending ? !!password : !!plan && !reading);

  async function pick(files) {
    const list = [...files].slice(0, 2);
    if (!list.length) return;
    reading = true;
    try {
      chosen = await Promise.all(list.map(async (file) => ({ file, part: await backupPart(file) })));
    } finally {
      reading = false;
    }
  }

  async function sendArchive(id, name, file, piece) {
    let offset = 0;
    while (offset < file.size) {
      if (cancel) throw new Error(tr('site_backups.upload_failed', { error: tr('common.cancel') }));
      const res = await api('PUT', '/api/backups/' + id + '/upload/' + name + '?offset=' + offset, file.slice(offset, offset + piece));
      offset = res.size;
      state = tr('site_backups.upload_progress', { name: PARTS[name], done: fmtSize(offset), all: fmtSize(file.size) });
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
        for (const p of plan) await sendArchive(id, p.name, p.file, started.piece);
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
      <DropTarget label={tr('backup_upload.drop')} enabled={!busy} ondrop={pick}>
        <div class="file-drop" id="sb-upload-drop">
          <span>{tr('backup_upload.drop')}</span>
          <button class="btn" type="button" id="sb-upload-choose" disabled={busy} onclick={() => input.click()}>{tr('backup_upload.choose')}</button>
          <span class="muted">{tr('backup_upload.hint')}</span>
          <input type="file" id="sb-upload-input" multiple hidden accept=".zip,application/zip" bind:this={input} onchange={(e) => { pick(e.currentTarget.files || []); e.currentTarget.value = ''; }} />
        </div>
      </DropTarget>
      {#if chosen.length}
        <ul class="file-parts" id="sb-upload-files">
          {#each chosen as c (c.file.name + c.file.size)}
            <li data-part={c.part}><span class="cell-clip strong" title={c.file.name}>{c.file.name}</span><span class="muted">{fmtSize(c.file.size)}</span><span class="badge {c.part ? 'ok' : 'error'}">{reading ? tr('backup_upload.reading') : PARTS[c.part]}</span></li>
          {/each}
        </ul>
      {/if}
      {#if invalid}<p class="error-text" id="sb-upload-invalid">{tr('backup_upload.invalid')}</p>{/if}
    {/if}
    {#if state}<p class="muted" id="sb-upload-state">{state}</p>{/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={close}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="sb-upload-go" disabled={!ready || busy} onclick={upload}>{pending ? tr('backup_upload.unlock') : tr('site_backups.upload_start')}</button>
  {/snippet}
</Dialog>
