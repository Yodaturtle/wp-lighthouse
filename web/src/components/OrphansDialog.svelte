<script>
  import { tr } from '../lib/i18n.js';
  // Accounts of the identity provider that have no access any more: gone from the directory
  // or without a matching mapping. They can be removed here, one by one or together.
  import { onMount } from 'svelte';
  import { get, post } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { fmtDate } from '../lib/format.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Loading from './Loading.svelte';

  let { onclose, onchanged } = $props();

  let rows = $state(null);
  let error = $state('');
  let selected = $state([]);
  let busy = $state(false);

  const columns = [
    { key: 'username', label: tr('common.username'), strong: true },
    { key: 'name', label: tr('common.name') },
    { key: 'email', label: tr('common.email') },
    { key: 'reason', label: tr('signin_orphans.reason'), text: (r) => tr('signin_orphans.reason_' + r.reason), filter: tr('signin_orphans.all_reasons') },
    { key: 'orphaned_at', label: tr('signin_orphans.since'), text: (r) => fmtDate(r.orphaned_at), sort: (r) => r.orphaned_at },
    { key: 'last_login_at', label: tr('settings.last_sign_in'), text: (r) => fmtDate(r.last_login_at), sort: (r) => r.last_login_at }
  ];

  async function load() {
    try {
      rows = (await get('/api/settings/oidc/orphans')).orphans;
      selected = selected.filter((id) => rows.some((r) => r.id === id));
    } catch (err) {
      error = err.message;
      rows = [];
    }
  }
  onMount(load);

  async function remove() {
    if (!(await confirmAction({ title: tr('signin_orphans.delete_title'), message: tr('signin_orphans.delete_question', { count: selected.length }), action: tr('common.delete'), danger: true }))) return;
    busy = true;
    try {
      const res = await post('/api/settings/oidc/orphans/delete', { ids: selected });
      toast(tr('signin_orphans.deleted', { count: res.deleted }));
      selected = [];
      await load();
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<Dialog title={tr('signin_orphans.title')} size="l" {onclose} flush guard={false}>
  <div id="orphans-dialog">
    {#if rows === null}
      <Loading />
    {:else if error}
      <p class="form-error" style="margin: 18px">{error}</p>
    {:else}
      <DataTable {rows} {columns} rowKey={(r) => r.id} bind:selected sortKey="orphaned_at" searchPlaceholder={tr('signin_orphans.search')} empty={tr('signin_orphans.empty')} />
    {/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.close')}</button>
    <button class="btn danger" type="button" id="orphans-delete" disabled={busy || !selected.length} onclick={remove}>{tr('signin_orphans.delete', { count: selected.length })}</button>
  {/snippet}
</Dialog>
