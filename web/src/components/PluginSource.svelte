<script>
  // The address a plugin of the repository is fetched from: Lighthouse loads the package from
  // there itself and keeps it in the repository. Shown with the plugin; without an address the
  // field to set one.
  import { tr } from '../lib/i18n.js';
  import { post, put, del } from '../lib/api.js';
  import { fail, toast, confirmAction } from '../lib/app.svelte.js';
  import { fmtAgo, fmtSize } from '../lib/format.js';
  import ExtLink from './ExtLink.svelte';

  // source: what the repository knows about the address, or null; editable: whether it can be changed.
  let { pluginId, source = null, editable = false, onchanged = null } = $props();

  let url = $state('');
  let auto = $state(false);
  let limit = $state(50);
  let busy = $state(false);
  $effect(() => {
    url = source?.url || '';
    auto = !!source?.auto;
    limit = source?.limit_mb || 50;
  });
  const dirty = $derived(!!source && (url.trim() !== source.url || auto !== !!source.auto || Number(limit) !== source.limit_mb));
  const STATES = { '': ['ok', tr('sources.state_ok')], check: ['warn', tr('sources.state_check')], failed: ['error', tr('sources.state_failed')] };
  const state = $derived(STATES[source?.state || ''] || STATES['']);

  async function run(call) {
    busy = true;
    try {
      const res = await call();
      if (res?.message) toast(res.message, res.source?.state === 'failed' ? 'error' : undefined);
      await onchanged?.();
    } catch (err) {
      fail(err);
    }
    busy = false;
  }
  const save = (e) => {
    e.preventDefault();
    run(() => put(`/api/repo/plugins/${pluginId}/source`, { url, auto, limit_mb: Number(limit) }));
  };
  const check = () => run(() => post(`/api/repo/plugins/${pluginId}/source/check`, {}));
  async function remove() {
    if (!(await confirmAction({ title: tr('sources.remove'), message: tr('sources.remove_question'), action: tr('common.remove') }))) return;
    run(() => del(`/api/repo/plugins/${pluginId}/source`));
  }
</script>

<div class="section" id="plugin-source">
  <div class="section-head">
    <h2>{tr('sources.title')}</h2>
    {#if source}<span class="badge {state[0]}" id="source-state" title={source.message}>{state[1]}</span>{/if}
  </div>
  {#if source}
    <dl class="facts">
      {#if !editable}
        <dt>{tr('sources.address')}</dt>
        <dd><ExtLink href={source.url} /></dd>
      {/if}
      <dt>{tr('sources.checked')}</dt>
      <dd>{source.checked_at ? fmtAgo(source.checked_at) : tr('common.never')}{#if source.message}<span class="muted">{' · ' + source.message}</span>{/if}</dd>
      <dt>{tr('sources.fetched_at')}</dt>
      <dd>{source.fetched_at ? fmtAgo(source.fetched_at) : tr('common.never')}{#if source.size}<span class="muted">{' · ' + fmtSize(source.size)}</span>{/if}</dd>
    </dl>
  {/if}
  {#if editable}
    <form class="form" id="source-form" onsubmit={save}>
      <div class="form-row">
        <label for="src-url">{source ? tr('sources.address') : tr('sources.set_address')}</label>
        <input class="field" id="src-url" type="url" required placeholder="https://" bind:value={url} />
      </div>
      {#if !source}<p class="hint" id="source-notice">{tr('sources.kept_notice')}</p>{/if}
      <div class="form-grid">
        <label class="check"><input type="checkbox" id="src-auto" bind:checked={auto} /> {tr('sources.check_daily')}</label>
        {#if auto}
          <div class="form-row">
            <label for="src-limit" title={tr('sources.limit_hint')}>{tr('sources.limit')}</label>
            <input class="field" id="src-limit" type="number" min="1" max="200" title={tr('sources.limit_hint')} bind:value={limit} />
          </div>
        {/if}
      </div>
      <div class="row">
        <button class="btn primary" type="submit" id="src-save" disabled={busy || (!!source && !dirty)}>{source ? tr('common.save') : tr('sources.set')}</button>
        {#if source}
          <button class="btn" type="button" id="src-check" disabled={busy} onclick={check}>{busy ? tr('sources.checking') : tr('sources.check_now')}</button>
          <button class="btn quiet" type="button" id="src-remove" disabled={busy} onclick={remove}>{tr('sources.remove')}</button>
        {/if}
      </div>
    </form>
  {/if}
</div>
