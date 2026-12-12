<script>
  import { tr } from '../lib/i18n.js';
  // Draws a QR code as plain SVG, without any markup produced outside this component.
  import qrcode from 'qrcode-generator';

  let { text, size = 180 } = $props();

  const code = $derived.by(() => {
    const qr = qrcode(0, 'M');
    qr.addData(text);
    qr.make();
    const n = qr.getModuleCount();
    let path = '';
    for (let r = 0; r < n; r++) {
      for (let c = 0; c < n; c++) {
        if (qr.isDark(r, c)) path += `M${c + 4},${r + 4}h1v1h-1z`;
      }
    }
    return { n: n + 8, path }; // four modules of quiet zone on every side, as scanners expect
  });
</script>

<svg class="qr" width={size} height={size} viewBox="0 0 {code.n} {code.n}" role="img" aria-label={tr('qr_code.qr_code')} shape-rendering="crispEdges">
  <rect width={code.n} height={code.n} fill="#fff" />
  <path d={code.path} fill="#000" />
</svg>

<style>
  .qr {
    border-radius: 6px;
    border: 1px solid var(--border);
  }
</style>
