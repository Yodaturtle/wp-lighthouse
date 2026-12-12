<script module>
  // The kind of a file entry for its symbol: folder, link or the kind of file by its ending.
  const KINDS = [
    ['code', /\.(php|phtml|js|mjs|cjs|ts|css|scss|less|html?|json|xml|twig|tpl|inc|sh|py|rb|sql)$/i],
    ['image', /\.(png|jpe?g|gif|webp|avif|svg|ico|bmp|tiff?)$/i],
    ['archive', /\.(zip|gz|tgz|tar|bz2|xz|7z|rar|wpress)$/i],
    ['text', /\.(txt|md|log|ini|conf|ya?ml|csv|po|pot|mo|lock|env)$|^\.htaccess$|^\.user\.ini$|^(readme|license|changelog)$/i]
  ];
  export function fileKind(entry) {
    if (entry.type === 'link') return 'link';
    if (entry.dir) return 'folder';
    for (const [kind, re] of KINDS) if (re.test(entry.name)) return kind;
    return 'file';
  }
</script>

<script>
  // A small symbol in front of the name of a file entry; up is the row that leads one level higher.
  let { kind = 'file' } = $props();
</script>

<svg class="file-icon {kind}" viewBox="0 0 16 16" aria-hidden="true">
  {#if kind === 'up'}
    <path d="M13 13H8a3 3 0 0 1-3-3V3" /><path d="M2 6l3-3 3 3" />
  {:else if kind === 'folder' || kind === 'link'}
    <path class="fill" d="M1.5 3.5h4.2l1.5 1.8h7.3v8.2h-13z" />
    {#if kind === 'link'}<path d="M7 11.5l3.5-3.5M8 8h2.5v2.5" />{/if}
  {:else}
    <path d="M3.5 1.5h6L12.5 4.5v10h-9z" /><path d="M9.5 1.5v3h3" />
    {#if kind === 'code'}
      <path d="M6.5 8L5 9.75 6.5 11.5M9.5 8L11 9.75 9.5 11.5" />
    {:else if kind === 'image'}
      <circle cx="6.5" cy="7.5" r="1" /><path d="M3.5 12.5l2.5-2.5 1.5 1.5 2-2 3 3" />
    {:else if kind === 'archive'}
      <path d="M6.5 2v1.2M7.5 3.2v1.2M6.5 4.4v1.2M7.5 5.6v1.2" /><path d="M6 8.2h2v2.3H6z" />
    {:else if kind === 'text'}
      <path d="M5.5 8h5M5.5 10h5M5.5 12h3" />
    {/if}
  {/if}
</svg>
