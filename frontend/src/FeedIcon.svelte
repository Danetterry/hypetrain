<script>
  import Icon from './Icon.svelte';

  let { feed } = $props();
  let broken = $state('');
</script>

{#if feed.last_error}
  <Icon name="warning" class="text-error" size={18} />
{:else if feed.icon_url && feed.icon_url !== broken}
  <img src={feed.icon_url} alt="" width="18" height="18" draggable="false" loading="lazy"
    class="feed-icon size-[18px] shrink-0 rounded-[3px] object-contain" onerror={() => broken = feed.icon_url} />
{:else}
  <Icon name="rss_feed" class="feed-icon" size={18} />
{/if}
