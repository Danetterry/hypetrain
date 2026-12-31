<script>
  let { daily } = $props();
  let period = $state(14);
  let preview = $state('');
  let selected = $state('');
  const days = $derived((daily ?? []).slice(-period));
  const sum = $derived(days.reduce((total, day) => total + day.n, 0));
  const peak = $derived(Math.max(1, ...days.map((day) => day.n)));
  const current = $derived(days.find((day) => day.day === (preview || selected)));
</script>

<div class="flex flex-wrap flex-1">
  <div class="cell flex-[1_1_154px] panel-body flex flex-col gap-1">
    <span class="text-mute text-sm" aria-live="polite">{current?.day ?? 'За период'}</span>
    <strong class="text-3xl num">{daily ? (current?.n ?? sum) : '—'}</strong>
    <div class="join mt-auto pt-3">
      {#each [7, 14] as n}
        <button
          class="btn join-item btn-sm px-2"
          class:btn-primary={period === n}
          aria-pressed={period === n}
          onclick={() => {
            period = n;
            preview = '';
            selected = '';
          }}
        >
          {n} дней
        </button>
      {/each}
    </div>
  </div>
  {#if !daily || !sum}
    <p class="flex-1 panel-body min-w-40 text-mute self-center">{daily ? 'За этот период публикаций нет' : 'Нет данных'}</p>
  {:else}
    <div
      role="group"
      aria-label="Число публикаций по дням"
      class:week={days.length <= 7}
      class="days flex-[4_1_410px] min-w-0 panel-inset py-4 flex"
    >
      {#each days as d, k (d.day)}
        <button
          class="flex-1 min-w-0 flex flex-col day justify-end items-center gap-2"
          aria-pressed={selected === d.day}
          aria-label="{d.day} — {d.n}"
          onpointerenter={(e) => {
            if (e.pointerType !== 'touch') preview = d.day;
          }}
          onpointerleave={() => (preview = '')}
          onfocus={(e) => {
            if (e.currentTarget.matches(':focus-visible')) preview = d.day;
          }}
          onblur={() => (preview = '')}
          onclick={() => (selected = selected === d.day ? '' : d.day)}
        >
          <span class="bar-track">
            <span
              class="grow-y w-full rounded-t-sm"
              style:background={selected === d.day ? 'currentColor' : d.n ? 'var(--muted)' : 'var(--rule)'}
              style:height={Math.max(2, (d.n / peak) * 100) + 'px'}
              style:animation-delay={k * 22 + 'ms'}
            ></span>
          </span>
          <span class="text-xs num">{d.day}</span>
        </button>
      {/each}
    </div>
  {/if}
</div>

<style>
  .days {
    container: plot / inline-size;
  }
  .day .num {
    min-height: 18px;
  }
  @container plot (width < 480px) {
    .days:not(.week) .num {
      writing-mode: vertical-rl;
      transform: rotate(180deg);
      font-size: 11px;
    }
  }
  .bar-track {
    display: flex;
    align-items: flex-end;
    height: 100px;
    width: calc(100% - 8px);
    border-radius: 4px 4px 0 0;
    transition: background-color 0.16s;
  }
  .day:is(:hover, :focus-visible) .bar-track {
    background: var(--color-base-300);
  }
  .day:is(:hover, :focus-visible, [aria-pressed='true']) .num {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  @container (width < 610px) {
    .days {
      padding-inline: 10px;
    }
    .bar-track {
      width: calc(100% - 4px);
    }
  }
</style>
