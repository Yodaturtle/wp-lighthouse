<script>
  import { tr } from '../lib/i18n.js';
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { app, fail, toast, confirmAction, go } from '../lib/app.svelte.js';
  import { manage, backend } from '../lib/actions.js';
  import { fmtSiteTime, fmtSize, siteLink, CONTENT_STATUS } from '../lib/format.js';
  import Dialog from '../components/Dialog.svelte';
  import Loading from '../components/Loading.svelte';

  // Media library of a site, read live from the site. Previews come along as small images,
  // so nothing is loaded from the site by the browser.
  let { site } = $props();

  let search = $state('');
  let items = $state([]);
  let total = $state(0);
  let pages = $state(0);
  let page = $state(1);
  let maxUpload = $state(0);
  let loading = $state(true);
  let error = $state('');
  let edit = $state(null);
  let editBusy = $state(false);
  // Where the file in the dialog is used: null while loading, then { usages, settings } or { error }.
  let usage = $state(null);
  let uploading = $state(false);
  let over = $state(false);
  let picker = $state();
  let seq = 0;
  let timer;

  const canEdit = $derived(site.level >= 3);

  async function load(more = false) {
    const mine = ++seq;
    loading = true;
    try {
      const res = await manage(site.id, 'media.list', { search: search.trim(), page: more ? page + 1 : 1, per_page: 24 });
      if (mine !== seq) return;
      items = more ? [...items, ...res.items] : res.items;
      page = more ? page + 1 : 1;
      total = res.total;
      pages = res.pages;
      maxUpload = res.max_upload || 0;
      error = '';
    } catch (err) {
      if (mine !== seq) return;
      error = err.message;
      if (!more) items = [];
    }
    if (mine === seq) loading = false;
  }

  // Everything at once, in the largest pages the site gives; it takes its time on large libraries.
  let loadingAll = $state(false);
  async function loadAll() {
    const mine = ++seq;
    loading = loadingAll = true;
    try {
      let all = [];
      for (let p = 1; ; p++) {
        const res = await manage(site.id, 'media.list', { search: search.trim(), page: p, per_page: 60 });
        if (mine !== seq) return;
        all = [...all, ...res.items];
        items = all;
        total = res.total;
        if (p >= res.pages || !res.items.length) break;
      }
      // From here on, "Load more" has nothing left to do.
      page = pages = 1;
      error = '';
    } catch (err) {
      if (mine === seq) error = err.message;
    }
    if (mine === seq) loading = loadingAll = false;
  }
  onMount(() => {
    load().then(async () => {
      // Opened from elsewhere, for example from the media of a page.
      const wanted = Number(app.route.query.open);
      if (!wanted) return;
      go(`sites/${site.id}/media`);
      let known = items.find((m) => m.id === wanted);
      if (!known) {
        // Not among the newest files: fetched on its own.
        try {
          known = (await manage(site.id, 'media.list', { include: wanted, per_page: 1 })).items.find((m) => m.id === wanted);
        } catch (err) {
          fail(err);
        }
      }
      if (known) openFile(known);
      else toast(tr('site_media.file_gone'), 'error');
    });
    const again = () => load();
    window.addEventListener('lh-frame-closed', again);
    return () => window.removeEventListener('lh-frame-closed', again);
  });

  // Opens the dialog of a file and looks up where the file is used.
  async function openFile(m) {
    const mine = { ...m };
    edit = mine;
    usage = null;
    try {
      const res = await manage(site.id, 'media.usage', { id: m.id });
      if (edit === mine || edit?.id === m.id) usage = { usages: res.usages || [], settings: res.settings || [] };
    } catch (err) {
      if (edit?.id === m.id) usage = { error: err.code === 'UNKNOWN' || /unbekannt/i.test(err.message) ? tr('site_media.usage_needs_connector_012') : err.message };
    }
  }
  const usedCount = $derived(usage?.usages ? usage.usages.length + usage.settings.length : 0);

  function onsearch() {
    clearTimeout(timer);
    timer = setTimeout(() => load(), 350);
  }

  const kindOf = (m) => (m.mime || '').split('/').pop().toUpperCase().slice(0, 5) || tr('common.file_upper');

  async function upload(files) {
    if (!files?.length || uploading) return;
    const list = [...files];
    const tooBig = maxUpload ? list.filter((f) => f.size > maxUpload) : [];
    if (tooBig.length) {
      fail({ message: tr('site_media.larger_than_limit', { join: tooBig.map((f) => f.name).join(', '), fmtSize: fmtSize(maxUpload) }) });
      return;
    }
    uploading = true;
    const body = new FormData();
    for (const f of list) body.append('files', f, f.name);
    try {
      const res = await api('POST', `/api/sites/${encodeURIComponent(site.id)}/media`, body);
      const failed = res.results.filter((r) => !r.ok);
      if (failed.length) fail({ message: failed.map((r) => `${r.file}: ${r.message}`).join(' ') });
      const done = res.results.length - failed.length;
      if (done) toast(done === 1 ? tr('site_media.file_uploaded') : tr('site_media.n_files_uploaded', { done }));
      search = '';
      await load();
    } catch (err) {
      fail(err);
    }
    uploading = false;
  }

  async function save(e) {
    e.preventDefault();
    editBusy = true;
    try {
      const res = await manage(site.id, 'media.update', { id: edit.id, title: edit.title, alt: edit.alt, caption: edit.caption });
      toast(res?.message || tr('common.saved'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
    editBusy = false;
  }

  async function remove() {
    const where = usedCount ? " " + tr('site_media.used_at_places', { v: usedCount === 1 ? tr('site_media.one_place') : tr('site_media.n_places', { usedCount }) }) : usage?.usages ? " " + tr('site_media.no_usage_found_note') : " " + tr('site_media.file_disappears_hint');
    const ok = await confirmAction({ title: tr('site_media.delete_file'), message: tr('site_media.delete_file_question', { v: edit.filename || edit.title, name: site.name, where }), action: tr('common.delete'), danger: true });
    if (!ok) return;
    try {
      const res = await manage(site.id, 'media.delete', { id: edit.id });
      toast(res?.message || tr('common.deleted'));
      edit = null;
      load();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#if error}
  <div class="banner inset"><span>{error}</span><button class="btn small" type="button" onclick={() => load()}>{tr('common.retry')}</button></div>
{/if}
<div class="table-tools">
  <input class="field search" type="search" placeholder={tr('site_media.search_media')} aria-label={tr('site_media.search_media')} bind:value={search} oninput={onsearch} />
  <span class="spacer"></span>
  {#if canEdit}
    <button class="btn primary" type="button" disabled={uploading} onclick={() => picker.click()}>{uploading ? tr('common.uploading') : tr('site_media.upload_files')}</button>
    <input bind:this={picker} type="file" multiple hidden onchange={(e) => { upload(e.target.files); e.target.value = ''; }} />
  {/if}
</div>
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="media-area" class:over
  ondragover={(e) => { if (canEdit) { e.preventDefault(); over = true; } }}
  ondragleave={() => (over = false)}
  ondrop={(e) => { if (canEdit) { e.preventDefault(); over = false; upload(e.dataTransfer?.files); } }}>
  {#if items.length}
    <div class="media-grid">
      {#each items as m (m.id)}
        <button class="media-tile" type="button" title={m.filename} onclick={() => openFile(m)}>
          <span class="media-thumb">
            {#if m.thumb}<img src={m.thumb} alt="" loading="lazy" />{:else}<span class="media-kind">{kindOf(m)}</span>{/if}
          </span>
          <span class="media-name">{m.title || m.filename}</span>
          <span class="media-meta">{fmtSize(m.size)}{m.width ? ` · ${m.width}×${m.height}` : ''}</span>
        </button>
      {/each}
    </div>
  {:else}
    {#if loading}<Loading label={tr('common.loading_from_site')} />{:else}<div class="empty">{search.trim() ? tr('common.no_matches') : tr('site_media.library_empty')}</div>{/if}
  {/if}
</div>
{#if items.length}
  <div class="list-foot">
    <span class="muted">{tr('common.items_of_total', { items: items.length, total, v: canEdit ? " " + tr('site_media.drag_files_hint') : '' })}</span>
    {#if page < pages && items.length < total}
      <button class="btn small" type="button" disabled={loading} onclick={() => load(true)}>{tr('common.load_more')}</button>
      <button class="btn small" type="button" id="media-all" disabled={loading} onclick={loadAll}>{loadingAll ? tr('site_media.loading_n_of_total', { items: items.length, total }) : tr('site_media.load_all_n', { total })}</button>
    {/if}
  </div>
{/if}

{#if edit}
  <Dialog title={edit.filename || tr('common.file')} size="m" onclose={() => (edit = null)}>
    <form class="form" id="media-form" onsubmit={save}>
      <div class="media-detail">
        <span class="media-thumb large">
          {#if edit.thumb}<img src={edit.thumb} alt="" />{:else}<span class="media-kind">{kindOf(edit)}</span>{/if}
        </span>
        <dl class="facts">
          <dt>{tr('site_media.type')}</dt><dd>{edit.mime || '–'}</dd>
          <dt>{tr('common.size')}</dt><dd>{edit.size ? fmtSize(edit.size) : '–'}{edit.width ? " " + tr('site_media.dimensions', { width: edit.width, height: edit.height }) : ''}</dd>
          <dt>{tr('common.uploaded')}</dt><dd>{edit.date ? fmtSiteTime(edit.date) : '–'}</dd>
          {#if edit.used_in}<dt>{tr('site_media.uploaded_to')}</dt><dd>{edit.used_in}</dd>{/if}
        </dl>
      </div>
      <div class="form-row">
        <label for="md-title">{tr('common.title')}</label>
        <input class="field" id="md-title" disabled={!canEdit} bind:value={edit.title} />
      </div>
      <div class="form-row">
        <label for="md-alt">{tr('site_media.alt_text')}</label>
        <input class="field" id="md-alt" disabled={!canEdit} bind:value={edit.alt} />
      </div>
      <div class="form-row">
        <label for="md-caption">{tr('site_media.caption')}</label>
        <input class="field" id="md-caption" disabled={!canEdit} bind:value={edit.caption} />
      </div>
      <div class="form-row" id="md-usage">
        <span class="label">{tr('site_media.usage_v', { v: usage?.usages ? ` (${usedCount})` : '' })}</span>
        {#if !usage}
          <Loading inline label={tr('site_media.searching_site')} />
        {:else if usage.error}
          <span class="hint">{usage.error}</span>
        {:else if !usedCount}
          <span class="muted">{tr('site_media.no_usage_found')}</span>
        {:else}
          <div class="file-list">
            {#each usage.settings as place (place)}
              <div><span class="file-path">{place}</span><span class="file-meta">{tr('site_media.site_setting')}</span></div>
            {/each}
            {#each usage.usages as u (u.id)}
              <div>
                <span class="file-path">{u.title}</span>
                <span class="file-meta">{u.kind} · {u.how}{u.status !== 'publish' ? ` · ${CONTENT_STATUS[u.status]?.text || u.status}` : ''}</span>
                {#if u.managed}
                  <button class="btn small" type="button" onclick={() => { edit = null; go(`sites/${site.id}/content?open=${u.id}`); }}>{tr('common.open')}</button>
                {:else if siteLink(u.link, site.url)}
                  <a class="btn small" href={siteLink(u.link, site.url)} target="_blank" rel="noopener noreferrer">{tr('common.view')}</a>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </form>
    {#snippet footer()}
      {#if canEdit}<button class="btn danger" type="button" onclick={remove}>{tr('common.delete')}</button>{/if}
      {#if siteLink(edit.url, site.url)}<a class="btn" href={siteLink(edit.url, site.url)} target="_blank" rel="noopener noreferrer">{tr('common.open')}</a>{/if}
      {#if site.can_login}<button class="btn" type="button" onclick={() => backend(site, `upload.php?item=${edit.id}`)}>{tr('common.in_backend')}</button>{/if}
      <span class="spacer"></span>
      <button class="btn" type="button" onclick={() => (edit = null)}>{canEdit ? tr('common.cancel') : tr('common.close')}</button>
      {#if canEdit}<button class="btn primary" type="submit" form="media-form" disabled={editBusy}>{tr('common.save')}</button>{/if}
    {/snippet}
  </Dialog>
{/if}
