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
  {#each fields as [name, title, min, max, step, hint]}
    <NumberControl {name} {title} {min} {max} {step} {hint} {disabled} bind:value={cfg[name]} />
  {/each}
  <p class="text-sm text-mute border-t border-line p-5">
    Изменение алгоритмов создаёт новую версию для сравнения метрик. Для обучения используются оценки этой версии.
    Сохранённые личные оценки остаются в KNN.
  </p>
</section>
