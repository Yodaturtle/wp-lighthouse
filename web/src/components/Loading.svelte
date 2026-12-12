<script>
  import { tr } from '../lib/i18n.js';
  // One loading indicator for the whole interface.
  let { label = tr('common.loading_short'), inline = false } = $props();
</script>

<div class="loading" class:inline role="status" aria-live="polite"><span class="spinner" aria-hidden="true"></span><span>{label}</span></div>
