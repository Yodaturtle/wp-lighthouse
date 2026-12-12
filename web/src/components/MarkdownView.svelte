<script>
  // Shows a Markdown document. marked turns it into HTML, DOMPurify removes everything that could run.
  import { marked } from 'marked';
  import DOMPurify from 'dompurify';

  let { source = '' } = $props();

  DOMPurify.addHook('afterSanitizeAttributes', (node) => {
    if (node.tagName === 'A' && node.getAttribute('href')) {
      node.setAttribute('target', '_blank');
      node.setAttribute('rel', 'noopener noreferrer');
    }
  });

  const html = $derived(DOMPurify.sanitize(marked.parse(source, { gfm: true, async: false }), { USE_PROFILES: { html: true } }));
</script>

<div class="markdown">{@html html}</div>
