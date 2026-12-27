<script>
  import { onMount } from 'svelte';
  import { api } from './api.js';

  let version = $state('');
  let loading = $state(true);

  onMount(() => {
    let active = true;
    api('/version').then((data) => {
      if (active && typeof data?.version === 'string' && /^[a-f0-9]{7,64}$/i.test(data.version.trim())) {
        version = data.version.trim().slice(0, 7).toLowerCase();
      }
    }).catch(() => {
      // An older server or a missing build hash does not imply the latest commit.
    }).finally(() => {
      if (active) loading = false;
    });
    return () => { active = false; };
  });
</script>

<p class="text-sm text-mute px-4 md:px-10 pb-6 flex gap-2 items-center" aria-label="Версия Hypetrain">
  Версия: <code class="num font-mono text-ink">{loading ? 'проверка…' : version || 'не определена'}</code>
</p>
