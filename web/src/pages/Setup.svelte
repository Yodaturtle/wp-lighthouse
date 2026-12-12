<script>
  import { tr, language, languages, useLanguage } from '../lib/i18n.js';
  import Combobox from '../components/Combobox.svelte';
  import { app, loadInfo, loadSession, fail, toast } from '../lib/app.svelte.js';
  import { api } from '../lib/api.js';

  let form = $state({ app_name: 'WP Lighthouse', language, base_url: window.location.origin, username: '', password: '', repeat: '', recovery: '' });
  const languageItems = languages.map((code) => ({ value: code, label: tr('languages.' + code) }));
  const needsRecovery = $derived(!!app.info?.setup_recovery);
  let keyFile = $state();

  async function loadKeyFile(e) {
    const file = e.currentTarget.files?.[0];
    e.currentTarget.value = '';
    if (!file || file.size > 4096) return;
    form.recovery = (await file.text()).trim();
  }
  let busy = $state(false);
  let error = $state('');
  let recoveryKey = $state('');
  let stored = $state(false);

  async function submit(e) {
    e.preventDefault();
    error = '';
    if (form.password !== form.repeat) {
      error = tr('common.passwords_mismatch');
      return;
    }
    busy = true;
    try {
      app.setupPending = true;
      const body = { app_name: form.app_name, base_url: form.base_url, username: form.username, password: form.password, language: form.language };
      if (needsRecovery) body.recovery_key = form.recovery.trim();
      const res = await api('POST', '/api/setup', body, { quiet: true });
      recoveryKey = res.recovery_key || '';
      await loadInfo();
      await loadSession();
      // With the key of the existing installation there is no new key to show.
      if (!recoveryKey) app.setupPending = false;
    } catch (err) {
      app.setupPending = false;
      error = err.message;
    }
    busy = false;
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(recoveryKey);
      toast(tr('common.copied'));
    } catch (err) {
      fail({ message: tr('common.copy_failed') });
    }
  }

  function download() {
    const blob = new Blob([recoveryKey + '\n'], { type: 'text/plain' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = tr('setup.key_file_name');
    a.click();
    URL.revokeObjectURL(a.href);
  }

  function finish() {
    recoveryKey = '';
    app.setupPending = false;
  }
</script>

<div class="center">
  <div class="card wide">
    <div class="brand"><img src="/favicon.svg" alt="" /><span>{tr('setup.title')}</span></div>
    {#if !recoveryKey}
      <form class="form" onsubmit={submit}>
        <div class="form-row">
          <label for="s-language">{tr('setup.language')}</label>
          <Combobox id="s-language" items={languageItems} bind:value={form.language} onchange={(code) => useLanguage(code)} />
        </div>
        <div class="form-grid">
          <div class="form-row">
            <label for="s-name">{tr('common.instance_name')}</label>
            <input class="field" id="s-name" required bind:value={form.app_name} />
          </div>
          <div class="form-row">
            <label for="s-url">{tr('common.address')}</label>
            <input class="field" id="s-url" type="url" required bind:value={form.base_url} />
          </div>
        </div>
        <div class="form-row">
          <label for="s-user">{tr('setup.admin_username')}</label>
          <input class="field" id="s-user" autocomplete="username" required bind:value={form.username} />
        </div>
        <div class="form-grid">
          <div class="form-row">
            <label for="s-pass">{tr('common.password')}</label>
            <input class="field" id="s-pass" type="password" autocomplete="new-password" minlength="12" required bind:value={form.password} />
          </div>
          <div class="form-row">
            <label for="s-repeat">{tr('common.repeat_password')}</label>
            <input class="field" id="s-repeat" type="password" autocomplete="new-password" minlength="12" required bind:value={form.repeat} />
          </div>
        </div>
        <p class="hint">{tr('setup.min_12_chars')}</p>
        {#if needsRecovery}
          <p id="s-recovery-note">{tr('setup.recovery_required')}</p>
          <div class="form-row">
            <label for="s-recovery">{tr('common.recovery_key')}</label>
            <div class="row" style="flex-wrap: nowrap">
              <input class="field mono" id="s-recovery" type="password" autocomplete="off" required bind:value={form.recovery} />
              <button class="btn" type="button" onclick={() => keyFile.click()}>{tr('setup.load_key_file')}</button>
              <input type="file" accept=".txt,text/plain" hidden bind:this={keyFile} onchange={loadKeyFile} />
            </div>
          </div>
        {/if}
        {#if error}<p class="error-text">{error}</p>{/if}
        <button class="btn primary" type="submit" disabled={busy}>{tr('common.set_up')}</button>
      </form>
    {:else}
      <div class="form">
        <h1>{tr('common.recovery_key')}</h1>
        <p>{tr('setup.recovery_key_hint')}</p>
        <code class="secret">{recoveryKey}</code>
        <div class="row">
          <button class="btn" type="button" onclick={copy}>{tr('common.copy')}</button>
          <button class="btn" type="button" onclick={download}>{tr('common.save_as_file')}</button>
        </div>
        <label class="check"><input type="checkbox" bind:checked={stored} /> {tr('setup.key_stored_safely')}</label>
        <button class="btn primary" type="button" disabled={!stored} onclick={finish}>{tr('common.done')}</button>
      </div>
    {/if}
  </div>
</div>
