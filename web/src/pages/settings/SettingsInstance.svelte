<script>
  // The instance itself: version, keys and the recovery key.
  import { tr } from '../../lib/i18n.js';
  import { post } from '../../lib/api.js';
  import { app, fail } from '../../lib/app.svelte.js';
  import Dialog from '../../components/Dialog.svelte';

  let { settings, load } = $props();

  let rekey = $state(null); // { rotate, key, busy, results }
  async function runRekey(e) {
    e.preventDefault();
    rekey.busy = true;
    try {
      const res = await post('/api/settings/rekey', { recovery_key: rekey.key.trim(), rotate: rekey.rotate });
      rekey.results = res.results;
      rekey.key = '';
      await load();
    } catch (err) {
      fail(err);
    }
    rekey.busy = false;
  }
</script>

<div style="padding: 18px">
  <dl class="facts">
    <dt>{tr('common.version')}</dt>
    <dd>{app.session.version}</dd>
    <dt>{tr('settings.instance_id')}</dt>
    <dd><code>{settings.instance.id}</code></dd>
    <dt>{tr('settings.instance_key')}</dt>
    <dd><code>{settings.instance.fingerprint}</code></dd>
    <dt>{tr('common.recovery_key')}</dt>
    <dd>{#if settings.instance.has_recovery}<code>{settings.instance.recovery_fingerprint}</code> <span class="hint">{tr('settings.instance_key_public_hint')}</span>{:else}–{/if}</dd>
    <dt>{tr('settings.app_key')}</dt>
    <dd id="app-key-origin">{tr('settings.app_key_local')} <span class="hint">{tr('settings.app_key_backup_hint')}</span></dd>
  </dl>
  <div class="section">
    <h2>{tr('settings.instance_key_and_sites')}</h2>
    <p class="hint">{tr('settings.rekey_hint')}</p>
    <div class="row">
      <button class="btn" type="button" onclick={() => (rekey = { rotate: false, key: '', busy: false, results: null })}>{tr('settings.rekey_sites')}</button>
      <button class="btn danger" type="button" onclick={() => (rekey = { rotate: true, key: '', busy: false, results: null })}>{tr('settings.renew_key')}</button>
    </div>
  </div>
</div>

{#if rekey}
  <Dialog title={rekey.rotate ? tr('settings.renew_key') : tr('settings.rekey_sites')} size="m" onclose={() => (rekey = null)} flush={!!rekey.results}>
    {#if rekey.results}
      <table class="data">
        <thead><tr><th>{tr('common.site')}</th><th>{tr('common.result')}</th><th>{tr('common.message')}</th></tr></thead>
        <tbody>
          {#each rekey.results as r (r.site_id)}
            <tr>
              <td class="strong">{r.site_name}</td>
              <td><span class="badge {r.ok ? 'ok' : 'error'}">{r.ok ? tr('settings.rekeyed') : tr('common.failed')}</span></td>
              <td>{r.message}</td>
            </tr>
          {:else}
            <tr><td colspan="3" class="empty">{tr('common.no_paired_sites')}</td></tr>
          {/each}
        </tbody>
      </table>
    {:else}
      <form class="form" id="rekey-form" onsubmit={runRekey}>
        {#if rekey.rotate}
          <p>{tr('settings.renew_key_question')}</p>
        {/if}
        <div class="form-row">
          <label for="rk-key">{tr('common.recovery_key')}</label>
          <!-- svelte-ignore a11y_autofocus -->
          <input class="field mono" id="rk-key" type="password" autocomplete="off" required autofocus bind:value={rekey.key} />
        </div>
      </form>
    {/if}
    {#snippet footer()}
      {#if rekey.results}
        <button class="btn primary" type="button" onclick={() => (rekey = null)}>{tr('common.close')}</button>
      {:else}
        <button class="btn" type="button" onclick={() => (rekey = null)}>{tr('common.cancel')}</button>
        <button class="btn {rekey.rotate ? 'danger' : 'primary'}" type="submit" form="rekey-form" disabled={rekey.busy || !rekey.key}>{rekey.rotate ? tr('settings.renew_and_rekey') : tr('settings.rekey')}</button>
      {/if}
    {/snippet}
  </Dialog>
{/if}
