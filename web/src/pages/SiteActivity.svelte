<script>
  import { tr } from '../lib/i18n.js';
  // The activity of all sites the account manages: who did what in WordPress.
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import ActivityList from '../components/ActivityList.svelte';
</script>

<ActivityTabs current="site-activity" />

<div class="card">
  <ActivityList />
</div>
