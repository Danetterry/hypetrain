<script>
  let { status } = $props();
  const mb = (n) => (n / 1e6).toLocaleString('ru', { maximumFractionDigits: 1 });
</script>

{#snippet task(step, fallback)}
  {@const percent = step?.total ? Math.min(100, Math.floor((100 * step.done) / step.total)) : null}
  <div class="job">
    <div class="progress-labels flex flex-wrap items-center gap-x-4 gap-y-1">
      <strong role="status">{step?.stage || fallback}</strong>
      {#if percent != null}
        <span class="num text-sm ml-auto">
          {#if step.unit === 'байт'}{mb(step.done)} / {mb(step.total)} МБ
          {:else}{step.done} / {step.total} {step.unit}{/if}
          · {percent}%
        </span>
      {/if}
    </div>
    <progress
      class="progress w-full h-1 mt-2 block"
      aria-label={step?.stage || fallback}
      max="100"
      value={percent ?? undefined}
    ></progress>
    {#if step?.detail}<p class="text-sm text-mute truncate">{step.detail}</p>{/if}
  </div>
{/snippet}
{#if status?.running || status?.pulling}
  <div class="progress-panel sticky top-0 z-20 bg-card border-b border-line grid gap-2 flex-none">
    {#if status.pulling}{@render task(status.download, 'Подключение к Ollama')}{/if}
    {#if status.running}{@render task(status.work, 'Подготовка обработки')}{/if}
    {#if status.queued && status.work?.stage !== 'В очереди'}<small>В очереди есть ещё один пересчёт</small>{/if}
  </div>
{/if}
