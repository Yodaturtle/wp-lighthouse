<script>
  import { tr } from '../lib/i18n.js';
  // Accounts of the directory created ahead of their first sign-in: a preview of who holds one
  // of the mapped groups or roles and what would happen, and the creation after confirming.
  import { onMount } from 'svelte';
  import { post } from '../lib/api.js';
  import { fail, toast } from '../lib/app.svelte.js';
  import Dialog from './Dialog.svelte';
  import DataTable from './DataTable.svelte';
  import Loading from './Loading.svelte';

  let { onclose, onchanged } = $props();

  let rows = $state(null);
  let error = $state('');
  let busy = $state(false);

  const statusKind = { new: 'ok', exists: '', link: 'warn' };
  const columns = [
    { key: 'username', label: tr('common.username'), strong: true },
    { key: 'name', label: tr('common.name') },
    { key: 'email', label: tr('common.email') },
    { key: 'status', label: tr('common.status'), custom: true, text: (r) => tr('signin_provision.status_' + r.status), filter: tr('signin_provision.all_states') }
  ];
  const pending = $derived((rows || []).filter((r) => r.status !== 'exists').length);

  onMount(async () => {
    try {
      rows = (await post('/api/settings/oidc/provision', {})).rows;
    } catch (err) {
      error = err.message;
      rows = [];
    }
  });

  async function create() {
    busy = true;
    try {
      const res = await post('/api/settings/oidc/provision', { apply: true });
      toast(tr('signin_provision.done', { created: res.created, linked: res.linked }));
      await onchanged?.();
      onclose();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
</script>

<Dialog title={tr('signin_provision.title')} size="l" {onclose} flush guard={false}>
  <div id="provision-dialog">
    {#if rows === null}
      <Loading />
    {:else if error}
      <p class="form-error" style="margin: 18px">{error}</p>
    {:else}
      <DataTable {rows} {columns} rowKey={(r) => r.username + '|' + r.email} sortKey="username" searchPlaceholder={tr('signin_provision.search')} empty={tr('signin_provision.empty')}>
        {#snippet cell(row, col)}
          <span class="badge {statusKind[row.status]}">{tr('signin_provision.status_' + row.status)}</span>
        {/snippet}
      </DataTable>
    {/if}
  </div>
  {#snippet footer()}
    <button class="btn" type="button" onclick={onclose}>{tr('common.cancel')}</button>
    <button class="btn primary" type="button" id="provision-apply" disabled={busy || !pending} onclick={create}>{tr('signin_provision.apply', { count: pending })}</button>
  {/snippet}
</Dialog>
