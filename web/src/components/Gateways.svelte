<script>
  import { tr } from '../lib/i18n.js';
  // Gateways: other places in the network through which Lighthouse reaches sites. The token is
  // shown when a gateway is created and on request; it goes into the gateway container.
  import { onMount } from 'svelte';
  import { get, post, put, del } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { fmtAgo } from '../lib/format.js';
  import { copyText } from '../lib/actions.js';
  import DataTable from './DataTable.svelte';
  import Dialog from './Dialog.svelte';
  import Loading from './Loading.svelte';

  let list = $state(null);
  let edit = $state(null); // { id?, name, url, extra }
  let shown = $state(null); // { name, token }
  let busy = $state(false);

  const stateText = (g) => (g.check_error ? g.check_error : g.checked_at ? tr('gateways.ok_since', { ago: fmtAgo(g.checked_at), version: g.version || '?' }) : tr('gateways.not_checked'));
  // A list keeps sites from being reached when it leaves them out; an old gateway relays everywhere.
  const allowProblem = (g) => g.allow_state === 'old' || (g.missing || []).length > 0;
  const allowText = (g) => {
    if (g.allow_state === 'old') return tr('gateways.allow_old');
    if (g.allow_state === 'none') return g.sites ? tr('gateways.allow_none') : tr('gateways.allow_none_unused');
    if ((g.missing || []).length) return tr('gateways.allow_missing', { hosts: g.missing.join(', ') });
    if (g.allow_state === 'managed' || g.allow_state === 'limited') return [...g.hosts, ...g.extra.filter((e) => !g.hosts.includes(e))].join(', ') || tr('gateways.allow_managed_none');
    if (g.allow_state === 'list') return g.allow.join(', ');
    return tr('gateways.allow_unknown');
  };
  const managed = (g) => g.allow_state === 'managed' || g.allow_state === 'limited' || g.allow_state === '';
  const problems = $derived((list || []).filter(allowProblem).length);
  const editing = $derived(edit?.id ? (list || []).find((g) => g.id === edit.id) : null);
  const columns = [
    { key: 'name', label: tr('common.name'), strong: true },
    { key: 'url', label: tr('common.address') },
    { key: 'sites', label: tr('common.sites'), num: true, sort: (r) => r.sites },
    { key: 'checked_at', label: tr('common.state'), custom: true, text: stateText, sort: (r) => (r.check_error ? -1 : r.checked_at) },
    { key: 'allow', label: tr('gateways.col_allow'), custom: true, text: allowText, sort: (r) => (allowProblem(r) ? 0 : 1) }
  ];

  async function load() {
    try {
      list = (await get('/api/gateways')).gateways;
    } catch (err) {
      fail(err);
      list = [];
    }
  }
  onMount(load);

  async function save(e) {
    e.preventDefault();
    busy = true;
    try {
      if (edit.id) {
        await put(`/api/gateways/${edit.id}`, { name: edit.name, url: edit.url, extra: edit.extra.split('\n').map((e) => e.trim()).filter(Boolean) });
        toast(tr('common.saved'));
        edit = null;
      } else {
        const res = await post('/api/gateways', { name: edit.name, url: edit.url });
        edit = null;
        shown = { name: res.gateway.name, token: res.token, created: true };
      }
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function check(g) {
    busy = true;
    try {
      const res = await post(`/api/gateways/${g.id}/check`);
      res.gateway.check_error ? toast(res.gateway.check_error, 'error') : toast(tr('gateways.check_ok', { version: res.gateway.version || '?' }));
      await load();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }

  async function showToken(g) {
    try {
      shown = { name: g.name, token: (await post(`/api/gateways/${g.id}/token/show`)).token };
    } catch (err) {
      fail(err);
    }
  }

  async function rotate(g) {
    if (!(await confirmAction({ title: tr('gateways.rotate'), message: tr('gateways.rotate_question', { name: g.name }), action: tr('gateways.rotate'), danger: true }))) return;
    try {
      shown = { name: g.name, token: (await post(`/api/gateways/${g.id}/token`)).token, created: true };
      await load();
    } catch (err) {
      fail(err);
    }
  }

  async function remove(g) {
    if (!(await confirmAction({ title: tr('common.remove'), message: tr('gateways.remove_question', { name: g.name, count: g.sites }), action: tr('common.remove'), danger: true }))) return;
    try {
      await del(`/api/gateways/${g.id}`);
      toast(tr('gateways.removed'));
      await load();
    } catch (err) {
      fail(err);
    }
  }
</script>

{#snippet stateCell(row, col)}
  {#if col?.key === 'allow'}
    {#if allowProblem(row)}<span class="badge warn">{tr('notifications.level_warn')}</span> {/if}<span class="cell-clip wide" title={allowText(row)}>{allowText(row)}</span>
  {:else if row.check_error}<span class="badge error">{tr('common.error')}</span> <span class="cell-clip wide" title={row.check_error}>{row.check_error}</span>{:else if row.checked_at}<span class="badge ok">{tr('gateways.reachable')}</span> {stateText(row)}{:else}<span class="muted">{tr('gateways.not_checked')}</span>{/if}
{/snippet}

<div class="table-title" id="gw-list"><h2>{tr('gateways.title')}</h2></div>
{#if problems}<div class="banner inset" id="gw-allow-banner"><span>{tr('gateways.allow_problems', { count: problems })}</span></div>{/if}
{#if list === null}
  <Loading />
{:else}
  <DataTable rows={list} {columns} sortKey="name" search={false} empty={tr('gateways.none')} onrow={(r) => (edit = { id: r.id, name: r.name, url: r.url, extra: r.extra.join('\n') })} cell={stateCell}>
    {#snippet tools()}
      <span class="spacer"></span>
      <button class="btn primary" type="button" id="gw-add" onclick={() => (edit = { name: '', url: 'https://' })}>{tr('gateways.add')}</button>
    {/snippet}
    {#snippet actions(row)}
      <button class="btn small" type="button" disabled={busy} onclick={() => check(row)}>{tr('gateways.check')}</button>
      <button class="btn small" type="button" onclick={() => showToken(row)}>{tr('gateways.token')}</button>
      <button class="btn small danger" type="button" onclick={() => remove(row)}>{tr('common.remove')}</button>
    {/snippet}
  </DataTable>
{/if}

{#if edit}
  <Dialog title={edit.id ? tr('gateways.edit') : tr('gateways.add')} size="m" onclose={() => (edit = null)}>
    <form class="form" id="gw-form" onsubmit={save}>
      <div class="form-row"><label for="gw-name">{tr('common.name')}</label><input id="gw-name" class="field" bind:value={edit.name} maxlength="80" required /></div>
      <div class="form-row"><label for="gw-url">{tr('common.address')}</label><input id="gw-url" class="field" bind:value={edit.url} required placeholder="https://gateway.example.org" /></div>
      {#if editing}
        {#if managed(editing)}
          <fieldset class="settings-section" id="gw-allow">
            <legend>{tr('gateways.col_allow')}</legend>
            <div class="form-row"><span class="label">{tr('gateways.hosts_of_sites')}</span><span id="gw-hosts">{editing.hosts.join(', ') || tr('gateways.hosts_none')}</span></div>
            <div class="form-row"><label for="gw-extra">{tr('gateways.extra')}</label><textarea id="gw-extra" class="field mono" rows="3" spellcheck="false" bind:value={edit.extra}></textarea><span class="hint">{tr('gateways.extra_hint')}</span></div>
            {#if editing.allow_state === 'limited'}<div class="form-row"><span class="label">{tr('gateways.limit')}</span><span id="gw-limit">{editing.allow.join(', ')}</span></div>{/if}
            {#if editing.missing.length}<p class="error-text" id="gw-missing">{allowText(editing)}</p>{/if}
          </fieldset>
        {:else}
          <div class="form-row"><span class="label">{tr('gateways.col_allow')}</span><span id="gw-allow-state">{allowText(editing)}</span><span class="hint">{tr('gateways.needs_update')}</span></div>
        {/if}
        {#if editing.suggest && editing.allow_state !== 'old' && (allowProblem(editing) || editing.allow_state === 'none')}
          <div class="form-row">
            <span class="label">{tr('gateways.allow_value')}</span>
            <div class="secret mono" id="gw-allow-suggest">{editing.suggest}</div>
            <div class="row"><button class="btn small" type="button" onclick={() => copyText(editing.suggest)}>{tr('common.copy')}</button></div>
          </div>
        {/if}
      {/if}
    </form>
    {#snippet footer()}
      {#if edit.id}
        <button class="btn danger" type="button" onclick={() => { const g = list.find((x) => x.id === edit.id); edit = null; rotate(g); }}>{tr('gateways.rotate')}</button>
        <span class="spacer"></span>
      {/if}
      <button class="btn" type="button" onclick={() => (edit = null)}>{tr('common.cancel')}</button>
      <button class="btn primary" type="submit" form="gw-form" disabled={busy}>{edit.id ? tr('common.save') : tr('gateways.create')}</button>
    {/snippet}
  </Dialog>
{/if}

{#if shown}
  <Dialog title={tr('gateways.token_title', { name: shown.name })} size="m" onclose={() => (shown = null)}>
    <div class="form">
      <p>{shown.created ? tr('gateways.token_new_hint') : tr('gateways.token_hint')}</p>
      <div class="secret mono" id="gw-token">{shown.token}</div>
      <div class="row"><button class="btn" type="button" onclick={() => copyText(shown.token)}>{tr('common.copy')}</button></div>
    </div>
    {#snippet footer()}
      <button class="btn primary" type="button" onclick={() => (shown = null)}>{tr('common.close')}</button>
    {/snippet}
  </Dialog>
{/if}
