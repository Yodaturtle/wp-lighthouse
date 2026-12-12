<script>
  import { tr } from '../lib/i18n.js';
  // Opens the backend of a site: asks for the login fields and posts them to the site.
  // They travel in the request body, never in the address. "to" names the screen to open.
  import { onMount } from 'svelte';
  import { post } from '../lib/api.js';

  let { id, to = '' } = $props();
  let error = $state('');

  onMount(async () => {
    try {
      const res = await post(`/api/sites/${encodeURIComponent(id)}/login`, to ? { to } : {});
      // A site in push mode gets a one-time token, a site in pull mode a signed ticket.
      const fields = res.fields && Object.keys(res.fields).length ? res.fields : { token: res.token };
      const form = document.createElement('form');
      form.method = 'POST';
      form.action = res.url;
      for (const [name, value] of Object.entries(fields)) {
        const input = document.createElement('input');
        input.type = 'hidden';
        input.name = name;
        input.value = value;
        form.appendChild(input);
      }
      document.body.appendChild(form);
      form.submit();
    } catch (err) {
      error = err.message;
    }
  });
</script>

<div class="center">
  <div class="card">
    {#if error}
      <div class="form">
        <h1>{tr('handoff.login_impossible')}</h1>
        <p class="error-text">{error}</p>
        <button class="btn" type="button" onclick={() => window.close()}>{tr('common.close')}</button>
      </div>
    {:else}
      <p class="muted">{tr('handoff.opening_backend')}</p>
    {/if}
  </div>
</div>
