<script>
  import { tr } from '../lib/i18n.js';
  // The window of a test sign-in: what the provider sent and what a real sign-in would lead
  // to. Nobody was signed in and nothing was stored.
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { shortPath } from '../lib/format.js';
  import { rightText, claimKind } from '../lib/settings.js';
  import Loading from '../components/Loading.svelte';

  let data = $state(null);
  let error = $state('');

  onMount(async () => {
    try {
      data = await get('/api/settings/oidc/test', { quiet: true });
      // The settings page learns that a test went through.
      if (data.test.ok) new BroadcastChannel('lh-signin-test').postMessage('done');
    } catch (err) {
      error = err.message;
    }
  });

  const test = $derived(data?.test);
  const result = $derived(test?.result);
  const groupName = (id) => data.groups.find((g) => g.id === id)?.name || '?';
  const raw = $derived(Object.entries(test?.raw || {}).sort(([a], [b]) => a.localeCompare(b)));
  const show = (v) => (typeof v === 'string' ? v : JSON.stringify(v));
</script>

<div class="test-window" id="signin-test">
  <h1>{tr('signin_test.title')}</h1>
  {#if error}
    <p class="form-error">{error}</p>
  {:else if !test}
    <Loading />
  {:else if !test.ok}
    <p class="form-error" id="test-error">{test.error}</p>
  {:else}
    <p id="test-outcome"><span class="badge {result.action === 'denied' ? 'error' : 'ok'}">{tr('signin_test.action_' + result.action)}</span> {result.action === 'denied' ? tr(result.reason) : result.account}</p>
    <p class="hint">{tr('signin_test.nothing_stored')}</p>

    <h2>{tr('signin_test.account')}</h2>
    <dl class="facts">
      <dt>{tr('common.name')}</dt><dd>{test.name || '–'}</dd>
      <dt>{tr('common.email')}</dt><dd id="test-email">{test.email || '–'}{#if test.email} <span class="badge {test.email_verified ? 'ok' : 'warn'}">{tr(test.email_verified ? 'signin_test.email_verified' : 'signin_test.email_unverified')}</span>{/if}</dd>
      <dt>{tr('signin_test.subject')}</dt><dd class="mono">{test.subject}</dd>
    </dl>

    <h2>{tr('signin_test.groups_roles')} ({result.claims.length})</h2>
    <ul class="plain" id="test-claims">
      {#each result.claims as c (c.type + c.name + c.id)}
        <li>{#if c.type}<span class="badge tag">{claimKind(c.type)}</span>{/if} <span title={c.name || c.id}>{shortPath(c.name || c.id, 70)}</span></li>
      {:else}
        <li class="muted">{tr('signin_test.none')}</li>
      {/each}
    </ul>

    <h2>{tr('signin_test.mappings')} ({result.matched.length})</h2>
    <ul class="plain" id="test-matched">
      {#each result.matched as m (m.id)}
        <li><span title={m.claim_value}>{shortPath(m.claim_value, 50)}</span> → {rightText(m.right)}{#if m.group_id} · {groupName(m.group_id)}{/if}</li>
      {:else}
        <li class="muted">{tr('signin_test.none')}</li>
      {/each}
    </ul>

    <h2>{tr('signin_test.claims')}</h2>
    <dl class="facts" id="test-raw">
      {#each raw as [key, value] (key)}
        <dt class="mono">{key}</dt><dd class="mono info-value">{show(value)}</dd>
      {/each}
    </dl>
  {/if}
  <div class="row" style="margin-top: 18px"><button class="btn" type="button" onclick={() => window.close()}>{tr('common.close')}</button></div>
</div>
