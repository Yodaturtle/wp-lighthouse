<script>
  import { tr } from '../lib/i18n.js';
  // The privacy report of this application: which kinds of data it processes and how long it
  // keeps them. A report only; the server builds it from its register and the settings in force.
  import { onMount } from 'svelte';
  import { get } from '../lib/api.js';
  import { fail } from '../lib/app.svelte.js';
  import Loading from './Loading.svelte';
  import PrivacyView from './PrivacyView.svelte';

  let view = $state(null);

  onMount(async () => {
    try {
      view = (await get('/api/privacy')).view;
    } catch (err) {
      fail(err);
    }
  });
</script>

{#if !view}
  <Loading />
{:else}
  <div style="padding: 18px; max-width: 980px" id="privacy-report">
    <div class="section-head">
      <h2>{tr('privacy.report_title')}</h2>
      <span class="page-actions"><a class="btn" id="privacy-export-pdf" href="/api/privacy/report.pdf" download>{tr('privacy.export_pdf')}</a><a class="btn" id="privacy-export" href="/api/privacy/report.md">{tr('privacy.export_markdown')}</a><a class="btn" id="privacy-export-json" href="/api/privacy/report.json">{tr('privacy.export_json')}</a></span>
    </div>
    <PrivacyView {view} />
  </div>
{/if}
