<script>
  import { tr } from '../lib/i18n.js';
  // What "install all updates" would install, to look at and to choose from before it starts.
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { fmtAgo } from '../lib/format.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import { startJob } from '../lib/actions.js';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';

  // plugins: slugs; the list then holds the updates of these plugins only, all of them chosen.
  let { siteIds = [], plugins = null, onclose } = $props();

  let rows = $state(null);
  let selected = $state([]);
  let busy = $state(false);
  let sites = $state({}); // id -> site, for the state of the backups

  const KINDS = { plugin: tr('common.plugin'), theme: tr('common.theme'), translations: tr('common.translations'), core: 'WordPress' };

  onMount(async () => {
    try {
      const [res, list] = await Promise.all([post('/api/updates/pending', { site_ids: siteIds }), get('/api/sites').catch(() => [])]);
      sites = Object.fromEntries(list.map((s) => [s.id, s]));
      rows = plugins ? res.updates.filter((r) => r.kind === 'plugin' && plugins.includes(r.slug)) : res.updates;
      selected = rows.filter((r) => r.preselected).map((r) => r.key);
    } catch (err) {
      fail(err);
      onclose?.();
    }
  });

  const several = $derived(new Set((rows || []).map((r) => r.site_id)).size > 1);
  const columns = $derived([
    ...(several ? [{ key: 'site_name', label: tr('common.site') }] : []),
    { key: 'kind', label: tr('common.kind'), text: (r) => KINDS[r.kind] || r.kind },
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'version', label: tr('common.installed'), text: (r) => r.version || '–' },
    { key: 'update', label: tr('update_picker.new'), custom: true },
    ...((rows || []).some((r) => r.blocked) ? [{ key: 'blocked', label: tr('common.note') }] : [])
  ]);
  const chosen = $derived((rows || []).filter((r) => selected.includes(r.key)));
  const withCore = $derived(chosen.some((r) => r.kind === 'core'));
  // Sites of the choice whose backup plugin has no recent backup.
  const stale = $derived([...new Set(chosen.map((r) => r.site_id))].map((id) => sites[id]).filter((s) => s?.backup_stale));
  const staleText = (s) => `${s.name} (${s.backup_at ? tr('common.latest') + " " + fmtAgo(s.backup_at) : tr('update_picker.none')})`;
  const title = $derived(rows && !several && rows.length ? tr('update_picker.install_updates_site', { site_name: rows[0].site_name }) : tr('update_picker.install_updates'));

  async function confirm() {
    busy = true;
    const id = await startJob({ action: 'update.all', site_ids: [...new Set(chosen.map((r) => r.site_id))], only: chosen.map((r) => r.key) }, { open: false });
    busy = false;
    if (id) {
      toast(tr('common.updates_running_background'));
      onclose?.(true);
    }
  }
</script>

<Dialog {title} size="xl fit" {onclose} flush>
  {#if stale.length}
    <p class="dialog-note warn" id="up-backup">{tr('update_picker.without_backup', { join: stale.map(staleText).join(', ') })}</p>
  {/if}
  <DataTable rows={rows || []} {columns} rowKey={(r) => r.key} bind:selected selectable={(r) => !r.blocked} sortKey={several ? 'site_name' : 'name'} search={(rows || []).length > 12} searchPlaceholder={tr('update_picker.search_update')} empty={tr('update_picker.no_updates')} loading={rows === null}>
    {#snippet cell(row)}
      <span class="badge warn">{row.update}</span>
    {/snippet}
  </DataTable>
  {#snippet footer()}
    <span class="muted" style="margin-right: auto">{#if rows?.length}{tr('update_picker.chosen_of_rows', { chosen: chosen.length, rows: rows.length, v: withCore ? " " + tr('update_picker.wordpress_backup_hint') : '' })}{/if}</span>
    <button class="btn" type="button" onclick={() => onclose?.()}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" disabled={busy || !chosen.length} onclick={confirm}>{tr('update_picker.install_n', { chosen: chosen.length })}</button>
  {/snippet}
</Dialog>
