<script>
  import { tr } from '../lib/i18n.js';
  // The backend or a page of a site inside Lighthouse (capability "embed"). The site signs the
  // technical user in for this frame only and tells through messages what it is showing.
  // The frame is sandboxed: it cannot navigate the Lighthouse window.
  import { onMount } from 'svelte';
  import { post } from '../lib/api.js';
  import { openBackend, FRAME_KEY } from '../lib/actions.js';
  import { readableUrl, fmtDate } from '../lib/format.js';
  import Loading from './Loading.svelte';
  import { stack } from './Dialog.svelte';

  let { site, to = '', title = tr('common.backend'), reloaded = false, onclose } = $props();

  const name = 'lh-frame-' + Math.random().toString(36).slice(2);
  const origin = (() => {
    try {
      return new URL(site.url).origin;
    } catch {
      return '';
    }
  })();
  let frame = $state();
  let state = $state('opening'); // opening | loading | ready | signed-out | error
  let error = $state('');
  let silent = $state(false); // the site did not report in time
  let shown = $state({ url: '', title: '' });
  let timer = 0;

  function expectAnswer() {
    clearTimeout(timer);
    silent = false;
    timer = setTimeout(() => (silent = state !== 'ready'), 12000);
  }

  async function start() {
    state = 'opening';
    error = '';
    expectAnswer();
    try {
      const res = await post(`/api/sites/${encodeURIComponent(site.id)}/login`, { to, embed: true });
      // The fields travel in the body of a request into the frame, never in an address.
      const form = document.createElement('form');
      form.method = 'POST';
      form.action = res.url;
      form.target = name;
      form.style.display = 'none';
      for (const [field, value] of Object.entries(res.fields || {})) {
        const input = document.createElement('input');
        input.type = 'hidden';
        input.name = field;
        input.value = value;
        form.appendChild(input);
      }
      document.body.appendChild(form);
      form.submit();
      form.remove();
      state = 'loading';
    } catch (err) {
      clearTimeout(timer);
      state = 'error';
      error = err.message;
    }
  }

  function onmessage(e) {
    // Only the framed site is heard, and only with the address it was registered with.
    if (e.origin !== origin || e.source !== frame?.contentWindow || e.data?.lighthouse !== 'frame') return;
    const s = e.data.state;
    if (s === 'ready' || s === 'signed-out') {
      clearTimeout(timer);
      silent = false;
      state = s;
      shown = { url: typeof e.data.url === 'string' ? e.data.url.slice(0, 500) : '', title: typeof e.data.title === 'string' ? e.data.title.slice(0, 200) : '' };
    } else if (s === 'loading' && state === 'ready') {
      state = 'loading';
      expectAnswer();
    }
  }

  // Which sites may be framed is fixed when the interface is loaded. A site that got the capability
  // since then is refused by the browser: the interface loads once more and opens the frame again.
  function onviolation(e) {
    if (!String(e.violatedDirective || '').startsWith('frame-src') || !origin || !String(e.blockedURI || '').startsWith(origin)) return;
    if (reloaded) {
      clearTimeout(timer);
      state = 'error';
      error = tr('backend_frame.frame_refused');
      return;
    }
    try {
      sessionStorage.setItem(FRAME_KEY, JSON.stringify({ id: site.id, to, title }));
      window.location.reload();
    } catch {
      state = 'error';
      error = tr('backend_frame.reload_and_reopen');
    }
  }

  // The frame lies above the dialogs of the page: Escape closes it and nothing below.
  const layer = {};

  onMount(() => {
    stack.push(layer);
    window.addEventListener('message', onmessage);
    document.addEventListener('securitypolicyviolation', onviolation);
    start();
    return () => {
      const i = stack.indexOf(layer);
      if (i >= 0) stack.splice(i, 1);
      window.removeEventListener('message', onmessage);
      document.removeEventListener('securitypolicyviolation', onviolation);
      clearTimeout(timer);
    };
  });

  function onkeydown(e) {
    if (e.key === 'Escape' && stack[stack.length - 1] === layer) {
      e.stopPropagation();
      onclose?.();
    }
  }
  const newTab = () => openBackend(site.id, to);

  // Why the frame stays empty: what the site noted, how its web server answers, where Lighthouse runs.
  let diagnosis = $state(null);
  let diagnosing = $state(false);
  async function diagnose() {
    diagnosing = true;
    try {
      diagnosis = await post(`/api/sites/${encodeURIComponent(site.id)}/embed-check`, { origin: location.origin });
    } catch (err) {
      diagnosis = { verdict: err.message, checks: [], log: [] };
    }
    diagnosing = false;
  }
</script>

<svelte:window {onkeydown} />

<div class="overlay frame-overlay" role="presentation">
  <div class="dialog frame" role="dialog" aria-modal="true" aria-label="{title} · {site.name}">
    <div class="dialog-head">
      <h2 title={shown.url}>{title} · {site.name} <span class="badge">{tr('backend_frame.beta')}</span>{#if shown.url}<span class="frame-address">{readableUrl(shown.url).replace(/^https?:\/\//, '')}</span>{/if}</h2>
      <div class="row">
        <button class="btn small" type="button" onclick={newTab}>{tr('backend_frame.open_in_new_tab')}</button>
        <button class="icon-btn" type="button" aria-label={tr('common.close')} onclick={() => onclose?.()}>✕</button>
      </div>
    </div>
    <div class="frame-body">
      {#if state === 'error'}
        <div class="frame-note">
          <p class="error-text">{error}</p>
          <div class="row"><button class="btn" type="button" onclick={start}>{tr('common.retry')}</button><button class="btn" type="button" onclick={newTab}>{tr('backend_frame.open_in_new_tab')}</button></div>
        </div>
      {:else}
        <!-- No allow-top-navigation: the site cannot replace the Lighthouse window. -->
        <iframe bind:this={frame} {name} title="{title} · {site.name}" referrerpolicy="no-referrer"
          sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals"></iframe>
        {#if state === 'signed-out'}
          <div class="frame-cover">
            <div class="frame-note">
              <p>{tr('backend_frame.session_ended')}</p>
              <div class="row"><button class="btn primary" type="button" onclick={start}>{tr('backend_frame.sign_in_again')}</button></div>
            </div>
          </div>
        {:else if state !== 'ready'}
          <div class="frame-cover" class:through={state === 'loading' && shown.url !== ''}>
            <div class="frame-note">
              <Loading label={state === 'opening' ? tr('backend_frame.preparing_sign_in') : tr('common.loading_from_site')} />
              {#if silent}
                <p class="hint">{tr('backend_frame.site_not_answering')}</p>
                <div class="row">
                  <button class="btn" type="button" id="frame-diagnose" disabled={diagnosing} onclick={diagnose}>{diagnosing ? tr('backend_frame.checking') : tr('backend_frame.check_cause')}</button>
                  <button class="btn" type="button" onclick={() => { silent = false; state = 'ready'; }}>{tr('backend_frame.show_anyway')}</button>
                  <button class="btn" type="button" onclick={newTab}>{tr('backend_frame.open_in_new_tab')}</button>
                </div>
                {#if diagnosis}
                  <div class="frame-diagnosis" id="frame-diagnosis">
                    {#if diagnosis.verdict}<p class="strong">{diagnosis.verdict}</p>{/if}
                    {#each diagnosis.checks as c (c.label)}
                      <div class="diag-line" class:bad={!c.ok}><span class="diag-mark">{c.ok ? '✓' : '✕'}</span><span>{c.label}{#if c.detail}<span class="muted"> · {c.detail}</span>{/if}</span></div>
                    {/each}
                    {#if diagnosis.log?.length}
                      <details>
                        <summary>{tr('backend_frame.site_log_n', { log: diagnosis.log.length })}</summary>
                        {#each [...diagnosis.log].reverse() as n, i (i)}
                          <div class="diag-log"><span class="muted">{fmtDate(n.at)}</span> {n.text}</div>
                        {/each}
                      </details>
                    {/if}
                  </div>
                {/if}
              {/if}
            </div>
          </div>
        {/if}
      {/if}
    </div>
  </div>
</div>
