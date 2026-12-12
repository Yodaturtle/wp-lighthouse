<script>
  import { tr } from '../lib/i18n.js';
  // A secret is never shown again: a stored one reads "Saved" and can only be replaced.
  // One given by the environment is read-only. With expires bound, an optional expiry date can
  // be entered after ticking a box.
  let { id, label, stored = false, env = false, value = $bindable(''), expires = $bindable(undefined), autocomplete = 'new-password' } = $props();
  let replacing = $state(false);
  let withExpiry = $state(!!expires);
  $effect(() => {
    if (!withExpiry && expires) expires = '';
  });
  // Once the entered value is gone again, after saving or by clearing it, the stored one shows as stored.
  let entered = false;
  $effect(() => {
    if (value) entered = true;
    else if (entered) {
      entered = false;
      if (stored) replacing = false;
    }
  });
</script>

<div class="form-row">
  <label for={id}>{label}</label>
  {#if env}
    <span class="field secret-state" id={id + '-env'}>{tr('secret.from_environment')}</span>
  {:else if stored && !replacing}
    <div class="row secret-stored" style="flex-wrap: nowrap">
      <span class="field secret-state" id={id + '-state'}>{tr('secret.stored')}</span>
      <button class="btn" type="button" id={id + '-replace'} onclick={() => (replacing = true)}>{tr('secret.replace')}</button>
    </div>
  {:else}
    <input class="field" {id} type="password" {autocomplete} bind:value />
  {/if}
  {#if expires !== undefined}
    <label class="check"><input type="checkbox" id={id + '-expiry-on'} bind:checked={withExpiry} /> {tr('secret.set_expiry')}</label>
    {#if withExpiry}<input class="field" id={id + '-expiry'} type="date" bind:value={expires} />{/if}
  {/if}
</div>
