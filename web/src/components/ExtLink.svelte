<script>
  // An address that opens in a new tab; inside a clickable row it does not open the row.
  let { href, text = '', title = '' } = $props();
</script>

<a class="ext-link" {href} target="_blank" rel="noopener noreferrer" title={title || href} onclick={(e) => e.stopPropagation()}>
  <span class="ext-text">{text || href}</span>
  <svg class="ext-icon" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
    <path d="M9 2h5v5M14 2 7.5 8.5M12 9.5V13a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1h3.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
  </svg>
</a>
