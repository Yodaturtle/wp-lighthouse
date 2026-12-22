<script>
  import { untrack } from 'svelte';
  import { tr } from '../lib/i18n.js';
  // Exceptions of the file checks that apply to one site: its own and those for all sites.
  // For a site of a coupled instance they are read from that instance.
  import { get, del, post } from '../lib/api.js';
  import { toast, fail, confirmAction } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import DataTable from './DataTable.svelte';

  let { site, onchange } = $props();
  // Only another site starts the view over, not a reloaded copy of the same one.
  const siteId = $derived(site.id);
  let rows = $state(null);
  let remoteName = $state('');
  let manage = $state(false);
  let error = $state('');

  async function load() {
    try {
      const res = await get(`/api/sites/${encodeURIComponent(site.id)}/security/exceptions`);
      // Exceptions another instance of the site left there apply here too, unless set aside.
      const foreign = (res.foreign || []).map((f) => ({ ...f, id: `f:${f.instance}:${f.key}:${f.path}`, scope: 'foreign', created_at: f.at, created_by: f.by }));
      rows = [...res.exceptions, ...foreign];
      remoteName = res.remote_name || '';
      manage = !!res.manage;
      error = '';
    } catch (err) {
      rows = [];
      error = err.message;
    }
  }
  $effect(() => {
    siteId;
    untrack(() => {
      load();
    });
  });

  const scopeOf = (r) =>
    r.scope === 'foreign'
      ? tr('site_exceptions.from_instance', { instance: r.instance }) + (r.ignored ? ' · ' + tr('site_exceptions.set_aside') : '')
      : r.scope === 'site'
        ? tr('site_exceptions.this_site')
        : remoteName
          ? tr('site_exceptions.all_sites_of_remote', { remoteName })
          : tr('common.all_own_sites');
  const columns = [
    { key: 'path', label: tr('site_exceptions.file_or_folder'), strong: true, wide: true },
    { key: 'title', label: tr('common.check') },
    { key: 'scope', label: tr('common.applies_to'), text: scopeOf },
    { key: 'note', label: tr('common.reason'), text: (r) => r.note || '–' },
    { key: 'created_at', label: tr('common.created'), text: (r) => `${fmtDate(r.created_at)} · ${r.created_by}`, sort: (r) => r.created_at }
  ];

  async function setAside(r, ignore) {
    try {
      await post(`/api/sites/${encodeURIComponent(site.id)}/security/foreign-exception`, { key: r.key, path: r.path, ignore });
      toast(tr('common.saved'));
      await load();
      onchange?.();
    } catch (err) {
      fail(err);
    }
  }

  async function remove(r) {
    const where = r.scope === 'all' ? " " + tr('site_exceptions.on_all_own_sites') : '';
    if (!(await confirmAction({ title: tr('common.remove_exception'), message: tr('site_exceptions.reported_again', { path: r.path, where }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/sites/${encodeURIComponent(site.id)}/security/exceptions/${r.id}`);
      toast(tr('common.removed'));
      await load();
      onchange?.();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#if error}
  <p class="hint">{error}</p>
{:else if rows}
  {#if remoteName}<p class="hint">{tr('site_exceptions.stored_at_remote', { remoteName })}</p>{/if}
  <DataTable {rows} {columns} rowKey={(r) => r.id} sortKey="path" searchPlaceholder={tr('common.search_file')} empty={tr('site_exceptions.none_yet')}>
    {#snippet actions(row)}
      {#if row.scope === 'foreign'}
        {#if manage}<button class="btn small" type="button" onclick={() => setAside(row, !row.ignored)}>{row.ignored ? tr('site_exceptions.apply_again') : tr('site_exceptions.set_aside_action')}</button>{/if}
      {:else if row.removable}<button class="btn small danger" type="button" onclick={() => remove(row)}>{tr('common.remove')}</button>{/if}
    {/snippet}
  </DataTable>
{:else}
  <p class="muted">{tr('common.loading')}</p>
{/if}
