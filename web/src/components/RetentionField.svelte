<script>
  import { tr } from '../lib/i18n.js';
  // A retention period in days, with the choice to keep for good. The value 0 means "for
  // good"; the number last entered comes back when the choice is taken away again.

  // fallback: the days shown when "for good" is unticked and no number was entered before.
  // row draws it as a line of a settings list: the name on the left, the field on the right.
  let { id, label, value = $bindable(), fallback = 90, row = false } = $props();

  let last = $state(0);
  const forever = $derived(value === 0);

  function toggle(e) {
    if (e.target.checked) {
      last = Number(value) || last;
      value = 0;
    } else {
      value = last || fallback;
    }
  }
</script>

{#snippet control()}
  <div class="row" style="flex-wrap: nowrap; gap: 12px">
    <input class="field" {id} type="number" min="1" max="3650" required={!forever} disabled={forever} value={forever ? '' : (value ?? '')} oninput={(e) => (value = e.target.value === '' ? null : Number(e.target.value))} />
    <label class="check" style="white-space: nowrap"><input type="checkbox" id={id + '-forever'} checked={forever} onchange={toggle} /> {tr('common.keep_forever')}</label>
  </div>
{/snippet}

{#if row}
  <div class="setting retention-row" data-field={id}>
    <div class="setting-text"><label for={id}>{label}</label></div>
    <div class="setting-control">{@render control()}</div>
  </div>
{:else}
  <div class="form-row">
    <label for={id}>{label}</label>
    {@render control()}
  </div>
{/if}
