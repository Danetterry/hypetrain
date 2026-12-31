<script>
  import { onMount } from 'svelte';
  import { api } from './api.js';
  import SourcePicker from './SourcePicker.svelte';

  let { route = $bindable() } = $props();
  let list = $state.raw([]), selected = $state(''), loading = $state(true), problem = $state('');

  let catalogRequest;
  async function load() {
    catalogRequest?.abort();
    const controller = new AbortController();
    catalogRequest = controller;
    loading = true;
    problem = '';
    try {
      const catalog = await api('/hub-routes', { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]) });
      if (controller.signal.aborted || catalogRequest !== controller) return;
      list = Object.entries(catalog).flatMap(([namespace, site]) =>
        Object.entries(site.routes ?? {}).map(([path, item]) => {
          const template = `/${namespace}${path}`;
          return [template, {
            name: [site.name || namespace, item.name].filter(Boolean).join(' · '),
            uri: site.url,
            detail: template,
            example: item.example,
          }];
        }),
      ).sort((a, b) => a[1].name.localeCompare(b[1].name));
      if (!list.length) problem = 'В каталоге RSSHub нет маршрутов.';
    } catch (e) {
      if (!controller.signal.aborted && catalogRequest === controller) problem = e.message;
    } finally {
      if (!controller.signal.aborted && catalogRequest === controller) loading = false;
    }
  }
  function choose(template) {
    selected = template;
    const example = list.find(([id]) => id === template)[1].example;
    route = example?.startsWith('/') ? example : template;
  }
  onMount(() => { load(); return () => catalogRequest?.abort(); });
</script>

{#if loading}
  <p role="status"><span class="loading loading-sm"></span> Загружаем каталог…</p>
{:else if problem}
  <p role="alert" class="text-error">{problem}</p>
  <button type="button" class="btn" onclick={load}>Повторить</button>
{:else}
  <SourcePicker {list} {selected} {choose} label="Источник RSSHub" plural="Маршруты" />
  {#if selected}
    <p class="text-sm text-mute wrap-anywhere">Шаблон: {selected}</p>
  {/if}
{/if}
