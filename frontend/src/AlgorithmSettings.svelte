<script>
  import Icon from './Icon.svelte';
  import NumberControl from './NumberControl.svelte';
  let { cfg = $bindable(), disabled } = $props();
  const fields = [
    [
      'half_life',
      'Полураспад интересов, дней',
      0,
      36500,
      1,
      'Вес личной оценки за этот срок уменьшается вдвое. 0 отключает затухание.',
    ],
    ['feed_prior', 'Сглаживание фида', 0.1, 10000, 0.1, 'Сколько условных средних оценок добавить источнику.'],
    ['feed_weight', 'Влияние фида', 0, 1, 0.01, 'Доля поправки на средний рейтинг источника.'],
    [
      'ridge_limit',
      'Предел поправки Ridge в баллах',
      0,
      1,
      0.01,
      '0 отключает коррекцию. Она применяется только при снижении ошибки на отложенных оценках.',
    ],
    [
      'mmr',
      'Релевантность MMR',
      0,
      1,
      0.01,
      '1 сохраняет приоритет прогноза, меньшие значения усиливают разнообразие.',
    ],
    ['explore', 'Linear Thompson Sampling', 0, 5, 1, 'Сколько позиций из десяти отдать исследованию. 0 отключает.'],
    ['thompson_scale', 'Разброс Thompson Sampling', 0.01, 5, 0.01, 'Чем выше, тем смелее подбор новых тем.'],
    [
      'control_percent',
      'Контрольная группа, %',
      0,
      100,
      1,
      'Доля новых сессий с сортировкой только по прогнозу, без MMR и исследования.',
    ],
  ];
</script>

<section class="card">
  <h2 class="card-h"><Icon name="psychology" />Рекомендации</h2>
  <div class="cell panel-inset py-4 flex flex-col gap-2">
    <label for="ranking-mode" class="font-semibold">Режим ленты</label>
    <select id="ranking-mode" class="select w-full" {disabled} bind:value={cfg.ranking_mode}>
      <option value="classic">Классический</option>
      <option value="fast">Быстрая лента (как в X)</option>
    </select>
    <p class="text-sm text-mute m-0">
      {#if cfg.ranking_mode === 'fast'}
        Ваши оценки — основной сигнал интереса. Просмотр и чтение лишь немного уменьшают повторные показы, не заменяя оценки. Свежие статьи поднимаются до построения векторов; добавлено разнообразие тем и место для непрочитанного архива.
      {:else}
        Стабильный порядок в течение сессии, KNN, MMR и Thompson Sampling.
      {/if}
    </p>
  </div>
  {#each fields as [name, title, min, max, step, hint]}
    <NumberControl {name} {title} {min} {max} {step} {hint} {disabled} bind:value={cfg[name]} />
  {/each}
  <p class="text-sm text-mute border-t border-line panel-body">
    Настройки классического алгоритма создают новую версию для сравнения метрик. Быстрая лента использует тот же базовый прогноз и свежие личные оценки, но не смешивает своей динамической выдачей статистику классических сессий. Все оценки сохраняются.
  </p>
</section>
