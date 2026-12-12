<script>
  // A bundle: its name and the plugins it brings to a site. Plugins come from the own repository
  // or from WordPress.org; each can be held at one version instead of the current one.
  import { untrack } from 'svelte';
  import { tr } from '../lib/i18n.js';
  import { get, post, put, del } from '../lib/api.js';
  import { fail, toast, confirmAction, canRepo } from '../lib/app.svelte.js';
  import { SOURCE_LABELS } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Combobox from './Combobox.svelte';
  import PluginPicker from './PluginPicker.svelte';

  // bundle: the bundle to change, or null for a new one.
  let { bundle: given = null, onclose, onsaved } = $props();
  // The dialog edits the bundle it was opened with.
  const bundle = untrack(() => given);

  const editable = canRepo();
  let name = $state(bundle?.name || '');
  let note = $state(bundle?.note || '');
  let items = $state((bundle?.items || []).map((i) => ({ ...i })));
  let adding = $state(false);
  let busy = $state(false);
  // The versions that can be chosen for a plugin, read when its row is shown.
  let versions = $state({});

  const key = (i) => i.source + ':' + i.slug;
  async function loadVersions(item) {
    if (versions[key(item)]) return;
    versions[key(item)] = [];
    try {
      if (item.source === 'repo') {
        const all = await get('/api/repo/plugins', { quiet: true });
        const plugin = all.find((p) => p.slug === item.slug);
        if (plugin) versions[key(item)] = (await get('/api/repo/plugins/' + plugin.id, { quiet: true })).versions.map((v) => v.version);
      } else {
        versions[key(item)] = (await get('/api/store/plugins/' + encodeURIComponent(item.slug), { quiet: true })).versions || [];
      }
    } catch {
      // Without the list the version can still be typed.
    }
  }
  $effect(() => {
    if (editable) for (const item of items) loadVersions(item);
  });
  const versionItems = (item) => [...new Set([...(versions[key(item)] || []), ...(item.version ? [item.version] : [])])].map((v) => ({ value: v, label: v }));

  const columns = [
    { key: 'name', label: tr('common.plugin'), strong: true, text: (r) => r.name || r.slug },
    { key: 'source', label: tr('common.source'), text: (r) => (r.source === 'repo' ? tr('common.own_repository') : SOURCE_LABELS.wporg) },
    { key: 'version', label: tr('common.version'), custom: true, sortable: false }
  ];

  function add(picks) {
    items = [...items, ...picks.filter((p) => !items.some((i) => i.slug === p.slug)).map((p) => ({ source: p.source, slug: p.slug, name: p.name, version: '' }))];
    adding = false;
  }
  const remove = (row) => (items = items.filter((i) => i !== row));

  async function save(e) {
    e.preventDefault();
    busy = true;
    try {
      const body = { name, note, items: items.map((i) => ({ source: i.source, slug: i.slug, name: i.name, version: i.version || '' })) };
      const saved = bundle ? await put('/api/bundles/' + bundle.id, body) : await post('/api/bundles', body);
      toast(tr('common.saved'));
      onsaved?.(saved);
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
  async function drop() {
    if (!(await confirmAction({ title: tr('bundles.delete'), message: tr('bundles.delete_question', { name: bundle.name }), action: tr('common.delete'), danger: true }))) return;
    try {
      await del('/api/bundles/' + bundle.id);
      toast(tr('bundles.deleted'));
      onsaved?.(null);
    } catch (err) {
      fail(err);
    }
  }
</script>

<Dialog title={bundle ? tr('bundles.bundle_name', { name: bundle.name }) : tr('bundles.new')} size="l" {onclose} flush>
  <form class="form pad-block" id="bundle-form" onsubmit={save}>
    <div class="form-grid">
      <div class="form-row">
        <label for="bd-name">{tr('common.name')}</label>
        <input class="field" id="bd-name" required maxlength="80" disabled={!editable} bind:value={name} />
      </div>
      <div class="form-row">
        <label for="bd-note">{tr('common.notes')}</label>
        <input class="field" id="bd-note" maxlength="500" disabled={!editable} bind:value={note} />
      </div>
    </div>
  </form>
  <div id="bundle-items">
    <DataTable rows={items} {columns} rowKey={key} sortKey="" search={false} empty={tr('bundles.no_plugins')} count={[tr('common.plugin'), tr('common.plugins')]} actions={editable ? rowActions : null}>
      {#snippet tools()}
        {#if editable}<button class="btn" type="button" id="bd-add" onclick={() => (adding = true)}>{tr('bundles.add_plugins')}</button>{/if}
        <span class="spacer"></span>
      {/snippet}
      {#snippet cell(row)}
        {#if editable}
          <div style="width: 190px"><Combobox items={versionItems(row)} value={row.version} onchange={(v) => (row.version = v || '')} allowCustom placeholder={tr('bundles.current_version')} /></div>
        {:else}
          {row.version || tr('bundles.current_version')}
        {/if}
      {/snippet}
    </DataTable>
  </div>
  {#snippet rowActions(row)}
    <button class="btn small" type="button" data-remove={row.slug} onclick={() => remove(row)}>{tr('common.remove')}</button>
  {/snippet}
  {#snippet footer()}
    {#if bundle && editable}<button class="btn danger" type="button" id="bd-delete" style="margin-right: auto" onclick={drop}>{tr('common.delete')}</button>{/if}
    <button class="btn" type="button" onclick={() => onclose?.()}>{editable ? tr('common.cancel') : tr('common.close')}</button>
    {#if editable}<button class="btn primary" type="submit" form="bundle-form" id="bd-save" disabled={busy || !items.length || !name.trim()}>{tr('common.save')}</button>{/if}
  {/snippet}
</Dialog>

{#if adding}
  <PluginPicker collect has={items.map((i) => i.slug)} title={tr('bundles.add_plugins')} onconfirm={add} onclose={() => (adding = false)} />
{/if}
