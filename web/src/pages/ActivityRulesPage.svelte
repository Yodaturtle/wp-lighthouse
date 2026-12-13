<script>
  // The rules that turn activity on the sites into notifications, for whoever manages a group.
  import ActivityTabs from '../components/ActivityTabs.svelte';
  import ActivityRules from '../components/ActivityRules.svelte';
</script>

<ActivityTabs current="activity-rules" />

<div class="card">
  <ActivityRules />
</div>
