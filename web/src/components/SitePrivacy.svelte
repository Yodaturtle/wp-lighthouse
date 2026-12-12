<script>
  import { tr } from '../lib/i18n.js';
  // The structured privacy report of one plugin of a site, as Lighthouse read it last, with
  // the PDF export for this plugin and for all plugins of the site.
  import { get } from '../lib/api.js';
  import { fmtDate } from '../lib/format.js';
  import Loading from './Loading.svelte';
  import PrivacyView from './PrivacyView.svelte';

  let { site, slug } = $props();
  let view = $state(null);
  let error = $state('');

  $effect(() => {
    view = null;
    error = '';
    get(`/api/sites/${encodeURIComponent(site.id)}/privacy/report?slug=${encodeURIComponent(slug)}`)
      .then((v) => (view = v))
      .catch((err) => (error = err.message));
  });
</script>

<div class="site-privacy" id="site-privacy">
  <div class="section-head">
    <h2>{tr('privacy.report_title')}</h2>
    <span class="page-actions">
      <a class="btn" id="privacy-pdf" href={`/api/sites/${site.id}/privacy.pdf?slug=${encodeURIComponent(slug)}`} download>{tr('privacy.export_pdf')}</a>
      <a class="btn" id="privacy-pdf-site" href={`/api/sites/${site.id}/privacy.pdf`} download title={tr('privacy.export_site_pdf_hint')}>{tr('privacy.export_site_pdf')}</a>
    </span>
  </div>
  {#if error}
    <div class="banner"><span>{error}</span></div>
  {:else if !view}
    <Loading />
  {:else}
    <PrivacyView {view} extra={[{ label: tr('privacy.col_fetched'), value: fmtDate(view.fetched_at) }, { label: tr('privacy.col_changed'), value: fmtDate(view.changed_at) }]} />
  {/if}
</div>
