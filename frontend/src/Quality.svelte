<script>
  import Icon from './Icon.svelte';
  import { fmt } from './format.js';
  let { stats, cfg } = $props();
  const required = $derived(
    Math.max((cfg?.min_train ?? 10) + 3, Math.floor((((cfg?.min_train ?? 10) - 1) * 5) / 4) + 1),
  );
  const groups = $derived(stats?.quality ?? []);
  let selected = $state('');
  const key = (g) => g.version + '-' + g.control;
  const current = $derived(groups.find((g) => key(g) === selected) ?? groups[0]);
  const other = $derived(groups.find((g) => g.version === current?.version && g.control !== current?.control));
  const pct = (v) => (v == null ? '—' : (v * 100).toFixed(1) + '%');
  const label = (g) => (g.control ? 'Контроль' : 'Рекомендации') + ' · ' + g.model + ' · ' + g.version.slice(-8);
</script>

<div class="px-5 py-4 flex flex-col gap-4">
  <div class="flex flex-wrap items-center gap-2 text-sm text-mute">
    <span>За 90 дней</span><span>·</span><span>Личных оценок {stats?.personal ?? '—'}</span>
    <span>·</span><span>
      Ridge {stats?.ridge_active ? 'активна' : cfg?.ridge_limit === 0 ? 'отключена' : 'без поправки'}
    </span>
  </div>
  {#if stats?.labels != null}
    <div class="grid gap-4 grid-cols-[repeat(auto-fit,minmax(min(100%,210px),1fr))] text-sm">
      {#if cfg?.ridge_limit > 0}
        <div>
          <div class="flex justify-between gap-3">
            <strong>Проверка Ridge</strong><span class="num">{stats.labels} / {required}</span>
          </div>
          <progress
            class="progress h-1.5 w-full"
            aria-label="Оценок для проверки регрессии"
            value={Math.min(required, stats.labels)}
            max={required}
          ></progress>
          <span class="text-mute">
            {stats.labels < required
              ? 'Нужны первые оценки рекомендаций этой версии'
              : stats.ridge_active
                ? 'Поправка снизила ошибку'
                : 'Базовый прогноз точнее или равен'}
          </span>
        </div>
      {/if}
      {#if cfg?.ranking_mode !== 'fast'}
      <div>
        <div class="flex justify-between gap-3">
          <strong>Стартовая адаптация</strong><span class="num">{pct(stats.cold_weight)}</span>
        </div>
        <progress class="progress h-1.5 w-full" aria-label="Вес стартовой адаптации" value={stats.cold_weight ?? 0} max="1"
        ></progress>
        <span class="text-mute">
          {stats.cold_weight > 0 ? 'Свежие темы из ваших подписок; первые оценки сразу меняют подборку' : 'Подборка опирается на ваши оценки'}
        </span>
      </div>
      {:else}<p class="text-mute">Быстрая лента учитывает последние оценки и осознанное чтение.</p>{/if}
    </div>
  {/if}
  {#if current}
    <div class="relative">
      <select
        aria-label="Версия рекомендаций"
        class="select w-full max-w-full bg-none! pr-10"
        value={key(current)}
        onchange={(e) => (selected = e.currentTarget.value)}
      >
        {#each groups as group}<option value={key(group)}>{label(group)}</option>{/each}
      </select>
      <Icon name="chevron_left" class="absolute right-3 top-1/2 -translate-y-1/2 -rotate-90 pointer-events-none" />
    </div>
    <div class="metrics">
      {#each [['MAE', fmt(current.mae), 'Средняя ошибка в баллах'], ['RMSE', fmt(current.rmse), 'С учётом крупных ошибок'], ['Precision@10', pct(current.precision10), 'Доля оценок от 4 баллов'], ['NDCG@10', fmt(current.ndcg10, 3), 'Качество порядка'], ['Разнообразие', fmt(current.diversity10), 'Расстояние в топ-10'], ['Охват фидов', current.sources + ' / ' + current.available, 'Источники в показах'], ['Исследование', pct(current.success), 'От 4 баллов среди оценённых'], ['Отклик', pct(current.rated / current.shown), current.rated + ' оценок из ' + current.shown + ' показов']] as [name, value, hint]}
        <div>
          <span>{name}</span><strong class="num block text-2xl">{value}</strong><small class="text-mute">{hint}</small>
        </div>
      {/each}
    </div>
    <div class="text-sm text-mute">
      <p>
        Полных десяток {current.full_lists}, оценены целиком {current.complete}. Только они входят в Precision и NDCG.
      </p>
      <p>Linear Thompson Sampling · {current.explored} показов, {current.explored_rated} оценок.</p>
    </div>
    <details class="group">
      <summary class="flex items-center gap-1 cursor-pointer font-bold py-2">
        <Icon name="chevron_left" class="rotate-180 group-open:rotate-270 transition-transform" />
        Сравнение и калибровка
      </summary>
      <p class="text-sm">
        MAE по этапам · KNN {fmt(current.knn_mae)} · базовый прогноз {fmt(current.base_mae)} · итог {fmt(current.mae)}
      </p>
      {#if other}
        <p class="text-sm mt-2">
          {label(other)} · {other.shown} показов · MAE {fmt(other.mae)} · NDCG@10 {fmt(other.ndcg10, 3)} · отклик {pct(
            other.rated / other.shown,
          )}
        </p>
      {:else}<p class="text-sm mt-2">Для этой версии ещё нет второй группы для сравнения.</p>{/if}
      {#each current.calibration ?? [] as bin}
        <div class="mt-3 text-sm">
          <div class="flex justify-between flex-wrap gap-1">
            <span>Прогноз {fmt(bin.predicted)}</span><span>Факт {fmt(bin.actual)} · {bin.n} оц.</span>
          </div>
          <progress class="progress w-full h-1" aria-label="Средняя оценка" value={bin.actual} max="5"></progress>
        </div>
      {:else}<p class="mt-2 text-sm text-mute">Калибровка появится после первой оценки.</p>{/each}
    </details>
  {:else}
    <p>
      {!stats
        ? 'Ожидаем статистику'
        : 'Откройте «Все статьи» с сортировкой по рангу. После первых показов здесь появятся охват и отклик, а после ваших оценок — точность прогнозов.'}
    </p>
    <span class="text-sm text-mute">Стартовые примеры, повторные оценки и пропуски не влияют на точность.</span>
  {/if}
</div>

<style>
  .metrics {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 175px), 1fr));
    gap: 1.2rem;
  }
  .metrics > div {
    border-top: 1px solid var(--rule);
    padding-top: 0.6rem;
  }
</style>
